# Repository configuration (go-uptime-kuma-client)

Covers the CI workflow, `Taskfile.yml` and `.opencodereview/rule.json`.

- [high] A changed Uptime Kuma image in the CI matrix
  (`.github/workflows/ci.yml`) is changed everywhere it is pinned:
  `defaultKumaImage` in `main_test.go`, the README, the image line in
  CLAUDE.md (Integration Tests) and any rule file that names it.
- [medium] A changed or removed task in `Taskfile.yml` is not still referenced
  by CLAUDE.md, AGENTS.md, the README or CI.
- [medium] `.opencodereview/rule.json`: every `rule` path exists (`ocr` only
  warns on stderr about a missing one and falls back to the built-in rule),
  more specific paths come before general ones since the first match wins, and
  every Go package is covered by a project rule rather than the fallback.
