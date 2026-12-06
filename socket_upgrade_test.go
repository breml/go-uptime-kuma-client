package kuma_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	kuma "github.com/breml/go-uptime-kuma-client"
	"github.com/breml/go-uptime-kuma-client/notification"
)

// refusedUpgradeServer offers the upgrade to WebSocket in the handshakes of the
// server it wraps while offer is set, and answers the upgrade with a 502, as a
// proxy that does not pass WebSocket connections on does.
type refusedUpgradeServer struct {
	next     http.Handler
	offer    atomic.Bool
	upgrades atomic.Int32
}

func (s *refusedUpgradeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	switch {
	case query.Get("transport") == "websocket":
		s.upgrades.Add(1)
		http.Error(w, "refused", http.StatusBadGateway)

	case s.offer.Load() && query.Get("transport") == "polling" && query.Get("sid") == "":
		recorder := httptest.NewRecorder()
		s.next.ServeHTTP(recorder, r)

		_, _ = w.Write(bytes.Replace(
			recorder.Body.Bytes(), []byte(`"upgrades":[]`), []byte(`"upgrades":["websocket"]`), 1))

	default:
		s.next.ServeHTTP(w, r)
	}
}

// newRefusedUpgradeServer starts a refusedUpgradeServer in front of a fake 3.x
// server. The returned context has no deadline a refused upgrade could end
// with, and outlives the checks of the test, so that it does not clean up what
// the client leaks.
func newRefusedUpgradeServer(t *testing.T) (ctx context.Context, handler *refusedUpgradeServer, url string) {
	t.Helper()

	fake := &fakeAckServer{messages: make(chan []byte, 32)}
	fake.setHTTPAuth()

	handler = &refusedUpgradeServer{next: fake}
	server := httptest.NewServer(handler)

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)

	t.Cleanup(func() {
		cancel()
		server.CloseClientConnections()
		server.Close()
	})

	return ctx, handler, server.URL
}

// requireSocketIOGoroutines waits for the goroutines of the socket.io client to
// go down to the count before what is tested.
func requireSocketIOGoroutines(t *testing.T, before int) {
	t.Helper()

	running, stack := before+1, ""

	for range 100 {
		running, stack = socketIOGoroutines()
		if running <= before {
			return
		}

		time.Sleep(50 * time.Millisecond)
	}

	require.LessOrEqual(t, running, before, "the failed connection kept its goroutines running:\n%s", stack)
}

// TestNewRefusedUpgrade covers an upgrade to WebSocket the server refuses: New
// reports it at once instead of waiting for its context, and leaves nothing of
// the connection behind. It counts goroutines, so it does not run in parallel.
//
//nolint:paralleltest // see above.
func TestNewRefusedUpgrade(t *testing.T) {
	ctx, handler, url := newRefusedUpgradeServer(t)
	handler.offer.Store(true)

	before, _ := socketIOGoroutines()

	_, err := kuma.New(ctx, url, "user", "password")
	require.NoError(t, ctx.Err(), "New does not wait for its context")
	require.ErrorContains(t, err, "dial websocket on ")
	require.ErrorContains(t, err, `bad status: 502 Bad Gateway: "refused"`)
	require.Equal(t, int32(1), handler.upgrades.Load(), "not retried")

	requireSocketIOGoroutines(t, before)
}

// TestResyncRefusedUpgrade is TestNewRefusedUpgrade for Resync, which leaves
// the old connection in service and can be tried again.
//
//nolint:paralleltest // see TestNewRefusedUpgrade.
func TestResyncRefusedUpgrade(t *testing.T) {
	ctx, handler, url := newRefusedUpgradeServer(t)

	kumaClient, err := kuma.New(ctx, url, "user", "password")
	require.NoError(t, err)

	t.Cleanup(func() { _ = kumaClient.Disconnect() })

	before, _ := socketIOGoroutines()

	handler.offer.Store(true)

	resyncCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	err = kumaClient.Resync(resyncCtx)
	require.NoError(t, resyncCtx.Err(), "Resync does not wait for its context")
	require.ErrorContains(t, err, "dial websocket on ")
	require.ErrorContains(t, err, `bad status: 502 Bad Gateway: "refused"`)
	require.Equal(t, int32(1), handler.upgrades.Load(), "not retried")

	requireSocketIOGoroutines(t, before)

	msg, err := kumaClient.TestNotification(ctx, notification.Generic{
		Base:           notification.Base{Name: "after the failed resync"},
		GenericDetails: notification.GenericDetails{},
		TypeName:       "generic",
	})
	require.NoError(t, err, "the old connection stays in service")
	require.Equal(t, "ok", msg)

	handler.offer.Store(false)

	require.NoError(t, kumaClient.Resync(ctx))
}
