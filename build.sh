#!/bin/sh
# build.sh — build quern into bin/quern with the version, commit and date
# stamped from git, for a build from a checkout. It puts nothing on a PATH: the
# ways to install quern are in README.md.
set -eu
DIR="$(cd "$(dirname "$0")" && pwd)"
cd "$DIR"

# --match: only a version tag may name the build; any other tag reachable from
# HEAD would otherwise be described instead.
VERSION="$(git describe --tags --match 'v[0-9]*' --always --dirty 2>/dev/null || echo dev)"
COMMIT="$(git rev-parse HEAD 2>/dev/null || true)"
# The commit's committer date in UTC, the form and the meaning of the
# toolchain's vcs.time — never the time of this run, so a rebuild of one commit
# prints one date. Empty outside a checkout, like COMMIT.
DATE="$(TZ=UTC0 git log -1 --format=%cd --date=format-local:%Y-%m-%dT%H:%M:%SZ 2>/dev/null || true)"
PKG="github.com/akira-toriyama/quern/internal/version"

# GOTOOLCHAIN stays unset, as in CI: go honors go.mod's `toolchain` line.
mkdir -p bin
go build -trimpath \
  -ldflags "-s -w -X '${PKG}.Version=${VERSION}' -X '${PKG}.Commit=${COMMIT}' -X '${PKG}.Date=${DATE}'" \
  -o bin/quern ./cmd/quern

echo "built: $DIR/bin/quern  (${VERSION})"
