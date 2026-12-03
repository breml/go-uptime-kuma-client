# Monitor type tests (go-uptime-kuma-client)

Upstream reference: `.scratch/uptime-kuma` is a git checkout of Uptime Kuma at
the 3.x tag pinned in `.github/workflows/ci.yml`
(`git -C .scratch/uptime-kuma describe --tags`); read the 2.x side at the 2.x
tag pinned there with `git -C .scratch/uptime-kuma show <tag>:<path>`. If the
checkout is not available, do not report an upstream mismatch you cannot
verify; list it as an open question instead.

- [high] Round-trip fixtures use the exact upstream type string and field names
  (`server/model/monitor.js` toJSON, `src/pages/EditMonitor.vue`), not values
  written by hand the same way on both sides.
- [medium] Null versus empty-string versus absent is pinned wherever the server
  distinguishes them (for example the automatic IP family is sent as null, see
  2be6ccc).
- [medium] Fields whose shape differs between Uptime Kuma 2.x and 3.x (moved
  into `config`, renamed, new) are covered on both shapes.
- [medium] For a new or changed secret field, a `String()` test asserts it is
  redacted as `"***"` (see `monitor/monitor_sftp_test.go`).
- [low] An `UnmarshalJSON` with logic beyond decoding `Base` and the details
  has its error path covered.
- [low] Table-driven style consistent with the sibling `monitor_*_test.go`
  files.
