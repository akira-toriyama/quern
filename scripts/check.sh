#!/bin/sh
# check.sh — the full local verification, runnable with no TTY. It mirrors what
# CI enforces (build.yml and govulncheck.yml). Like CI, it leaves GOTOOLCHAIN
# unset so go honors go.mod's `toolchain` line.
#
# Differences from CI:
#   + gofmt               (CI has no format step)
#   - go-bite             (needs a pull request's base and head)
#   - the other OS        (CI runs Linux and macOS)
#   - golangci-lint, govulncheck and goreleaser when they are not installed:
#     each is skipped with a line that says so. `nix develop` has all three.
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
go test -race ./...

echo "→ parity with DuckDB"
sh scripts/parity.sh

if command -v golangci-lint >/dev/null 2>&1; then
  # The list is the hub go-ci.yml LINT_FLOOR, byte for byte.
  echo "→ golangci-lint"
  golangci-lint run --enable=errcheck,govet,ineffassign,misspell,revive,staticcheck,unconvert,unused,gosec ./...
else
  echo "→ golangci-lint (skipped — not installed; CI runs it)"
fi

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

if command -v goreleaser >/dev/null 2>&1; then
  echo "→ release dry run (goreleaser snapshot, then the artifact checks)"
  log="$(mktemp)"
  if ! goreleaser release --snapshot --clean --skip=publish,announce >"$log" 2>&1; then
    cat "$log" >&2
    rm -f "$log"
    exit 1
  fi
  rm -f "$log"
  sh scripts/check-release-artifacts.sh dist
else
  echo "→ release dry run (skipped — goreleaser not installed; CI runs it)"
fi
echo "✓ all checks passed"
