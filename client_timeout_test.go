package kuma_test

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	kuma "github.com/breml/go-uptime-kuma-client"
	"github.com/breml/go-uptime-kuma-client/monitor"
	"github.com/breml/go-uptime-kuma-client/notification"
)

// fakeSocketIOServer implements a minimal socket.io server over HTTP long-polling.
// It handles the initial engine.io handshake, socket.io CONNECT, and login phases,
// but then deliberately blocks on subsequent GET requests without ever emitting
// ready events (e.g. apiKeyList). This simulates the Uptime Kuma 2.3.x behavior
// that triggers issue #271.
type fakeSocketIOServer struct {
	messages chan []byte
	// eventsAfterLogin are socket.io EVENT frames enqueued right after the
	// login ACK, e.g. `42["monitorList",{}]`. This lets a test emit only a
	// subset of the initial list events to exercise the tolerant ready gate.
	eventsAfterLogin []string
	// noConnectACK leaves the socket.io CONNECT unanswered, the way a reverse
	// proxy that forwards the engine.io handshake but nothing beyond it does.
	// The transport comes up, so the dial succeeds, but the connect event
	// never arrives.
	noConnectACK bool
	// swallowACKsAfterLogin answers the login and then leaves every further
	// command unacknowledged. The connection stays up and keeps carrying
	// traffic, which is what makes a lost ack indistinguishable from a slow
	// one to the client, and is how the Uptime Kuma acceptance suite hung in
	// CI.
	swallowACKsAfterLogin bool
	// loggedIn records that the login has been answered, so that
	// swallowACKsAfterLogin only applies to what comes after it.
	loggedIn atomic.Bool
	// swallowedCommands counts the commands that arrived after the login and
	// went unacknowledged. It is what tells a command that reached the wire
	// from one that gave up before it was sent.
	swallowedCommands atomic.Int64
	// onCommand, when set, answers every EVENT after the first, which is the
	// login, in place of the default. It gets the command's name and ack ID and
	// enqueues whatever frames it likes on messages. It runs on the POST that
	// carried the command, so it must not block: delayed frames belong on a
	// goroutine of its own. swallowACKsAfterLogin takes precedence over it.
	onCommand func(command string, ackID string)
	// commandArgs holds the arguments of the commands passed to onCommand, as
	// []json.RawMessage by ack ID.
	commandArgs sync.Map
	// pingInterval is the ping interval the handshake states, in milliseconds;
	// zero states 50. The fake pings an idle poll after it, see
	// fakePingPacket, so it is also how long a client that polls once per
	// interval leaves a queued packet unread.
	pingInterval int
	// pingTimeout is the ping timeout the handshake states, in milliseconds;
	// zero states 5000. A client takes a server that has not pinged for the
	// interval and the timeout together for gone.
	pingTimeout int
}

func (s *fakeSocketIOServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("sid")

	switch {
	case r.URL.Path == "/api/auth/ok":
		// A 2.x server has no such route; see fakeAckServer.serveAuthHTTP.
		http.NotFound(w, r)

	case r.Method == http.MethodGet && sid == "":
		// Initial engine.io handshake: respond with PacketOpen ("0") + JSON.
		type engineIOHandshake struct {
			Sid          string   `json:"sid"`
			Upgrades     []string `json:"upgrades"`
			PingInterval int      `json:"pingInterval"`
			PingTimeout  int      `json:"pingTimeout"`
			MaxPayload   int      `json:"maxPayload"`
		}
		pingTimeout := s.pingTimeout
		if pingTimeout == 0 {
			pingTimeout = 5000
		}

		data, err := json.Marshal(engineIOHandshake{
			Sid:          "test-sid",
			Upgrades:     []string{}, // no WebSocket upgrade keeps the client on polling
			PingInterval: s.interval(),
			PingTimeout:  pingTimeout,
			MaxPayload:   1000000,
		})
		if err != nil {
			http.Error(w, "marshal handshake", http.StatusInternalServerError)
			return
		}

		_, _ = w.Write(append([]byte("0"), data...))

	case r.Method == http.MethodPost && sid != "":
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read body", http.StatusInternalServerError)
			return
		}

		s.handleClientMessage(body)
		w.WriteHeader(http.StatusOK)

	case r.Method == http.MethodGet && sid != "":
		// Long-poll: deliver the next queued message, or end an idle poll
		// with a ping once the ping interval is up.
		ping := time.NewTimer(time.Duration(s.interval()) * time.Millisecond)
		defer ping.Stop()

		select {
		case msg := <-s.messages:
			_, _ = w.Write(msg)

		case <-ping.C:
			_, _ = w.Write([]byte(fakePingPacket))

		case <-r.Context().Done():
		}

	default:
	}
}

// interval is the ping interval the handshake states, in milliseconds.
func (s *fakeSocketIOServer) interval() int {
	if s.pingInterval == 0 {
		return 50
	}

	return s.pingInterval
}

