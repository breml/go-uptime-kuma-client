# Notification provider tests (go-uptime-kuma-client)

Upstream reference: `.scratch/uptime-kuma` is a git checkout of Uptime Kuma at
the 3.x tag pinned in `.github/workflows/ci.yml`
(`git -C .scratch/uptime-kuma describe --tags`); read the 2.x side at the 2.x
tag pinned there with `git -C .scratch/uptime-kuma show <tag>:<path>`. If the
checkout is not available, do not report an upstream mismatch you cannot
verify; list it as an open question instead.

- [high] Round-trip fixtures use the exact upstream spelling of the provider
  name (`name = "…"` in `server/notification-providers/*.js`) and of every
  config key (the form reached through `src/components/notifications/index.js`).
  A fixture written by hand with the same wrong value on both sides of the
  round trip proves nothing (3a87d3f, eight providers with a wrong `Type()`).
- [medium] Required fields without `omitempty` are pinned to survive as an empty
  key; optional `omitempty` fields are pinned to be absent when unset.
- [medium] A new provider is added to the provider name list in
  `notification_type_test.go` (`TestTypeMatchesUpstreamProviderName`), and the
  prose there stays true.
- [medium] `String()` tests assert that every secret is masked.
- [low] An `UnmarshalJSON` with logic beyond `unmarshalTo` has its error path
  covered. Do not ask for error-path tests of the plain `unmarshalTo` pattern.
- [low] Table-driven style consistent with the sibling `notification_*_test.go`
  files.
