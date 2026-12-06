package kuma_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	kuma "github.com/breml/go-uptime-kuma-client"
)

// upgradeRaceSession is an engine.io session of upgradeRaceServer.
type upgradeRaceSession struct {
	// probed is closed once the client probed the WebSocket of the session.
	probed    chan struct{}
	probeOnce sync.Once
	// pendingPolls counts the polls of the session the server holds.
	pendingPolls int
}

// upgradeRaceServer is an Uptime Kuma 2.x server with authentication disabled
// that offers the upgrade to WebSocket, and that treats a long-polling request
// the way Node's engine.io does: a request the client closes before it was
// answered is a transport error, which ends the session, and an upgrade on a
// session that ended is answered with a 400 "Session ID unknown". A poll is
// held until the client probes the WebSocket of its session, and then answered
// with a noop, which is what engine.io does to let the poll go.
//
// A client that cancels the pending poll before it upgrades, which is what
// the socket.io library does, loses its session to that, see issue 451.
type upgradeRaceServer struct {
	mu       sync.Mutex
	sessions map[string]*upgradeRaceSession
	// handshakes counts the engine.io handshakes, earlyCloses the polls the
	// client closed before they were answered.
	handshakes  int
	earlyCloses int
	// pendingPolls counts the polls the server holds.
	pendingPolls int
	// unansweredPolls makes the server hold every poll until the client
	// closes it, as a proxy that holds the noop back does.
	unansweredPolls bool
	// apiKey makes the server an Uptime Kuma 3.x server that takes the client
	// for authenticated by its API key, so a Resync replaces the connection.
	apiKey bool
	// silentUpgrades makes the server take the connection of an upgrade and
	// never answer the handshake, as a proxy that hangs does. The connections
	// the client closed are sent to silentClosed.
	silentUpgrades bool
	// splitRefusals makes the server send the head and the body of a refused
	// upgrade apart, as a proxy can.
	splitRefusals bool
	silentClosed  chan struct{}
	// refuseUpgrades is how many more upgrades the server answers as for a
	// session it no longer knows, whether it does or not.
	refuseUpgrades int
	// sockets are the WebSocket connections that are up, which drop closes.
	sockets map[*upgradeRaceSocket]struct{}
}

// upgradeRaceSocket is one WebSocket connection of upgradeRaceServer.
type upgradeRaceSocket struct {
	closed    chan struct{}
	closeOnce sync.Once
}

func newUpgradeRaceServer(t *testing.T) (server *upgradeRaceServer, url string) {
	t.Helper()

	server = &upgradeRaceServer{
		sessions: map[string]*upgradeRaceSession{},
		sockets:  map[*upgradeRaceSocket]struct{}{},
	}

	httpServer := httptest.NewServer(server)
	t.Cleanup(func() {
		server.drop()
		httpServer.CloseClientConnections()
		httpServer.Close()
	})

	return server, httpServer.URL
}

func (s *upgradeRaceServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("sid")

	switch {
	case r.URL.Path == "/api/auth/ok":
		s.mu.Lock()
		apiKey := s.apiKey
		s.mu.Unlock()

		if !apiKey {
			http.NotFound(w, r)

			return
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))

	case r.URL.Query().Get("transport") == "websocket":
		s.serveWebSocket(w, r, sid)

	case r.Method == http.MethodGet && sid == "":
		s.serveHandshake(w)

	case r.Method == http.MethodPost:
		_, _ = io.Copy(io.Discard, r.Body)

		if s.session(sid) == nil {
			sessionIDUnknown(w)

			return
		}

		_, _ = w.Write([]byte("ok"))

	default:
		s.servePoll(w, r, sid)
	}
}

func (s *upgradeRaceServer) serveHandshake(w http.ResponseWriter) {
	s.mu.Lock()
	s.handshakes++
	sid := fmt.Sprintf("race-sid-%d", s.handshakes)
	s.sessions[sid] = &upgradeRaceSession{probed: make(chan struct{})}
	s.mu.Unlock()

	data, err := json.Marshal(map[string]any{
		"sid":          sid,
		"upgrades":     []string{"websocket"},
		"pingInterval": 25000,
		"pingTimeout":  20000,
		"maxPayload":   1000000,
	})
	if err != nil {
		http.Error(w, "marshal handshake", http.StatusInternalServerError)

		return
	}

	_, _ = w.Write(append([]byte("0"), data...))
}