// fakePingPacket is the engine.io ping the fake servers end an idle poll with,
// and send over an idle WebSocket, once the ping interval their handshake
// states is up. A real server pings the same way, and a client takes one that
// does not ping within the interval and timeout it stated for gone.
const fakePingPacket = "2"

// handleClientMessage processes socket.io messages received from the client via POST.
// The body format is: engine.io type byte ("4" for Message) + socket.io packet.
func (s *fakeSocketIOServer) handleClientMessage(body []byte) {
	if len(body) < 2 {
		return
	}

	socketIOData := body[1:] // strip engine.io "4" (Message) prefix

	switch socketIOData[0] {
	case '0': // socket.io CONNECT
		if s.noConnectACK {
			return
		}

		// Enqueue CONNECT ACK: engine.io "4" (Message) + socket.io "0" (Connect).
		s.messages <- []byte("40")

		// A real server states how it wants to be authenticated right after
		// the connect, which is what the client waits for before it logs in.
		s.messages <- []byte(`42["loginRequired"]`)

	case '2': // socket.io EVENT — the login request, then any command
		if s.swallowACKsAfterLogin && s.loggedIn.Swap(true) {
			s.swallowedCommands.Add(1)

			return
		}

		// Extract the ack ID: digits immediately after the "2" type byte.
		i := 1
		for i < len(socketIOData) && socketIOData[i] >= '0' && socketIOData[i] <= '9' {
			i++
		}

		ackID := string(socketIOData[1:i])

		if s.onCommand != nil && s.loggedIn.Swap(true) {
			var frame []json.RawMessage

			var command string

			if json.Unmarshal(socketIOData[i:], &frame) == nil && len(frame) > 0 {
				_ = json.Unmarshal(frame[0], &command)
				s.commandArgs.Store(ackID, frame[1:])
			}

			s.onCommand(command, ackID)

			return
		}

		// Enqueue login ACK: engine.io "4" + socket.io "3" (Ack) + ack ID + JSON payload.
		ack := fmt.Sprintf(`43%s[{"ok":true,"msg":"Logged in successfully.","token":"fake-session-token"}]`, ackID)
		s.messages <- []byte(ack)

		// Enqueue any configured post-login list events.
		for _, event := range s.eventsAfterLogin {
			s.messages <- []byte(event)
		}

	default:
	}
}

// fakeSocketIOServerWithWebSocket is like fakeSocketIOServer but advertises a
// WebSocket upgrade in the initial handshake and completes the full engine.io
// upgrade sequence (2probe → 3probe → upgrade packet "5") plus the socket.io
// CONNECT and login phases over WebSocket. It never sends ready events
// (apiKeyList, monitorList, etc.) so kuma.New() must return with a
// "missing events" error within the configured ConnectTimeout.
//
// This server is the minimal reproduction for issue #325: the socket.io
// polling connection opens ("New polling connection") but without the
// afterConnect goroutine fix the client deadlocks — afterConnect calls
// Send() which waits on waitUpgrade, while waitUpgrade only closes after
// messageLoop processes 3probe, which it can't do because it is blocked
// in afterConnect. The result is a hang for the full ConnectTimeout duration.
type fakeSocketIOServerWithWebSocket struct{}

func (*fakeSocketIOServerWithWebSocket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("sid")
	transport := r.URL.Query().Get("transport")

	switch {
	case transport == "websocket":
		handleWebSocketUpgrade(w, r)

	case r.Method == http.MethodGet && sid == "":
		// Initial engine.io handshake — offer WebSocket upgrade.
		type engineIOHandshake struct {
			Sid          string   `json:"sid"`
			Upgrades     []string `json:"upgrades"`
			PingInterval int      `json:"pingInterval"`
			PingTimeout  int      `json:"pingTimeout"`
			MaxPayload   int      `json:"maxPayload"`
		}
		data, err := json.Marshal(engineIOHandshake{
			Sid:          "test-sid",
			Upgrades:     []string{"websocket"},
			PingInterval: 50,
			PingTimeout:  5000,
			MaxPayload:   1000000,
		})
		if err != nil {
			http.Error(w, "marshal handshake", http.StatusInternalServerError)
			return
		}

		_, _ = w.Write(append([]byte("0"), data...))

	case r.Method == http.MethodPost && sid != "":
		// Drain any polling POST that arrives during the upgrade window.
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)

	case r.Method == http.MethodGet && sid != "":
		// Block polling GET until the client disconnects.
		<-r.Context().Done()

	default:
	}
}

