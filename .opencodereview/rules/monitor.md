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

- [high] A type's `MarshalJSON` builds the payload from scratch and writes the
  `Base` fields `id`, `type` (a string literal, the exact upstream type),
  `name`, `description`, `parent`, `interval`, `retryInterval`,
  `resendInterval`, `maxretries`, `upsideDown`, `active` and
  `notificationIDList` (a `map[string]bool`), and every type-specific field
  under its exact upstream key. Nothing the server generates is sent
  (`pathName`, `childrenIDs`), and never `tags` (they go through the
  monitor-tag commands). `proxyId`: upstream uses it only for http, keyword and
  json-query (`server/model/monitor.js`, the proxy block in `EditMonitor.vue`);
  real-browser, globalping and websocket-upgrade send it too, which the server
  ignores. Do not ask for it on a new type the server does not proxy.
  `accepted_statuscodes`: a type without the field sends `[]`; a type with it
  (http, keyword, json-query, real-browser, globalping, websocket-upgrade)
  passes the caller's slice through, so a nil slice goes out as null and the
  server rejects it, as the field's doc comment says. Do not report that
  pass-through. `conditions` goes through `conditionsForWire` for types with
  conditions. `monitor.Base.MarshalJSON` is the known exception: it starts from
  the raw server payload; report it only if a change touches it.
- [high] A secret field (password, token, key, private key, passphrase, a
  connection string that can embed credentials) carries the `secret:"true"`
  struct tag so `formatMonitor` redacts it in `String()`. For a new or changed
  field; do not report untagged fields the change does not touch.
- [high] Null versus empty string versus absent matches what the Uptime Kuma web
  interface sends; a shared type (for example `IPFamily`) maps consistently for
  every monitor type that uses it.
- [high] Payload differences between Uptime Kuma 2.x and 3.x: the type reads
  both shapes (see `monitor/system_service_name.go`, 8ee66f4, the system
  service name moved into `config` on 3.x). The write shape cannot be chosen
  here, a monitor type does not know the server line: it is rewritten per line
  in the root `monitor.go` (`adaptMonitorPayload`). A new 3.x-only shape needs
  both.
- [medium] A monitor type file follows the sibling pattern: `Base` +
  `<X>Details`, `Type()` on the details returning a string literal,
  `UnmarshalJSON` decoding `Base` and then the details, `String()` through
  `formatMonitor`. A field upstream dropped keeps a `Deprecated:` note naming
  the Uptime Kuma version (see `monitor/monitor_tcp_port.go`) instead of being
  removed. Shared helpers (`conditions.go`, `helpers.go`, `ip_family.go`,
  `system_service_name.go`) are not monitor types; the payload and
  sibling-pattern items do not apply to them.
- [medium] Doc comments state server behavior upstream implements: defaults,
  required fields, units (seconds, fractional timeouts), accepted values. Prefer
  typed constants over raw integers or strings for enumerations.
- [medium] Removing, renaming or retyping an exported identifier without a
  `Deprecated:` path is a breaking change for callers: report it as a behavior
  change and ask for a deprecation or a `!` in the commit title.
