package kuma_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	kuma "github.com/breml/go-uptime-kuma-client"
)

func newTLSAuthFake(t *testing.T) (fake *fakeAckServer, server *httptest.Server) {
	t.Helper()

	fake = &fakeAckServer{messages: make(chan []byte, 32)}
	fake.setHTTPAuth()

	server = httptest.NewTLSServer(fake)

	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})

	return fake, server
}

func TestNewTLS(t *testing.T) {
	fake, server := newTLSAuthFake(t)

	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())

	newClient := func(opts ...kuma.Option) error {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()

		c, err := kuma.New(ctx, server.URL, "user", "password", opts...)
		if err == nil {
			_ = c.Disconnect()
		}

		return err
	}

	sum := sha256.Sum256(server.Certificate().Raw)
	fingerprint := hex.EncodeToString(sum[:])

	var colons []string
	for i := 0; i < len(fingerprint); i += 2 {
		colons = append(colons, strings.ToUpper(fingerprint[i:i+2]))
	}

	colonFingerprint := strings.Join(colons, ":")
	rootCAs := kuma.WithTLSConfig(&tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12})

	t.Run("rejects self-signed by default", func(t *testing.T) {
		err := newClient()

		var verifyErr *tls.CertificateVerificationError

		require.ErrorAs(t, err, &verifyErr)

		var unknownAuthority x509.UnknownAuthorityError

		require.ErrorAs(t, verifyErr.Err, &unknownAuthority)
	})

	wrongPin := kuma.WithCertificateFingerprint(strings.Repeat("00", sha256.Size))
	pin := kuma.WithCertificateFingerprint(fingerprint)
	// Fails on its own: the certificate is not valid for this host name.
	wrongHost := kuma.WithTLSConfig(&tls.Config{
		RootCAs: pool, ServerName: "other.invalid", MinVersion: tls.VersionTLS12,
	})

	t.Run("custom root CA", func(t *testing.T) {
		require.NoError(t, newClient(rootCAs))
	})

	t.Run("pinned fingerprint", func(t *testing.T) {
		require.NoError(t, newClient(pin))
		require.NoError(t, newClient(kuma.WithCertificateFingerprint(colonFingerprint)))
		require.NoError(t, newClient(kuma.WithCertificateFingerprint("sha256 Fingerprint="+colonFingerprint)))
	})

	t.Run("pinned fingerprint of another certificate", func(t *testing.T) {
		err := newClient(wrongPin)

		require.ErrorIs(t, err, kuma.ErrCertificateFingerprintMismatch)
		require.ErrorContains(t, err, fingerprint, "the error names the fingerprint the server presented")
	})

	t.Run("a wrong pin is not bypassed by a trusting TLS config", func(t *testing.T) {
		require.ErrorIs(t, newClient(wrongPin, rootCAs), kuma.ErrCertificateFingerprintMismatch)
		require.ErrorIs(t, newClient(rootCAs, wrongPin), kuma.ErrCertificateFingerprintMismatch)
	})

	t.Run("malformed fingerprint", func(t *testing.T) {
		for _, bad := range []string{"abc", "zz", strings.Repeat("00", sha256.Size-1), strings.Repeat("00", sha256.Size+1)} {
			require.ErrorContains(t, newClient(kuma.WithCertificateFingerprint(bad)), "certificate fingerprint", bad)
		}
	})

	t.Run("empty fingerprint means no pin", func(t *testing.T) {
		var verifyErr *tls.CertificateVerificationError

		require.ErrorAs(t, newClient(kuma.WithCertificateFingerprint("")), &verifyErr)
	})

	t.Run("fingerprint replaces the chain and host name verification, in either order", func(t *testing.T) {
		var verifyErr *tls.CertificateVerificationError

		require.ErrorAs(t, newClient(wrongHost), &verifyErr, "the config alone rejects the host name")

		require.NoError(t, newClient(pin, wrongHost))
		require.NoError(t, newClient(wrongHost, pin))
	})

	t.Run("a later TLS config replaces an earlier one", func(t *testing.T) {
		var verifyErr *tls.CertificateVerificationError

		empty := kuma.WithTLSConfig(&tls.Config{MinVersion: tls.VersionTLS12})

		require.ErrorAs(t, newClient(rootCAs, empty), &verifyErr)
	})

	t.Run("the TLS config is cloned", func(t *testing.T) {
		cfg := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
		option := kuma.WithTLSConfig(cfg)
		cfg.RootCAs = nil

		require.NoError(t, newClient(option))
	})

	t.Run("the caller's VerifyConnection runs after the pin", func(t *testing.T) {
		errCaller := errors.New("rejected by the caller")
		calls := 0

		option := kuma.WithTLSConfig(&tls.Config{
			MinVersion: tls.VersionTLS12,
			VerifyConnection: func(tls.ConnectionState) error {
				calls++

				return errCaller
			},
		})

		require.ErrorIs(t, newClient(pin, option), errCaller)
		require.Positive(t, calls)

		calls = 0

		require.ErrorIs(t, newClient(wrongPin, option), kuma.ErrCertificateFingerprintMismatch)
		require.Zero(t, calls, "a wrong pin is refused before the caller's check")
	})

	t.Run("resync reconnects over TLS", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()

		c, err := kuma.New(ctx, server.URL, "user", "password", pin)
		require.NoError(t, err)

		t.Cleanup(func() { _ = c.Disconnect() })

		before := fake.handshakeCount()

		require.NoError(t, c.Resync(ctx))
		require.Greater(t, fake.handshakeCount(), before)
	})
}