// handleWebSocketUpgrade performs the WebSocket handshake and then drives the
// engine.io upgrade sequence followed by the socket.io CONNECT and login.
// After the login ACK it blocks without emitting any ready events.
func handleWebSocketUpgrade(w http.ResponseWriter, r *http.Request) {
	conn, err := wsHandshake(w, r)
	if err != nil {
		return
	}
	defer conn.Close()

	// Engine.io probe exchange.
	msg, err := wsReadText(conn)
	if err != nil || msg != "2probe" {
		return
	}

	err = wsSendText(conn, "3probe")
	if err != nil {
		return
	}

	// Upgrade completion packet "5".
	_, err = wsReadText(conn)
	if err != nil {
		return
	}

	// socket.io CONNECT "40" → ACK.
	_, err = wsReadText(conn)
	if err != nil {
		return
	}

	err = wsSendText(conn, `40{"sid":"ws-test-sid"}`)
	if err != nil {
		return
	}

	err = wsSendText(conn, `42["loginRequired"]`)
	if err != nil {
		return
	}

	// socket.io login event "42N[\"login\",...]" → ACK.
	msg, err = wsReadText(conn)
	if err != nil || len(msg) < 3 || !strings.HasPrefix(msg, "42") {
		return
	}

	i := 2
	for i < len(msg) && msg[i] >= '0' && msg[i] <= '9' {
		i++
	}

	ackID := msg[2:i]
	ack := fmt.Sprintf(`43%s[{"ok":true,"msg":"Logged in successfully.","token":"fake-session-token"}]`, ackID)
	err = wsSendText(conn, ack)
	if err != nil {
		return
	}

	// Ping at the interval the handshake stated, until the client
	// disconnects; never send ready events. The client's pongs are read and
	// dropped.
	done := make(chan struct{})

	go func() {
		defer close(done)

		for {
			_, readErr := wsReadText(conn)
			if readErr != nil {
				return
			}
		}
	}()

	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-done:
			return

		case <-ticker.C:
			if wsSendText(conn, fakePingPacket) != nil {
				return
			}
		}
	}
}

// wsHandshake upgrades the HTTP connection to WebSocket using http.Hijacker.
func wsHandshake(w http.ResponseWriter, r *http.Request) (net.Conn, error) {
	key := r.Header.Get("Sec-Websocket-Key")
	h := sha1.New()
	_, _ = io.WriteString(h, key+"258EAFA5-E914-47DA-95CA-C5AB0DC85B11")
	accept := base64.StdEncoding.EncodeToString(h.Sum(nil))

	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("ResponseWriter is not a Hijacker")
	}

	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}

	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	_, err = rw.WriteString(resp)
	if err != nil {
		conn.Close()
		return nil, err
	}

	err = rw.Flush()
	if err != nil {
		conn.Close()
		return nil, err
	}

	return conn, nil
}

// wsSendText sends an unmasked WebSocket text frame (server → client).
// Handles payloads up to 125 bytes, sufficient for all test messages.
func wsSendText(conn net.Conn, msg string) error {
	data := []byte(msg)
	frame := make([]byte, 2+len(data))
	frame[0] = 0x81 // FIN=1, opcode=text
	frame[1] = byte(len(data))
	copy(frame[2:], data)
	_, err := conn.Write(frame)
	return err
}

// wsReadText reads one masked WebSocket text frame (client → server).
// Handles payloads up to 125 bytes, sufficient for all test messages.
func wsReadText(conn net.Conn) (string, error) {
	header := make([]byte, 2)
	_, err := io.ReadFull(conn, header)
	if err != nil {
		return "", err
	}

	masked := header[1]&0x80 != 0
	n := int(header[1] & 0x7F)
	var mask [4]byte
	if masked {
		_, err = io.ReadFull(conn, mask[:])
		if err != nil {
			return "", err
		}
	}

	data := make([]byte, n)
	_, err = io.ReadFull(conn, data)
	if err != nil {
		return "", err
	}

	if masked {
		for i := range data {
			data[i] ^= mask[i%4]
		}
	}

	return string(data), nil
}

// TestNewConnectTimeoutDuringReadyWait_WebSocketUpgrade is the WebSocket-upgrade
// variant of TestNewConnectTimeoutDuringReadyWait and is the direct regression
// test for issue #325.
//
// The fake server completes the full engine.io WebSocket upgrade sequence
// (polling handshake → 2probe/3probe → upgrade "5" → socket.io CONNECT ACK
// → login ACK), but never emits ready events (apiKeyList etc.). kuma.New()
// must return with a "missing events" error — NOT with "connect to server:"
// — meaning it successfully passed the WebSocket upgrade phase.
//
// With the bug (afterConnect called inline from messageLoop): messageLoop
// blocks in Send() waiting for waitUpgrade, 3probe sits unprocessed in the
// buffer, waitUpgrade never closes → the select in kuma.New() never reaches
// the "connect" case. The error is "connect to server: context deadline
// exceeded" (stuck in the connect-wait phase), and the test fails because
// "missing events:" is absent from the error.
func TestNewConnectTimeoutDuringReadyWait_WebSocketUpgrade(t *testing.T) {
	const timeout = 500 * time.Millisecond

	server := httptest.NewServer(&fakeSocketIOServerWithWebSocket{})

	ctx, cancel := context.WithTimeout(t.Context(), 10*timeout)
	t.Cleanup(func() {
		cancel()
		server.CloseClientConnections()
		server.Close()
	})

	start := time.Now()

	_, err := kuma.New(
		ctx,
		server.URL,
		"admin", "admin1",
		kuma.WithConnectTimeout(timeout),
	)

	elapsed := time.Since(start)

	require.Error(t, err)
	require.Less(t, elapsed, 2*timeout,
		"New() should not deadlock — elapsed %s exceeds 2× timeout", elapsed)
	require.ErrorIs(t, err, context.DeadlineExceeded,
		"error should wrap context.DeadlineExceeded, got: %v", err)
	// This assertion is the regression guard: with the bug, afterConnect deadlocks
	// so kuma.New() never reaches the ready-events phase and the error is
	// "connect to server: ...", not "missing events: ...".
	require.ErrorContains(t, err, "missing events:",
		"error should report missing events (not a connect-phase hang)")
	require.ErrorContains(t, err, "monitorList",
		"a required ready event should appear in the missing events list")
}

