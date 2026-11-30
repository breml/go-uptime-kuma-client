package kuma

import (
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ErrCertificateFingerprintMismatch is returned, wrapped, when the server
// presents a certificate other than the one pinned with
// WithCertificateFingerprint. The message names the fingerprint of the
// certificate the server presented.
//
// New and Resync return it for a mismatch until their socket.io connection is
// up, and for one on an HTTP login. On a long-polling connection that is up, a
// command that cannot be sent returns it, but a poll is tried again, so a
// certificate that changed can show up as ErrConnectionLost or a timeout
// instead.
var ErrCertificateFingerprintMismatch = errors.New("server certificate does not match the pinned fingerprint")

// WithTLSConfig sets the TLS configuration for every connection the client
// makes: the HTTP requests (login, autosetup, long-polling) and the WebSocket
// handshake. Use it to trust a private CA (RootCAs) or to present a client
// certificate. NextProtos applies to the HTTP requests only, the WebSocket
// handshake is always HTTP/1.1.
//
// The config is cloned when the option is created, so setting its fields
// afterwards has no effect. The clone is shallow: what the fields refer to,
// such as the RootCAs pool, is shared and must not be changed afterwards.
//
// The HTTP requests go through a clone of http.DefaultTransport, made by New,
// without its DialTLSContext and DialTLS, which would ignore the config, and
// with HTTP/2 connections of its own. New fails with a RequestConfigError if
// http.DefaultTransport is not an *http.Transport.
//
// A later WithTLSConfig replaces an earlier one. WithCertificateFingerprint can
// be given before or after it, and replaces its verification of the server's
// certificate, so RootCAs has no effect next to it. The rest of the config
// still applies, such as the client certificates and VerifyConnection, which
// runs once the fingerprint matched, but without VerifiedChains.
func WithTLSConfig(cfg *tls.Config) Option {
	cloned := cfg.Clone()

	return func(c *Client) {
		c.tlsConfig = cloned
	}
}

// WithCertificateFingerprint pins the server's certificate: the SHA-256
// fingerprint of its leaf certificate, in hex, upper or lower case, with
// optional ':' separators, as `openssl x509 -fingerprint -sha256` prints it.
// It allows connecting to a server with a self-signed certificate: the chain,
// the host name and the validity period are not verified, instead every
// connection, the HTTP requests and the WebSocket, is refused unless the server
// presents exactly that certificate, see ErrCertificateFingerprintMismatch. See
// WithTLSConfig for what still applies of a TLS config next to it, and for the
// http.DefaultTransport it needs as well.
//
// A renewed certificate has another fingerprint, even with the same key, so the
// pin has to be updated with it. For a certificate that is renewed
// automatically, trust its CA with WithTLSConfig instead.
//
// New rejects, with a RequestConfigError, a fingerprint that is malformed, and
// one next to a base URL that is not https or wss, where there is no
// certificate to check. An empty fingerprint pins nothing.
func WithCertificateFingerprint(fingerprint string) Option {
	return func(c *Client) {
		c.certFingerprint = fingerprint
	}
}

// buildTLSConfig returns the TLS configuration WithTLSConfig and
// WithCertificateFingerprint ask for, or nil for the default verification.
// It runs after all options are applied, so their order does not matter.
//
// A fingerprint is rejected unless httpBase, the server's HTTP base URL, is
// https: nothing would check it, and the login would go out unencrypted.
func (c *Client) buildTLSConfig(httpBase *url.URL) (*tls.Config, error) {
	if c.certFingerprint == "" {
		return c.tlsConfig, nil
	}

	want, err := parseFingerprint(c.certFingerprint)
	if err != nil {
		return nil, err
	}

	if httpBase.Scheme != "https" {
		return nil, &RequestConfigError{
			Option: RequestConfigCertificateFingerprint,
			message: "certificate fingerprint: WithCertificateFingerprint needs an https or wss base url, " +
				"there is no certificate to check without TLS",
		}
	}

	cfg := c.tlsConfig.Clone()
	if cfg == nil {
		cfg = &tls.Config{MinVersion: tls.VersionTLS12}
	}

	next := cfg.VerifyConnection

	// The chain is not verified; the pin takes its place. VerifyConnection,
	// unlike VerifyPeerCertificate, also runs for resumed sessions.
	cfg.InsecureSkipVerify = true
	cfg.VerifyConnection = func(state tls.ConnectionState) error {
		if len(state.PeerCertificates) == 0 {
			return fmt.Errorf("%w: the server presented no certificate", ErrCertificateFingerprintMismatch)
		}

		got := sha256.Sum256(state.PeerCertificates[0].Raw)
		if subtle.ConstantTimeCompare(got[:], want) != 1 {
			return fmt.Errorf("%w: the server's is %s", ErrCertificateFingerprintMismatch, hex.EncodeToString(got[:]))
		}

		if next != nil {
			return next(state)
		}

		return nil
	}

	return cfg, nil
}

// parseFingerprint reads the SHA-256 fingerprint as `openssl x509
// -fingerprint -sha256` prints it, with its "sha256 Fingerprint=" prefix or
// without, or as plain hex.
func parseFingerprint(fingerprint string) ([]byte, error) {
	value := strings.TrimSpace(fingerprint)

	if algorithm, rest, found := strings.Cut(value, "="); found {
		name, label, _ := strings.Cut(strings.ToLower(strings.TrimSpace(algorithm)), " ")
		if name != "sha256" || label != "fingerprint" {
			return nil, badFingerprintError()
		}

		value = rest
	}

	value = strings.TrimSpace(value)

	// With separators, every byte is two digits: "A:BC" and "AB::CD" are typos.
	if groups := strings.Split(value, ":"); len(groups) > 1 {
		for _, group := range groups {
			if len(group) != 2 {
				return nil, badFingerprintError()
			}
		}
	}

	want, err := hex.DecodeString(strings.ReplaceAll(value, ":", ""))
	if err != nil || len(want) != sha256.Size {
		return nil, badFingerprintError()
	}

	return want, nil
}

// badFingerprintError reports a fingerprint parseFingerprint cannot read.
func badFingerprintError() error {
	return &RequestConfigError{
		Option: RequestConfigCertificateFingerprint,
		message: fmt.Sprintf(
			"certificate fingerprint: want the SHA-256 as %d hex bytes, optionally separated by ':'",
			sha256.Size,
		),
	}
}

// newTLSTransport returns a clone of http.DefaultTransport every connection of
// which is made with tlsConfig. It fails, naming option, if there is nothing to
// clone: sending the requests through http.DefaultTransport as it is would
// ignore tlsConfig.
func newTLSTransport(tlsConfig *tls.Config, option RequestConfigOption) (*http.Transport, error) {
	defaultTransport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, &RequestConfigError{
			Option: option,
			message: fmt.Sprintf(
				"tls: %s needs http.DefaultTransport to be an *http.Transport, it is a %T",
				option, http.DefaultTransport,
			),
		}
	}

	transport := defaultTransport.Clone()
	transport.TLSClientConfig = tlsConfig.Clone()

	// With a TLS dialer of its own, the transport ignores TLSClientConfig,
	// and the pinned fingerprint with it.
	transport.DialTLSContext = nil
	transport.DialTLS = nil //nolint:staticcheck // Deprecated, but still used by the transport if set.

	// An HTTP/2 hook, such as the one of x/net's http2.ConfigureTransport, can
	// send the requests over a connection of the original transport, which
	// tlsConfig never applied to. Without the hook, the clone sets up HTTP/2 on
	// its own if forced to. A map without one turns HTTP/2 off, and is kept.
	_, hasHook := transport.TLSNextProto["h2"]
	if hasHook {
		transport.TLSNextProto = nil
		transport.ForceAttemptHTTP2 = true
	}

	return transport, nil
}

// newHTTPClient builds the http.Client the probe, the login and the long
// polling share: the cookie jar, the configured headers and, for the TLS
// configuration the options ask for, a clone of the default transport.
func (c *Client) newHTTPClient(jar http.CookieJar, httpBase *url.URL) (*http.Client, error) {
	tlsConfig, err := c.buildTLSConfig(httpBase)
	if err != nil {
		return nil, err
	}

	base := http.DefaultTransport

	if tlsConfig != nil {
		option := RequestConfigTLSConfig
		if c.tlsConfig == nil {
			option = RequestConfigCertificateFingerprint
		}

		base, err = newTLSTransport(tlsConfig, option)
		if err != nil {
			return nil, err
		}
	}

	c.tlsConfig = tlsConfig

	return &http.Client{
		Jar:           jar,
		Transport:     &headerRoundTripper{base: base, headers: c.requestHeaderSet},
		CheckRedirect: checkRedirect(httpBase, c.redirectNote()),
	}, nil
}
