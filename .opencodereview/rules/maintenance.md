# Maintenance (go-uptime-kuma-client)

Upstream reference: `.scratch/uptime-kuma` is a git checkout of Uptime Kuma at
the 3.x tag pinned in `.github/workflows/ci.yml`
(`git -C .scratch/uptime-kuma describe --tags`); read the 2.x side at the 2.x
tag pinned there with `git -C .scratch/uptime-kuma show <tag>:<path>`. If the
checkout is not available, do not report an upstream mismatch you cannot
verify; list it as an open question instead.

Verify against `server/model/maintenance.js`,
`server/socket-handlers/maintenance-socket-handler.js` and
`src/pages/EditMaintenance.vue`.

- [high] Dates round-trip in the format the server stores and the UI writes,
  including values without an offset (fc46475, dates the UI stores without
  offset; ec7270d, `DateRange` held as `DateTime` values); the timezone of the
  maintenance, not of the client, decides how a local time is read.
- [high] A value another client wrote in a form this package cannot read fails
  to decode with an error rather than decoding to a wrong time; the root client
  keeps such an entry out of the list (see the root rules).
- [high] JSON keys, strategies and enumerations match upstream exactly; shapes
  that differ between Uptime Kuma 2.x and 3.x are handled on both lines.
- [medium] Doc comments state server behavior upstream implements (defaults,
  which fields a strategy uses, duration units).
- [medium] Removing, renaming or retyping an exported identifier without a
  `Deprecated:` path is a breaking change for callers: report it as a behavior
  change and ask for a deprecation or a `!` in the commit title.
