"""Makes testdata/parity/window.json: the draft cases of the stage "the latest
row of each group" (DISTINCT ON, row_number() OVER, QUALIFY).

A draft for whoever builds the stage. It is not for main: take the cases, and
leave this folder on its branch.

Each case is run on the pinned DuckDB first, and on the quern of bin/quern.
What DuckDB says decides the keys of the case, and is written to answers.txt
beside this file. From the root of the checkout:

    sh build.sh
    python3 -I draft/window/gen_window.py . "$(sh scripts/duckdb.sh)"
    go test -count=1 -tags parity ./test/parity -run TestParity/window
"""

import json
import os
import subprocess
import sys
import tempfile

ROOT, DUCKDB = sys.argv[1], sys.argv[2]
QUERN = os.path.join(ROOT, "bin", "quern")
HERE = os.path.dirname(os.path.abspath(__file__))
TMP = tempfile.mkdtemp()
READER = "sample_size=-1, field_appearance_threshold=0, map_inference_threshold=-1, maximum_object_size=1073741824"

# Seven runs. wf is null in two rows, the rows 2 and 6 have the same ts, and ts,
# n and tags are null in one row each.
R = "parity/inputs/runs.json"
# v is a text that is a number in every row but one, k mixes types, and z is
# null in every row.
TEXTS = [
    {"id": 1, "g": "a", "v": "10", "k": 1, "z": None},
    {"id": 2, "g": "a", "v": "web", "k": "1", "z": None},
    {"id": 3, "g": "b", "v": "2000", "k": 1.0, "z": None},
    {"id": 4, "g": "b", "v": "9", "k": True, "z": None},
    {"id": 5, "g": "a", "v": "3000", "k": None, "z": None},
    {"id": 6, "g": "b", "v": None, "k": "1", "z": None},
]
# The rows are a list inside one object.
NESTED = {"total": 4, "runs": [
    {"id": 11, "name": "ci", "result": "ok", "ts": "2026-12-16T10:00:00Z"},
    {"id": 12, "name": "ship", "result": "fail", "ts": "2026-12-16T09:00:00Z"},
    {"id": 13, "name": "ci", "result": None, "ts": "2026-12-16T11:00:00Z"},
    {"id": 14, "name": "ship", "result": "ok", "ts": "2026-12-14T09:00:00Z"},
]}
ONE = [{"id": 1, "wf": "build", "n": 3}]

LATEST = "row_number() over (partition by wf order by ts desc, id)"
BY_G = "row_number() over (partition by g order by v::int)"