func TestNewConnectTimeoutDuringReadyWait(t *testing.T) {
	// Regression test for issue #271: kuma.New() hangs indefinitely waiting for
	// ready events when WithConnectTimeout is set (Uptime Kuma 2.3.x).
	//
	// The fake server completes the handshake and login phases successfully, but
	// never sends the required ready events (e.g. apiKeyList). kuma.New() must
	// return a context.DeadlineExceeded error within the configured timeout.
	const timeout = 500 * time.Millisecond

	server := httptest.NewServer(&fakeSocketIOServer{
		messages: make(chan []byte, 10),
	})

	// Bound the test itself so it fails fast if the regression reappears and
	// kuma.New() blocks indefinitely rather than honouring the timeout.
	ctx, cancel := context.WithTimeout(t.Context(), 5*timeout)

	// Always cancel the context and close the server, even when a require.*
	// assertion short-circuits the test via FailNow.
	t.Cleanup(func() {
		cancel()
		server.CloseClientConnections()
		server.Close()
	})

	start := time.Now()

	_, err := kuma.New(
		ctx,
		server.URL,
		"admin", "admin1",
		kuma.WithConnectTimeout(timeout),
	)

	elapsed := time.Since(start)

	require.Error(t, err)
	require.ErrorIs(t, err, context.DeadlineExceeded, "error should wrap context.DeadlineExceeded, got: %v", err)
	require.ErrorContains(t, err, "missing events:", "error should list the still-missing ready events")
	require.ErrorContains(t, err, "monitorList", "a required ready event should appear in the missing events list")
	require.Less(t, elapsed, 2*timeout, "New() should return within 2x timeout, took %s", elapsed)
}

// TestNewReadyGateTolerant verifies that New() no longer requires the optional
// list events. The fake server emits only the required core events
// (monitorList, notificationList, statusPageList) and never sends the optional
// ones (maintenanceList, proxyList, dockerHostList, apiKeyList). New() must
// return successfully after the ready grace period, well before the connect
// timeout — the behavior older Uptime Kuma versions and some reverse proxies
// need (issue #358).
func TestNewReadyGateTolerant(t *testing.T) {
	const (
		timeout = 2 * time.Second
		grace   = 200 * time.Millisecond
	)

	server := httptest.NewServer(&fakeSocketIOServer{
		messages: make(chan []byte, 10),
		eventsAfterLogin: []string{
			`42["monitorList",{}]`,
			`42["notificationList",[]]`,
			`42["statusPageList",{}]`,
		},
	})

	ctx, cancel := context.WithTimeout(t.Context(), 5*timeout)
	t.Cleanup(func() {
		cancel()
		server.CloseClientConnections()
		server.Close()
	})

	start := time.Now()

	client, err := kuma.New(
		ctx,
		server.URL,
		"admin", "admin1",
		kuma.WithConnectTimeout(timeout),
		kuma.WithReadyGracePeriod(grace),
	)

	elapsed := time.Since(start)

	require.NoError(t, err)
	require.NotNil(t, client)
	t.Cleanup(func() { _ = client.Disconnect() })
	require.Less(t, elapsed, 5*grace, "New() should return after the grace period, not the connect timeout")
	require.Equal(t,
		[]string{"apiKeyList", "dockerHostList", "maintenanceList", "proxyList"},
		client.MissingReadyEvents(),
		"the caller has to be able to tell a cache left empty from an empty server")
}

// TestNewRejectsUnknownReadyEvent covers a typo in WithReadyEvents. Waiting for
// an event no server ever emits can only end in the connect timeout, so New
// says so up front, before it even dials.
func TestNewRejectsUnknownReadyEvent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)

	start := time.Now()

	_, err := kuma.New(
		ctx,
		// Unreachable on purpose: the check has to come before the dial.
		"http://127.0.0.1:1",
		"admin", "admin1",
		kuma.WithReadyEvents("monitorlist"),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.ErrorContains(t, err, "unknown")
	require.ErrorContains(t, err, "monitorlist")
	require.Less(t, time.Since(start), time.Second, "New() should not have dialed at all")
}

