package kuma_test

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	kuma "github.com/breml/go-uptime-kuma-client"
)

// TestRequestConfigError covers what New reports about each configuration it
// rejects, and the message texts, which callers of earlier versions match on.
func TestRequestConfigError(t *testing.T) {
	basicAuth := kuma.WithHeaders(http.Header{"authorization": {"Basic Zm9vOmJhcg=="}})

	tests := []struct {
		name       string
		username   string
		userinfo   string
		opts       []kuma.Option
		wantOption kuma.RequestConfigOption
		wantHeader string
		wantPrefix string
	}{
		{
			name:       "invalid header name",
			opts:       []kuma.Option{kuma.WithHeaders(http.Header{"X Bad": {"x"}})},
			wantOption: kuma.RequestConfigHeaders,
			wantHeader: "X Bad",
			wantPrefix: `headers: "X Bad" is not a valid header name`,
		},
		{
			name:       "reserved header",
			opts:       []kuma.Option{kuma.WithHeaders(http.Header{"origin": {"x"}})},
			wantOption: kuma.RequestConfigHeaders,
			wantHeader: "Origin",
			wantPrefix: "headers: Origin is set by the client",
		},
		{
			name:       "invalid header value",
			opts:       []kuma.Option{kuma.WithHeaders(http.Header{"X-Bad": {"secret\n"}})},
			wantOption: kuma.RequestConfigHeaders,
			wantHeader: "X-Bad",
			wantPrefix: "headers: X-Bad: not a valid header value",
		},
		{
			name:       "Bearer token in Authorization",
			opts:       []kuma.Option{kuma.WithHeaders(http.Header{"Authorization": {"Bearer secret"}})},
			wantOption: kuma.RequestConfigHeaders,
			wantHeader: "Authorization",
			wantPrefix: "headers: Authorization: a Bearer token is an API key",
		},
		{
			name:       "Authorization next to an API key",
			opts:       []kuma.Option{basicAuth, kuma.WithAPIKey(fakeAPIKey)},
			wantOption: kuma.RequestConfigHeaders,
			wantHeader: "Authorization",
			wantPrefix: "headers: WithAPIKey sets the Authorization header",
		},
		{
			name:       "invalid User-Agent",
			opts:       []kuma.Option{kuma.WithUserAgent("secret\n")},
			wantOption: kuma.RequestConfigUserAgent,
			wantHeader: "User-Agent",
			wantPrefix: "headers: WithUserAgent: not a valid header value",
		},
		{
			name:       "API key with the Bearer prefix",
			opts:       []kuma.Option{kuma.WithAPIKey("Bearer secret")},
			wantOption: kuma.RequestConfigAPIKey,
			wantPrefix: "api key: pass the key without the Bearer prefix",
		},
		{
			name:       "API key with whitespace",
			opts:       []kuma.Option{kuma.WithAPIKey("secret key")},
			wantOption: kuma.RequestConfigAPIKey,
			wantPrefix: "api key: the key contains whitespace",
		},
		{
			name:       "API key next to a username and password",
			username:   "admin",
			opts:       []kuma.Option{kuma.WithAPIKey(fakeAPIKey)},
			wantOption: kuma.RequestConfigAPIKey,
			wantPrefix: "credentials: WithAPIKey cannot be combined with a username and password",
		},
		{
			name:       "API key next to autosetup",
			opts:       []kuma.Option{kuma.WithAPIKey(fakeAPIKey), kuma.WithAutosetup()},
			wantOption: kuma.RequestConfigAPIKey,
			wantPrefix: "credentials: WithAPIKey cannot be combined with WithAutosetup",
		},
		{
			name:       "userinfo next to an API key",
			userinfo:   "user:secret@",
			opts:       []kuma.Option{kuma.WithAPIKey(fakeAPIKey)},
			wantOption: kuma.RequestConfigUserinfo,
			wantPrefix: "base url: userinfo",
		},
		{
			name:       "userinfo next to an Authorization header",
			userinfo:   "user:secret@",
			opts:       []kuma.Option{basicAuth},
			wantOption: kuma.RequestConfigUserinfo,
			wantPrefix: "base url: userinfo",
		},
		{
			name:       "malformed certificate fingerprint",
			opts:       []kuma.Option{kuma.WithCertificateFingerprint("abc")},
			wantOption: kuma.RequestConfigCertificateFingerprint,
			wantPrefix: "certificate fingerprint: want the SHA-256",
		},
		{
			name:       "certificate fingerprint without TLS",
			opts:       []kuma.Option{kuma.WithCertificateFingerprint(strings.Repeat("00", sha256.Size))},
			wantOption: kuma.RequestConfigCertificateFingerprint,
			wantPrefix: "certificate fingerprint: WithCertificateFingerprint needs an https or wss base url",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			newClient, err := kuma.New(
				t.Context(),
				"http://"+tc.userinfo+"kuma.invalid",
				tc.username,
				tc.username,
				tc.opts...)
			require.Nil(t, newClient)
			require.ErrorIs(t, err, kuma.ErrInvalidRequestConfig)

			var configErr *kuma.RequestConfigError

			require.ErrorAs(t, err, &configErr)
			require.Equal(t, tc.wantOption, configErr.Option)
			require.Equal(t, tc.wantHeader, configErr.Header)
			require.True(t, strings.HasPrefix(err.Error(), tc.wantPrefix), err.Error())
			require.NotContains(t, err.Error(), "secret")
		})
	}
}

