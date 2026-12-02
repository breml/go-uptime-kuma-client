# Documentation (go-uptime-kuma-client)

README.md is the user-facing documentation; CLAUDE.md and AGENTS.md instruct
coding agents.

- [medium] Every statement matches the code as changed: function, type, option
  and file names exist; line references (`file.go:NN`) still point at the right
  code; commands exist in `Taskfile.yml`; the Go version is the `go` directive
  in `go.mod`; Docker images match the CI matrix in `.github/workflows/ci.yml`.
- [medium] CLAUDE.md and AGENTS.md do not contradict each other; an invariant
  changed in CLAUDE.md is also changed in the matching `.opencodereview/rules/*.md`.
- [medium] README examples compile against the current API and show secrets only
  as placeholders.
- [low] Wording: precise and concise; no stale TODOs.
