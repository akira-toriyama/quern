#!/bin/sh
# check.sh — the full local verification, runnable with no TTY. It mirrors what
# CI enforces (build.yml and govulncheck.yml). Like CI, it leaves GOTOOLCHAIN
# unset so go honors go.mod's `toolchain` line.
#
# Differences from CI:
#   + gofmt               (in CI it is part of golangci-lint)
#   + 30 minutes for each package of go test -race, where CI gives 10: test/gen
#     takes minutes under -race, and more than 10 on a machine busy with other work
#   - go-bite             (needs a pull request's base and head)
#   - the other OS        (CI runs Linux and macOS)
#   - govulncheck when it is not installed: it is skipped with a line that says
#     so. `nix develop` has it.
#   - the release dry run (build.yml's release-dryrun job): it runs the hub's
#     go-release action, which holds the GoReleaser configuration and version.
# golangci-lint is never skipped: lint.sh builds the version that CI runs.
set -eu
cd "$(dirname "$0")/.."

echo "→ go mod tidy -diff && go mod verify"
go mod tidy -diff
go mod verify

echo "→ go build"
go build ./...

echo "→ go vet"
go vet ./...

echo "→ gofmt"
fmt_out="$(gofmt -l .)"
if [ -n "$fmt_out" ]; then
  printf '%s\n' "$fmt_out"
  echo "gofmt: files need formatting" >&2
  exit 1
fi

echo "→ go test -race"
go test -race -timeout 30m ./...

echo "→ parity with DuckDB"
sh scripts/parity.sh

sh scripts/lint.sh

if command -v govulncheck >/dev/null 2>&1; then
  # A plain build, not build.sh's: it is the binary that CI scans.
  echo "→ govulncheck (source and binary)"
  govulncheck ./...
  go build -o bin/quern ./cmd/quern
  govulncheck -mode binary bin/quern
else
  echo "→ govulncheck (skipped — not installed; CI runs it)"
fi

echo "→ build binary for live checks (sh build.sh)"
sh build.sh
head="$(git rev-parse --short=12 HEAD)"
case "$(bin/quern --version)" in
  *"($head, "*) ;;
  *)
    echo "build.sh: 'quern --version' does not name HEAD ($head): $(bin/quern --version)" >&2
    exit 1
    ;;
esac
sh scripts/smoke.sh bin/quern

echo "✓ all checks passed"
