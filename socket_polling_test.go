package kuma_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	kuma "github.com/breml/go-uptime-kuma-client"
	"github.com/breml/go-uptime-kuma-client/notification"
)

// socketIOConnect is the socket.io CONNECT packet in its engine.io message.
const socketIOConnect = "40"

// droppedConnectServer closes the HTTP connection a socket.io CONNECT arrives
// on without an answer while drop is set.
type droppedConnectServer struct {
	next http.Handler
	drop atomic.Bool
}

func (s *droppedConnectServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.drop.Load() && r.Method == http.MethodPost && r.URL.Query().Get("sid") != "" {
		body, err := io.ReadAll(r.Body)
		if err != nil || bytes.HasPrefix(body, []byte(socketIOConnect)) {
			panic(http.ErrAbortHandler)
		}

		r.Body = io.NopCloser(bytes.NewReader(body))
	}

	s.next.ServeHTTP(w, r)
}

// TestDroppedConnect covers a socket.io CONNECT that cannot be sent over long
// polling, which the library does not send again: New and Resync report it at
// once instead of waiting for their context, and leave nothing of the
// connection behind. It looks for new goroutines, so neither it nor its subtests run
// in parallel.
//
//nolint:paralleltest // see above.
func TestDroppedConnect(t *testing.T) {
	start := func(t *testing.T) (ctx context.Context, handler *droppedConnectServer, url string) {
		t.Helper()

		fake := &fakeAckServer{messages: make(chan []byte, 32)}
		fake.setHTTPAuth()

		handler = &droppedConnectServer{next: fake}
		server := httptest.NewServer(handler)

		// Outlives the checks, so that it does not clean up what is leaked.
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)

		t.Cleanup(func() {
			cancel()
			server.CloseClientConnections()
			server.Close()
		})

		return ctx, handler, server.URL
	}

	t.Run("New", func(t *testing.T) {
		ctx, handler, url := start(t)
		handler.drop.Store(true)

		before := socketIOGoroutines()

		_, err := kuma.New(ctx, url, "user", "password")
		require.NoError(t, ctx.Err(), "New does not wait for its context")
		require.ErrorIs(t, err, io.EOF)

		requireNoNewSocketIOGoroutines(t, before)
	})

	t.Run("Resync", func(t *testing.T) {
		ctx, handler, url := start(t)

		kumaClient, err := kuma.New(ctx, url, "user", "password")
		require.NoError(t, err)

		t.Cleanup(func() { _ = kumaClient.Disconnect() })

		before := socketIOGoroutines()

		handler.drop.Store(true)

		resyncCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()

		err = kumaClient.Resync(resyncCtx)
		require.NoError(t, resyncCtx.Err(), "Resync does not wait for its context")
		require.ErrorIs(t, err, io.EOF)

		requireNoNewSocketIOGoroutines(t, before)

		msg, err := kumaClient.TestNotification(ctx, notification.Generic{
			Base:           notification.Base{Name: "after the failed resync"},
			GenericDetails: notification.GenericDetails{},
			TypeName:       "generic",
		})
		require.NoError(t, err, "the old connection stays in service")
		require.Equal(t, "ok", msg)

		handler.drop.Store(false)

		require.NoError(t, kumaClient.Resync(ctx))
	})
}

// TestPollingFingerprintMismatch covers a server whose certificate changes
// while the client connects over long polling, and that closes every HTTP
// connection, so that the next request sees it: New reports the mismatch, and
// does so at once instead of waiting for its context.
func TestPollingFingerprintMismatch(t *testing.T) {
	tests := map[string]struct {
		// swapAfter is the request after which the certificate is another one.
		swapAfter func(r *http.Request) bool
	}{
		"after the handshake": {
			swapAfter: func(r *http.Request) bool {
				return r.Method == http.MethodGet && r.URL.Query().Get("sid") == ""
			},
		},
		// Nothing but a poll is sent after the CONNECT, and the library only
		// logs a poll that failed, and tries it again.
		"after the CONNECT": {
			swapAfter: func(r *http.Request) bool {
				return r.Method == http.MethodPost
			},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			other := newOtherCertificate(t)
			swapped := make(chan struct{})

			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Connection", "close")

				switch {
				case r.Method == http.MethodGet && r.URL.Query().Get("sid") == "":
					_, _ = io.WriteString(w,
						`0{"sid":"test-sid","upgrades":[],"pingInterval":25000,"pingTimeout":20000}`)

				case r.Method == http.MethodGet:
					// An engine.io noop ends the poll without asking for a pong.
					select {
					case <-swapped:
						_, _ = io.WriteString(w, "6")

					case <-r.Context().Done():
					}

				default:
					_, _ = io.Copy(io.Discard, r.Body)
				}

				if tc.swapAfter(r) {
					close(swapped)
				}
			}))
			server.TLS = &tls.Config{
				MinVersion: tls.VersionTLS12,
				GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
					select {
					case <-swapped:
						return &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{other}}, nil

					default:
						return nil, nil //nolint:nilnil // Documented as keeping the server's config.
					}
				},
			}
			server.StartTLS()

			t.Cleanup(func() {
				server.CloseClientConnections()
				server.Close()
			})

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			_, err := kuma.New(ctx, server.URL, "admin", "admin1",
				kuma.WithAuthScheme(kuma.AuthSchemeSocket), pinOf(server.Certificate().Raw))

			require.NoError(t, ctx.Err(), "New does not wait for its context")
			require.ErrorIs(t, err, kuma.ErrCertificateFingerprintMismatch)
		})
	}
}
