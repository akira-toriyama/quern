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