// TestInvalidBaseURL covers that a base URL New rejects is a
// RequestConfigError, and that its message shows no part of a password before
// an @ or %40, also where the URL does not parse or has its password outside
// of the userinfo.
func TestInvalidBaseURL(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		want    string
	}{
		{
			name:    "unsupported scheme",
			baseURL: "ftp://kuma.invalid",
			want:    `base url "ftp://kuma.invalid": unsupported scheme "ftp"`,
		},
		{
			name:    "unsupported scheme with a password",
			baseURL: "ftp://admin:s3cret@kuma.invalid",
			want:    `base url "xxxxx@kuma.invalid": unsupported scheme "ftp"`,
		},
		{
			name:    "missing scheme with a password",
			baseURL: "admin:s3cret@kuma.invalid",
			want:    `base url "xxxxx@kuma.invalid": unsupported scheme "admin"`,
		},
		{
			name:    "password with an at sign",
			baseURL: "ftp://admin:s3cret@s3cret@kuma.invalid",
			want:    `"xxxxx@kuma.invalid"`,
		},
		{
			name:    "invalid port",
			baseURL: "http://kuma.invalid:port",
			want:    `parse base url: parse "http://kuma.invalid:port": invalid port ":port" after host`,
		},
		{
			name:    "invalid port with a password",
			baseURL: "http://admin:s3cret@kuma.invalid:port",
			want:    `parse base url: "xxxxx@kuma.invalid:port" is not a valid URL; check its host and port, and, if`,
		},
		{
			name:    "password with a slash",
			baseURL: "http://admin:s3cret/s3cret@kuma.invalid",
			want:    `parse base url: "xxxxx@kuma.invalid" is not a valid URL`,
		},
		{
			name:    "invalid port with an at sign in the path",
			baseURL: "http://kuma.invalid:port/a@b",
			want:    `parse base url: "xxxxx@b" is not a valid URL; check its host and port, and, if`,
		},
		{
			name:    "password with an encoded at sign after it",
			baseURL: "http://admin:s3cret%40kuma.invalid",
			want:    `parse base url: "xxxxx%40kuma.invalid" is not a valid URL`,
		},
		{
			name:    "missing scheme with an encoded at sign",
			baseURL: "admin:s3cret%40kuma.invalid",
			want:    `base url "xxxxx%40kuma.invalid": unsupported scheme "admin"`,
		},
		{
			name:    "no host",
			baseURL: "http://",
			want:    `base url "http://": no host`,
		},
		{
			name:    "no slashes",
			baseURL: "http:kuma.invalid",
			want:    `base url "http:kuma.invalid": no host`,
		},
		{
			name:    "no slashes with a password",
			baseURL: "http:admin:s3cret@kuma.invalid",
			want:    `base url "xxxxx@kuma.invalid": no host`,
		},
		{
			name:    "one slash with a password",
			baseURL: "ws:/admin:s3cret@kuma.invalid",
			want:    `base url "xxxxx@kuma.invalid": no host`,
		},
		{
			name:    "userinfo without a host",
			baseURL: "http://admin:s3cret@",
			want:    `base url "xxxxx@": no host`,
		},
		{
			name:    "path",
			baseURL: "http://kuma.invalid/kuma",
			want:    `base url "http://kuma.invalid/kuma": has a path`,
		},
		{
			name:    "socket.io path",
			baseURL: "ws://kuma.invalid/socket.io/",
			want:    `base url "ws://kuma.invalid/socket.io/": has a path`,
		},
		{
			name:    "encoded slash as the path",
			baseURL: "http://kuma.invalid/%2F",
			want:    `base url "http://kuma.invalid/%2F": has a path`,
		},
		{
			name:    "path with a password",
			baseURL: "http://admin:s3cret@kuma.invalid/kuma",
			want:    `base url "xxxxx@kuma.invalid/kuma": has a path`,
		},
		{
			name:    "password with a slash after digits",
			baseURL: "http://admin:123/s3cret@kuma.invalid",
			want:    `percent-encode the special characters`,
		},
		{
			name:    "password with a question mark after digits",
			baseURL: "http://admin:123?s3cret@kuma.invalid",
			want:    `base url "xxxxx@kuma.invalid": has an @ in its query or fragment`,
		},
		{
			name:    "password with a hash after digits",
			baseURL: "http://admin:123#s3cret@kuma.invalid",
			want:    `base url "xxxxx@kuma.invalid": has an @ in its query or fragment`,
		},
		{
			name:    "password with a slash and a question mark after digits",
			baseURL: "http://admin:123/?s3cret@kuma.invalid",
			want:    `base url "xxxxx@kuma.invalid": has an @ in its query or fragment`,
		},
		{
			name:    "password with a question mark before an encoded @",
			baseURL: "http://admin:123?s3cret%40kuma.invalid",
			want:    `base url "xxxxx%40kuma.invalid": has an @ in its query or fragment`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			newClient, err := kuma.New(t.Context(), tc.baseURL, "", "")
			require.Nil(t, newClient)
			require.ErrorIs(t, err, kuma.ErrInvalidRequestConfig)
			require.ErrorContains(t, err, tc.want)
			require.NotContains(t, err.Error(), "s3cret")

			var configErr *kuma.RequestConfigError

			require.ErrorAs(t, err, &configErr)
			require.Equal(t, kuma.RequestConfigBaseURL, configErr.Option)
			require.Empty(t, configErr.Header)
		})
	}
}