# (name, input, sql, mode, ...). The modes:
#   same            DuckDB runs it, and quern is to give the same.
#   never           DuckDB runs it, and quern is to stay at unsupported-syntax.
#   today           DuckDB runs it, and so does quern today.
#   error <kind>    DuckDB refuses it, and quern is to refuse it with the kind.
#                   If quern refuses it with that kind today, the case is "same".
#   place           a place of the input (D-023): "returns" is what DuckDB gives
#                   with a view for the place. The SQL ends in ORDER BY.
#   order <rows>    the order without ORDER BY (D-007): "returns" is written here.
#   differs <id> <columns> <rows>
#                   a listed difference that is proposed: "returns" is written here.
CASES = [
    # --- DISTINCT ON: which row stays.
    ("distinct-on-keeps-the-first-row-of-order-by", R, "select distinct on (wf) wf, id from stdin order by wf, ts desc, id", "same"),
    ("distinct-on-rows-of-equal-rank-keep-the-first-of-the-input", R, "select distinct on (wf) wf, id from stdin order by wf, ts desc", "same"),
    ("distinct-on-last-key-descending", R, "select distinct on (wf) wf, id from stdin order by wf, ts desc, id desc", "same"),
    ("distinct-on-ascending", R, "select distinct on (wf) wf, id from stdin order by wf, ts", "same"),
    ("distinct-on-null-sorts-last-so-it-does-not-stay", R, "select distinct on (wf) wf, id, ts from stdin order by wf, ts desc", "same"),
    ("distinct-on-nulls-first-keeps-the-null", R, "select distinct on (wf) wf, id from stdin order by wf, ts nulls first", "same"),
    ("distinct-on-nulls-first-on-the-key", R, "select distinct on (wf) wf, id from stdin order by wf nulls first, ts desc nulls first, id", "same"),
    ("distinct-on-key-descending-keeps-null-last", R, "select distinct on (wf) wf, id from stdin order by wf desc, id", "same"),
    ("distinct-on-two-keys", R, "select distinct on (wf, branch) wf, branch, id from stdin order by wf, branch, ts desc", "same"),
    ("distinct-on-without-order-by-keeps-the-first-of-the-input", R, "select distinct on (wf) wf, id from stdin", "order", [["build", 1], ["lint", 3], [None, 5]]),
    ("distinct-on-key-outside-the-select-list", R, "select distinct on (wf) id from stdin", "order", [[1], [3], [5]]),
    ("distinct-on-star", R, "select distinct on (wf) * from stdin order by wf, id", "same"),
    ("distinct-on-order-by-another-column-than-the-key", R, "select distinct on (wf) wf, id from stdin order by id desc", "same"),
    ("distinct-on-order-by-starts-with-another-column", R, "select distinct on (wf) wf, id from stdin order by ts desc, id", "same"),
    ("distinct-on-order-by-the-keys-in-another-order", R, "select distinct on (wf, branch) wf, branch, id from stdin order by branch, wf, id desc", "same"),
    ("distinct-on-order-by-all", R, "select distinct on (wf) wf, id from stdin order by all", "same"),
    ("distinct-on-order-by-numbers", R, "select distinct on (wf) wf, id from stdin order by 1, 2 desc", "same"),

    # --- DISTINCT ON: the keys.
    ("distinct-on-a-condition", R, "select distinct on (status = 'ok') status, id from stdin order by status = 'ok', id", "same"),
    ("distinct-on-the-number-of-an-item", R, "select distinct on (1) wf, id from stdin order by 1, id", "same"),
    ("distinct-on-the-number-of-the-second-item", R, "select distinct on (2) id, wf from stdin order by wf, id", "same"),
    ("distinct-on-an-alias", R, "select distinct on (w) wf as w, id from stdin order by w, id", "same"),
    ("distinct-on-an-alias-goes-before-a-column", R, "select distinct on (wf) id as wf, branch from stdin order by id", "same"),
    ("distinct-on-a-column-inside-an-expression-goes-before-an-alias", R, "select distinct on (upper(wf)) id as wf from stdin order by 1", "same"),
    ("distinct-on-a-function", R, "select distinct on (upper(wf)) wf, id from stdin order by upper(wf), id", "same"),
    ("distinct-on-a-column-with-its-table", R, "select distinct on (s.wf) wf, id from stdin as s order by wf, id", "same"),
    ("distinct-on-a-list", R, "select distinct on (tags) id from stdin order by id", "same"),
    ("distinct-on-an-element", R, "select distinct on (tags[1]) id from stdin order by id", "same"),
    ("distinct-on-the-same-key-twice", R, "select distinct on (wf, wf) wf, id from stdin order by wf, id", "same"),
    ("distinct-on-every-column", R, "select distinct on (*) id from stdin order by id", "same"),
    ("distinct-on-comma-after-the-last-key", R, "select distinct on (wf,) wf, id from stdin order by wf, id", "same"),
    ("distinct-on-unknown-column", R, "select distinct on (nope) id from stdin", "error", "column-not-found"),
    ("distinct-on-no-key", R, "select distinct on () id from stdin", "error", "sql-syntax"),
    ("distinct-on-without-parentheses", R, "select distinct on wf, id from stdin", "error", "sql-syntax"),
    ("distinct-on-comma-after-the-keys", R, "select distinct on (wf), id from stdin", "error", "sql-syntax"),
    ("distinct-on-and-distinct", R, "select distinct on (wf) distinct id from stdin", "error", "sql-syntax"),
    ("distinct-on-without-select-list", R, "select distinct on (wf) from stdin", "error", "sql-syntax"),
    ("distinct-on-number-zero", R, "select distinct on (0) wf, id from stdin", "error", "column-not-found"),
    ("distinct-on-number-past-the-select-list", R, "select distinct on (3) wf, id from stdin", "error", "column-not-found"),
    ("distinct-on-a-text-does-nothing", R, "select distinct on ('x') wf, id from stdin", "error", "sql-syntax"),
    ("distinct-on-null-does-nothing", R, "select distinct on (null) wf, id from stdin", "error", "sql-syntax"),
    ("distinct-on-with-an-aggregate-and-no-group-by", R, "select distinct on (wf) wf, count(*) as c from stdin", "error", "sql-syntax"),

    # --- DISTINCT ON with the other clauses.
    ("distinct-on-after-where", R, "select distinct on (wf) wf, id from stdin where status = 'ok' order by wf, id", "same"),
    ("distinct-on-before-limit", R, "select distinct on (wf) wf, id from stdin order by wf, id limit 2", "same"),
    ("distinct-on-before-offset", R, "select distinct on (wf) wf, id from stdin order by wf, ts desc, id limit 1 offset 1", "same"),
    ("distinct-on-limit-zero", R, "select distinct on (wf) wf, id from stdin order by wf, id limit 0", "same"),
    ("distinct-on-over-groups", R, "select distinct on (branch) branch, wf, count(*) as c from stdin group by branch, wf order by branch, c desc, wf", "same"),
    ("distinct-on-after-unnest-of-the-select-list", R, "select distinct on (wf) wf, unnest(tags) as t from stdin order by wf, t desc", "same"),
    ("distinct-on-an-unnest-of-the-select-list", R, "select distinct on (t) unnest(tags) as t, id from stdin order by t, id desc", "same"),
    ("distinct-on-after-unnest-of-from", R, "select distinct on (t) t, id from stdin, unnest(tags) as u(t) order by t, id desc", "same"),
    ("distinct-on-in-a-query-of-from", R, "select wf, id from (select distinct on (wf) wf, id from stdin order by wf, id desc) where id > 4 order by id", "same"),
    ("distinct-on-in-a-query-of-with", R, "with last as (select distinct on (wf) wf, id, status from stdin order by wf, ts desc, id) select status, count(*) as c from last group by status order by status", "same"),
    ("distinct-on-one-row", ONE, "select distinct on (wf) wf, id from stdin order by wf", "same"),

    # --- row_number() over: the numbers.
    ("row-number-for-each-group", R, "select id, %s as rn from stdin order by id" % LATEST, "same"),
    ("row-number-rows-of-equal-rank-keep-the-order-of-the-input", R, "select id, row_number() over (partition by wf order by ts desc) as rn from stdin order by id", "same"),
    ("row-number-over-all-rows-in-the-order-of-the-input", R, "select id, row_number() over () as rn from stdin order by id", "same"),
    ("row-number-partition-alone-in-the-order-of-the-input", R, "select id, row_number() over (partition by wf) as rn from stdin order by id", "same"),
    ("row-number-order-alone", R, "select id, row_number() over (order by n, id) as rn from stdin order by id", "same"),
    ("row-number-descending-keeps-null-last", R, "select id, row_number() over (order by n desc, id) as rn from stdin order by id", "same"),
    ("row-number-nulls-first", R, "select id, row_number() over (order by n nulls first, id) as rn from stdin order by id", "same"),
    ("row-number-descending-nulls-first", R, "select id, row_number() over (partition by wf order by ts desc nulls first, id) as rn from stdin order by id", "same"),
    ("row-number-two-keys-of-partition", R, "select id, row_number() over (partition by wf, branch order by id desc) as rn from stdin order by id", "same"),
    ("row-number-partition-by-a-condition", R, "select id, row_number() over (partition by status = 'ok' order by id) as rn from stdin order by id", "same"),
    ("row-number-partition-by-a-function", R, "select id, row_number() over (partition by upper(wf) order by id) as rn from stdin order by id", "same"),
    ("row-number-order-by-a-function", R, "select id, row_number() over (order by len(tags) desc, id) as rn from stdin order by id", "same"),
    ("row-number-partition-by-a-list", R, "select id, row_number() over (partition by tags order by id) as rn from stdin order by id", "same"),
    ("row-number-order-by-a-list", R, "select id, row_number() over (order by tags, id) as rn from stdin order by id", "same"),
    ("row-number-partition-by-an-element", R, "select id, row_number() over (partition by tags[1] order by id) as rn from stdin order by id", "same"),
    ("row-number-two-windows", R, "select id, row_number() over (order by id desc) as a, row_number() over (partition by wf order by id desc) as b from stdin order by id", "same"),
    ("row-number-the-same-window-twice", R, "select id, %s as a, %s as b from stdin order by id" % (LATEST, LATEST), "same"),
    ("row-number-a-number-in-order-by-is-a-constant", R, "select n, row_number() over (order by 1) as rn from stdin order by rn", "same"),
    ("row-number-a-text-in-order-by-is-a-constant", R, "select id, row_number() over (order by 'x') as rn from stdin order by id", "same"),
    ("row-number-a-constant-in-partition-by", R, "select id, row_number() over (partition by 1 order by id desc) as rn from stdin order by id", "same"),
    ("row-number-comma-after-the-last-key", R, "select id, row_number() over (partition by wf, order by id,) as rn from stdin order by id", "same"),
    ("row-number-column-with-its-table", R, "select s.id, row_number() over (partition by s.wf order by s.id) as rn from stdin as s order by s.id", "same"),
    ("row-number-one-row", ONE, "select id, row_number() over (partition by wf order by n) as rn from stdin", "same"),
    ("row-number-no-rows", [], "select row_number() over () as rn from stdin", "same"),
    ("row-number-without-order-by-keeps-the-order-of-the-input", R, "select id, %s as rn from stdin" % LATEST, "order", [[1, 3], [2, 1], [3, 2], [4, 1], [5, 1], [6, 2], [7, 2]]),
    ("row-number-sorted-the-other-way-keeps-the-order-of-the-input", R, "select id, row_number() over (order by id desc) as rn from stdin", "order", [[1, 7], [2, 6], [3, 5], [4, 4], [5, 3], [6, 2], [7, 1]]),

    # --- row_number() over: names.
    ("row-number-name-without-alias", R, "select id, row_number() over (partition by wf order by ts desc) from stdin order by id", "same"),
    ("row-number-name-without-alias-empty-window", R, "select id, row_number() over () from stdin order by id", "same"),
    ("row-number-name-without-alias-keeps-the-written-words", R, "select id, row_number() over (order by n desc nulls first, id asc) from stdin order by id", "same"),
    ("row-number-name-without-alias-with-a-table", R, "select id, row_number() over (partition by stdin.wf order by ts nulls last, id) from stdin order by id", "same"),
    ("row-number-a-column-goes-before-an-alias", R, "select id as wf, row_number() over (partition by wf order by id) as rn from stdin order by 1", "same"),
    ("row-number-reads-an-alias-of-an-earlier-item", R, "select n as m, id, row_number() over (order by m desc nulls last, id) as r from stdin order by id", "same"),
    ("row-number-alias-of-a-later-item", R, "select row_number() over (order by m) as r, n as m from stdin", "error", "column-not-found"),
    ("row-number-its-alias-in-a-later-item", R, "select id, row_number() over (order by id) as r, r = 1 as first from stdin order by id", "same"),
    ("row-number-its-alias-in-order-by", R, "select id, row_number() over (order by n desc nulls last, id) as r from stdin order by r", "same"),
    ("over-is-a-name", R, "select id as over from stdin order by id limit 1", "today"),

    # --- row_number() over: where it can stand.
    ("row-number-in-a-comparison", R, "select id, row_number() over (partition by wf order by id) = 1 as first from stdin order by id", "same"),
    ("row-number-converted", R, "select id, row_number() over (order by id)::varchar as s from stdin order by id", "same"),
    ("row-number-in-a-function", R, "select id, coalesce(row_number() over (partition by wf order by id), 0) as c from stdin order by id", "same"),
    ("row-number-in-order-by", R, "select id from stdin order by row_number() over (order by n desc nulls last, id)", "same"),
    ("row-number-counts-the-rows-that-where-keeps", R, "select id, row_number() over (order by id) as rn from stdin where status = 'ok' order by id", "same"),
    ("row-number-before-distinct", R, "select distinct wf, row_number() over (partition by wf order by id) as rn from stdin order by wf, rn", "same"),
    ("row-number-before-limit", R, "select id, row_number() over (order by id desc) as rn from stdin order by id limit 2", "same"),
    ("row-number-after-unnest-of-from", R, "select t, row_number() over (partition by t order by id) as rn, id from stdin, unnest(tags) as u(t) order by id, t", "same"),
    ("row-number-before-unnest-of-the-select-list", R, "select id, row_number() over (order by id) as rn, unnest(tags) as t from stdin order by id, t", "same"),
    ("row-number-in-a-query-of-from", R, "select wf, list(id order by id) as ids from (select wf, id, %s as rn from stdin) where rn <= 2 group by wf order by wf" % LATEST, "same"),
    ("row-number-in-a-query-of-from-aggregated", R, "select max(rn) as m from (select row_number() over (partition by wf order by id) as rn from stdin)", "same"),
    ("row-number-in-a-query-of-with", R, "with numbered as (select id, wf, %s as rn from stdin) select id, wf from numbered where rn = 1 order by id" % LATEST, "same"),
    ("row-number-in-where", R, "select id from stdin where row_number() over (order by id) = 1", "error", "sql-syntax"),
    ("row-number-in-where-by-its-alias", R, "select id, row_number() over (order by id) as rn from stdin where rn = 1", "error", "sql-syntax"),
    ("row-number-in-group-by", R, "select count(*) as c from stdin group by row_number() over (order by id)", "error", "sql-syntax"),
    ("row-number-in-having", R, "select wf from stdin group by wf having row_number() over (order by wf) = 1", "error", "sql-syntax"),
    ("row-number-in-an-aggregate", R, "select max(row_number() over (order by id)) as m from stdin", "error", "sql-syntax"),
    ("row-number-in-a-window", R, "select row_number() over (order by row_number() over (order by id)) as rn from stdin", "error", "sql-syntax"),
    ("row-number-in-limit", R, "select id from stdin limit row_number() over ()", "error", "sql-syntax"),
    ("row-number-partition-by-an-unnest", R, "select id, row_number() over (partition by unnest(tags)) as rn from stdin", "error", "sql-syntax"),
    ("row-number-reads-the-alias-of-an-unnest", R, "select id, unnest(tags) as t, row_number() over (order by t desc) as rn from stdin", "error", "sql-syntax"),

    # --- row_number() over groups.
    ("row-number-over-groups", R, "select wf, count(*) as c, row_number() over (order by count(*) desc, wf) as rn from stdin group by wf order by wf", "same"),
    ("row-number-over-groups-by-an-alias", R, "select wf, count(*) as c, row_number() over (order by c desc, wf) as rn from stdin group by wf order by wf", "same"),
    ("row-number-over-groups-partition-by-a-key", R, "select wf, branch, count(*) as c, row_number() over (partition by wf order by count(*) desc, branch) as rn from stdin group by wf, branch order by wf, branch", "same"),
    ("row-number-over-the-one-row-of-an-aggregate", R, "select count(*) as c, row_number() over () as rn from stdin", "same"),
    ("row-number-over-group-by-all-with-an-aggregate-in-it", R, "select wf, max(id) as m, row_number() over (order by max(id) desc) as rn from stdin group by all order by wf", "same"),
    ("row-number-over-group-by-all-with-an-aggregate-and-a-column-in-it", R, "select wf, count(*) as c, row_number() over (order by count(*) desc, wf) as rn from stdin group by all", "error", "sql-syntax"),
    ("row-number-over-group-by-all-without-an-aggregate-in-it", R, "select wf, count(*) as c, row_number() over (order by wf) as rn from stdin group by all", "error", "sql-syntax"),
    ("row-number-over-groups-reads-a-column-outside-group-by", R, "select wf, row_number() over (order by id) as rn from stdin group by wf", "error", "sql-syntax"),
    ("row-number-over-groups-of-an-unnest", R, "select unnest(tags) as t, count(*) as c, row_number() over (order by count(*) desc, unnest(tags)) as rn from stdin group by unnest(tags) order by t", "same"),

    # --- row_number() written wrong.
    ("row-number-without-over", R, "select id, row_number() as rn from stdin", "error", "sql-syntax"),
    ("row-number-without-over-in-where", R, "select id from stdin where row_number() = 1", "error", "sql-syntax"),
    ("row-number-with-an-argument", R, "select row_number(id) over () as rn from stdin", "error", "type-mismatch"),
    ("row-number-with-filter", R, "select row_number() filter (where id > 1) over () as rn from stdin", "error", "sql-syntax"),
    ("row-number-ignore-nulls", R, "select row_number() over (order by id) ignore nulls from stdin", "error", "sql-syntax"),
    ("over-without-parentheses", R, "select row_number() over from stdin", "error", "sql-syntax"),
    ("over-partition-without-by", R, "select row_number() over (partition wf) as rn from stdin", "error", "sql-syntax"),
    ("over-order-by-nothing", R, "select row_number() over (order by) as rn from stdin", "error", "sql-syntax"),
    ("over-partition-by-nothing", R, "select row_number() over (partition by) as rn from stdin", "error", "sql-syntax"),
    ("over-order-by-before-partition-by", R, "select row_number() over (order by id partition by wf) as rn from stdin", "error", "sql-syntax"),
    ("over-a-column-alone-names-a-window", R, "select row_number() over (id) as rn from stdin", "error", "sql-syntax"),
    ("over-unknown-column", R, "select row_number() over (order by nope) as rn from stdin", "error", "column-not-found"),
    ("over-after-a-function-of-a-row", R, "select upper(wf) over () as u from stdin", "error", "sql-syntax"),
    ("over-after-an-unknown-function", R, "select nope() over () as u from stdin", "error", "function-not-found"),
    ("over-after-coalesce", R, "select coalesce(id, 1) over () as u from stdin", "error", "sql-syntax"),

    # --- QUALIFY.
    ("qualify-the-latest-of-each-group", R, "select id, wf from stdin qualify %s = 1 order by id" % LATEST, "same"),
    ("qualify-the-latest-two-of-each-group", R, "select id, wf from stdin qualify %s <= 2 order by id" % LATEST, "same"),
    ("qualify-rows-of-equal-rank-keep-the-first-of-the-input", R, "select id, wf from stdin qualify row_number() over (partition by wf order by ts desc) = 1 order by id", "same"),
    ("qualify-by-an-alias", R, "select id, %s as rn from stdin qualify rn = 1 order by id" % LATEST, "same"),
    ("qualify-by-an-alias-beside-star", R, "select *, %s as rn from stdin qualify rn = 1 order by id" % LATEST, "same"),
    ("qualify-after-where", R, "select id from stdin where status = 'ok' qualify %s = 1 order by id" % LATEST, "same"),
    ("qualify-with-the-condition-of-where", R, "select id from stdin qualify %s = 1 and status = 'ok' order by id" % LATEST, "same"),
    ("qualify-or", R, "select id from stdin qualify row_number() over (order by id) = 1 or status = 'fail' order by id", "same"),
    ("qualify-not", R, "select id from stdin qualify not (row_number() over (order by id) > 2) order by id", "same"),
    ("qualify-in", R, "select id from stdin qualify row_number() over (order by id) in (1, 3) order by id", "same"),
    ("qualify-before-limit", R, "select id from stdin qualify %s <= 2 order by id limit 3" % LATEST, "same"),
    ("qualify-before-distinct", R, "select distinct wf from stdin qualify %s = 2 order by wf" % LATEST, "same"),
    ("qualify-before-distinct-on", R, "select distinct on (branch) branch, id from stdin qualify row_number() over (partition by wf order by id) = 2 order by branch, id", "same"),
    ("qualify-a-column-goes-before-an-alias", R, "select id, 1 as n, row_number() over (order by id) as r from stdin qualify n > 2 order by id", "same"),
    ("qualify-a-column-goes-before-the-alias-of-the-window", R, "select id, row_number() over (order by id) as n from stdin qualify n = 1 order by id", "same"),
    ("qualify-a-column-goes-before-an-alias-in-its-window", R, "select id, status as wf from stdin qualify row_number() over (partition by wf order by id) = 1 order by id", "same"),
    ("qualify-its-window-reads-an-alias", R, "select id, n as m from stdin qualify row_number() over (order by m desc nulls last, id) <= 2 order by id", "same"),
    ("qualify-window-in-the-select-list-alone", R, "select id, row_number() over (order by id) as rn from stdin qualify status = 'fail' order by id", "same"),
    ("qualify-null-drops-the-row", R, "select id from stdin qualify row_number() over (partition by wf order by id) = 1 and n <> 3 order by id", "same"),
    ("qualify-no-row", R, "select id from stdin qualify row_number() over (order by id) = 0", "same"),
    ("qualify-over-groups", R, "select wf, count(*) as c from stdin group by wf qualify row_number() over (order by count(*) desc, wf) = 1", "same"),
    ("qualify-after-having", R, "select wf, count(*) as c from stdin group by wf having count(*) > 1 qualify row_number() over (order by c desc, wf) <= 2 order by wf", "same"),
    ("qualify-before-unnest-of-the-select-list", R, "select id, unnest(tags) as t from stdin qualify row_number() over (order by id) <= 3 order by id, t", "same"),
    ("qualify-after-unnest-of-from", R, "select id, t from stdin, unnest(tags) as u(t) qualify row_number() over (partition by t order by id desc) = 1 order by t", "same"),
    ("qualify-in-a-query-of-from", R, "select count(*) as c from (select id from stdin qualify %s = 1)" % LATEST, "same"),
    ("qualify-in-a-query-of-with", R, "with last as (select id, wf from stdin qualify %s = 1) select wf, id from last order by id" % LATEST, "same"),
    ("qualify-in-a-query-after-in", R, "select id from stdin where id in (select id from stdin qualify %s = 1) order by id" % LATEST, "same"),
    ("qualify-in-a-query-over-the-list-of-a-row", R, "select id, exists (select 1 from unnest(tags) as u(t) qualify row_number() over (order by t) = 2) as two from stdin order by id", "same"),
    ("qualify-without-order-by-keeps-the-order-of-the-input", R, "select id, wf from stdin qualify %s = 1" % LATEST, "order", [[2, "build"], [4, "lint"], [5, None]]),
    ("qualify-one-row", ONE, "select id from stdin qualify row_number() over (partition by wf order by n) = 1", "same"),
    ("qualify-without-a-window", R, "select id from stdin qualify id > 5", "error", "sql-syntax"),
    ("qualify-true-without-a-window", R, "select id from stdin qualify true", "error", "sql-syntax"),
    ("qualify-an-aggregate-without-a-window", R, "select wf, count(*) as c from stdin group by wf qualify c > 2", "error", "sql-syntax"),
    ("qualify-unknown-alias", R, "select id from stdin qualify rn = 1", "error", "column-not-found"),
    ("qualify-an-unnest-of-the-select-list", R, "select id, unnest(tags) as t, row_number() over () as rn from stdin qualify t = 'a'", "error", "sql-syntax"),
    ("qualify-with-group-by-all", R, "select wf, count(*) as c from stdin group by all qualify row_number() over (order by wf) = 1", "error", "sql-syntax"),
    ("qualify-after-order-by", R, "select id from stdin order by id qualify row_number() over (order by id) = 1", "error", "sql-syntax"),
    ("qualify-before-where", R, "select id from stdin qualify row_number() over (order by id) = 1 where id > 1", "error", "sql-syntax"),
    ("qualify-before-having", R, "select wf from stdin group by wf qualify row_number() over (order by wf) = 1 having count(*) > 1", "error", "sql-syntax"),
    ("qualify-after-limit", R, "select id from stdin limit 2 qualify row_number() over (order by id) = 1", "error", "sql-syntax"),
    ("qualify-twice", R, "select id from stdin qualify row_number() over (order by id) = 1 qualify id = 1", "error", "sql-syntax"),
    ("qualify-nothing", R, "select id from stdin qualify", "error", "sql-syntax"),

    # --- The rows are a list inside one object.
    ("latest-of-each-name-distinct-on-after-unnest-of-from", NESTED, "select distinct on (r.name) r.name, r.result from stdin, unnest(runs) as t(r) order by r.name, r.ts desc", "same"),
    ("latest-of-each-name-qualify-over-unnest-of-a-select-list", NESTED, "select r.name, r.result from (select unnest(runs) as r from stdin) qualify row_number() over (partition by r.name order by r.ts desc) = 1 order by r.name", "same"),
    ("latest-of-each-name-qualify-over-the-fields-of-an-element", NESTED, "select name, result from (select r.* from stdin, unnest(runs) as t(r)) qualify row_number() over (partition by name order by ts desc) = 1 order by name", "same"),
    ("latest-of-each-name-in-a-place", NESTED, "select name, result from stdin.runs qualify row_number() over (partition by name order by ts desc) = 1 order by name", "place"),
    ("latest-of-each-name-distinct-on-in-a-place", NESTED, "select distinct on (name) name, result from stdin.runs order by name, ts desc", "place"),

    # --- What stays out: a named window, a frame, every other function.
    ("named-window-stays-unsupported", R, "select id, row_number() over w as rn from stdin window w as (partition by wf order by id) order by id", "never"),
    ("named-window-in-parentheses-stays-unsupported", R, "select id, row_number() over (w order by id desc) as rn from stdin window w as (partition by wf) order by id", "never"),
    ("named-window-in-qualify-stays-unsupported", R, "select id from stdin window w as (partition by wf order by id) qualify row_number() over w = 1 order by id", "never"),
    ("window-clause-that-no-call-reads-stays-unsupported", R, "select id from stdin window w as (order by id) order by id", "never"),
    ("named-window-that-is-not-defined", R, "select row_number() over w as rn from stdin", "error", "sql-syntax"),
    ("frame-rows-between-stays-unsupported", R, "select id, row_number() over (order by id rows between unbounded preceding and current row) as rn from stdin order by id", "never"),
    ("frame-rows-preceding-stays-unsupported", R, "select id, row_number() over (partition by wf order by id rows 1 preceding) as rn from stdin order by id", "never"),
    ("frame-range-stays-unsupported", R, "select id, row_number() over (order by id range between unbounded preceding and unbounded following) as rn from stdin order by id", "never"),
    ("frame-groups-stays-unsupported", R, "select id, row_number() over (order by id groups between 1 preceding and 1 following) as rn from stdin order by id", "never"),
    ("frame-exclude-stays-unsupported", R, "select id, row_number() over (order by id rows between unbounded preceding and current row exclude current row) as rn from stdin order by id", "never"),
    ("rank-stays-unsupported", R, "select id, rank() over (partition by wf order by ts desc) as r from stdin order by id", "never"),
    ("dense-rank-stays-unsupported", R, "select id, dense_rank() over (order by n desc nulls last) as r from stdin order by id", "never"),
    ("lag-stays-unsupported", R, "select id, lag(id) over (partition by wf order by id) as before from stdin order by id", "never"),
    ("lead-stays-unsupported", R, "select id, lead(id) over (partition by wf order by id) as after from stdin order by id", "never"),
    ("first-value-stays-unsupported", R, "select id, first_value(id) over (partition by wf order by id desc) as f from stdin order by id", "never"),
    ("last-value-stays-unsupported", R, "select id, last_value(id) over (partition by wf order by id) as l from stdin order by id", "never"),
    ("nth-value-stays-unsupported", R, "select id, nth_value(id, 2) over (partition by wf order by id) as x from stdin order by id", "never"),
    ("ntile-stays-unsupported", R, "select id, ntile(2) over (order by id) as half from stdin order by id", "never"),
    ("percent-rank-stays-unsupported", R, "select id, percent_rank() over (order by id) as p from stdin order by id", "never"),
    ("cume-dist-stays-unsupported", R, "select id, cume_dist() over (order by id) as p from stdin order by id", "never"),
    ("count-over-stays-unsupported", R, "select id, count(*) over (partition by wf) as c from stdin order by id", "never"),
    ("count-over-all-rows-stays-unsupported", R, "select id, count(*) over () as c from stdin order by id", "never"),
    ("sum-over-stays-unsupported", R, "select id, sum(n) over (partition by wf order by id) as s from stdin order by id", "never"),
    ("max-over-stays-unsupported", R, "select id, max(ts) over (partition by wf) as last from stdin order by id", "never"),
    ("list-over-stays-unsupported", R, "select id, list(id) over (partition by wf order by id) as l from stdin order by id", "never"),
    ("string-agg-over-stays-unsupported", R, "select id, string_agg(status, ',') over (partition by wf order by id) as s from stdin order by id", "never"),
    ("arg-max-over-stays-unsupported", R, "select id, arg_max(id, ts) over (partition by wf) as last from stdin order by id", "never"),
    ("qualify-rank-stays-unsupported", R, "select id from stdin qualify rank() over (partition by wf order by ts desc) = 1 order by id", "never"),
    ("qualify-max-over-stays-unsupported", R, "select id from stdin qualify ts = max(ts) over (partition by wf) order by id", "never"),
    ("row-number-in-a-lambda-stays-unsupported", R, "select id, list_transform(tags, lambda x: row_number() over ()) as l from stdin order by id", "never"),

    # --- A conversion that fails: DISTINCT ON.
    ("distinct-on-computes-the-select-list-for-every-row", TEXTS, "select distinct on (g) g, v::int as n from stdin order by g, id", "error", "conversion"),
    ("distinct-on-sorts-every-row", TEXTS, "select distinct on (g) g, id from stdin order by g, v::int", "error", "conversion"),
    ("distinct-on-a-key-that-fails", TEXTS, "select distinct on (v::int) id from stdin", "error", "conversion"),
    ("distinct-on-where-drops-the-row-first", TEXTS, "select distinct on (g) g, v::int as n from stdin where id <> 2 order by g, id", "same"),
    ("distinct-on-column-that-the-query-around-does-not-read", TEXTS, "select g, id from (select distinct on (g) g, id, v::int as n from stdin order by g, id) order by g", "same"),
    ("distinct-on-where-of-the-query-around-comes-after", TEXTS, "select g, id from (select distinct on (g) g, id, v from stdin order by g, id) where v::int > 5 order by g", "same"),
    ("distinct-on-where-of-the-query-around-on-a-key-comes-after", TEXTS, "select g, n from (select distinct on (g) g, v::int as n from stdin order by g, id) where g = 'b'", "error", "conversion"),
    ("distinct-on-where-of-the-query-around-sees-the-row-that-stays", TEXTS, "select g, id from (select distinct on (g) g, id from stdin order by g, id) where id > 1 order by g", "same"),

    # --- A conversion that fails: the window.
    ("row-number-order-by-a-conversion-that-fails", TEXTS, "select id, row_number() over (order by v::int) as rn from stdin", "error", "conversion"),
    ("row-number-partition-by-a-conversion-that-fails", TEXTS, "select id, row_number() over (partition by v::int) as rn from stdin", "error", "conversion"),
    ("row-number-where-drops-the-row-first", TEXTS, "select id, row_number() over (order by v::int, id) as rn from stdin where id <> 2 order by id", "same"),
    ("row-number-try-cast", TEXTS, "select id, row_number() over (order by try_cast(v as int), id) as rn from stdin order by id", "same"),
    ("row-number-where-false", TEXTS, "select id, row_number() over (order by v::int) as rn from stdin where false", "same"),
    ("row-number-limit-zero", TEXTS, "select id, row_number() over (order by v::int) as rn from stdin limit 0", "same"),
    ("row-number-that-the-query-around-does-not-read", TEXTS, "select id from (select id, row_number() over (order by v::int) as rn from stdin) order by id", "same"),
    ("row-number-that-count-star-around-does-not-read", TEXTS, "select count(*) as c from (select id, row_number() over (order by v::int) as rn from stdin)", "same"),
    ("qualify-computes-the-select-list-for-the-rows-it-keeps", TEXTS, "select id, v::int as n from stdin qualify row_number() over (order by id) = 3", "same"),
    ("qualify-by-an-alias-computes-the-select-list-for-the-rows-it-keeps", TEXTS, "select id, row_number() over (order by id) as rn, v::int as n from stdin qualify rn = 1", "same"),
    ("qualify-keeps-a-row-whose-select-list-fails", TEXTS, "select id, v::int as n from stdin qualify row_number() over (order by id) = 2", "error", "conversion"),

    # --- A conversion that fails in a side of the AND of QUALIFY (D-029).
    ("qualify-and-window-first-drops-the-row-before-the-conversion", TEXTS, "select id from stdin qualify row_number() over (order by id) = 1 and v::int > 1000", "same"),
    ("qualify-and-conversion-first-of-a-row-that-the-window-drops", TEXTS, "select id from stdin qualify v::int > 1000 and row_number() over (order by id) = 1", "differs", "D-029", ["id"], []),
    ("qualify-and-window-first-keeps-one-row", TEXTS, "select id from stdin qualify row_number() over (order by id) = 3 and v::int > 1000", "same"),
    ("qualify-and-conversion-first-keeps-one-row", TEXTS, "select id from stdin qualify v::int > 1000 and row_number() over (order by id) = 3", "differs", "D-029", ["id"], [[3]]),
    ("qualify-and-window-first-not-equal", TEXTS, "select id from stdin qualify row_number() over (order by id) <> 2 and v::int > 1000 order by id", "same"),
    ("qualify-and-conversion-first-not-equal", TEXTS, "select id from stdin qualify v::int > 1000 and row_number() over (order by id) <> 2 order by id", "differs", "D-029", ["id"], [[3], [5]]),
    ("qualify-and-three-sides-conversion-last", TEXTS, "select id from stdin qualify g = 'b' and row_number() over (order by id) > 0 and v::int > 5 order by id", "same"),
    ("qualify-and-three-sides-conversion-first", TEXTS, "select id from stdin qualify v::int > 5 and g = 'b' and row_number() over (order by id) > 0 order by id", "differs", "D-029", ["id"], [[3], [4]]),
    ("qualify-and-conversion-of-a-row-that-the-window-keeps", TEXTS, "select id from stdin qualify row_number() over (order by id) = 2 and v::int > 1000", "error", "conversion"),
    ("qualify-and-conversion-first-of-a-row-that-the-window-keeps", TEXTS, "select id from stdin qualify v::int > 1000 and row_number() over (order by id) = 2", "error", "conversion"),
    ("qualify-or-computes-the-conversion", TEXTS, "select id from stdin qualify row_number() over (order by id) = 1 or v::int > 1000", "error", "conversion"),
    ("qualify-and-a-constant-that-is-false", TEXTS, "select id from stdin qualify row_number() over (order by v::int) = 1 and 1 = 2", "same"),

    # --- A side that reads only what every window is partitioned by is tested before the window.
    ("qualify-side-on-the-partition-key-is-tested-first", TEXTS, "select id from stdin qualify %s = 1 and g = 'b'" % BY_G, "same"),
    ("qualify-side-on-the-partition-key-written-first", TEXTS, "select id from stdin qualify g = 'b' and %s = 1" % BY_G, "same"),
    ("qualify-function-of-the-partition-key-is-tested-first", TEXTS, "select id from stdin qualify %s = 1 and upper(g) = 'B'" % BY_G, "same"),
    ("qualify-side-on-one-of-two-partition-keys-is-tested-first", TEXTS, "select id from stdin qualify row_number() over (partition by g, id order by v::int) = 1 and g = 'b' order by id", "same"),
    ("qualify-side-on-a-partition-that-is-no-column-comes-after", TEXTS, "select id from stdin qualify row_number() over (partition by upper(g) order by v::int) = 1 and upper(g) = 'B'", "error", "conversion"),
    ("qualify-side-on-the-key-of-one-of-two-windows-comes-after", TEXTS, "select id from stdin qualify %s = 1 and row_number() over (partition by id order by id) = 1 and g = 'b'" % BY_G, "error", "conversion"),
    ("qualify-side-on-a-column-without-partition-comes-after", TEXTS, "select id from stdin qualify row_number() over (order by v::int) = 1 and g = 'b'", "error", "conversion"),
    ("where-around-on-the-partition-key-is-tested-first", TEXTS, "select id, rn from (select id, g, %s as rn from stdin) where g = 'b' order by id" % BY_G, "same"),
    ("where-around-on-an-alias-of-the-partition-key-is-tested-first", TEXTS, "select id, rn from (select id, g as h, %s as rn from stdin) where h = 'b' order by id" % BY_G, "same"),
    ("where-around-or-on-the-partition-key-is-tested-first", TEXTS, "select id, rn from (select id, g, %s as rn from stdin) where g = 'b' or g = 'c' order by id" % BY_G, "same"),
    ("where-around-in-on-the-partition-key-is-tested-first", TEXTS, "select id, rn from (select id, g, %s as rn from stdin) where g in ('b', 'c') order by id" % BY_G, "same"),
    ("where-around-like-on-the-partition-key-is-tested-first", TEXTS, "select id, rn from (select id, g, %s as rn from stdin) where g like 'b%%' order by id" % BY_G, "same"),
    ("where-around-on-the-partition-key-and-on-the-number", TEXTS, "select id, rn from (select id, g, %s as rn from stdin) where g = 'b' and rn = 1" % BY_G, "same"),
    ("where-around-on-the-key-of-both-windows-is-tested-first", TEXTS, "select id, rn, r2 from (select id, g, %s as rn, row_number() over (partition by g, id) as r2 from stdin) where g = 'b' order by id" % BY_G, "same"),
    ("where-around-on-the-key-of-one-of-two-windows-comes-after", TEXTS, "select id, rn, r2 from (select id, g, %s as rn, row_number() over (partition by id) as r2 from stdin) where g = 'b' order by id" % BY_G, "error", "conversion"),
    ("where-around-on-the-key-of-one-of-two-windows-of-which-one-is-not-read", TEXTS, "select id, rn from (select id, g, %s as rn, row_number() over (partition by id) as r2 from stdin) where g = 'b' order by id" % BY_G, "error", "conversion"),
    ("where-around-on-a-partition-that-is-no-column-comes-after", TEXTS, "select id, rn from (select id, upper(g) as h, row_number() over (partition by upper(g) order by v::int) as rn from stdin) where h = 'B' order by id", "error", "conversion"),
    ("where-around-on-a-column-without-partition-comes-after", TEXTS, "select id, rn from (select id, g, row_number() over (order by v::int) as rn from stdin) where g = 'b'", "error", "conversion"),
    ("where-around-on-another-column-comes-after-the-window", TEXTS, "select id, rn from (select id, g, row_number() over (partition by g order by id) as rn from stdin) where id > 2 order by id", "same"),
    ("where-around-on-the-number-comes-before-the-select-list", TEXTS, "select id, n from (select id, v::int as n, row_number() over (partition by g order by id) as rn from stdin) where rn = 1 order by id", "same"),
    ("where-around-and-the-number-first", TEXTS, "select id from (select id, v, row_number() over (order by id) as rn from stdin) where rn = 3 and v::int > 1000", "same"),
    ("where-around-and-the-conversion-first", TEXTS, "select id from (select id, v, row_number() over (order by id) as rn from stdin) where v::int > 1000 and rn = 3", "same"),
    ("where-around-and-the-conversion-first-of-a-row-that-the-number-drops", TEXTS, "select id from (select id, v, row_number() over (order by id) as rn from stdin) where v::int > 1000 and rn = 1", "same"),
    ("where-around-a-qualify-drops-the-row-before-its-select-list", TEXTS, "select id, n from (select id, g, v::int as n from stdin qualify row_number() over (partition by g order by id) = 2) where g = 'b'", "same"),
    ("qualify-in-a-query-of-from-keeps-a-row-whose-select-list-fails", TEXTS, "select id, n from (select id, g, v::int as n from stdin qualify row_number() over (partition by g order by id) = 2) order by id", "error", "conversion"),

    # --- A column that mixes types (D-013), a column of nulls, numbers in texts.
    ("row-number-partition-by-a-column-that-mixes-types", TEXTS, "select id, row_number() over (partition by k order by id) as rn from stdin order by id", "differs", "D-013", ["id", "rn"], [[1, 1], [2, 1], [3, 2], [4, 1], [5, 1], [6, 2]]),
    ("row-number-order-by-a-column-that-mixes-types", TEXTS, "select id, row_number() over (order by k, id) as rn from stdin order by id", "differs", "D-013", ["id", "rn"], [[1, 2], [2, 4], [3, 3], [4, 1], [5, 6], [6, 5]]),
    ("qualify-partition-by-a-column-that-mixes-types", TEXTS, "select id from stdin qualify row_number() over (partition by k order by id) = 1 order by id", "differs", "D-013", ["id"], [[1], [2], [4], [5]]),
    ("distinct-on-a-column-that-mixes-types", TEXTS, "select distinct on (k) id from stdin order by id", "differs", "D-013", ["id"], [[1], [2], [4], [5]]),
    ("row-number-over-a-column-of-nulls", TEXTS, "select id, row_number() over (partition by z order by z, id desc) as rn from stdin order by id", "same"),
    ("qualify-a-column-of-nulls", TEXTS, "select id from stdin qualify z and row_number() over () = 1", "same"),
    ("distinct-on-a-column-of-nulls", TEXTS, "select distinct on (z) id from stdin order by id", "same"),
    ("row-number-order-by-numbers-in-texts", TEXTS, "select id, row_number() over (order by v desc, id) as rn from stdin order by id", "same"),
    ("distinct-on-order-by-numbers-in-texts", TEXTS, "select distinct on (g) g, v from stdin order by g, v desc", "same"),
]


