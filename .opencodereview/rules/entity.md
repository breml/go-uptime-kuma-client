# Entity packages (go-uptime-kuma-client)

Upstream reference: `.scratch/uptime-kuma` is a git checkout of Uptime Kuma at
the 3.x tag pinned in `.github/workflows/ci.yml`
(`git -C .scratch/uptime-kuma describe --tags`); read the 2.x side at the 2.x
tag pinned there with `git -C .scratch/uptime-kuma show <tag>:<path>`. If the
checkout is not available, do not report an upstream mismatch you cannot
verify; list it as an open question instead.

Verify against the matching `server/model/*.js` toJSON where one exists, the
socket handler that writes the entity, and the Vue form. Settings have no
model: see `getSettings` / `setSettings` in `server/server.js`.

- [high] JSON keys match upstream exactly; null versus empty versus absent
  matches what the web interface sends; nothing the server generates is sent on
  write.
- [high] A type with a `String()` masks its secrets: `proxy.Proxy` through
  `formatProxy`, which redacts the `Password` field by name. A new secret field
  in such a type, or a new `String()`, keeps it so. `dockerhost.DockerHost`
  prints `DockerDaemon`, a connection string that can embed credentials,
  unmasked: a known gap, report it only if a change touches that `String()` or
  field. `tag.Tag`, `tag.MonitorTag` and `maintenance.DateTime` hold no
  secrets. Types without a `String()` (`proxy.Config`, `settings.Settings`)
  are out of scope unless the change adds one.
- [high] Shapes that differ between Uptime Kuma 2.x and 3.x are read on both
  lines. On write, either round-trip the shape the server sent (`ids.UserID`:
  a number on 2.x, a string on 3.x), or use a pointer with `omitempty` for a
  field that exists on one line only and leave it nil on the other
  (`settings.Settings`). Branch on the server line in the root client only
  when the shape cannot follow from the value (as monitors do).
- [medium] Doc comments state server behavior upstream implements (defaults,
  validation, normalization).
- [medium] Removing, renaming or retyping an exported identifier without a
  `Deprecated:` path is a breaking change for callers: report it as a behavior
  change and ask for a deprecation or a `!` in the commit title.
