# Client, integration and e2e tests (go-uptime-kuma-client)

Integration tests run against a real Uptime Kuma container started in
`main_test.go`; a global `client` is shared across the suite.

- [high] Tests run against every image of the CI matrix in
  `.github/workflows/ci.yml`: the pinned 2.x and 3.x images must pass, the
  `nightly3` image may fail. A test that only holds on one line is skipped or
  branched explicitly on the server line / auth scheme, never silently passing.
- [high] A 3.x server allows three sign-ins per ten seconds per address: tests
  reuse the shared `client` or a session token instead of signing in again. A
  test whose subject is the login itself signs in after `awaitSignInWindow`.
- [medium] Integration tests skip on `testing.Short()`; e2e tests
  (`*_e2e_test.go`) also skip unless `E2E_TEST` is set.
- [medium] Tests run with `-shuffle on`, and `task test` with `-parallel=10`:
  a test must not depend on the order of tests or on state another test leaves
  behind. Created server-side entities are cleaned up or use unique names so
  tests sharing the container stay independent.
- [medium] A new `time.Sleep` that waits for an outcome uses the event, ack or
  cache state (or `require.Eventually`) instead. A sleep is fine when it delays
  a fake server's frame, bounds a window in which something must not happen,
  waits out a server-side time window (the sign-in rate limit, a TOTP step as
  in `waitForFreshTOTPStep`), paces a bounded polling loop, lets a command
  reach the wire before a fault is injected when no hook exists, or delays a
  `cancel()` so it lands inside a wait. Do not report existing sleeps the change
  does not touch. No timing assumptions that flake on a slow CI runner.
- [medium] For a new or changed CRUD case in `notification_test.go` /
  `monitor_test.go`: the update step changes secrets and clears optional
  fields, a guard against a server that merges instead of replaces the config.
  Do not ask for this in unchanged cases.
- [medium] A new notification provider has a case in `TestNotificationCRUD`
  (`notification_test.go`), with `requires3x: true` when the provider exists on
  3.x only. A new monitor type has a case in `TestMonitorCRUD`
  (`monitor_test.go`).
- [medium] Concurrency tests exercise the documented invariants (interleaved
  writes, whole-list broadcasts, resync, connection loss) and fail when the
  invariant is broken; they run under `-race` without data races.
- [medium] Maintenance list decoding: an entry that fails to decode is covered
  for the list read, the single read and a write that settles on it
  (`maintenance_list_test.go`).
