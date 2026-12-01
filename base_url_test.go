package kuma_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	kuma "github.com/breml/go-uptime-kuma-client"
)

// TestBaseURLNormalized covers that the parts of a base URL that make no
// difference to the server, such as a trailing slash, make none to the paths
// the client requests either: for the database setup, the auth scheme probe,
// the login and socket.io, on both server lines.
func TestBaseURLNormalized(t *testing.T) {
	servers := []struct {
		name      string
		newFake   func(t *testing.T) (*fakeAckServer, string)
		wantPaths []string
	}{
		{
			name:      "2.x",
			newFake:   newAuthFake,
			wantPaths: []string{"/api/entry-page", "/api/auth/ok", "/socket.io/"},
		},
		{
			name:    "3.x",
			newFake: newHTTPAuthFake,
			wantPaths: []string{
				"/api/entry-page", "/api/auth/ok", "/api/auth/sign-in/username", "/socket.io/",
			},
		},
	}

	urls := []struct {
		name     string
		scheme   string
		userinfo string
		suffix   string
	}{
		{name: "plain", scheme: "http"},
		{name: "trailing slash", scheme: "http", suffix: "/"},
		{name: "several trailing slashes", scheme: "http", suffix: "//"},
		{name: "ws with a trailing slash", scheme: "ws", suffix: "/"},
		{name: "upper case scheme", scheme: "WS", suffix: "/"},
		{name: "empty query", scheme: "http", suffix: "/?"},
		{name: "query and fragment", scheme: "http", suffix: "/?a=b#dashboard"},
		{name: "userinfo, query and fragment", scheme: "http", userinfo: "proxy:p%3Fss@", suffix: "/?a=b#dashboard"},
	}

	for _, server := range servers {
		for _, tc := range urls {
			t.Run(server.name+"/"+tc.name, func(t *testing.T) {
				fake, url := server.newFake(t)

				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()

				baseURL := tc.scheme + "://" + tc.userinfo + strings.TrimPrefix(url, "http://") + tc.suffix

				client, err := kuma.New(ctx, baseURL, "admin", "admin1",
					kuma.WithAutosetup(),
					kuma.WithConnectTimeout(5*time.Second),
				)
				require.NoError(t, err)

				t.Cleanup(func() { _ = client.Disconnect() })

				paths := map[string]struct{}{}
				for _, request := range fake.receivedRequests() {
					paths[request.path] = struct{}{}
				}

				for _, want := range server.wantPaths {
					require.Contains(t, paths, want)
				}

				for path := range paths {
					require.False(t, strings.HasPrefix(path, "//"), path)
					require.NotEqual(t, "/", path)
				}
			})
		}
	}
}
