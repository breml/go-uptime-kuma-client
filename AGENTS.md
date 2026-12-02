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
- **.scratch/uptime-kuma/**: Code of Uptime Kuma itself, copied here for reference
- **.scratch/**: Temporary code for testing ideas, not linted, not tested, not checked
  into git

## Code Style & Conventions

- **Formatting**: `gofumpt` for code formatting
- **Linting**: `golangci-lint` for static code analysis
- **Documentation**: Self-documenting code, avoid inline comments

## Tools & Dependencies

- **Go**: see the `go` directive in `go.mod`
- **Task**: Task runner for build commands (Taskfile.yml)
