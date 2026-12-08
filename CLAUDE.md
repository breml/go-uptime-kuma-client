# CLAUDE.md

This file provides guidance to Claude Code when working with code in this
repository.

## Build & Commands

- **Run Tests**: `task test`, use `task test-debug` for verbose output
- **Run Tests for a Single Package**: `go test ./path/to/package`
- **Run Single Test**: `go test -run TestName ./path/to/package`
- **Run Linter**: `task lint`
- **Compile code**: `task build`

## Upstream Project

- Never file issues on the upstream project `louislam/uptime-kuma`. Describe an
  upstream defect in the report to the user instead; whether and how to report
  it upstream is the user's call.

## Architecture & Structure

### Core Architecture

This is a Go client library for the Uptime Kuma API using Socket.IO for
real-time communication.

**Client Design (`Client` in `client.go`)**:

- `Client` struct wraps a Socket.IO client connection
- Maintains a local state cache for monitors (with their tags), notifications,
  maintenance, proxies, Docker hosts and status pages
- Uses signal-based event system for state updates
- Protects state with mutex for concurrent access
- Supports autosetup mode for first-time server initialization

**Entity-Based Package Structure**:

- Each Uptime Kuma entity (Monitor, Notification) has its own package under root
- Root-level files (`monitor.go`, `notification.go`) contain client methods
- Entity packages contain type definitions and implementations
- Example: `monitor/` contains `monitor_base.go`, `monitor_http.go`, `monitor_group.go`

### Key Patterns

**Type Conversion Pattern**:

- Base types (`monitor.Base`, `notification.Base`) store raw JSON for flexible conversion
- Use `.As(target)` method to convert base types to specific types
- Example: `monitor.Base` can be converted to `monitor.HTTP` or `monitor.Group`
- Client methods: `GetMonitorAs()` and `GetNotificationAs()` for type-safe retrieval

**Event-Driven Updates**:

- `syncEmitWithUpdateEvent()` waits for both ack response AND update event
- Uses UUID-based listeners for tracking specific operations
- Ensures state consistency before returning from operations

The update events are broadcasts matched by name, so a waiting write cannot tell
which write caused the one it sees. Three rules keep the cache correct when several
writes are in flight on one connection (a Terraform apply runs its resource
operations concurrently over a single client):

- `syncEmitWithConfirmedUpdateEvent()` takes a confirmation and keeps waiting
  until the state cache actually holds the write. Create and delete supply one
  (ID present / ID gone); edit, pause and resume cannot, because they change no
  property the cache can be checked against, and keep the plain name-matched
  wait.
- Writes whose broadcast replaces a whole list are serialized per event, see
  `wholeListUpdateEvents()`. Uptime Kuma reads the list after the write and emits
  it afterwards, so two interleaved writes can put the older snapshot last and
  drop the newer write from the cache.
- Single-entry merges (`updateMonitorIntoList`, `deleteMonitorFromList`, the
  monitor-tag commands, `UpdateTag` and `DeleteTag`) take the shared side of
  their list's lock, see `sharedListUpdateEvents()`: concurrent with each
  other, but excluded from a whole-list command in flight, whose older
  snapshot would otherwise drop them.
  `GetMonitors()` is such a whole-list command: it waits for the `monitorList`
  broadcast it asked for under the exclusive side. The ack alone says nothing
  about the cache.

- Every command holds the shared side of the connection lock from its emit to
  its ack (and update event), see `lockConn()`. A `Resync()` against an Uptime
  Kuma 3.x server, or after a lost connection on either line, replaces the
  socket.io connection, see `reconnectLocked()`,
  under the exclusive side, so no command is emitted on a connection about to
  be closed. Lock order: list lock, then connection lock, never the other way
  round: code holding the connection lock takes no list lock and calls no
  command method.

`Resync()` remains the way out of a cache that missed a broadcast anyway.

**Authentication (`auth.go`, `auth_http.go`, `socket.go`, `transport.go`)**:

