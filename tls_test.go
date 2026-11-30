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
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/http2"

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

// TestWebSocketCertificateChange covers a server whose certificate changes
// between the HTTP requests and the WebSocket handshake: New refuses it with
// either TLS option, and does so at once instead of waiting for its context.
func TestWebSocketCertificateChange(t *testing.T) {
	// x/net/websocket offers no ALPN protocols, unlike net/http, which offers
	// h2 and http/1.1 unless HTTP/2 is turned off (GODEBUG=http2client=0).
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

	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())

	otherSum := sha256.Sum256(other.Certificate[0])

	tests := map[string]struct {
		option  kuma.Option
		wantErr func(t *testing.T, err error)
	}{
		"pinned fingerprint": {
			option: pinOf(server.Certificate().Raw),
			wantErr: func(t *testing.T, err error) {
				t.Helper()

				require.ErrorIs(t, err, kuma.ErrCertificateFingerprintMismatch)
				require.ErrorContains(t, err, hex.EncodeToString(otherSum[:]))
			},
		},
		"custom root CA": {
			option: kuma.WithTLSConfig(&tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}),
			wantErr: func(t *testing.T, err error) {
				t.Helper()

				var unknownAuthority x509.UnknownAuthorityError

				require.ErrorAs(t, err, &unknownAuthority)
			},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			before := websocketHandshakes.Load()

			// No WithConnectTimeout: nothing but the refusal ends the wait early.
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()

			_, err := kuma.New(ctx, server.URL, "admin", "admin1",
				kuma.WithAuthScheme(kuma.AuthSchemeSocket), tc.option)

			require.NoError(t, ctx.Err(), "New does not wait for its context")
			require.ErrorContains(t, err, "dial websocket on "+server.Listener.Addr().String())
			tc.wantErr(t, err)
			require.Greater(t, websocketHandshakes.Load(), before)
		})
	}
}

// pinOf pins the certificate with the given DER encoding.
func pinOf(der []byte) kuma.Option {
	sum := sha256.Sum256(der)

	return kuma.WithCertificateFingerprint(hex.EncodeToString(sum[:]))
}

// newOtherCertificate creates a self-signed certificate other than the one
// httptest uses. It is valid for 127.0.0.1, so nothing but its issuer and its
// fingerprint tells the two apart.
func newOtherCertificate(t *testing.T) tls.Certificate {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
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

// TestWebSocketWithHTTP2Config covers a TLS config that offers HTTP/2, such as
// one net/http has used before, against a server that speaks it: the HTTP
// requests may use it, but the WebSocket handshake is HTTP/1.1.
func TestWebSocketWithHTTP2Config(t *testing.T) {
	recorder := &headerRecorder{next: &fakeSocketIOServerWithWebSocket{}}
	server := httptest.NewUnstartedServer(recorder)
	server.EnableHTTP2 = true
	server.StartTLS()

	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})

	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	_, err := kuma.New(ctx, server.URL, "admin", "admin1",
		kuma.WithConnectTimeout(time.Second),
		kuma.WithTLSConfig(&tls.Config{
			RootCAs:    pool,
			NextProtos: []string{"h2", "http/1.1"},
			MinVersion: tls.VersionTLS12,
		}))

	// The fake never sends the lists, which New gets to wait for only once the
	// upgrade is complete.
	require.ErrorContains(t, err, "missing events")
	require.NotNil(t, recorder.websocketHeader())
}

// TestFingerprintMatchesLeafOnly covers a server that appends the pinned
// certificate, which is public, to a leaf of its own.
func TestFingerprintMatchesLeafOnly(t *testing.T) {
	fake := &fakeAckServer{messages: make(chan []byte, 32)}
	fake.setHTTPAuth()

	pinned := newOtherCertificate(t)
	attacker := newOtherCertificate(t)
	attacker.Certificate = append(attacker.Certificate, pinned.Certificate[0])

	server := httptest.NewUnstartedServer(fake)
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{attacker}}
	server.StartTLS()

	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	_, err := kuma.New(ctx, server.URL, "user", "password", pinOf(pinned.Certificate[0]))
	require.ErrorIs(t, err, kuma.ErrCertificateFingerprintMismatch)
}

