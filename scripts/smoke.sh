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

# A query prints the column names and then the rows, tab-separated, and says
# nothing on stderr.
echo "→ smoke: a query prints a header line and the rows"
want="$(printf 'lane\tid\nready\tt-1\ndone\tt-2')"
out="$(printf '%s' "$BOARD" | "$BIN" "select lane, id from stdin" 2>/dev/null)"
if [ "$out" != "$want" ]; then
  echo "  'select lane, id from stdin' printed: $out" >&2
  exit 1
fi
err="$(printf '%s' "$BOARD" | "$BIN" "select lane, id from stdin" 2>&1 >/dev/null)"
if [ -n "$err" ]; then
  echo "  'select lane, id from stdin' wrote to stderr: $err" >&2
  exit 1
fi

# WHERE keeps the rows that the condition holds for.
echo "→ smoke: a query with WHERE prints the rows that match"
want="$(printf 'id\nt-1')"
out="$(printf '%s' "$BOARD" | "$BIN" "select id from stdin where lane = 'ready'" 2>/dev/null)"
if [ "$out" != "$want" ]; then
  echo "  a query with WHERE printed: $out" >&2
  exit 1
fi

# SQL that this build does not run stops with exit 2, an empty stdout and one
# line of JSON on stderr that names the kind.
echo "→ smoke: unsupported SQL exits 2 with a JSON error on stderr"
UNSUPPORTED="select lane from stdin group by lane"
rc=0
out="$(printf '%s' "$BOARD" | "$BIN" "$UNSUPPORTED" 2>/dev/null)" || rc=$?
if [ "$rc" -ne 2 ]; then
  echo "  expected exit 2 for a query with GROUP BY, got $rc" >&2
  exit 1
fi
if [ -n "$out" ]; then
  echo "  a query with GROUP BY wrote to stdout: $out" >&2
  exit 1
fi
err="$(printf '%s' "$BOARD" | "$BIN" "$UNSUPPORTED" 2>&1 >/dev/null)" || true
case "$err" in
  '{"error":{"kind":"unsupported-syntax","retryable":false,"exit":2,'*) ;;
  *)
    echo "  a query with GROUP BY wrote to stderr: $err" >&2
    exit 1
    ;;
esac
