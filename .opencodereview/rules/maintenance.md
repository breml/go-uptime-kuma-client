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

- [high] Dates keep their kind across a round trip, floating (no offset) or
  with offset, not their exact bytes (`maintenance/datetime.go`): a floating
  value is written in the form the UI writes (`2006-01-02T15:04`, with `:05`
  appended when the seconds are not zero), a value with
  an offset as `time.Time` encodes it. SQLite keeps a date as it was sent;
  MariaDB rejects one with an offset and, after a server restart, returns a
  floating one as `2006-01-02 15:04:05`, which must decode too (fc46475, dates
  the UI stores without offset; ec7270d, `DateRange` held as `DateTime`
  values). The timezone of the maintenance, not
  of the client, decides how a local time is read; DST gaps and folds resolve
  as `time.Date` does, by documented choice.
- [high] A value another client wrote in a form this package cannot read fails
  to decode with an error rather than decoding to a wrong time; the root client
  keeps such an entry out of the list (`decodeMaintenanceList` in the root
  `socket.go`, error wrapping `ErrMaintenanceDecode`).
- [high] JSON keys, strategies and enumerations match upstream exactly; shapes
  that differ between Uptime Kuma 2.x and 3.x are handled on both lines.
- [medium] Doc comments state server behavior upstream implements (defaults,
  which fields a strategy uses, duration units).
- [medium] Removing, renaming or retyping an exported identifier without a
  `Deprecated:` path is a breaking change for callers: report it as a behavior
  change and ask for a deprecation or a `!` in the commit title.
