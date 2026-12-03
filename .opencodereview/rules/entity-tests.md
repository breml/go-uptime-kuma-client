# Entity tests (go-uptime-kuma-client)

Upstream reference: `.scratch/uptime-kuma` is a git checkout of Uptime Kuma at
the 3.x tag pinned in `.github/workflows/ci.yml`
(`git -C .scratch/uptime-kuma describe --tags`); read the 2.x side at the 2.x
tag pinned there with `git -C .scratch/uptime-kuma show <tag>:<path>`. If the
checkout is not available, do not report an upstream mismatch you cannot
verify; list it as an open question instead.

- [high] Round-trip fixtures use the exact upstream field names and value
  formats, not values written by hand the same way on both sides.
- [medium] Empty or missing fields are covered; null versus absent is pinned
  where the server distinguishes them.
- [medium] maintenance: dates are covered with and without an offset (the UI
  stores some without one) and in the form MariaDB returns
  (`2006-01-02 15:04:05`), and a form the package cannot read is pinned to fail
  rather than to decode wrongly.
  Timezone and DST cases are asked for only when the change touches timezone
  conversion (`In`, `NewFloatingDateTime`).
- [medium] Shapes that differ between Uptime Kuma 2.x and 3.x are covered on
  both.
