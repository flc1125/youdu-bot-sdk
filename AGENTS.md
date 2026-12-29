# Repository Guidelines

## Project Structure and Modules

This Go SDK connects applications to Youdu digital employees. Use Go 1.26.0 or later.

- The root `youdubot` package contains the public client, callback handlers, and media API.
- `im/` and `kb/` contain the read-only query readers and their types. `internal/v5/` holds their shared HTTP client and token handling.
- `internal/wire/` contains protocol frames and JSON types. Tests live alongside the code they cover.
- `examples/echo/` contains a runnable bot. `internal/certs/` contains the embedded Youdu CA bundle.
- `internal/tools/` is a separate Go module that pins GolangCI-Lint through the Go `tool` directive.

## Build and Development Commands

- `go build ./...` compiles the SDK and echo example.
- `go run ./examples/echo` starts the echo bot. See the [README quick start](README.md#quick-start) for configuration.
- `make check-mod` checks the SDK module for dependency drift. `make go-mod-tidy` updates the SDK and tools module files.
- `make lint` tidies both modules and runs the rules in `.golangci.yml`. `make lint-fix` applies automatic fixes.

## Go Style and Naming

Use tabs for indentation and follow the `gofumpt` and `goimports` rules enforced by lint. Group standard library imports before other imports. Use `MixedCaps` for exported names and `mixedCaps` for unexported names. Start exported doc comments with the symbol name.

## Testing

Use `*_test.go` files and `TestXxx` functions with Go's `testing` package and `testify` assertions. Reuse the fake Youdu server in `harness_test.go` for client tests. `make test` runs the race detector. Use `go test -run '^TestReplyAndSend$' .` for a focused test or `make test-coverage` to produce `coverage.out`. The Go 1.27 CI job uploads its report to Codecov.

For live authentication, set `YOUDU_HOST`, `YOUDU_BOT_ID`, and `YOUDU_BOT_SECRET` for a test bot, then run `go test -tags=integration -run '^TestLiveAuthentication$' -count=1 .`. Keep real credentials in environment variables.

## Commits and Pull Requests

Use Conventional Commit-style subjects such as `feat(sdk): initialize Youdu Bot SDK`. Target `main` and describe the motivation and verification in the PR. Link relevant issues. Run `make lint` and `make test` before submitting. CI checks the working tree after lint and tests Go 1.26.0 and 1.27.x.
