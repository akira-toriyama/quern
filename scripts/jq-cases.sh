#!/bin/sh
# jq-cases.sh <directory> — run the jq program of every case in <directory>
# (testdata/jq/furrow, testdata/jq/facet) on its input again, and write what jq
# printed into the case's "expected" key. No diff afterwards means that every
# recorded output is the output of its program.
#
# A case is <directory>/<kind>.json. Its "input" names a file under
# <directory>/inputs/. jq runs in <directory>, so a path in "flags" (a second
# input for --slurpfile) starts with inputs/. A key this script does not know
# keeps its value and its place. testdata/jq/furrow/inputs.sh writes the inputs
# of testdata/jq/furrow again from a fictional board.
#
# In testdata/jq/furrow a kind is what a program asks, not how it is spelled.
# Its name reads: the shape of the input (object, rows, nested, ...), then the
# hardest condition, the unnesting, the aggregate or the order, and the hardest
# value function. Field names, constants and the number of columns do not split
# a kind. "count" is how many programs of that kind past sessions ran.
#
# The recorded outputs are jq 1.8.2's.
set -eu
DIR="${1:?usage: sh scripts/jq-cases.sh <directory>}"
cd "$DIR"

tmp="$(mktemp -d "${TMPDIR:-/tmp}/jq-cases.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT

n=0
for case in *.json; do
  [ -f "$case" ] || { echo "jq-cases: no case in $DIR" >&2; exit 1; }
  args="$(jq -r '[.flags[], "--", .jq, "inputs/" + .input] | @sh' "$case")"
  eval "set -- $args"
  jq "$@" >"$tmp/out" || { echo "jq-cases: jq failed on $DIR/$case" >&2; exit 1; }
  jq --rawfile out "$tmp/out" '.expected = $out' "$case" >"$tmp/case"
  # cat, not mv: the case keeps its mode, and a rerun with no change is no diff.
  cat "$tmp/case" >"$case"
  n=$((n + 1))
done
echo "jq-cases: $n cases in $DIR"