// TestNewAPIKeyListReadyEvent covers apiKeyList, which only a 2.x server emits:
// against a 3.x server New and Resync must not spend the grace period on it,
// and requiring it fails before the login rather than in the connect timeout.
func TestNewAPIKeyListReadyEvent(t *testing.T) {
	t.Run("a 3.x server is not waited for", func(t *testing.T) {
		// Long enough that waiting it out is unmistakable.
		const grace = 5 * time.Second

		_, url := newHTTPAuthFake(t)

		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()

		start := time.Now()

		client, err := kuma.New(ctx, url, "admin", "admin1", kuma.WithReadyGracePeriod(grace))
		require.NoError(t, err)

		t.Cleanup(func() { _ = client.Disconnect() })

		require.Less(t, time.Since(start), grace)
		require.Empty(t, client.MissingReadyEvents())

		start = time.Now()

		require.NoError(t, client.Resync(ctx))
		require.Less(t, time.Since(start), grace)
	})

	t.Run("requiring it from a 3.x server fails before the login", func(t *testing.T) {
		fake, url := newHTTPAuthFake(t)

		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()

		client, err := kuma.New(ctx, url, "admin", "admin1", kuma.WithReadyEvents("monitorList", "apiKeyList"))

		require.ErrorContains(t, err, "not emitted by an Uptime Kuma 3.x server: apiKeyList")
		require.Nil(t, client)
		require.Zero(t, fake.loginFrameCount())
		require.Zero(t, fake.handshakeCount())
	})

	t.Run("a 2.x server can be required to send it", func(t *testing.T) {
		_, url := newAuthFake(t)

		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()

		client, err := kuma.New(ctx, url, "admin", "admin1", kuma.WithReadyEvents("apiKeyList"))
		require.NoError(t, err)

		t.Cleanup(func() { _ = client.Disconnect() })
	})
}

// TestNewReadyEventsOption verifies that WithReadyEvents narrows the required
// ready set: the fake server emits only monitorList, and New() returns as soon
// as it arrives because monitorList is the sole required event and the grace
// period is disabled.
func TestNewReadyEventsOption(t *testing.T) {
	const timeout = 2 * time.Second

	server := httptest.NewServer(&fakeSocketIOServer{
		messages:         make(chan []byte, 10),
		eventsAfterLogin: []string{`42["monitorList",{}]`},
	})

	ctx, cancel := context.WithTimeout(t.Context(), 5*timeout)
	t.Cleanup(func() {
		cancel()
		server.CloseClientConnections()
		server.Close()
	})

	client, err := kuma.New(
		ctx,
		server.URL,
		"admin", "admin1",
		kuma.WithConnectTimeout(timeout),
		kuma.WithReadyEvents("monitorList"),
		kuma.WithReadyGracePeriod(0),
	)

	require.NoError(t, err)
	require.NotNil(t, client)
	t.Cleanup(func() { _ = client.Disconnect() })
}

// TestNewConnectTimeoutDoesNotLeakTheDial covers the connect timeout firing
// after client.Connect has already returned successfully — it only brings the
// transport up, so it returns long before the socket.io CONNECT this server
// never answers. New hands back the timeout error without a *Client, so nobody
// can disconnect the transport afterwards and New has to do it itself.
func TestNewConnectTimeoutDoesNotLeakTheDial(t *testing.T) {
	const timeout = 500 * time.Millisecond

	server := httptest.NewServer(&fakeSocketIOServer{
		messages:     make(chan []byte, 10),
		noConnectACK: true,
	})

	// Deliberately without a deadline: the context governs the lifetime of the
	// connection, so an abandoned one lives on until the caller happens to
	// cancel it.
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		server.CloseClientConnections()
		server.Close()
	})

	before := socketIOGoroutines()

	_, err := kuma.New(
		ctx,
		server.URL,
		"admin", "admin1",
		kuma.WithConnectTimeout(timeout),
	)

	require.Error(t, err)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	// The connection has to wind down on its own: the context that governs it
	// is still alive and the caller was handed no *Client to disconnect.
	requireNoNewSocketIOGoroutines(t, before)
	require.NotContains(t, goroutineDump(), "chan receive (nil chan)",
		"draining the spent connectErr channel blocks forever")
}

// socketIOPackage appears in the stack of every goroutine the socket.io client
// runs, which is what socketIOGoroutines selects them by.
const socketIOPackage = "go.socket.io"

// goroutinePattern matches the ID of a goroutine in its stack, and the ID of
// the goroutine that created it, which the main goroutine does not have.
var goroutinePattern = regexp.MustCompile(`(?s)^goroutine (\d+) .*?(?:\ncreated by [^\n]* in goroutine (\d+)\n|$)`)

// goroutineDump returns the stacks of all running goroutines.
func goroutineDump() string {
	buf := make([]byte, 1<<16)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return string(buf[:n])
		}

		buf = make([]byte, 2*len(buf))
	}
}

// socketIOGoroutine is a running goroutine whose stack mentions
// socketIOPackage.
type socketIOGoroutine struct {
	creator string
	stack   string
}

