#!/bin/sh
# duckdb.sh — provide the pinned DuckDB CLI, the reference quern's results are
# compared against, and print its path as the only line on stdout. The first
# run downloads it from DuckDB's GitHub release; later runs find it in place.
#
# Usage: duckdb="$(sh scripts/duckdb.sh)"
#
# How to run the binary, so that a result does not depend on where it runs:
#
#   "$duckdb" -no-init -json -cmd "set autoinstall_known_extensions=false" \
#     -cmd "set TimeZone='UTC'" -c "select …"
#
#   -json     Always name an output format. With none, DuckDB's agent mode turns
#             on inside Claude Code and prints a Markdown table.
#   -no-init  Skips ~/.duckdbrc.
#   autoinstall_known_extensions=false
#             DuckDB otherwise downloads a missing extension from
#             extensions.duckdb.org, and GitHub is the only source allowed here.
#             TimeZone and the JSON reader need no download: icu and json are
#             linked into both pinned binaries.
#   TimeZone  Defaults to the machine's zone. UTC is an example: set the zone
#             the comparison needs.
set -eu

version=2.0.1
# Each sha256 is the asset's `digest` in the GitHub API's answer for the
# release (repos/duckdb/duckdb/releases/tags/v2.0.1).
platform="$(uname -s) $(uname -m)"
case "$platform" in
  "Darwin arm64")
    asset=duckdb-cli-osx-arm64.tar.gz
    sha256=7809dc1ea9215db53f76bdd539e38186c2310b6a3b5800581bf65876048556aa
    ;;
  "Linux x86_64")
    asset=duckdb-cli-linux-amd64.tar.gz
    sha256=b676268be4d39e4e41a904442c9796c9914e645cc085c7505f048f2c992b5eca
    ;;
  *)
    echo "duckdb.sh: no DuckDB $version is pinned for $platform (pinned: Darwin arm64, Linux x86_64)" >&2
    exit 1
    ;;
esac

# Only this subdirectory: ~/.cache/quern/ itself belongs to the dotfiles
# wrapper that builds quern.
dir="$HOME/.cache/quern/duckdb/$version"
bin="$dir/duckdb"

# A file at $bin is always complete and verified: the last step below, a rename
# within one file system, is the only thing that puts one there.
if [ -x "$bin" ]; then
  printf '%s\n' "$bin"
  exit 0
fi

mkdir -p "$dir"
tmp="$(mktemp -d "$dir/.fetch.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

url="https://github.com/duckdb/duckdb/releases/download/v$version/$asset"
echo "duckdb.sh: downloading $url" >&2
curl --fail --silent --show-error --location --proto '=https' \
  --retry 3 --connect-timeout 20 --max-time 300 --output "$tmp/$asset" "$url"

if command -v shasum >/dev/null 2>&1; then
  got="$(shasum -a 256 "$tmp/$asset" | cut -d' ' -f1)"
else
  got="$(sha256sum "$tmp/$asset" | cut -d' ' -f1)"
fi
if [ "$got" != "$sha256" ]; then
  echo "duckdb.sh: sha256 mismatch for $asset: want $sha256, got $got; the download was deleted" >&2
  exit 1
fi

tar -xzf "$tmp/$asset" -C "$tmp"
mv "$tmp/duckdb" "$bin"
printf '%s\n' "$bin"
