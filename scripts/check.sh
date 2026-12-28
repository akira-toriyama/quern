#!/bin/sh
# check.sh — the full local verification, runnable with no TTY. It mirrors what
# CI enforces (build.yml and govulncheck.yml). Like CI, it leaves GOTOOLCHAIN
# unset so go honors go.mod's `toolchain` line.
#
# Differences from CI:
#   + gofmt               (in CI it is part of golangci-lint)
#   - go-bite             (needs a pull request's base and head)
#   - the other OS        (CI runs Linux and macOS)
#   - govulncheck when it is not installed: it is skipped with a line that says
#     so. `nix develop` has it.
#   - the release dry run when scripts/goreleaser.sh cannot provide GoReleaser
#     here: it is skipped with a line that says why.
# golangci-lint is never skipped: lint.sh builds the version that CI runs.
# GoReleaser is the build that the release runs, from scripts/goreleaser.sh.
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

# The GoReleaser of the release, from scripts/goreleaser.sh. Its exit status 3
# says that it cannot be provided here, and its last line says why.
# macOS mktemp needs a template to use $TMPDIR, which a sandbox can write.
tmp="$(mktemp -d "${TMPDIR:-/tmp}/quern-check.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
goreleaser_version="$(sh scripts/goreleaser.sh version)"
status=0
goreleaser="$(sh scripts/goreleaser.sh 2>"$tmp/provide")" || status=$?
case "$status" in
  0)
    cat "$tmp/provide" >&2
    echo "→ release dry run (GoReleaser $goreleaser_version snapshot, then the artifact checks)"
    if ! "$goreleaser" release --snapshot --clean --skip=publish,announce >"$tmp/log" 2>&1; then
      cat "$tmp/log" >&2
      exit 1
    fi
    sh scripts/check-release-artifacts.sh dist
    ;;
  3)
    echo "→ release dry run (skipped — $(tail -n 1 "$tmp/provide" | sed 's/^goreleaser\.sh: //'); CI runs it)"
    ;;
  *)
    cat "$tmp/provide" >&2
    exit 1
    ;;
esac
echo "✓ all checks passed"