// socketIOGoroutines returns the running goroutines of the socket.io client by
// their ID.
func socketIOGoroutines() map[string]socketIOGoroutine {
	goroutines := map[string]socketIOGoroutine{}

	for stack := range strings.SplitSeq(goroutineDump(), "\n\n") {
		if !strings.Contains(stack, socketIOPackage) {
			continue
		}

		match := goroutinePattern.FindStringSubmatch(stack)
		if match == nil {
			continue
		}

		goroutines[match[1]] = socketIOGoroutine{creator: match[2], stack: stack}
	}

	return goroutines
}

// requireNoNewSocketIOGoroutines waits for the goroutines of the socket.io
// client that were started since before to end.
//
// The rest of the suite keeps clients of its own connected, and the library
// reads every WebSocket message on a new goroutine, so neither the number nor
// the IDs of their goroutines are stable. What a goroutine in before created
// is therefore not new.
func requireNoNewSocketIOGoroutines(t *testing.T, before map[string]socketIOGoroutine) {
	t.Helper()

	var leaked []string

	for range 100 {
		leaked = nil

		for id, goroutine := range socketIOGoroutines() {
			_, known := before[id]
			_, knownCreator := before[goroutine.creator]

			if !known && !knownCreator {
				leaked = append(leaked, goroutine.stack)
			}
		}

		if len(leaked) == 0 {
			return
		}

		time.Sleep(50 * time.Millisecond)
	}

	require.Empty(t, leaked, "the failed connection kept its goroutines running:\n%s", strings.Join(leaked, "\n\n"))
}

// TestNewReadyGraceWithinCallerDeadline covers the caller that bounds New with
// a context deadline instead of WithConnectTimeout, against a server that never
// emits the optional lists. The required events arrive well within the
// deadline, so the deadline running out during the best-effort grace window has
// to hand the client over, not throw it away.
func TestNewReadyGraceWithinCallerDeadline(t *testing.T) {
	server := httptest.NewServer(&fakeSocketIOServer{
		messages: make(chan []byte, 10),
		eventsAfterLogin: []string{
			`42["monitorList",{}]`,
			`42["notificationList",[]]`,
			`42["statusPageList",{}]`,
		},
	})

	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})

	// Shorter than the default ready grace period, and no WithConnectTimeout,
	// so nothing but this deadline ends the grace window. The long-polling
	// transport delivers one frame per poll, so the budget has to cover the
	// loginRequired frame the client waits for before it logs in as well.
	ctx, cancel := context.WithTimeout(t.Context(), 400*time.Millisecond)
	defer cancel()

	client, err := kuma.New(ctx, server.URL, "admin", "admin1")

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })
}

// TestNewTransportErrorSurfaced verifies that a real transport/handshake failure
// is surfaced immediately instead of being masked by the connect timeout. The
// endpoint points at a closed port (connection refused), so New() must return
// the underlying error well before the generous connect timeout and must not
// wrap context.DeadlineExceeded.
func TestNewTransportErrorSurfaced(t *testing.T) {
	// Reserve a port, then close the listener so nothing is listening.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	addr := listener.Addr().String()
	require.NoError(t, listener.Close())

	const timeout = 10 * time.Second

	ctx, cancel := context.WithTimeout(t.Context(), 2*timeout)
	t.Cleanup(cancel)

	start := time.Now()

	_, err = kuma.New(
		ctx,
		"http://"+addr,
		"admin", "admin1",
		kuma.WithConnectTimeout(timeout),
	)

	elapsed := time.Since(start)

	require.Error(t, err)
	require.ErrorContains(t, err, "connect to server:")
	require.NotErrorIs(t, err, context.DeadlineExceeded,
		"a real transport error should be surfaced, not a context deadline")
	require.Less(t, elapsed, timeout, "New() should fail fast, not wait out the connect timeout")
}

// newOperationTimeoutClient connects to a fake server that completes the login
// and then leaves every command unacknowledged, and returns the connected
// client together with that fake. The connection itself is healthy throughout:
// what the test exercises is an ack that never comes, not a connection that
// breaks.
func newOperationTimeoutClient(t *testing.T, opts ...kuma.Option) (*kuma.Client, *fakeSocketIOServer) {
	t.Helper()

	fake := &fakeSocketIOServer{
		messages:              make(chan []byte, 10),
		swallowACKsAfterLogin: true,
		eventsAfterLogin: []string{
			`42["monitorList",{}]`,
			`42["notificationList",[]]`,
			`42["statusPageList",{}]`,
		},
	}

	server := httptest.NewServer(fake)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(func() {
		cancel()
		server.CloseClientConnections()
		server.Close()
	})

	client, err := kuma.New(
		ctx, server.URL, "user", "pass",
		append([]kuma.Option{
			kuma.WithConnectTimeout(5 * time.Second),
			kuma.WithReadyGracePeriod(0),
		}, opts...)...,
	)
	require.NoError(t, err, "connecting to the fake server must succeed")

	// Registered after the connect, so the LIFO order disconnects the client
	// before the cleanup above closes the server under it.
	t.Cleanup(func() { _ = client.Disconnect() })

	return client, fake
}

