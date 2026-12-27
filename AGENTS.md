# Development

Enter the development shell with `nix develop`. It supplies Go and installs the git-hooks.nix pre-commit hook. Inspect existing hooks and `git config --get core.hooksPath` before entering if local hooks may already be configured.

Use Go modules (`go.mod` and `go.sum`) for project libraries; use Nix for the compiler and shared development tools. The module requires Go 1.25 or newer.

Build with `go build -o ghron .`. With `GH_TOKEN` set, preview one polling cycle with `./ghron --config config.example.toml --once --dry-run`. The automated tests do not require a token.

## Checks

- Format Go files: `gofmt -w <files>`; check formatting: `gofmt -l <files>` (any output identifies files to format).
- Static checks: `go vet ./...`.
- Fast tests: `go test ./...`.
- Race tests: `go test -race ./...`.
- Evaluate flake outputs on all four supported systems: `nix flake check --all-systems --no-build`. New files must be visible to Git's flake source first. This evaluates outputs; it does not run their checks.
- Run the pre-commit checks in the Nix sandbox: `nix flake check`. After changing Go module dependencies, update `vendorHash` in `flake.nix` if the pinned module cache hash changes.

Pre-commit checks formatting, runs `go vet ./...`, and runs `go test ./...` once without passing filenames. Race tests run separately.

## Open question

- Which CI checks should be required by GitHub rules?