// TestFingerprintNeedsTLS covers that a pinned fingerprint keeps New from
// sending anything to a server without TLS, and that wss counts as TLS.
func TestFingerprintNeedsTLS(t *testing.T) {
	var requests atomic.Int64

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	t.Cleanup(server.Close)

	pin := kuma.WithCertificateFingerprint(strings.Repeat("00", sha256.Size))

	for _, scheme := range []string{"http", "ws"} {
		_, err := kuma.New(t.Context(), scheme+strings.TrimPrefix(server.URL, "http"), "user", "password", pin)

		var configErr *kuma.RequestConfigError

		require.ErrorAs(t, err, &configErr, scheme)
		require.Equal(t, kuma.RequestConfigCertificateFingerprint, configErr.Option, scheme)
	}

	require.Zero(t, requests.Load(), "nothing is sent without TLS")

	_, tlsServer := newTLSAuthFake(t)
	sum := sha256.Sum256(tlsServer.Certificate().Raw)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	c, err := kuma.New(ctx, "wss"+strings.TrimPrefix(tlsServer.URL, "https"), "user", "password",
		kuma.WithCertificateFingerprint(hex.EncodeToString(sum[:])))
	require.NoError(t, err)
	require.NoError(t, c.Disconnect())
}

// TestTLSDialerOfDefaultTransport covers that a TLS dialer the application set
// on http.DefaultTransport does not bypass the TLS options. It replaces the
// global, so neither it nor its subtests run in parallel.
//
//nolint:paralleltest,reassign // see above.
func TestTLSDialerOfDefaultTransport(t *testing.T) {
	_, server := newTLSAuthFake(t)

	original, ok := http.DefaultTransport.(*http.Transport)
	require.True(t, ok)

	t.Cleanup(func() { http.DefaultTransport = original })

	insecure := &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}

	dialers := map[string]func(transport *http.Transport){
		"DialTLSContext": func(transport *http.Transport) {
			transport.DialTLSContext = (&tls.Dialer{Config: insecure}).DialContext
		},
		"DialTLS": func(transport *http.Transport) {
			//nolint:staticcheck // Deprecated, but still used by the transport if set.
			transport.DialTLS = func(network string, addr string) (net.Conn, error) {
				return (&tls.Dialer{Config: insecure}).DialContext(t.Context(), network, addr)
			}
		},
	}

	for name, setDialer := range dialers {
		t.Run(name, func(t *testing.T) {
			transport := original.Clone()
			setDialer(transport)

			http.DefaultTransport = transport

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			_, err := kuma.New(ctx, server.URL, "user", "password",
				kuma.WithCertificateFingerprint(strings.Repeat("00", sha256.Size)))
			require.ErrorIs(t, err, kuma.ErrCertificateFingerprintMismatch)

			var verifyErr *tls.CertificateVerificationError

			_, err = kuma.New(ctx, server.URL, "user", "password",
				kuma.WithTLSConfig(&tls.Config{RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS12}))
			require.ErrorAs(t, err, &verifyErr)
		})
	}
}

