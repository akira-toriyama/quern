#!/bin/sh
# lint.sh — run golangci-lint alone, at the version CI runs. scripts/check.sh
# calls it; run it by itself for a quick look before a push.
#
# It uses no golangci-lint from PATH: the one in `nix develop` is not the
# version CI runs. The first run builds the pinned version with `go install`, and
# later runs find it in place.
#
# In a sandbox that can write only the checkout and $TMPDIR, set GOCACHE to a
# directory there. The first run writes the build under ~/.cache/quern, so it
# goes outside the sandbox, or with XDG_CACHE_HOME set to such a directory too.
set -eu
cd "$(dirname "$0")/.."

# build.yml is the one place that names the version: the hub's go-ci.yml
# installs what this line says.
version="$(sed -nE 's/^ *golangci-lint-version: *(v[0-9]+\.[0-9]+\.[0-9]+)( +#.*)?$/\1/p' .github/workflows/build.yml)"
if [ -z "$version" ]; then
  echo "lint.sh: no line 'golangci-lint-version: vX.Y.Z' in .github/workflows/build.yml: write the version there, exact and unquoted" >&2
  exit 1
fi

# Without this check, golangci-lint answers an unwritable GOCACHE with "no go
# files to analyze: running `go mod tidy` may solve the problem".
gocache="$(go env GOCACHE)"
if ! mkdir -p "$gocache" 2>/dev/null || ! [ -w "$gocache" ]; then
  echo "lint.sh: cannot write Go's build cache, $gocache: set GOCACHE to a directory that can be written" >&2
  exit 1
fi

# The binary reads the standard library with the go/types it was built with, so
# a build from an older Go fails on a newer library. The Go version is part of
# the path, so that sessions on two versions of Go do not replace each other's.
go_version="$(go env GOVERSION)"
dir="${XDG_CACHE_HOME:-$HOME/.cache}/quern/golangci-lint/$version-$go_version"
bin="$dir/golangci-lint"

is_pinned() {
  case "$("$1" version 2>/dev/null)" in
    *"version ${version#v} built with $go_version "*) return 0 ;;
    *) return 1 ;;
  esac
}

if ! is_pinned "$bin"; then
  echo "→ golangci-lint $version: building it with $go_version into $dir"
  if ! mkdir -p "$dir" || ! tmp="$(mktemp -d "$dir/.install.XXXXXX")"; then
    echo "lint.sh: cannot write $dir: run lint.sh once outside the sandbox, or set XDG_CACHE_HOME to a directory that can be written" >&2
    exit 1
  fi
  trap 'rm -rf "$tmp"' EXIT
  trap 'exit 129' HUP
  trap 'exit 130' INT
  trap 'exit 143' TERM
  # The module cache comes first in GOPROXY, so a machine that has the modules
  # needs no network.
  GOBIN="$tmp" GOPROXY="file://$(go env GOMODCACHE)/cache/download,$(go env GOPROXY)" \
    go install "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$version"
  if ! is_pinned "$tmp/golangci-lint"; then
    echo "lint.sh: the build does not say that it is $version built with $go_version: $("$tmp/golangci-lint" version 2>&1)" >&2
    exit 1
  fi
  # A rename within one file system, so two sessions can install at the same
  # time and neither sees half a binary.
  mv -f "$tmp/golangci-lint" "$bin"
fi

echo "→ golangci-lint $version, built with $go_version"
# --enable is the hub go-ci.yml LINT_FLOOR, byte for byte.
# --allow-parallel-runners: without it, golangci-lint takes one lock in $TMPDIR
# for every repo, and fails after 5 seconds while another session is linting.
# Its cache goes inside GOCACHE, so that a sandbox needs only that one set.
GOLANGCI_LINT_CACHE="$gocache/golangci-lint/$version-$go_version" "$bin" run --allow-parallel-runners \
  --enable=errcheck,govet,ineffassign,misspell,revive,staticcheck,unconvert,unused,gosec ./...