- Uptime Kuma 2.x logs in with a socket command (`AuthSchemeSocket`), 3.x over
  HTTP with better-auth and a session cookie the socket.io handshake carries
  (`AuthSchemeHTTP`). `New` detects the scheme with `GET /api/auth/ok` before
  connecting: JSON on a 2xx (or better-auth's 429) means 3.x, non-JSON on a
  2xx, 404 or 429 means 2.x; anything else, including a probe that ends at
  another URL, is an error rather than a guess (`detectAuthScheme`).
- The socket.io client (upstream `maldikhan/go.socket.io`) is built with
  cookie-aware transports in `transport.go`. Its automatic reconnect is off
  (a reconnected 2.x socket is not logged in; `Resync()` reconnects), and the
  long-polling payload limit is raised from 4 MiB to the 32 MiB of the WebSocket
  side, since a client that polls gets the post-login lists in one body. Over
  long polling a pong is sent on its own goroutine (`asyncPongTransport`): the
  library sends it on the one that watches the heartbeat, so a POST the server
  never answers would hide the drop. One pong is in flight at a time, and the
  pings that arrive meanwhile are answered by one more once its request ends.
- A connection that drops for good (closed, session forgotten, heartbeat
  missed) is reported by the engine.io `close` handler, which the socket.io
  client does not pass on; `connectionLost()` (`socket.go`) fails the commands
  on it with `ErrConnectionLost`. Commands send through `emitOn()` (`await.go`),
  because a socket.io send over long polling can block without a deadline.
  `Resync()` reconnects after a drop on both server lines; on 2.x the new
  connection logs in with the session token (`authenticateReconnectSocket()`).
- `WithHeaders`, `WithUserAgent` and `WithAPIKey` (`headers.go`) are one
  mechanism: a round tripper on the shared `http.Client` (probe, better-auth,
  long polling) plus the same headers in `cookieWebSocket.Dial`. A configured
  `Cookie` is appended to the jar's, never replaces it. Only requests to the
  base URL's origin (strict scheme+host+port, `sameOrigin`) get them;
  others get only the UA, and `checkRedirect` refuses every redirect off that
  origin, for every client, an http to https upgrade included.
  `validateHeaders` rejects reserved headers.
- `request_errors.go` holds the typed errors of what fails before the login:
  `RequestConfigError`, `RedirectError` and `ProbeError`, each wrapping its
  sentinel. A new check of the request configuration in `New` returns a
  `RequestConfigError`.
- `WithAPIKey` (`Authorization: Bearer`) works on 3.x only (`apiEnabled` on):
  no HTTP login, the `session` event on connect means logged in, and
  `loginRequired` is `ErrAPIKeyRejected`. On 2.x `New` fails with
  `ErrAPIKeyUnsupported`. The key excludes every other credential, and
  `SessionToken()` is empty for such a client.
- The library cancels the pending long-poll before it upgrades to WebSocket,
  and engine.io ends a session whose poll the client closes early ("Session ID
  unknown" on the upgrade). `pollingHTTPClient` gives such a poll up but
  leaves its request open until the server answers it or the connection ends.
  `dialWebSocket` (`websocket_dial.go`) reports a refused handshake with its
  status and body, and `connectSocket()` retries an upgrade refused for an
  unknown session once on a new connection.
- `authBarrier` waits 500 ms for the server to state how it wants to be
  authenticated (`awaitMode`), which tolerates a 2.x server or proxy that
  states nothing. A 3.x server and every reconnect must state it, and a loaded
  server can take over a second, so `confirmSession()` and `reconnectLocked()`
  use `awaitStatedMode()`, which waits up to `authStatementWait`.
- The socket.io client is single-use, so a reconnect is a new `socketConn` with
  every handler registered again (`newSocket()`); handlers drop events of a
  torn-down connection (`applyEvent()`).

**NotificationIDList Handling**:

- Server expects `map[string]bool` format for notification IDs
- Client uses `[]int64` for NotificationIDs field
- Conversion happens in `CreateMonitor` and `UpdateMonitor` (`monitor.go`)

### Review Rules (`ocr`)

- `.opencodereview/rule.json` maps paths to the checklists in
  `.opencodereview/rules/*.md` that `ocr` hands to the reviewer; the first
  matching entry wins.
- When an invariant in this file, a pinned Uptime Kuma image or a file named in
  the rules changes, update the matching rule file with it.
- After renaming or adding a rule file, check the mapping with
  `ocr rules check <path>`: a rule file `ocr` cannot read only warns on stderr,
  and the path then silently gets the built-in rule alone.

### Integration Tests

- Integration tests launch real Uptime Kuma instance via Docker (main_test.go)
- **IMPORTANT**: Assume Uptime Kuma is running when executing integration tests
- Uses dockertest library with automatic container cleanup
- Global `client` variable shared across test suite
- Container expires after 300 seconds (600 with `E2E_TEST` set)
- Image: `UPTIME_KUMA_IMAGE`, default `louislam/uptime-kuma:2.5.13`; use
  `louislam/uptime-kuma:3.0.0-beta.4` for the 3.x line (CI runs both, and
  `nightly3` as well, which is allowed to fail)
- Test credentials: `testUsername` / `testPassword` in main_test.go (the password
  satisfies the 3.x rules; the container gets `UPTIME_KUMA_DISABLE_LEAK_PWD_CHECK=1`)
- A 3.x server allows three sign-ins per ten seconds per address: tests reuse
  the shared client or a session token rather than signing in repeatedly

### Directory Structure

- `.scratch/uptime-kuma/`: Git checkout of Uptime Kuma at the 3.x tag pinned in
  CI, for reference (`git show <2.x tag>:<path>` reads the 2.x side)
- `.scratch/`: Temporary code for experiments (not linted, tested, or committed)

## Code Style & Conventions

- **Formatting**: Use `gofumpt` (stricter than `gofmt`)
- **Linting**: `golangci-lint` enforces style
- **Documentation**: Self-documenting code preferred, minimal inline comments
- **Go Version**: see the `go` directive in `go.mod`

## Working with Monitors

Monitor types include `http`, `group`, and others. Each has:

- Base fields in `monitor.Base` (ID, Name, Interval, etc.)
- Type-specific fields in dedicated structs (e.g., `monitor.HTTP`)
- Parent field for hierarchical organization (groups can contain monitors)

## Working with Notifications

Notification types include `Generic`, `Ntfy`, `Slack`, `Teams`, etc.:

- Base fields in `notification.Base` (ID, Name, IsActive, etc.)
- Type-specific configuration stored as JSON string internally
- Configuration details unmarshaled to type-specific structs
