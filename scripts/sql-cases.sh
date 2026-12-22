#!/bin/sh
# sql-cases.sh <directory> — run the SQL of every case in <directory>
# (testdata/jq/furrow, testdata/jq/facet) on the pinned DuckDB, write what it
# printed into the case, and check the verdict against jq's recorded output. No
# diff afterwards means that every recorded result is the result of its SQL.
#
# The header of jq-cases.sh describes the other keys of a case. This script reads:
#
#   sql       The question of the jq program in SQL. The layout of the text
#             (labels, a list joined into one string, everything on one line) is
#             not part of the question: quern prints columns.
#   verdict   same        DuckDB returns the values of "expected", in its order.
#             shape       The rows answer the question in another form.
#             difference  DuckDB stops, and quern answers as jq does. The user
#                         decided that quern differs here.
#             none        No SQL over the table stdin gives the answer. If the
#                         case has an "sql", it stops in DuckDB and in quern.
#   stage     The highest stage of docs/design.md that the SQL needs.
#   gaps      What the SQL uses that docs/design.md puts in no stage.
#   sql_note  How a verdict other than "same" comes about, or what to know about
#             the SQL.
#
# It writes "duckdb", what DuckDB printed, or "duckdb_error", the first line of
# the error. When it compares values, it reads a time that DuckDB printed back
# into the form of the input, and takes a number and the same number in a
# string as equal: DuckDB prints a sum of integers as a string.
set -eu
DIR="${1:?usage: sh scripts/sql-cases.sh <directory>}"
duckdb="$(sh "$(dirname "$0")/duckdb.sh")"
cd "$DIR"

tmp="$(mktemp -d "${TMPDIR:-/tmp}/sql-cases.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT

# Whether the rows of DuckDB are the values of "expected". jq prints a row as an
# object, an array, a line of text or, for one column, a bare value, and may wrap
# all of them in one array.
cat >"$tmp/matches.jq" <<'JQ'
def plain: walk(
  if type == "number" then tostring
  elif type == "string" then
    sub("^(?<d>\\d{4}-\\d\\d-\\d\\d) (?<t>\\d\\d:\\d\\d:\\d\\d)\\+00$"; "\(.d)T\(.t)Z")
  else . end);
def cell: if type == "string" then [.] | @tsv else tojson end;
.expected as $expected
| ($out | fromjson | plain) as $rows
| ($rows | map([.[]])) as $values
| (if all($values[]; length == 1) then $values | map(.[0]) else null end) as $single
| ($docs[0] | plain) as $docs
| ($expected | split("\n")[:-1]) == ($values | map(map(cell) | join("\t")))
  or ($docs != null and
      ($docs == $rows or $docs == [$rows] or $docs == $values
       or ($single != null and ($docs == $single or $docs == [$single]))))
JQ

n=0
bad=0
for case in *.json; do
  [ -f "$case" ] || { echo "sql-cases: no case in $DIR" >&2; exit 1; }
  n=$((n + 1))
  verdict="$(jq -r .verdict "$case")"
  if jq -e 'has("sql") | not' "$case" >/dev/null; then
    got=none
  else
    input="$(jq -r .input "$case")"
    if "$duckdb" -no-init -json \
      -cmd "set autoinstall_known_extensions=false; set TimeZone='UTC'" \
      -cmd "create view stdin as select * from read_json('inputs/$input', sample_size=-1)" \
      -c "$(jq -r .sql "$case")" >"$tmp/out" 2>"$tmp/err"; then
      jq --rawfile out "$tmp/out" '.duckdb = $out | del(.duckdb_error)' "$case" >"$tmp/case"
      # The JSON values in "expected", or null when it is text.
      jq -j .expected "$case" | jq -s . >"$tmp/docs" 2>/dev/null || echo null >"$tmp/docs"
      got="$(jq -r --rawfile out "$tmp/out" --slurpfile docs "$tmp/docs" -f "$tmp/matches.jq" "$case")"
      if [ "$got" = true ]; then got=same; else got=shape; fi
    else
      jq --arg err "$(sed -n '/./{p;q;}' "$tmp/err")" '.duckdb_error = $err | del(.duckdb)' "$case" >"$tmp/case"
      got=error
    fi
    # cat, not mv: the case keeps its mode, and a rerun with no change is no diff.
    cat "$tmp/case" >"$case"
  fi
  case "$verdict $got" in
    "same same" | "shape shape" | "difference error" | "none error" | "none none") ;;
    *)
      echo "sql-cases: $DIR/$case says \"$verdict\", and the run gives \"$got\"" >&2
      bad=$((bad + 1))
      ;;
  esac
done
jq -r .verdict ./*.json | sort | uniq -c
echo "sql-cases: $n cases in $DIR, $bad wrong"
[ "$bad" -eq 0 ]
