# Entity packages (go-uptime-kuma-client)

Upstream reference: `.scratch/uptime-kuma` is a git checkout of Uptime Kuma at
the 3.x tag pinned in `.github/workflows/ci.yml`
(`git -C .scratch/uptime-kuma describe --tags`); read the 2.x side at the 2.x
tag pinned there with `git -C .scratch/uptime-kuma show <tag>:<path>`. If the
checkout is not available, do not report an upstream mismatch you cannot
verify; list it as an open question instead.

Verify against the matching `server/model/*.js` toJSON, the socket handler that
writes the entity, and the Vue form.

- [high] JSON keys match upstream exactly; null versus empty versus absent
  matches what the web interface sends; nothing the server generates is sent on
  write.
- [high] A secret field (for example the proxy `Password`) is masked in
  `String()`; a new secret field or a new `String()` keeps it so.
- [high] Shapes that differ between Uptime Kuma 2.x and 3.x are read on both
  lines; the write shape per line is chosen in the root client, which knows the
  server line.
- [medium] Doc comments state server behavior upstream implements (defaults,
  validation, normalization).
- [medium] Removing, renaming or retyping an exported identifier without a
  `Deprecated:` path is a breaking change for callers: report it as a behavior
  change and ask for a deprecation or a `!` in the commit title.