// TestClientCertificate covers that the client certificate of WithTLSConfig is
// presented on the HTTP requests and on the WebSocket handshake, also next to
// a pinned fingerprint.
func TestClientCertificate(t *testing.T) {
	recorder := &headerRecorder{next: &fakeSocketIOServerWithWebSocket{}}
	server := httptest.NewUnstartedServer(recorder)
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12, ClientAuth: tls.RequireAnyClientCert}
	server.StartTLS()

	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})

	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())

	clientCertificate := kuma.WithTLSConfig(&tls.Config{
		RootCAs:      pool,
		Certificates: []tls.Certificate{newOtherCertificate(t)},
		MinVersion:   tls.VersionTLS12,
	})

	tests := map[string][]kuma.Option{
		"custom root CA":     {clientCertificate},
		"pinned fingerprint": {clientCertificate, pinOf(server.Certificate().Raw)},
	}

	for name, opts := range tests {
		t.Run(name, func(t *testing.T) {
			recorder.mu.Lock()
			recorder.websocket = nil
			recorder.mu.Unlock()

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			_, err := kuma.New(ctx, server.URL, "admin", "admin1",
				append(opts, kuma.WithConnectTimeout(time.Second))...)

			require.ErrorContains(t, err, "missing events", "the fake accepted every connection")
			require.NotNil(t, recorder.websocketHeader())
		})
	}
}

// roundTripperFunc is an http.RoundTripper that is not an *http.Transport, such
// as one an application wraps http.DefaultTransport in for tracing.
type roundTripperFunc func(req *http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// TestWrappedDefaultTransport covers an http.DefaultTransport the TLS options
// cannot be applied to: New refuses them instead of sending requests without
// them. It replaces the global, so neither it nor its subtests run in parallel.
//
//nolint:paralleltest,reassign // see above.
func TestWrappedDefaultTransport(t *testing.T) {
	_, server := newTLSAuthFake(t)

	plain := &fakeAckServer{messages: make(chan []byte, 32)}
	plain.setHTTPAuth()

	plainServer := httptest.NewServer(plain)

	t.Cleanup(func() {
		plainServer.CloseClientConnections()
		plainServer.Close()
	})

	original := http.DefaultTransport

	t.Cleanup(func() { http.DefaultTransport = original })

	var requests atomic.Int64

	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		requests.Add(1)

		return original.RoundTrip(req)
	})

	pin := pinOf(server.Certificate().Raw)
	tlsConfig := kuma.WithTLSConfig(&tls.Config{MinVersion: tls.VersionTLS12})

	tests := map[string]struct {
		opts       []kuma.Option
		wantOption kuma.RequestConfigOption
	}{
		"TLS config": {
			opts:       []kuma.Option{tlsConfig},
			wantOption: kuma.RequestConfigTLSConfig,
		},
		"fingerprint": {
			opts:       []kuma.Option{pin},
			wantOption: kuma.RequestConfigCertificateFingerprint,
		},
		"both": {
			opts:       []kuma.Option{pin, tlsConfig},
			wantOption: kuma.RequestConfigTLSConfig,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := kuma.New(t.Context(), server.URL, "user", "password", tc.opts...)

			var configErr *kuma.RequestConfigError

			require.ErrorAs(t, err, &configErr)
			require.Equal(t, tc.wantOption, configErr.Option)
			require.ErrorContains(t, err, string(tc.wantOption)+" needs http.DefaultTransport to be an *http.Transport")
			require.Zero(t, requests.Load(), "nothing is sent without the TLS options")
		})
	}

	t.Run("no TLS option", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()

		c, err := kuma.New(ctx, plainServer.URL, "user", "password")
		require.NoError(t, err)
		require.NoError(t, c.Disconnect())
		require.Positive(t, requests.Load(), "the wrapper is used as it is")
	})
}

// protoRecorder records from where and with which HTTP version the requests to
// the server it wraps come.
type protoRecorder struct {
	next http.Handler

	mu          sync.Mutex
	remoteAddrs []string
	protoMajors []int
}

func (r *protoRecorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.remoteAddrs = append(r.remoteAddrs, req.RemoteAddr)
	r.protoMajors = append(r.protoMajors, req.ProtoMajor)
	r.mu.Unlock()

	r.next.ServeHTTP(w, req)
}

// take returns what was recorded since the last call.
func (r *protoRecorder) take() (remoteAddrs []string, protoMajors []int) {
	r.mu.Lock()
	defer r.mu.Unlock()

	remoteAddrs, protoMajors = r.remoteAddrs, r.protoMajors
	r.remoteAddrs, r.protoMajors = nil, nil

	return remoteAddrs, protoMajors
}

