#!/bin/sh
# duckdb-tests.sh — provide the test files of the pinned DuckDB release, which
# test/slt selects from, and print their directory as the only line on stdout.
# The first run fetches them from DuckDB's own repository on GitHub, about
# 5,000 files; later runs find them in place. Nothing in them is ever run as a
# program: they are read as text.
#
# Usage: source="$(sh scripts/duckdb-tests.sh)"
#
# CI does not call this. It runs the queries that are already in testdata/slt.
set -eu

version=2.0.1
# The commit of the tag v2.0.1. It is also the source_id that the binary of
# scripts/duckdb.sh reports: "$duckdb" -c "pragma version". git checks every
# object against its hash, so the commit pins the content.
commit=8d78114e90a53823803660bf821f6073ac87da8c

# The directory of the binary: both belong to one release.
dir="$HOME/.cache/quern/duckdb/$version"
tests="$dir/tests-$(printf '%.12s' "$commit")"

# A directory at $tests is always complete: the last step below, a rename
# within one file system, is the only thing that puts one there.
if [ -d "$tests" ]; then
  printf '%s\n' "$tests"
  exit 0
fi

mkdir -p "$dir"
tmp="$(mktemp -d "$dir/.tests.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

url=https://github.com/duckdb/duckdb
echo "duckdb-tests.sh: fetching test/sql of $url at $commit" >&2
# Only the files under test/sql and those at the root, which include LICENSE.
# The empty hooksPath keeps the hooks of the user out.
git init --quiet "$tmp/repo"
cd "$tmp/repo"
git config core.hooksPath /dev/null
git config core.autocrlf false
git remote add origin "$url"
git sparse-checkout set test/sql
git fetch --quiet --depth 1 --no-tags --filter=blob:none origin "$commit"
git -c advice.detachedHead=false checkout --quiet "$commit"
got="$(git rev-parse HEAD)"
if [ "$got" != "$commit" ]; then
  echo "duckdb-tests.sh: want the commit $commit, got $got" >&2
  exit 1
fi
rm -rf .git
[ -f LICENSE ] && [ -d test/sql ] || {
  echo "duckdb-tests.sh: LICENSE or test/sql is missing at $commit" >&2
  exit 1
}
mv "$tmp/repo" "$tests"
printf '%s\n' "$tests"
