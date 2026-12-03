# Documentation (go-uptime-kuma-client)

README.md is the user-facing documentation; CLAUDE.md and AGENTS.md instruct
coding agents.

- [medium] Every statement matches the code as changed: function, type, option
  and file names exist; references name a function or type rather than a line
  (`file.go:NN` goes stale); commands exist in `Taskfile.yml`; the Go version
  is the `go` directive in `go.mod`; Docker images match the CI matrix in
  `.github/workflows/ci.yml`.
- [medium] CLAUDE.md and AGENTS.md do not contradict each other; an invariant
  changed in CLAUDE.md is also changed in the matching
  `.opencodereview/rules/*.md`.
- [medium] Rule files (`.opencodereview/rules/*.md`): cited commit hashes
  resolve, named functions, files and test helpers exist, claims hold for the
  existing code they would be applied to, and a new or renamed rule file is
  mapped in `.opencodereview/rule.json` (check with `ocr rules check <path>`).
- [medium] README examples compile against the current API and show secrets only
  as placeholders.
- [low] Wording: precise and concise; no stale TODOs.
