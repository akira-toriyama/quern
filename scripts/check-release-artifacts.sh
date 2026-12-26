#!/bin/sh
# check-release-artifacts.sh [dist] — assert that a GoReleaser run produced the
# release .goreleaser.yaml describes, and that the binary in it carries the
# version GoReleaser stamped. One implementation for three callers: build.yml's
# release-dryrun job (a snapshot on every pull request), goreleaser.yml (a
# published release) and scripts/check.sh (when goreleaser is installed).
#
#   1. one archive per goos × goarch in .goreleaser.yaml, and no other;
#   2. checksums.txt names each archive exactly once, as a whole field;
#   3. the archive for this machine holds a quern whose `--version` line starts
#      with GoReleaser's version and commit (dist/metadata.json). An ldflags -X
#      path that no longer resolves stamps nothing and leaves "dev", which no
#      other check would see.
set -eu
cd "$(dirname "$0")/.."
dist="${1:-dist}"
[ -d "$dist" ] || { echo "✖ no such directory: $dist (run goreleaser first)" >&2; exit 1; }
fail=0
note() { echo "✖ $*" >&2; fail=1; }

# metadata.json is one line of JSON; read the two string fields by pattern.
meta="$dist/metadata.json"
[ -f "$meta" ] || { echo "✖ no $meta — did GoReleaser run?" >&2; exit 1; }
field() { sed -n "s/.*\"$1\":\"\([^\"]*\)\".*/\1/p" "$meta" | head -1; }
v="$(field version)"
commit="$(field commit)"
[ -n "$v" ] && [ -n "$commit" ] || { echo "✖ could not read version and commit from $meta" >&2; exit 1; }
echo "release artifacts: version=$v commit=$commit"

goos="$(sed -n 's/^[[:space:]]*goos:[[:space:]]*\[\(.*\)\].*/\1/p' .goreleaser.yaml | head -1 | tr ',' ' ')"
goarch="$(sed -n 's/^[[:space:]]*goarch:[[:space:]]*\[\(.*\)\].*/\1/p' .goreleaser.yaml | head -1 | tr ',' ' ')"
[ -n "$goos" ] && [ -n "$goarch" ] || { echo "✖ could not read goos/goarch from .goreleaser.yaml (expected the one-line \`goos: [a, b]\` form)" >&2; exit 1; }
expected=""
for os in $goos; do
  for arch in $goarch; do
    expected="$expected ${os}_${arch}"
  done
done

# 1. the archives
for a in "$dist"/quern_*.tar.gz; do
  [ -f "$a" ] || continue
  platform="${a#"$dist"/quern_"${v}"_}"
  platform="${platform%.tar.gz}"
  case " $expected " in
    *" $platform "*) ;;
    *) note "$a is not one of the configured platforms ($expected)" ;;
  esac
done
for platform in $expected; do
  [ -f "$dist/quern_${v}_${platform}.tar.gz" ] || note "missing archive: $dist/quern_${v}_${platform}.tar.gz"
done

# 2. checksums.txt
sums="$dist/checksums.txt"
if [ ! -f "$sums" ]; then
  note "no $sums"
else
  for platform in $expected; do
    archive="quern_${v}_${platform}.tar.gz"
    n="$(awk -v f="$archive" '$2 == f' "$sums" | wc -l | tr -d ' ')"
    [ "$n" = "1" ] || note "checksums.txt names $archive on $n line(s) — want exactly 1"
  done
fi

# 3. the stamped binary, for the platform this runs on
os="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) arch="" ;;
esac
archive="$dist/quern_${v}_${os}_${arch}.tar.gz"
if [ -n "$arch" ] && [ -f "$archive" ]; then
  # macOS mktemp needs a template to use $TMPDIR, which a sandbox can write.
  tmp="$(mktemp -d "${TMPDIR:-/tmp}/quern-release.XXXXXX")"
  trap 'rm -rf "$tmp"' EXIT
  tar -xzf "$archive" -C "$tmp" quern
  got="$("$tmp/quern" --version)"
  # quern prints the first 12 characters of the commit.
  want="quern $v ($(printf %.12s "$commit"), "
  case "$got" in
    "$want"*) ;;
    *) note "the ${os}_${arch} binary prints '$got' — want a line that starts with '$want'" ;;
  esac
else
  echo "  (no ${os}_${arch:-$(uname -m)} archive to run here — the binary check is skipped)"
fi

[ "$fail" -eq 0 ] && echo "✓ release artifacts match .goreleaser.yaml"
exit "$fail"