// operationTimeoutMonitor is the smallest monitor CreateMonitor accepts. Its
// contents are irrelevant: the command never gets an answer.
func operationTimeoutMonitor() *monitor.HTTP {
	return &monitor.HTTP{
		Base: monitor.Base{
			Name:       "operation timeout",
			Interval:   60,
			MaxRetries: 3,
			IsActive:   true,
		},
		HTTPDetails: monitor.HTTPDetails{
			URL:     "https://example.com",
			Timeout: 48,
			Method:  "GET",
		},
	}
}

// TestOperationTimeoutLostAck is the regression test for a command whose ack
// never arrives. Before WithOperationTimeout such a command waited on the
// caller's context alone, so a caller with no deadline - a Terraform provider
// is handed one per RPC and Terraform sets none - blocked forever. The
// acceptance suite of terraform-provider-uptimekuma hit exactly this: a single
// CreateMonitor sat in the ack wait for over nine minutes until the whole test
// binary was killed by its own -timeout.
func TestOperationTimeoutLostAck(t *testing.T) {
	t.Parallel()

	const operationTimeout = 200 * time.Millisecond

	client, _ := newOperationTimeoutClient(t, kuma.WithOperationTimeout(operationTimeout))

	// Deliberately without a deadline: it is the client's own budget that has
	// to end this call, which is the whole point of the option. t.Context() is
	// cancelled when the test ends, not before, so it imposes none.
	start := time.Now()
	_, err := client.CreateMonitor(t.Context(), operationTimeoutMonitor())
	elapsed := time.Since(start)

	require.Error(t, err)
	require.ErrorIs(t, err, kuma.ErrOperationTimeout,
		"a lost ack must be reported as the client's own timeout, got: %v", err)
	require.ErrorIs(t, err, context.DeadlineExceeded,
		"the operation timeout must keep reporting as an expired deadline")
	require.NotErrorIs(t, err, kuma.ErrUpdateEventTimeout,
		"without an ack the command was never confirmed applied")
	require.GreaterOrEqual(t, elapsed, operationTimeout,
		"the budget must cover the whole command, not start before it was sent")
	require.Less(t, elapsed, 5*operationTimeout,
		"the call must return on the operation timeout, not hang")
}

// TestOperationTimeoutOnPlainCommand covers the emitAck path, which commands
// that need no update event use.
func TestOperationTimeoutOnPlainCommand(t *testing.T) {
	t.Parallel()

	const operationTimeout = 200 * time.Millisecond

	client, _ := newOperationTimeoutClient(t, kuma.WithOperationTimeout(operationTimeout))

	start := time.Now()
	_, err := client.GetTags(t.Context())
	elapsed := time.Since(start)

	require.ErrorIs(t, err, kuma.ErrOperationTimeout,
		"a lost ack on a plain command must be reported as the client's own timeout, got: %v", err)
	require.GreaterOrEqual(t, elapsed, operationTimeout,
		"the budget must cover the whole command, not start before it was sent")
	require.Less(t, elapsed, 5*operationTimeout,
		"the call must return on the operation timeout, not hang")
}

// TestOperationTimeoutDisabled pins the opt-out: with the timeout off, a lost
// ack is bounded by the caller's context and by nothing else, and the error is
// the caller's own.
func TestOperationTimeoutDisabled(t *testing.T) {
	t.Parallel()

	const callerTimeout = 200 * time.Millisecond

	client, _ := newOperationTimeoutClient(t, kuma.WithOperationTimeout(0))

	ctx, cancel := context.WithTimeout(t.Context(), callerTimeout)
	defer cancel()

	_, err := client.GetTags(ctx)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NotErrorIs(t, err, kuma.ErrOperationTimeout,
		"with the option disabled the expiry is the caller's, not the client's")
}

// TestOperationTimeoutKeepsShorterCallerDeadline pins that the option only ever
// tightens the bound: a caller that wants to give up sooner still does, and the
// error stays its own.
func TestOperationTimeoutKeepsShorterCallerDeadline(t *testing.T) {
	t.Parallel()

	const callerTimeout = 200 * time.Millisecond

	client, _ := newOperationTimeoutClient(t, kuma.WithOperationTimeout(time.Minute))

	ctx, cancel := context.WithTimeout(t.Context(), callerTimeout)
	defer cancel()

	start := time.Now()
	_, err := client.GetTags(ctx)
	elapsed := time.Since(start)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NotErrorIs(t, err, kuma.ErrOperationTimeout)
	require.Less(t, elapsed, 5*callerTimeout,
		"the caller's shorter deadline must win over the client's budget")
}