def views(source):
    """Returns the arguments of DuckDB that make the view stdin of source, and its path."""
    if isinstance(source, str):
        path = os.path.join(ROOT, "testdata", source)
        with open(path) as f:
            value = json.load(f)
    else:
        value = source
        path = os.path.join(TMP, "input.json")
        with open(path, "w") as f:
            json.dump(value, f)
    args = [DUCKDB, "-no-init", "-json", "-cmd", "set autoinstall_known_extensions=false", "-cmd", "set TimeZone='Asia/Tokyo'"]
    args += ["-cmd", "create view stdin as select * from read_json('%s', %s)" % (path, READER)]
    if isinstance(value, dict):
        args += ["-cmd", "create schema stdin"]
        for key, rows in value.items():
            if not isinstance(rows, list):
                continue
            part = os.path.join(TMP, "place-%s.json" % key)
            with open(part, "w") as f:
                json.dump(rows, f)
            args += ["-cmd", 'create view stdin."%s" as select * from read_json(\'%s\', %s)' % (key, part, READER)]
    return args, path


def duckdb(source, sql):
    """Returns (columns, rows, error) of sql over source on DuckDB."""
    args, _ = views(source)
    done = subprocess.run(args + ["-c", sql], capture_output=True, text=True)
    if done.returncode != 0 or done.stderr.strip():
        return None, None, done.stderr.strip().split("\n")[0]
    out = done.stdout.strip()
    if out in ("", "[]"):
        described = subprocess.run(args + ["-c", "describe " + sql], capture_output=True, text=True)
        return [c["column_name"] for c in json.loads(described.stdout)], [], None
    rows = json.loads(out, object_pairs_hook=lambda pairs: pairs)
    return [name for name, _ in rows[0]], [[v for _, v in row] for row in rows], None


