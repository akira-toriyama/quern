#!/bin/sh
# smoke.sh <binary> — the built binary's CLI contract, asserted on the real
# process. build.yml's extras job and scripts/check.sh both call it, so an
# assertion added here runs in both.
set -eu
BIN="${1:?usage: sh scripts/smoke.sh <binary>}"
case "$BIN" in
  /*) ;;
  *) BIN="$(pwd)/$BIN" ;;
esac

echo "→ smoke: --version / --help"
"$BIN" --version >/dev/null
"$BIN" --help >/dev/null

# A usage error exits 2 and writes nothing to stdout: stdout is the payload a
# caller parses.
echo "→ smoke: a usage error exits 2 with an empty stdout"
rc=0
out="$("$BIN" --no-such-flag 2>/dev/null)" || rc=$?
if [ "$rc" -ne 2 ]; then
  echo "  expected exit 2 for 'quern --no-such-flag', got $rc" >&2
  exit 1
fi
if [ -n "$out" ]; then
  echo "  'quern --no-such-flag' wrote to stdout: $out" >&2
  exit 1
fi

# Each query below runs twice, once to capture stdout and once to capture
# stderr, so the script needs no temporary file.
BOARD='[{"id":"t-1","lane":"ready"},{"id":"t-2","lane":"done"}]'

# A query prints the column names and then the rows, tab-separated, and says on
# stderr how many rows there are.
echo "→ smoke: a query prints a header line and the rows"
want="$(printf 'lane\tid\nready\tt-1\ndone\tt-2')"
out="$(printf '%s' "$BOARD" | "$BIN" "select lane, id from stdin" 2>/dev/null)"
if [ "$out" != "$want" ]; then
  echo "  'select lane, id from stdin' printed: $out" >&2
  exit 1
fi
err="$(printf '%s' "$BOARD" | "$BIN" "select lane, id from stdin" 2>&1 >/dev/null)"
if [ "$err" != "rows: 2 (read 2)" ]; then
  echo "  'select lane, id from stdin' wrote to stderr: $err" >&2
  exit 1
fi

# The notes on stderr come before the result: a reader who gets only the start of
# a long output sees them.
echo "→ smoke: the notes come before the rows"
want="$(printf 'rows: 1 of 2, cut by limit 1 (read 2)\n[{"id":"t-1"}]')"
out="$(printf '%s' "$BOARD" | "$BIN" --json "select id from stdin limit 1" 2>&1)"
if [ "$out" != "$want" ]; then
  echo "  a query with --json and LIMIT printed, with stderr: $out" >&2
  exit 1
fi
out="$(printf '%s' "$BOARD" | "$BIN" "select id from stdin" 2>&1 | head -1)"
if [ "$out" != "rows: 2 (read 2)" ]; then
  echo "  the first line of stdout and stderr together is: $out" >&2
  exit 1
fi

# The time zone comes from TZ, and is named when a time was read in it.
echo "→ smoke: a time without an offset is read in the time zone of TZ"
want="$(printf 'rows: 1 (read 2)\ntime zone: America/New_York, from TZ\nid\nlate')"
out="$(printf '[{"id":"early","seen":"2026-12-14T04:00:00Z"},{"id":"late","seen":"2026-12-14T06:00:00Z"}]' |
  TZ=America/New_York "$BIN" "select id from stdin where seen >= '2026-12-14'" 2>&1)"
if [ "$out" != "$want" ]; then
  echo "  a query with a date in New York printed, with stderr: $out" >&2
  exit 1
fi

# No bytes are not the same as an empty array, and are a warning.
echo "→ smoke: an empty input is a warning"
err="$(: | "$BIN" "select id from stdin" 2>&1 >/dev/null)"
case "$err" in
  'rows: 0 (read 0)
{"warning":{"kind":"input-empty",'*) ;;
  *)
    echo "  an empty input wrote to stderr: $err" >&2
    exit 1
    ;;
esac

# Without a pipe there is nothing to wait for. /dev/null stands for a terminal
# here: both are character devices.
echo "→ smoke: no input exits 2 at once"
rc=0
err="$("$BIN" "select id from stdin" 2>&1 >/dev/null </dev/null)" || rc=$?
case "$rc $err" in
  '2 {"error":{"kind":"usage",'*'"message":"no input: '*) ;;
  *)
    echo "  a query without input exited $rc and wrote to stderr: $err" >&2
    exit 1
    ;;
esac

# WHERE keeps the rows that the condition holds for.
echo "→ smoke: a query with WHERE prints the rows that match"
want="$(printf 'id\nt-1')"
out="$(printf '%s' "$BOARD" | "$BIN" "select id from stdin where lane = 'ready'" 2>/dev/null)"
if [ "$out" != "$want" ]; then
  echo "  a query with WHERE printed: $out" >&2
  exit 1
fi

# An aggregate makes one row out of the rows of a group, and the groups are in
# the order of the input.
echo "→ smoke: a query with GROUP BY prints a row for each group"
want="$(printf 'lane\tn\nready\t1\ndone\t1')"
out="$(printf '%s' "$BOARD" | "$BIN" "select lane, count(*) as n from stdin group by lane" 2>/dev/null)"
if [ "$out" != "$want" ]; then
  echo "  a query with GROUP BY printed: $out" >&2
  exit 1
fi

# --describe lists every column and every place inside one, and says on stderr
# how many places there are and how many rows it read. A place picks the rows
# inside an object, as FROM does.
echo "→ smoke: --describe lists the places of the rows"
want="$(printf 'name\ttype\tcount\tmissing\tnulls\tempty\tvalues\tnote\nid\tVARCHAR\t2\t0\t0\t0\t%s\t\nlane\tVARCHAR\t2\t0\t0\t0\t%s\t' \
  "'t-1' (1), 't-2' (1)" "'ready' (1), 'done' (1)")"
out="$(printf '%s' "$BOARD" | "$BIN" --describe 2>/dev/null)"
if [ "$out" != "$want" ]; then
  echo "  'quern --describe' printed: $out" >&2
  exit 1
fi
out="$(printf '{"total":2,"tasks":%s}' "$BOARD" | "$BIN" --describe stdin.tasks 2>&1)"
if [ "$out" != "$(printf 'places: 2 (read 2 rows)\n%s' "$want")" ]; then
  echo "  'quern --describe stdin.tasks' printed, with stderr: $out" >&2
  exit 1
fi

# SQL that this build does not run stops with exit 2, an empty stdout and one
# line of JSON on stderr that names the kind.
echo "→ smoke: unsupported SQL exits 2 with a JSON error on stderr"
UNSUPPORTED="select lane, count(*) over () from stdin"
rc=0
out="$(printf '%s' "$BOARD" | "$BIN" "$UNSUPPORTED" 2>/dev/null)" || rc=$?
if [ "$rc" -ne 2 ]; then
  echo "  expected exit 2 for a query with OVER, got $rc" >&2
  exit 1
fi
if [ -n "$out" ]; then
  echo "  a query with OVER wrote to stdout: $out" >&2
  exit 1
fi
err="$(printf '%s' "$BOARD" | "$BIN" "$UNSUPPORTED" 2>&1 >/dev/null)" || true
case "$err" in
  '{"error":{"kind":"unsupported-syntax","retryable":false,"exit":2,'*) ;;
  *)
    echo "  a query with OVER wrote to stderr: $err" >&2
    exit 1
    ;;
esac
