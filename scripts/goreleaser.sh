#!/bin/sh
# goreleaser.sh — provide GoReleaser at the version that the release runs, and
# print its path as the only line on stdout. scripts/check.sh calls it for the
# release dry run.
#
#   sh scripts/goreleaser.sh           the path of the binary
#   sh scripts/goreleaser.sh version   the version alone: build.yml's
#                                      release-dryrun job passes it to
#                                      goreleaser-action
#
# .github/workflows/goreleaser.yml is the one place that names the version. The
# release runs it, and the release-dryrun job and check.sh read the same line
# through this script, so the three run one GoReleaser. It uses no goreleaser
# from PATH, which can be another version: 2.16.0 cannot read .goreleaser.yaml.
#
# The first run builds the version with `go install` into ~/.cache/quern, and
# later runs find it in place. In a sandbox that can write only the checkout and
# $TMPDIR, run this once outside it, or set XDG_CACHE_HOME to a directory that
# can be written.
#
# Exit status: 0 with the path; 3 when GoReleaser cannot be provided here (a
# directory that cannot be written, a build that fails, as with no network),
# with the reason as the last line on stderr; 1 when this repository is wrong.
set -eu
cd "$(dirname "$0")/.."

workflow=.github/workflows/goreleaser.yml
version="$(sed -nE 's/^ *version: *(v[0-9]+\.[0-9]+\.[0-9]+)( +#.*)?$/\1/p' "$workflow")"
case "$version" in
  "" | *"
"*)
    echo "goreleaser.sh: want one line 'version: vX.Y.Z' in $workflow, exact and unquoted" >&2
    exit 1
    ;;
esac

case "${1:-}" in
  "") ;;
  version)
    printf '%s\n' "$version"
    exit 0
    ;;
  *)
    echo "goreleaser.sh: unknown argument '$1' (usage: sh scripts/goreleaser.sh [version])" >&2
    exit 1
    ;;
esac

# Only this subdirectory: ~/.cache/quern/ itself belongs to the dotfiles wrapper
# that builds quern.
dir="${XDG_CACHE_HOME:-$HOME/.cache}/quern/goreleaser/$version"
bin="$dir/goreleaser"

# A build by `go install` takes its version from the module, with the v.
is_pinned() {
  [ "$("$1" --version 2>/dev/null | sed -n 's/^GitVersion: *//p')" = "$version" ]
}

if is_pinned "$bin"; then
  printf '%s\n' "$bin"
  exit 0
fi

cannot() {
  echo "goreleaser.sh: $*" >&2
  exit 3
}

echo "→ GoReleaser $version: building it into $dir" >&2
if ! mkdir -p "$dir" 2>/dev/null || ! tmp="$(mktemp -d "$dir/.install.XXXXXX" 2>/dev/null)"; then
  cannot "cannot write $dir: run sh scripts/goreleaser.sh once outside the sandbox, or set XDG_CACHE_HOME to a directory that can be written"
fi
trap 'rm -rf "$tmp"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

# The module cache comes first in GOPROXY, so a machine that has the modules
# needs no network.
if ! GOBIN="$tmp" GOPROXY="file://$(go env GOMODCACHE)/cache/download,$(go env GOPROXY)" \
  go install "github.com/goreleaser/goreleaser/v2@$version" >"$tmp/log" 2>&1; then
  cat "$tmp/log" >&2
  cannot "go install of GoReleaser $version failed: $(tail -n 1 "$tmp/log")"
fi
if ! is_pinned "$tmp/goreleaser"; then
  echo "goreleaser.sh: the build does not say that it is $version: $("$tmp/goreleaser" --version 2>&1 | grep '^GitVersion' || true)" >&2
  exit 1
fi
# A rename within one file system, so two sessions can install at the same time
# and neither sees half a binary.
mv -f "$tmp/goreleaser" "$bin"
printf '%s\n' "$bin"
