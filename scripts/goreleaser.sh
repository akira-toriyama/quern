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
# The first run downloads the archive of GoReleaser's GitHub release for this
# machine, as goreleaser-action does in CI, and checks it against the
# checksums.txt of the same release, as goreleaser-action does. Later runs find
# the binary in ~/.cache/quern. It is not built with `go install`, as lint.sh
# builds golangci-lint: golangci-lint must be built by the Go that it lints
# with, and GoReleaser need not be. The archive is the build that the release
# runs, and it is 28 MB against a build of 130 MB that takes minutes.
#
# In a sandbox that can write only the checkout and $TMPDIR, run this once
# outside it. Or set XDG_CACHE_HOME to a directory that can be written, and let
# the run reach github.com and release-assets.githubusercontent.com.
#
# Exit status: 0 with the path; 3 when GoReleaser cannot be provided here (a
# directory that cannot be written, a download that fails, as with no network,
# a machine that the release has no archive for), with the reason as the last
# line on stderr; 1 when the download does not match its checksum, or when this
# repository is wrong.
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

cannot() {
  echo "goreleaser.sh: $*" >&2
  exit 3
}

# The names of the release's archives. Each release has more, for systems
# that quern is not developed on.
case "$(uname -s) $(uname -m)" in
  "Darwin arm64") asset=goreleaser_Darwin_arm64.tar.gz ;;
  "Darwin x86_64") asset=goreleaser_Darwin_x86_64.tar.gz ;;
  "Linux aarch64" | "Linux arm64") asset=goreleaser_Linux_arm64.tar.gz ;;
  "Linux x86_64") asset=goreleaser_Linux_x86_64.tar.gz ;;
  *) cannot "no archive of GoReleaser is named here for $(uname -s) $(uname -m)" ;;
esac

# Only this subdirectory: ~/.cache/quern/ itself belongs to the dotfiles wrapper
# that builds quern.
dir="${XDG_CACHE_HOME:-$HOME/.cache}/quern/goreleaser/$version"
bin="$dir/goreleaser"

# The release's build says its version without the v. A build by `go install`
# says it with the v, so one left here by an older form of this script is
# downloaded again.
is_pinned() {
  [ "$("$1" --version 2>/dev/null | sed -n 's/^GitVersion: *//p')" = "${version#v}" ]
}

if is_pinned "$bin"; then
  printf '%s\n' "$bin"
  exit 0
fi

echo "→ GoReleaser $version: downloading it into $dir" >&2
if ! mkdir -p "$dir" 2>/dev/null || ! tmp="$(mktemp -d "$dir/.fetch.XXXXXX" 2>/dev/null)"; then
  cannot "cannot write $dir: run sh scripts/goreleaser.sh once outside the sandbox, or set XDG_CACHE_HOME to a directory that can be written"
fi
trap 'rm -rf "$tmp"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

base="https://github.com/goreleaser/goreleaser/releases/download/$version"
fetch() {
  if ! curl --fail --silent --show-error --location --proto '=https' \
    --retry 3 --connect-timeout 20 --max-time 300 \
    --output "$tmp/$1" "$base/$1" 2>"$tmp/curl.err"; then
    cannot "cannot download $base/$1: $(tail -n 1 "$tmp/curl.err")"
  fi
}
fetch checksums.txt
fetch "$asset"

want="$(awk -v a="$asset" '$2 == a { print $1 }' "$tmp/checksums.txt")"
if command -v shasum >/dev/null 2>&1; then
  got="$(shasum -a 256 "$tmp/$asset" | cut -d' ' -f1)"
else
  got="$(sha256sum "$tmp/$asset" | cut -d' ' -f1)"
fi
if [ -z "$want" ] || [ "$got" != "$want" ]; then
  echo "goreleaser.sh: $asset does not match the checksums.txt of GoReleaser $version: want '$want', got $got; the download was deleted" >&2
  exit 1
fi

tar -xzf "$tmp/$asset" -C "$tmp" goreleaser
if ! is_pinned "$tmp/goreleaser"; then
  echo "goreleaser.sh: the binary in $asset does not say that it is $version: $("$tmp/goreleaser" --version 2>&1 | grep '^GitVersion' || true)" >&2
  exit 1
fi
# A rename within one file system, so two sessions can download at the same
# time and neither sees half a binary.
mv -f "$tmp/goreleaser" "$bin"
printf '%s\n' "$bin"