// TestWebSocketFingerprintMismatch covers a server whose certificate changes
// between the HTTP requests and the WebSocket handshake: New reports the
// mismatch, and does so at once instead of waiting for its context.
func TestWebSocketFingerprintMismatch(t *testing.T) {
	// The fake does not offer HTTP/2, so the WebSocket handshake is the one
	// that comes without the ALPN protocols net/http offers.
	server := httptest.NewUnstartedServer(&fakeSocketIOServerWithWebSocket{})
	other := newOtherCertificate(t)

	var websocketHandshakes atomic.Int64

	server.TLS = &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			if len(hello.SupportedProtos) > 0 {
				return nil, nil //nolint:nilnil // Documented as keeping the server's config.
			}

			websocketHandshakes.Add(1)

			return &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{other}}, nil
		},
	}
	server.StartTLS()

	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})

	sum := sha256.Sum256(server.Certificate().Raw)
	otherSum := sha256.Sum256(other.Certificate[0])

	// No WithConnectTimeout: nothing but the mismatch ends the wait early.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	_, err := kuma.New(ctx, server.URL, "admin", "admin1",
		kuma.WithAuthScheme(kuma.AuthSchemeSocket),
		kuma.WithCertificateFingerprint(hex.EncodeToString(sum[:])))

	require.NoError(t, ctx.Err(), "New does not wait for its context")
	require.ErrorIs(t, err, kuma.ErrCertificateFingerprintMismatch)
	require.ErrorContains(t, err, hex.EncodeToString(otherSum[:]))
	require.Positive(t, websocketHandshakes.Load(), "the WebSocket handshake is what failed")
}

// newOtherCertificate creates a self-signed certificate other than the one
// httptest uses.
func newOtherCertificate(t *testing.T) tls.Certificate {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	require.NoError(t, err)

	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// TestWebSocketOverTLS covers the WebSocket upgrade, which does not go through
// the shared http.Client, see cookieWebSocket: the handshake must reach the
// server with the TLS config in place.
func TestWebSocketOverTLS(t *testing.T) {
	recorder := &headerRecorder{next: &fakeSocketIOServerWithWebSocket{}}
	server := httptest.NewTLSServer(recorder)

	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})

	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())

	sum := sha256.Sum256(server.Certificate().Raw)

	tests := map[string]kuma.Option{
		"custom root CA":     kuma.WithTLSConfig(&tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}),
		"pinned fingerprint": kuma.WithCertificateFingerprint(hex.EncodeToString(sum[:])),
	}

	for name, option := range tests {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			// The fake upgrades and then never sends the lists, so New fails
			// waiting for them; the handshake has been made by then.
			_, err := kuma.New(ctx, server.URL, "admin", "admin1", kuma.WithConnectTimeout(time.Second), option)
			require.Error(t, err)

			require.NotNil(t, recorder.websocketHeader(), "the client upgraded to WebSocket over TLS")
		})

		recorder.mu.Lock()
		recorder.websocket = nil
		recorder.mu.Unlock()
	}
}
