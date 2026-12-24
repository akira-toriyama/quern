#!/bin/sh
# parity.sh — run the tests that need the pinned DuckDB, which are those with the
# build tag parity:
#
#   - under internal/, the tests that ask DuckDB about one function, one cast or
#     one comparison at a time. The tag also turns on the queries that the other
#     tests of internal/exec and internal/value send to DuckDB (withDuckDB).
#   - under test/: every case of testdata/parity on quern and on DuckDB
#     (test/parity), the types of every input in testdata/infer (test/infer), the
#     queries from DuckDB's own tests in testdata/slt (test/slt), the SQL that the
#     errors suggest (test/messages), and the helper that runs DuckDB
#     (test/oracle). The tests of the SQL generator (test/gen) run here too.
#
# scripts/check.sh and build.yml's parity job both call it. On success it prints
# one line per package and the numbers of cases.
set -eu
cd "$(dirname "$0")/.."

# -count=1: Go caches a passing test, and it does not see that the tests build
# the quern binary, so a change to quern would not run them again.
go test -count=1 -tags parity ./internal/...

# -v: the number of cases is a log line, which go test drops when all pass. The
# packages under internal/ log no such line, and run without it: a failure there
# is then the only output.
rc=0
out="$(go test -count=1 -v -tags parity ./test/... 2>&1)" || rc=$?
if [ "$rc" -ne 0 ]; then
  printf '%s\n' "$out"
  exit "$rc"
fi
printf '%s\n' "$out" | grep -E '^ok|parity: ran'
