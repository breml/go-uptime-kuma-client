# Go file without a dedicated rule (go-uptime-kuma-client)

This file is in a package no entry of `.opencodereview/rule.json` maps to a
dedicated rule (today only `internal/`).

- [medium] A new top-level package for an Uptime Kuma entity gets a mapping in
  `.opencodereview/rule.json` (usually to `entity.md` and `entity-tests.md`);
  report a missing one.
- [medium] Code under `internal/` stays free of Uptime Kuma wire knowledge;
  helpers that encode a server payload belong in the entity's package.
