// Package kuma provides a Go client library for the Uptime Kuma API.
//
// This library enables programmatic interaction with Uptime Kuma instances
// using Socket.IO for real-time communication. It supports comprehensive
// management of Uptime Kuma resources like monitors, notifications, etc.
//
// # Architecture
//
// The library uses an entity-based package structure:
//   - monitor/      - Monitor types (HTTP, TCP, DNS, gRPC, etc.)
//   - notification/ - Notification provider types
//   - tag/          - Tag management
//   - proxy/        - Proxy configuration
//   - maintenance/  - Maintenance windows
//   - statuspage/   - Public status pages
//
// The Client type maintains a local state cache synchronized via Socket.IO
// events, ensuring consistency with the Uptime Kuma server.
//
// # Basic Usage
//
//	ctx := context.Background()
//	client, err := kuma.New(ctx, "http://localhost:3001", "username", "password")
//	if err != nil {
//	    log.Fatal(err)
//	}
//	defer client.Disconnect()
//
//	monitor := &monitor.HTTP{
//	    Base: monitor.Base{Name: "Example", Interval: 60},
//	    HTTPDetails: monitor.HTTPDetails{
//	        URL:    "https://example.com",
//	        Method: "GET",
//	    },
//	}
//	id, err := client.CreateMonitor(ctx, monitor)
//
// # Authentication
//
// A username and password is the usual way in. An account with two-factor
// authentication enabled additionally needs the shared secret, which the
// client turns into the one-time code the server asks for:
//
//	client, err := kuma.New(ctx, url, "username", "password",
//	    kuma.WithTOTPSecret(secret))
//
// A successful login answers with a session token. Persisting it lets a later
// client connect with neither the password nor a one-time code, which is also
// how several clients start at once against an account with two-factor
// authentication: the server refuses a one-time code it has already accepted,
// but takes the same token any number of times.
//
//	token := client.SessionToken()
//	// ... later, in another process
//	client, err := kuma.New(ctx, url, "", "", kuma.WithSessionToken(token))
//
// The token is a bearer credential. Store it the way the password would be
// stored, see [WithSessionToken] for what invalidates it and for the fallback a
// client with a password gets when it is refused. On an Uptime Kuma 3.x server
// it expires, so keep the username and password configured alongside.
//
// [Client.Disconnect] leaves the session alive for the token to be used again.
// [Client.SignOut] ends it instead, which on a 3.x server is how a token is
// retired before it expires. A 2.x server keeps no state for a token, so there
// it stays valid, see [WithSessionToken] for what invalidates it.
//
// A server with authentication disabled logs the client in by itself, so it
// takes no credentials at all:
//
//	client, err := kuma.New(ctx, url, "", "")
//
// An Uptime Kuma 3.x server with "API and MCP" turned on in its settings also
// takes an API key, presented on every request instead of a login, see
// [WithAPIKey]. It is the only credential such a client has:
//
//	client, err := kuma.New(ctx, url, "", "", kuma.WithAPIKey(key))
//
// [WithHeaders] adds HTTP headers to every request to the server, the
// socket.io transports included, for an access proxy in front of it, and
// [WithUserAgent] replaces the default User-Agent. Neither the headers nor the
// key leave the server's origin, which only the User-Agent does, and the
// client follows no redirect that leaves it, an upgrade from http to https
// included.
//
// # Server Versions
//
// The client targets Uptime Kuma 2.x and 3.x and is tested against 2.5.13,
// 3.0.0-beta.4 and the 3.0 nightly image. The two lines authenticate
// differently, see
// [AuthSchemeSocket] and [AuthSchemeHTTP]: a 2.x server takes a login command
// on the socket.io connection, a 3.x server takes it over HTTP and
// authenticates the connection from the session cookie that answers it. New
// detects the scheme with one request before it connects, [Client.AuthScheme]
// reports it, and [WithAuthScheme] pins it. On a 3.x server the session token
// expires, logins are rate limited per client address (see [RateLimitedError])
// and [Client.Resync] connects again instead of logging in again.
//
// Uptime Kuma 1.x is not supported and connecting to it is not expected to
// work: it never announces loginRequired, so New cannot tell a server that
// wants a login from one that does not and takes the full auth barrier wait on
// every connect, and it reports rejected logins with untranslated messages that
// are not mapped to the package's sentinel errors, see [New].
//
// # Supported Monitor Types
//
// HTTP, TCP, Ping, DNS, gRPC, Redis, PostgreSQL, Real Browser, and more.
// Each monitor type has its own struct with type-specific fields.
//
// # Type Conversion
//
// The library provides base types (monitor.Base, notification.Base) that
// can be converted to specific types using the .As(target) method:
//
//	base, _ := client.GetMonitor(ctx, id)
//	var httpMon monitor.HTTP
//	base.As(&httpMon)
package kuma