// TestAPIKeySentinelsAreNotRequestConfigErrors covers the errors that are the
// server's answer to an API key, two of which share the "api key: " prefix
// with a rejected configuration.
func TestAPIKeySentinelsAreNotRequestConfigErrors(t *testing.T) {
	for _, err := range []error{
		kuma.ErrAPIKeyUnsupported,
		kuma.ErrAPIKeySetupRequired,
		kuma.ErrAPIKeyRejected,
	} {
		require.NotErrorIs(t, err, kuma.ErrInvalidRequestConfig)
	}
}

// TestRedirectErrorFromEveryRequest covers that a refused redirect is still
// a RedirectError after it passed through net/http and, for the long polling,
// the socket.io client.
func TestRedirectErrorFromEveryRequest(t *testing.T) {
	tests := []struct {
		name     string
		opts     []kuma.Option
		wantPath string
	}{
		{
			name:     "auth scheme probe",
			wantPath: "/api/auth/ok",
		},
		{
			name:     "HTTP login",
			opts:     []kuma.Option{kuma.WithAuthScheme(kuma.AuthSchemeHTTP)},
			wantPath: "/api/auth/sign-in/username",
		},
		{
			name:     "long polling",
			opts:     []kuma.Option{kuma.WithAuthScheme(kuma.AuthSchemeSocket)},
			wantPath: "/socket.io/",
		},
		{
			name:     "database setup",
			opts:     []kuma.Option{kuma.WithAutosetup()},
			wantPath: "/api/entry-page",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			const other = "http://other.invalid"

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, other+r.URL.RequestURI(), http.StatusFound)
			}))

			t.Cleanup(server.Close)

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			newClient, err := kuma.New(ctx, server.URL, "admin", "admin1",
				append([]kuma.Option{kuma.WithConnectTimeout(5 * time.Second)}, tc.opts...)...)
			require.Nil(t, newClient)
			require.ErrorIs(t, err, kuma.ErrRedirectRefused)
			require.NotErrorIs(t, err, kuma.ErrAuthSchemeProbe)

			var redirectErr *kuma.RedirectError

			require.ErrorAs(t, err, &redirectErr)
			require.True(t, strings.HasPrefix(redirectErr.From, server.URL+tc.wantPath), redirectErr.From)
			require.True(t, strings.HasPrefix(redirectErr.To, other+tc.wantPath), redirectErr.To)
			require.False(t, redirectErr.HTTPSUpgrade)
		})
	}
}