func (s *upgradeRaceServer) servePoll(w http.ResponseWriter, r *http.Request, sid string) {
	session := s.session(sid)
	if session == nil {
		sessionIDUnknown(w)

		return
	}

	s.mu.Lock()
	s.pendingPolls++
	session.pendingPolls++
	probed := session.probed

	if s.unansweredPolls {
		probed = nil
	}

	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.pendingPolls--
		session.pendingPolls--
		s.mu.Unlock()
	}()

	select {
	case <-probed:
		_, _ = w.Write([]byte("6"))

	case <-r.Context().Done():
		s.mu.Lock()
		s.earlyCloses++
		delete(s.sessions, sid)
		s.mu.Unlock()
	}
}

// upgradeGrace is how long the server lets a poll the client closed take to
// be noticed before it looks the session of an upgrade up.
const upgradeGrace = 50 * time.Millisecond

func (s *upgradeRaceServer) serveWebSocket(w http.ResponseWriter, r *http.Request, sid string) {
	time.Sleep(upgradeGrace)

	s.mu.Lock()
	session, silent, split := s.sessions[sid], s.silentUpgrades, s.splitRefusals
	s.mu.Unlock()

	if silent {
		s.serveSilentUpgrade(w)

		return
	}

	s.mu.Lock()

	if s.refuseUpgrades > 0 {
		s.refuseUpgrades--
		delete(s.sessions, sid)

		session = nil
	}

	s.mu.Unlock()

	if session == nil && split {
		sessionIDUnknownSplit(w)

		return
	}

	if session == nil {
		sessionIDUnknown(w)

		return
	}

	conn, err := wsHandshake(w, r)
	if err != nil {
		return
	}

	defer conn.Close()

	socket := &upgradeRaceSocket{closed: make(chan struct{})}

	s.mu.Lock()
	s.sockets[socket] = struct{}{}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.sockets, socket)
		s.mu.Unlock()
	}()

	probe, err := wsReadText(conn)
	if err != nil || probe != "2probe" {
		return
	}

	session.probeOnce.Do(func() { close(session.probed) })

	// The probe's answer, the upgrade packet and the socket.io CONNECT.
	for _, step := range []string{"3probe", "read", "read"} {
		if step == "read" {
			_, err = wsReadText(conn)
		} else {
			err = wsSendText(conn, step)
		}

		if err != nil {
			return
		}
	}

	s.mu.Lock()
	authMode := `42["autoLogin"]`

	if s.apiKey {
		authMode = `42["session","admin"]`
	}

	s.mu.Unlock()

	for _, msg := range []string{
		`40{"sid":"race-socket"}`,
		authMode,
		`42["monitorList",{}]`,
		`42["notificationList",[]]`,
		`42["statusPageList",{}]`,
	} {
		if wsSendText(conn, msg) != nil {
			return
		}
	}

	go func() {
		for {
			_, readErr := wsReadText(conn)
			if readErr != nil {
				return
			}
		}
	}()

	select {
	case <-socket.closed:
	case <-r.Context().Done():
	}
}

// serveSilentUpgrade takes the connection of an upgrade and reads from it
// until the client closes it, without answering.
func (s *upgradeRaceServer) serveSilentUpgrade(w http.ResponseWriter) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}

	defer conn.Close()

	_, _ = io.Copy(io.Discard, conn)

	s.silentClosed <- struct{}{}
}

func (s *upgradeRaceServer) session(sid string) *upgradeRaceSession {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.sessions[sid]
}

// drop closes every WebSocket connection, as a server that shuts down does.
func (s *upgradeRaceServer) drop() {
	s.mu.Lock()
	defer s.mu.Unlock()

	for socket := range s.sockets {
		socket.closeOnce.Do(func() { close(socket.closed) })
	}
}

func (s *upgradeRaceServer) setUnansweredPolls() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.unansweredPolls = true
}

func (s *upgradeRaceServer) setSilentUpgrades() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.silentUpgrades = true
	s.silentClosed = make(chan struct{}, 1)
}

func (s *upgradeRaceServer) setSplitRefusals() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.splitRefusals = true
}

func (s *upgradeRaceServer) setAPIKey() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.apiKey = true
}

func (s *upgradeRaceServer) heldPolls() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.pendingPolls
}

func (s *upgradeRaceServer) setRefuseUpgrades(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.refuseUpgrades = n
}

// holdUpgradeForPoll makes the client wait with the upgrade to WebSocket until
// the server holds a poll, which is what lets the race of issue 451 happen
// every time, see kuma.SetStopPollingHook.
func (s *upgradeRaceServer) holdUpgradeForPoll(t *testing.T) {
	t.Helper()

	t.Cleanup(kuma.SetStopPollingHook(func() {
		deadline := time.Now().Add(2 * time.Second)

		for time.Now().Before(deadline) {
			s.mu.Lock()
			waiting := s.unprobedSessionsWithoutPoll()
			s.mu.Unlock()

			// Not an upgrade on this server, but a close, or another test's
			// connection, or the poll is pending.
			if waiting == 0 {
				return
			}

			time.Sleep(time.Millisecond)
		}
	}))
}