// TestHTTP2OfDefaultTransport covers the HTTP/2 setup of an
// http.DefaultTransport the application configured. Its connection pool holds
// connections the TLS options never applied to, so the client must not use it.
// It replaces the global, so neither it nor its subtests run in parallel.
//
//nolint:paralleltest,reassign // see above.
func TestHTTP2OfDefaultTransport(t *testing.T) {
	original, ok := http.DefaultTransport.(*http.Transport)
	require.True(t, ok)

	t.Cleanup(func() { http.DefaultTransport = original })

	// start starts a server that presents other, if set, on its first
	// connection, and its own certificate on every later one.
	start := func(t *testing.T, other *tls.Certificate) (*protoRecorder, *httptest.Server) {
		t.Helper()

		fake := &fakeAckServer{messages: make(chan []byte, 32)}
		fake.setHTTPAuth()

		var connections atomic.Int64

		recorder := &protoRecorder{next: fake}
		server := httptest.NewUnstartedServer(recorder)
		server.EnableHTTP2 = true
		server.TLS = &tls.Config{
			MinVersion: tls.VersionTLS12,
			GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
				if connections.Add(1) > 1 || other == nil {
					return nil, nil //nolint:nilnil // Documented as keeping the server's config.
				}

				return &tls.Config{
					Certificates: []tls.Certificate{*other},
					NextProtos:   []string{"h2"},
					MinVersion:   tls.VersionTLS12,
				}, nil
			},
		}
		server.StartTLS()

		t.Cleanup(func() {
			server.CloseClientConnections()
			server.Close()
		})

		return recorder, server
	}

	connect := func(t *testing.T, server *httptest.Server, opts ...kuma.Option) {
		t.Helper()

		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()

		c, err := kuma.New(ctx, server.URL, "user", "password",
			append(opts, pinOf(server.Certificate().Raw))...)
		require.NoError(t, err)
		require.NoError(t, c.Disconnect())
	}

	offerHTTP2 := kuma.WithTLSConfig(&tls.Config{
		NextProtos: []string{"h2", "http/1.1"},
		MinVersion: tls.VersionTLS12,
	})

	// Go 1.26 is where x/net brings a connection pool of its own.
	t.Run("a connection of the application is not reused", func(t *testing.T) {
		other := newOtherCertificate(t)
		recorder, server := start(t, &other)

		transport := &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12},
		}
		//nolint:staticcheck // Deprecated, but still what applications use.
		require.NoError(t, http2.ConfigureTransport(transport))
		t.Cleanup(transport.CloseIdleConnections)

		http.DefaultTransport = transport

		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/api/auth/ok", http.NoBody)
		require.NoError(t, err)

		resp, err := transport.RoundTrip(req)
		require.NoError(t, err)

		_, err = io.Copy(io.Discard, resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())

		appAddrs, appProtos := recorder.take()
		require.Len(t, appAddrs, 1)
		require.Equal(t, []int{2}, appProtos)

		connect(t, server, offerHTTP2)

		addrs, protos := recorder.take()
		require.NotContains(t, addrs, appAddrs[0], "the pin was never checked on that connection")
		require.Contains(t, protos, 2, "HTTP/2 stays on")
	})

	t.Run("an HTTP/2 hook is not called", func(t *testing.T) {
		recorder, server := start(t, nil)

		var calls atomic.Int64

		// The hook is all that turns HTTP/2 on.
		transport := original.Clone()
		transport.ForceAttemptHTTP2 = false
		transport.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{
			"h2": func(string, *tls.Conn) http.RoundTripper {
				calls.Add(1)

				return roundTripperFunc(func(*http.Request) (*http.Response, error) {
					return nil, errors.New("request sent through the hook of the application")
				})
			},
		}

		http.DefaultTransport = transport

		connect(t, server, offerHTTP2)

		_, protos := recorder.take()
		require.Zero(t, calls.Load())
		require.Contains(t, protos, 2, "HTTP/2 stays on")
	})

	t.Run("HTTP/2 stays turned off", func(t *testing.T) {
		recorder, server := start(t, nil)

		transport := original.Clone()
		transport.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}

		http.DefaultTransport = transport

		connect(t, server)

		_, protos := recorder.take()
		require.Contains(t, protos, 1)
		require.NotContains(t, protos, 2)
	})
}
