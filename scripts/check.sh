#!/bin/sh
# check.sh — the full local verification, runnable with no TTY. It mirrors what
# CI enforces (build.yml and govulncheck.yml). Like CI, it leaves GOTOOLCHAIN
# unset so go honors go.mod's `toolchain` line.
#
# Differences from CI:
#   + gofmt               (CI has no format step)
#   - go-bite             (needs a pull request's base and head)
#   - the other OS        (CI runs Linux and macOS)
#   - parity              (runs scripts/duckdb.sh, which downloads DuckDB)
#   - golangci-lint and govulncheck when they are not installed: each is
#     skipped with a line that says so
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

if command -v golangci-lint >/dev/null 2>&1; then
  # The list is the hub go-ci.yml LINT_FLOOR, byte for byte.
  echo "→ golangci-lint"
  golangci-lint run --enable=errcheck,govet,ineffassign,misspell,revive,staticcheck,unconvert,unused,gosec ./...
else
  echo "→ golangci-lint (skipped — not installed; CI runs it)"
fi

echo "→ build binary for live checks"
go build -o bin/quern ./cmd/quern

if command -v govulncheck >/dev/null 2>&1; then
  echo "→ govulncheck (source and binary)"
  govulncheck ./...
  govulncheck -mode binary bin/quern
else
  echo "→ govulncheck (skipped — not installed; CI runs it)"
fi

sh scripts/smoke.sh bin/quern
echo "✓ all checks passed"
