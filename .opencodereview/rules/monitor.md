# Monitor types (go-uptime-kuma-client)

Upstream reference: `.scratch/uptime-kuma` is a git checkout of Uptime Kuma at
the 3.x tag pinned in `.github/workflows/ci.yml`
(`git -C .scratch/uptime-kuma describe --tags`); read the 2.x side at the 2.x
tag pinned there with `git -C .scratch/uptime-kuma show <tag>:<path>`. If the
checkout is not available, do not report an upstream mismatch you cannot
verify; list it as an open question instead.

Verify against `server/model/monitor.js` (toJSON), `server/server.js`
(add / editMonitor), `server/monitor-types/` and `src/pages/EditMonitor.vue`.
See CLAUDE.md, Working with Monitors.

- [high] `MarshalJSON` writes every `Base` field the sibling monitor types
  write, the exact upstream type string, and every type-specific field under its
  exact upstream key; nothing the server generates (`pathName`) is sent.
- [high] Null versus empty string versus absent matches what the Uptime Kuma web
  interface sends; a shared type (for example `IPFamily`) maps consistently for
  every monitor type that uses it.
- [high] Payload differences between Uptime Kuma 2.x and 3.x: the type reads
  both shapes (see `monitor/system_service_name.go`, 8ee66f4, the system
  service name moved into `config` on 3.x). The write shape cannot be chosen
  here, a monitor type does not know the server line: it is rewritten per line
  in the root `monitor.go` (`adaptMonitorPayload`). A new 3.x-only shape needs
  both.
- [medium] Doc comments state server behavior upstream implements: defaults,
  required fields, units (seconds, fractional timeouts), accepted values. Prefer
  typed constants over raw integers or strings for enumerations.
- [medium] Removing, renaming or retyping an exported identifier without a
  `Deprecated:` path is a breaking change for callers: report it as a behavior
  change and ask for a deprecation or a `!` in the commit title.