// TestOperationTimeoutDefault pins the budget New applies when the caller
// configures none. Every other test here passes WithOperationTimeout
// explicitly, so without this one the default could be dropped from New - which
// would leave every command unbounded again - and the suite would stay green.
//
// It shortens the default rather than waiting a minute for it, which is why it
// does not run in parallel: the value it swaps is package state.
func TestOperationTimeoutDefault(t *testing.T) {
	const operationTimeout = 200 * time.Millisecond

	restore := kuma.SetDefaultOperationTimeout(operationTimeout)
	t.Cleanup(restore)

	client, _ := newOperationTimeoutClient(t)

	// A backstop far above the budget, so that a New which stopped applying
	// the default fails this test with the caller's own expiry instead of
	// hanging until the whole binary is killed.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	start := time.Now()
	_, err := client.GetTags(ctx)
	elapsed := time.Since(start)

	require.ErrorIs(t, err, kuma.ErrOperationTimeout,
		"a client built without the option must still bound its commands, got: %v", err)
	require.GreaterOrEqual(t, elapsed, operationTimeout)
	require.Less(t, elapsed, 5*operationTimeout)
}

// TestOperationTimeoutNotSpentQueueing pins the reason the budget is derived
// after the list lock and not before it. Writes that broadcast the same
// whole list are serialized, see the wholeListUpdateEvents comment in client.go,
// so the second one here waits out the first one's full budget before it may
// emit at all.
//
// Derived before the lock, the two would expire together: the queued write
// would spend its budget waiting its turn and return at roughly one budget,
// having had none of it for the round trip it was meant to bound. Derived
// after, it gets a full budget of its own once the lock is its, and so returns
// at roughly two.
func TestOperationTimeoutNotSpentQueueing(t *testing.T) {
	t.Parallel()

	const operationTimeout = 200 * time.Millisecond

	client, fake := newOperationTimeoutClient(t, kuma.WithOperationTimeout(operationTimeout))

	newNotification := func(name string) notification.Generic {
		return notification.Generic{
			Base:           notification.Base{Name: name},
			GenericDetails: notification.GenericDetails{},
			TypeName:       "generic",
		}
	}

	type result struct {
		err     error
		elapsed time.Duration
	}

	results := make(chan result, 2)

	// One start for both: a goroutine that took its own after the other
	// already held the lock would start its clock late and measure less than
	// the two budgets it waited out.
	start := time.Now()

	for _, name := range []string{"first", "second"} {
		go func() {
			_, err := client.CreateNotification(t.Context(), newNotification(name))
			results <- result{err: err, elapsed: time.Since(start)}
		}()
	}

	var queued time.Duration

	for range 2 {
		select {
		case res := <-results:
			require.ErrorIs(t, res.err, kuma.ErrOperationTimeout,
				"both writes must end on the budget, got: %v", res.err)

			queued = max(queued, res.elapsed)

		case <-time.After(20 * operationTimeout):
			t.Fatal("a queued write never returned")
		}
	}

	require.Equal(t, int64(2), fake.swallowedCommands.Load(),
		"both writes must reach the wire")
	require.GreaterOrEqual(t, queued, 2*operationTimeout,
		"the queued write must get a full budget of its own, not the remainder of the first one's")
}

// TestListWriteQueueIsCancellable pins that a write waiting its turn on a list
// can give up. The budget starts once the lock is won, see
// TestOperationTimeoutNotSpentQueueing, so the queue is bounded by the caller's
// context and by nothing else - and against a server that stopped answering,
// every write ahead waits out its full budget before releasing the lock.
//
// Without a cancellable queue the caller below would sit behind the first write
// for the whole of its ten seconds, long after it asked to stop.
func TestListWriteQueueIsCancellable(t *testing.T) {
	t.Parallel()

	const (
		heldBudget    = 10 * time.Second
		callerTimeout = 100 * time.Millisecond
	)

	client, fake := newOperationTimeoutClient(t, kuma.WithOperationTimeout(heldBudget))

	newNotification := func(name string) notification.Generic {
		return notification.Generic{
			Base:           notification.Base{Name: name},
			GenericDetails: notification.GenericDetails{},
			TypeName:       "generic",
		}
	}

	// Holds the notificationList write lock until its own budget expires.
	go func() {
		_, _ = client.CreateNotification(t.Context(), newNotification("holder"))
	}()

	require.Eventually(t, func() bool {
		return fake.swallowedCommands.Load() >= 1
	}, 5*time.Second, 10*time.Millisecond, "the first write must reach the wire and hold the lock")

	ctx, cancel := context.WithTimeout(t.Context(), callerTimeout)
	defer cancel()

	start := time.Now()
	_, err := client.CreateNotification(ctx, newNotification("queued"))
	elapsed := time.Since(start)

	require.ErrorIs(t, err, context.DeadlineExceeded,
		"a caller that gives up while queued must get its own expiry back, got: %v", err)
	require.NotErrorIs(t, err, kuma.ErrOperationTimeout,
		"the queue is bounded by the caller, not by the client's budget")
	require.Less(t, elapsed, heldBudget/2,
		"the caller must leave the queue when it says so, not when the write ahead finishes")
}
