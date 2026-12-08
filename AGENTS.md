# Go Client for Uptime Kuma API

## Build & Commands

- **Run Tests**: `task test`, use `task test-debug` for verbose output
- **Run Linter**: `task lint`
- **Compile code**: `task build`

## Architecture & Structure

- Each entity of Uptime Kuma (Monitor, Notification, etc.) has its own package
- The client it self is in the project's root directory
- The client runs integration tests via Docker (see `main_test.go`). Uptime Kuma
  must be running when executing integration tests.
- **.scratch/uptime-kuma/**: Git checkout of Uptime Kuma at the 3.x tag pinned
  in CI, for reference (`git show <2.x tag>:<path>` reads the 2.x side)
- **.scratch/**: Temporary code for testing ideas, not linted, not tested, not checked
  into git

## Review Rules (`ocr`)

- `.opencodereview/rule.json` maps paths to the checklists in
  `.opencodereview/rules/*.md` that `ocr` hands to the reviewer; the first
  matching entry wins.
- When an invariant in CLAUDE.md, a pinned Uptime Kuma image or a file named
  in the rules changes, update the matching rule file with it.
- After renaming or adding a rule file, check the mapping with
  `ocr rules check <path>`: a rule file `ocr` cannot read only warns on stderr,
  and the path then silently gets the built-in rule alone.

## Code Style & Conventions

- **Formatting**: `gofumpt` for code formatting
- **Linting**: `golangci-lint` for static code analysis
- **Documentation**: Self-documenting code, avoid inline comments

## Tools & Dependencies

- **Go**: see the `go` directive in `go.mod`
- **Task**: Task runner for build commands (Taskfile.yml)
