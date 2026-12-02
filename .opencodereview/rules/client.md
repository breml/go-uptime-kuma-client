# Client core: state cache, connection, auth (go-uptime-kuma-client)

The invariants below are explained in CLAUDE.md (Event-Driven Updates,
Authentication). A Terraform apply runs many operations concurrently over one
client, so treat concurrent use as given.

- [high] State cache: create and delete of a cached entity (monitor,
  notification, maintenance, proxy, docker host) use
  `syncEmitWithConfirmedUpdateEvent()` with a confirmation the cache can check;
  tags and status pages are not cached and use plain `syncEmit()`; writes whose
  broadcast replaces a whole list are serialized per event
  (`wholeListUpdateEvents()`); single-entry merges take the shared side of their
  list lock (`sharedListUpdateEvents()`); `GetMonitors()`-style whole-list reads
  wait for the broadcast they asked for under the exclusive side. A new command
  or event must be registered in the right set.
- [high] Connection: every command holds the shared side of the connection lock
  from emit to ack and update event (`lockConn()`), sends through `emitOn()`,
  and fails with `ErrConnectionLost` on a dropped connection instead of waiting
  forever. A list lock is taken before the connection lock, never the other way
  round, and the connection lock is never held while another command is
  emitted (`list_lock.go`). Handlers drop events of a torn-down connection
  (`applyEvent()`); a reconnect registers every handler again (`newSocket()`).
- [high] Waits: every wait is bounded by the caller's context or the operation
  timeout and ends on connection loss. An ack that arrived is not discarded when
  the update event then fails to arrive: the error is an
  `UpdateEventTimeoutError` wrapping `ErrUpdateEventTimeout` (the write was
  applied) and a create still returns the assigned ID; an ack and update event
  both in hand when the wait ends is a success (`resultOnWaitEnded` in
  `await.go`). Channels written by event handlers cannot block the socket
  goroutine.
- [high] Maintenance list decoding: `maintenanceList` (`decodeMaintenanceList`
  in `socket.go`) decodes entry by entry, since its dates may have been written
  by another client in a form this package cannot read; an entry that fails to
  decode is left out without dropping the others, its error wraps
  `ErrMaintenanceDecode`, and a write waiting on such an entry still settles
  (975fb62, decode entries one by one; 063382e, settle writes on windows that
  fail to decode).
- [high] Server lines: behavior that differs between Uptime Kuma 2.x
  (`AuthSchemeSocket`) and 3.x (`AuthSchemeHTTP`) is branched on `c.scheme`,
  and both branches are reachable and tested. A payload shape that differs per
  line is rewritten in the root command, as `adaptMonitorPayload` in
  `monitor.go` does; sending both shapes is not an option when the server
  imports the payload into a frozen table.
- [high] Auth scheme detection (`detectAuthScheme`): JSON on a 2xx, or
  better-auth's 429, means 3.x; non-JSON on a 2xx, 404 or 429 means 2.x;
  anything else, including a probe that ends at another URL, is an error, not a
  guess.
- [high] Headers: configured headers, cookies and API keys go only to the base
  URL's origin (`sameOrigin`, strict scheme+host+port); redirects off that
  origin are refused for every client; reserved headers are rejected
  (`validateHeaders`); `WithAPIKey` excludes every other credential and fails
  with `ErrAPIKeyUnsupported` on 2.x.
- [high] Secrets: credentials in a URL shown in an error are hidden
  (`url.URL.Redacted()`, or `hideUserinfo` for a URL that does not parse), and
  the base URL carries no query; passwords, TOTP
  secrets, session tokens and API keys never appear in errors, logs or
  `String()`.
- [medium] Errors of the request configuration in `New` are
  `RequestConfigError`; redirect and probe failures use `RedirectError` /
  `ProbeError` and wrap their sentinel so `errors.Is` works.
- [medium] Upstream behavior is verified in `.scratch/uptime-kuma`, a checkout
  at the 3.x tag pinned in `.github/workflows/ci.yml`; read the 2.x side with
  `git -C .scratch/uptime-kuma show <tag>:<path>`. If the checkout is not
  available, do not report an upstream mismatch you cannot verify; list it as
  an open question instead.
- [medium] Removing, renaming or retyping an exported identifier, option or
  error without a `Deprecated:` path is a breaking change for callers: report it
  as a behavior change and ask for a deprecation or a `!` in the commit title.
- [medium] When a change alters one of these invariants, CLAUDE.md and the
  matching `.opencodereview/rules/*.md` are updated with it.