def quern(source, sql):
    """Returns the kind of the error of quern today, or "" if it runs."""
    _, path = views(source)
    with open(path) as f:
        done = subprocess.run([QUERN, "--json", sql], stdin=f, capture_output=True, text=True, env=dict(os.environ, TZ="Asia/Tokyo"))
    for line in done.stderr.split("\n"):
        if line.startswith('{"error"'):
            return json.loads(line)["error"]["kind"]
    if done.returncode != 0:
        sys.exit("quern broke on %s: %s" % (sql, done.stderr))
    return ""


def cell(v):
    return json.dumps(v, ensure_ascii=False, separators=(", ", ": "))


def table(columns, rows):
    return '{"columns": [%s], "rows": [%s]}' % (
        ", ".join(cell(c) for c in columns),
        ", ".join("[" + ", ".join(cell(v) for v in row) + "]" for row in rows))


def main():
    out, answers, names = [], [], set()
    for name, source, sql, mode, *rest in CASES:
        if name in names:
            sys.exit("two cases are called " + name)
        names.add(name)
        columns, rows, err = duckdb(source, sql)
        today = quern(source, sql)
        keys = ['"name": ' + cell(name)]
        if isinstance(source, str):
            keys.append('"input": ' + cell(source))
        elif isinstance(source, list):
            keys.append('"input": [' + ", ".join(json.dumps(row) for row in source) + "]")
        else:
            keys.append('"input": ' + json.dumps(source))
        keys.append('"sql": ' + cell(sql))
        if mode == "today" or mode == "error" and today == rest[0]:
            if mode == "today" and today:
                sys.exit("%s: quern stops today with %s" % (name, today))
            keys.append('"expect": "same"')
            shown = mode if mode == "today" else "error " + rest[0] + ", today too"
        else:
            if today != "unsupported-syntax":
                sys.exit("%s: quern does not stop with unsupported-syntax today: %s" % (name, today or "it runs"))
            keys.append('"expect": "unsupported"')
            shown = " ".join([mode] + [str(r) for r in rest[:1] if isinstance(r, str)])
        if mode in ("same", "never", "today"):
            if err:
                sys.exit("%s: DuckDB refuses it: %s" % (name, err))
        elif mode == "error":
            if not err:
                sys.exit("%s: DuckDB runs it: %s" % (name, rows))
            keys.append('"error": ' + cell(rest[0]))
        elif mode == "place":
            if err:
                sys.exit("%s: DuckDB refuses it: %s" % (name, err))
            keys.append('"then": "differs: D-023"')
            keys.append('"returns": ' + table(columns, rows))
        elif mode == "order":
            if err:
                sys.exit("%s: DuckDB refuses it: %s" % (name, err))
            if sorted(map(cell, rows)) != sorted(map(cell, rest[0])):
                sys.exit("%s: DuckDB has other rows: %s" % (name, rows))
            keys.append('"then": "differs: D-007"')
            keys.append('"returns": ' + table(columns, rest[0]))
        elif mode == "differs":
            if not err and rows == rest[2]:
                sys.exit("%s: DuckDB gives these rows too" % name)
            keys.append('"then": "differs: %s"' % rest[0])
            keys.append('"returns": ' + table(rest[1], rest[2]))
        else:
            sys.exit("%s: the mode %s is not known" % (name, mode))
        out.append("  {\n    " + ",\n    ".join(keys) + "\n  }")
        said = err if err else json.dumps([dict(zip(columns, row)) if len(set(columns)) == len(columns) else row for row in rows], ensure_ascii=False)
        if not err and len(set(columns)) != len(columns):
            said = "columns " + ", ".join(columns) + ": " + said
        answers.append("%s [%s]\n  SQL    %s\n  DuckDB %s\n" % (name, shown, sql, said))
    with open(os.path.join(ROOT, "testdata", "parity", "window.json"), "w") as f:
        f.write("[\n" + ",\n".join(out) + "\n]\n")
    with open(os.path.join(HERE, "answers.txt"), "w") as f:
        f.write("\n".join(answers))
    print(len(out), "cases")


main()