// unprobedSessionsWithoutPoll counts the sessions whose WebSocket was not
// probed yet and that have no poll pending. The caller holds s.mu.
func (s *upgradeRaceServer) unprobedSessionsWithoutPoll() int {
	count := 0

	for _, session := range s.sessions {
		select {
		case <-session.probed:
		default:
			if session.pendingPolls == 0 {
				count++
			}
		}
	}

	return count
}

// counts returns the handshakes and the polls the client closed early.
func (s *upgradeRaceServer) counts() (handshakes int, earlyCloses int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.handshakes, s.earlyCloses
}

// sessionIDUnknown answers a request on a session the server does not know,
// the way engine.io answers an upgrade on one.
func sessionIDUnknown(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(http.StatusBadRequest)
	_, _ = w.Write([]byte("Session ID unknown"))
}

// sessionIDUnknownSplit is sessionIDUnknown with the body sent after the head.
func sessionIDUnknownSplit(w http.ResponseWriter) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}

	defer conn.Close()

	_, err = conn.Write([]byte("HTTP/1.1 400 Bad Request\r\n" +
		"Content-Type: text/html\r\nContent-Length: 18\r\n\r\n"))
	if err != nil {
		return
	}

	time.Sleep(50 * time.Millisecond)

	_, _ = conn.Write([]byte("Session ID unknown"))
}

// TestNewUpgradeKeepsPendingPoll covers the upgrade to WebSocket against a
// server that ends the session when the client closes a pending poll before
// it was answered: the client has to leave the poll open, see issue 451. It
// sets a global hook, so it does not run in parallel.
//
//nolint:paralleltest // see above.
func TestNewUpgradeKeepsPendingPoll(t *testing.T) {
	server, url := newUpgradeRaceServer(t)
	server.holdUpgradeForPoll(t)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	kumaClient, err := kuma.New(ctx, url, "", "", kuma.WithConnectTimeout(5*time.Second))
	require.NoError(t, err)

	t.Cleanup(func() { _ = kumaClient.Disconnect() })

	handshakes, earlyCloses := server.counts()
	require.Equal(t, 1, handshakes, "connected without a retry")
	require.Zero(t, earlyCloses, "no poll was closed before it was answered")
}

// TestResyncUpgradeKeepsPendingPoll is TestNewUpgradeKeepsPendingPoll for the
// new connection of a Resync, which upgrades again every time.
//
//nolint:paralleltest // see TestNewUpgradeKeepsPendingPoll.
func TestResyncUpgradeKeepsPendingPoll(t *testing.T) {
	server, url := newUpgradeRaceServer(t)
	server.holdUpgradeForPoll(t)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	kumaClient, err := kuma.New(ctx, url, "", "", kuma.WithConnectTimeout(5*time.Second))
	require.NoError(t, err)

	t.Cleanup(func() { _ = kumaClient.Disconnect() })

	const resyncs = 5

	for range resyncs {
		server.drop()

		require.Eventually(t, func() bool {
			_, tagsErr := kumaClient.GetTags(ctx)

			return errors.Is(tagsErr, kuma.ErrConnectionLost)
		}, 5*time.Second, 10*time.Millisecond)

		require.NoError(t, kumaClient.Resync(ctx))
	}

	handshakes, earlyCloses := server.counts()
	require.Equal(t, 1+resyncs, handshakes, "reconnected without a retry")
	require.Zero(t, earlyCloses, "no poll was closed before it was answered")
}

// TestUnansweredPollEndsWithConnection covers a poll left open across the
// upgrade that the server never answers: it is closed with the connection it
// belongs to, on a Resync that replaces it and on Disconnect, instead of
// staying open for the life of the client.
//
//nolint:paralleltest // see TestNewUpgradeKeepsPendingPoll.
func TestUnansweredPollEndsWithConnection(t *testing.T) {
	server, url := newUpgradeRaceServer(t)
	server.setUnansweredPolls()
	server.setAPIKey()
	server.holdUpgradeForPoll(t)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	kumaClient, err := kuma.New(ctx, url, "", "",
		kuma.WithAPIKey("key"), kuma.WithConnectTimeout(5*time.Second))
	require.NoError(t, err)

	t.Cleanup(func() { _ = kumaClient.Disconnect() })

	require.Equal(t, 1, server.heldPolls(), "the poll of the upgrade is left open")

	require.NoError(t, kumaClient.Resync(ctx))

	require.Eventually(t, func() bool {
		return server.heldPolls() == 1
	}, 5*time.Second, 10*time.Millisecond, "the poll of the replaced connection is closed")

	require.NoError(t, kumaClient.Disconnect())

	require.Eventually(t, func() bool {
		return server.heldPolls() == 0
	}, 5*time.Second, 10*time.Millisecond, "the poll is closed with its connection")
}

