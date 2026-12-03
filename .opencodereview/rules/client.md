# Client core: state cache, connection, auth (go-uptime-kuma-client)

The locking and authentication invariants below are explained in CLAUDE.md
(Event-Driven Updates, Authentication); the others are documented here and in
the code they name. A Terraform apply runs many operations concurrently over one
client, so treat concurrent use as given.

- [high] State cache: create and delete of a cached entity (monitor,
  notification, maintenance, proxy, docker host) use
  `syncEmitWithConfirmedUpdateEvent()` with a confirmation the cache can check
  (ID present / ID gone). Edit, pause and resume change nothing the cache can
  check and keep the plain name-matched `syncEmitWithUpdateEvent()`; do not
  ask them for a confirmation. Writes whose broadcast replaces a whole list are
  serialized per event (`wholeListUpdateEvents()`); single-entry merges take
  the shared side of their list lock (`sharedListUpdateEvents()`);
  `GetMonitors()`-style whole-list reads wait for the broadcast they asked for
  under the exclusive side. A new command or event must be registered in the
  right set.
- [high] Caches without a write broadcast: tag definitions are not cached and
  `addTag` / `editTag` use plain `syncEmit()`, but the monitor cache holds each
  monitor's tags (`tag.MonitorTag`, read by `GetMonitorTags` and
  `GetTagMonitors`). A command that rewrites `c.state.monitors` itself must
  take the shared `monitorList` side first, as the monitor-tag commands below
  do. Known gaps, report them only if a change touches them: `DeleteTag` strips
  the tag from the cached monitors without that lock, and `UpdateTag` leaves
  the cached name and color stale (#441). Status pages are cached
  (`state.statusPages`), but only from the `statusPageList` that login and
  `Resync` deliver: no status page write broadcasts it, so add, save and delete
  use plain `syncEmit()` and `GetStatusPages` does not show them until a
  resync. The monitor-tag commands (`addMonitorTag`, `editMonitorTag`,
  `deleteMonitorTag` in `tag.go`) use plain `syncEmit()` but refresh the
  monitor cache themselves (`refreshMonitorInCache`) and therefore take the
  shared `monitorList` side via `lockList(ctx, "updateMonitorIntoList")` first;
  that lock must stay.
- [high] Connection: every command holds the shared side of the connection lock
  from emit to ack and update event (`lockConn()`), sends through `emitOn()`,
  and fails with `ErrConnectionLost` on a dropped connection instead of waiting
  forever. A list lock is taken before the connection lock, never the other way
  round: code holding the connection lock neither takes a list lock nor calls
  a command method (`list_lock.go`). The one emit under the exclusive side is
  the 2.x `loginByToken` of a reconnect, sent with `emitAckOn` on the new
  connection. Handlers drop events of a torn-down connection
  (`applyEvent()`); a reconnect registers every handler again (`newSocket()`).
- [high] Transport and reconnect (`transport.go`, `socket.go`, `client.go`):
  the socket.io automatic reconnect stays off (`engineio.WithReconnect(false)`;
  a reconnected 2.x socket is not logged in). The long-polling payload limit
  stays at `maxPollingPayloadSize` (32 MiB, the WebSocket side's). Over long
  polling a pong is sent from `asyncPongTransport`, never on the heartbeat
  goroutine, with one pong in flight at a time. A drop is detected through the
  engine.io `close` handler, which calls `connectionLost()`. `Resync()` replaces
  the connection in `reconnectLocked()` under the exclusive side of the
  connection lock; on 2.x the new connection logs in with the session token
  (`authenticateReconnectSocket()`).
- [high] Waits: every wait for an ack or update event is bounded by the
  caller's context or the operation timeout and ends on connection loss. The
  queue wait in `lockList` is bounded by the caller's context alone and spends
  no operation budget, by design: the operation context is derived after it.
  The wait in `lockConn` comes after that derivation and does spend the
  budget. The commands in `unboundedCommands` (wire names `testNotification`,
  `testDockerHost`) are exempt from the operation timeout.
  An ack that arrived is not discarded when the update event then fails to
  arrive: the error is an `UpdateEventTimeoutError` wrapping
  `ErrUpdateEventTimeout` (the write was applied), and a create still returns
  the assigned ID and puts it into the error with `withCreatedID`; an ack and
  update event both in hand when the wait ends is a success
  (`resultOnWaitEnded` in `await.go`). Channels written by event handlers
  cannot block the socket goroutine.
- [high] Maintenance list decoding: `maintenanceList` (`decodeMaintenanceList`
  in `socket.go`) decodes entry by entry, since its dates may have been written
  by another client in a form this package cannot read; an entry that fails to
  decode is left out without dropping the others, its error wraps
  `ErrMaintenanceDecode`, and a write waiting on such an entry still settles.
- [high] Server lines: behavior that differs between Uptime Kuma 2.x
  (`AuthSchemeSocket`) and 3.x (`AuthSchemeHTTP`) is branched on `c.scheme`,
  and both branches are reachable and tested. A monitor payload shape that
  differs per line is rewritten in the root command, as `adaptMonitorPayload`
  in `monitor.go` does; sending both shapes is not an option when the server
  imports the payload into a frozen table. Other entities may handle the lines
  in their own package (see the entity rules).
- [high] Auth scheme detection (`detectAuthScheme` in `auth_http.go`): a 2xx
  with JSON, or a 429 with an `X-Retry-After` header (better-auth's, whatever
  the media type), means 3.x; non-JSON on a 2xx, 404 or 429 means 2.x; anything
  else, including a JSON non-2xx without `X-Retry-After` and a probe that ends
  at another URL, is an error, not a guess.
- [high] Headers (`headers.go`): configured headers, cookies and API keys go
  only to the base URL's origin (`sameOrigin`, strict scheme+host+port);
  requests to other origins get only the User-Agent
  (`requestHeaderSet.apply`). A configured `Cookie` is appended to the cookie
  jar's, never replaces it. Redirects off that origin are refused for every
  client, an http to https upgrade included (`RedirectError.HTTPSUpgrade`).
  Reserved headers are rejected (`validateHeaders`).
- [high] API key: `WithAPIKey` excludes every other credential and fails with
  `ErrAPIKeyUnsupported` on 2.x. On 3.x there is no HTTP login: the `session`
  event on connect means logged in, `loginRequired` is `ErrAPIKeyRejected`, and
  `SessionToken()` is empty.
- [high] Secrets: credentials in a URL shown in an error are hidden
  (`url.URL.Redacted()`, or `hideUserinfo` for a URL that does not parse). The
  one documented exception is a password in a malformed base URL without an
  `@` (or `%40`), such as `http://admin:password`, which cannot be told from a
  port (`RequestConfigError.Error`). `httpBaseURL` drops the query and
  fragment of the base URL and rejects an `@` in them. Otherwise the client's
  own credentials (password, TOTP secret, session token, API key) never appear
  in its errors, logs or `String()`. Secrets inside entities are covered by the
  entity rules.
- [medium] Errors of the request configuration in `New` are
  `RequestConfigError`; redirect and probe failures use `RedirectError` /
  `ProbeError` and wrap their sentinel so `errors.Is` works.
- [medium] Upstream behavior is verified in `.scratch/uptime-kuma`, a checkout
  at the 3.x tag pinned in `.github/workflows/ci.yml`; read the 2.x side at the
  2.x tag pinned there with `git -C .scratch/uptime-kuma show <tag>:<path>`. If
  the checkout is not available, do not report an upstream mismatch you cannot
  verify; list it as an open question instead.
- [medium] Removing, renaming or retyping an exported identifier, option or
  error without a `Deprecated:` path is a breaking change for callers: report it
  as a behavior change and ask for a deprecation or a `!` in the commit title.
- [medium] When a change alters one of these invariants, CLAUDE.md and the
  matching `.opencodereview/rules/*.md` are updated with it.