// TestUnansweredPollEndsWithFailedConnect is
// TestUnansweredPollEndsWithConnection for a connection New gives up on.
//
//nolint:paralleltest // see TestNewUpgradeKeepsPendingPoll.
func TestUnansweredPollEndsWithFailedConnect(t *testing.T) {
	server, url := newUpgradeRaceServer(t)
	server.setUnansweredPolls()
	server.setRefuseUpgrades(2)
	server.holdUpgradeForPoll(t)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	_, err := kuma.New(ctx, url, "", "", kuma.WithConnectTimeout(5*time.Second))
	require.ErrorContains(t, err, `bad status: 400 Bad Request: "Session ID unknown"`)

	require.Eventually(t, func() bool {
		return server.heldPolls() == 0
	}, 5*time.Second, 10*time.Millisecond, "the polls are closed with their connections")
}

// TestNewUpgradeHandshakeTimeout covers an upgrade whose handshake the server
// never answers: New fails at its connect timeout, and the connection of the
// handshake is closed rather than left waiting for good.
func TestNewUpgradeHandshakeTimeout(t *testing.T) {
	t.Parallel()

	server, url := newUpgradeRaceServer(t)
	server.setSilentUpgrades()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	_, err := kuma.New(ctx, url, "", "", kuma.WithConnectTimeout(500*time.Millisecond))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, ctx.Err(), "New does not wait for its context")

	select {
	case <-server.silentClosed:
	case <-time.After(5 * time.Second):
		require.Fail(t, "the connection of the handshake was not closed")
	}
}

// TestNewRetriesUpgradeOnUnknownSession covers a server that forgets the
// session before the upgrade: New connects once more, with a new session.
func TestNewRetriesUpgradeOnUnknownSession(t *testing.T) {
	t.Parallel()

	server, url := newUpgradeRaceServer(t)
	server.setRefuseUpgrades(1)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	kumaClient, err := kuma.New(ctx, url, "", "", kuma.WithConnectTimeout(5*time.Second))
	require.NoError(t, err)

	t.Cleanup(func() { _ = kumaClient.Disconnect() })

	handshakes, _ := server.counts()
	require.Equal(t, 2, handshakes)
}

// TestNewRetriesUpgradeOnSplitRefusal is
// TestNewRetriesUpgradeOnUnknownSession for a refusal whose body arrives after
// its head, as it can behind a proxy: the body it is recognized by is read
// all the same.
func TestNewRetriesUpgradeOnSplitRefusal(t *testing.T) {
	t.Parallel()

	server, url := newUpgradeRaceServer(t)
	server.setRefuseUpgrades(1)
	server.setSplitRefusals()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	kumaClient, err := kuma.New(ctx, url, "", "", kuma.WithConnectTimeout(5*time.Second))
	require.NoError(t, err)

	t.Cleanup(func() { _ = kumaClient.Disconnect() })

	handshakes, _ := server.counts()
	require.Equal(t, 2, handshakes)
}

// TestNewUpgradeUnknownSessionTwice covers a server that forgets the session
// of the retry too: New gives up after it, and says what the server answered.
func TestNewUpgradeUnknownSessionTwice(t *testing.T) {
	t.Parallel()

	server, url := newUpgradeRaceServer(t)
	server.setRefuseUpgrades(2)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	_, err := kuma.New(ctx, url, "", "", kuma.WithConnectTimeout(5*time.Second))
	require.ErrorContains(t, err, "dial websocket on ")
	require.ErrorContains(t, err, `bad status: 400 Bad Request: "Session ID unknown"`)

	handshakes, _ := server.counts()
	require.Equal(t, 2, handshakes, "retried once")
}

// TestResyncRetriesUpgradeOnUnknownSession is
// TestNewRetriesUpgradeOnUnknownSession for Resync.
func TestResyncRetriesUpgradeOnUnknownSession(t *testing.T) {
	t.Parallel()

	server, url := newUpgradeRaceServer(t)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	kumaClient, err := kuma.New(ctx, url, "", "", kuma.WithConnectTimeout(5*time.Second))
	require.NoError(t, err)

	t.Cleanup(func() { _ = kumaClient.Disconnect() })

	server.setRefuseUpgrades(1)
	server.drop()

	require.Eventually(t, func() bool {
		_, tagsErr := kumaClient.GetTags(ctx)

		return errors.Is(tagsErr, kuma.ErrConnectionLost)
	}, 5*time.Second, 10*time.Millisecond)

	require.NoError(t, kumaClient.Resync(ctx))

	handshakes, _ := server.counts()
	require.Equal(t, 3, handshakes)
}
