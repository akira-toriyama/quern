"""Makes testdata/parity/scalar-subquery.json and testdata/parity/union.json:
the draft cases of a query in the place of a value that reads no column of the
query around it, and of UNION.

A draft for whoever builds the two. It is not for main: take the cases, and
leave this folder on its branch.

Each case is run on the pinned DuckDB first. What DuckDB says decides the keys
of the case, and is written to answers.txt beside this file, with the types of
the columns. From the root of the checkout:

    python3 -I draft/one-query/gen.py . "$(sh scripts/duckdb.sh)"
    go test -count=1 -tags parity ./test/parity -run 'TestParity/(scalar-subquery|union)'
"""

import json
import os
import subprocess
import sys
import tempfile

ROOT, DUCKDB = sys.argv[1], sys.argv[2]
HERE = os.path.dirname(os.path.abspath(__file__))
TMP = tempfile.mkdtemp()
READER = "sample_size=-1, field_appearance_threshold=0, map_inference_threshold=-1, maximum_object_size=1073741824"

T = "parity/inputs/tasks.json"
H = "parity/inputs/hosts.json"
N = "parity/inputs/numbers-past-64-bits.json"
# Columns that mix types (p, q), texts that are numbers (t), a column that is
# null in every row (z), decimal numbers (f) and dates (d).
M = [
    {"id": 1, "p": 8080, "q": "8080", "t": "5", "z": None, "f": 1.0, "d": "2026-12-16"},
    {"id": 2, "p": "web", "q": 443, "t": "x", "z": None, "f": 2.5, "d": "2026-12-17"},
    {"id": 3, "p": 1, "q": 1.0, "t": "7", "z": None, "f": 3.0, "d": None},
    {"id": 4, "p": True, "q": "true", "t": None, "z": None, "f": None, "d": "2026-12-16"},
    {"id": 5, "p": None, "q": None, "t": "5", "z": None, "f": 1.0, "d": "2026-12-16"},
]
E = []

TOP = "(select max(priority) from stdin)"
# It fails: port is 'web' in the second row of hosts.json.
FAILS = "(select max(port::int) from stdin)"
# One column of hosts.json fails in one branch of a union.
PORTS = "(select id, port::int as p from stdin union all select id, 0 from stdin)"
BOTH = "select id, priority from stdin union all select lane, value from stdin "
BIG = 10000000000000000000000000000000000000

# (name, input, sql, mode, ...). The modes:
#   same            DuckDB runs it, and quern is to give the same.
#   never           DuckDB runs it, and quern is to stay at unsupported-syntax.
#   error <kind>    DuckDB refuses it, and quern is to refuse it with the kind.
#   order <rows>    the order without ORDER BY (D-007): "returns" is written here.
#   differs <id> <columns> <rows>
#                   a listed difference that is proposed: "returns" is written here.
#   ahead <id> <sql>
#                   a listed difference that is proposed: DuckDB stops, and quern is
#                   to give what DuckDB gives for the other SQL, which is "duckdb".
#   open <n>        the candidate n of the survey is not decided. DuckDB runs it,
#                   and the case says no more than that quern stops today.
#   note <n>        as open, but DuckDB refuses it, so a case cannot say it yet:
#                   the answer is in answers.txt alone.
#   aside <why>     DuckDB runs it, and quern stops today with another kind than
#                   unsupported-syntax, so a case cannot say "unsupported": the
#                   answer is in answers.txt alone.
SCALAR = [
    # Where it stands.
    ("where-equals-the-largest", T, "select id from stdin where priority = " + TOP, "same"),
    ("share-of-all-rows", T, "select lane, count(*) * 100.0 / (select count(*) from stdin) as pct from stdin group by lane order by lane", "same"),
    ("share-of-all-rows-rounded", T, "select lane, round(count(*) * 100.0 / (select count(*) from stdin), 1) as pct from stdin group by lane order by lane", "same"),
    ("item-of-the-select-list", T, "select id, " + TOP + " as top from stdin", "same"),
    ("item-beside-an-aggregate", T, "select " + TOP + " as m, count(*) as c from stdin", "same"),
    ("item-beside-a-group", T, "select lane, " + TOP + " as m from stdin group by lane order by lane", "same"),
    ("added-to-an-aggregate", T, "select lane, max(value) + " + TOP + " as m from stdin group by lane order by lane", "same"),
    ("difference-from-the-smallest", T, "select id, priority - (select min(priority) from stdin) as more from stdin order by id", "same"),
    ("in-having", T, "select lane, count(*) as c from stdin group by lane having count(*) = (select count(*) from stdin where done)", "same"),
    ("in-order-by", T, "select id from stdin order by priority = " + TOP + " desc, id desc", "same"),
    ("in-group-by", T, "select count(*) as c from stdin group by priority = " + TOP + " order by c", "same"),
    ("inside-an-aggregate", T, "select sum(" + TOP + ") as s, max((select min(priority) from stdin)) as m from stdin", "same"),
    ("in-the-filter-of-an-aggregate", T, "select count(*) filter (where priority = " + TOP + ") as c from stdin", "same"),
    ("in-a-list-after-in", T, "select id from stdin where priority in (" + TOP + ", (select min(priority) from stdin)) order by id", "same"),
    ("in-between", T, "select id from stdin where priority between (select min(priority) from stdin) and 40 order by id", "same"),
    ("in-coalesce", T, "select id, coalesce(value, (select max(value) from stdin)) as v from stdin order by id", "same"),
    ("in-case", T, "select id, case when id = 'a' then " + TOP + " end as m from stdin order by id", "same"),
    ("condition-that-is-a-query-alone", T, "select id from stdin where (select count(*) from stdin) > 3 order by id", "same"),
    ("two-queries-in-one-condition", T, "select id from stdin where priority < " + TOP + " and priority > (select min(priority) from stdin) order by id", "same"),
    ("the-same-query-twice", T, "select (select count(*) from stdin) as a, (select count(*) from stdin) as b from stdin limit 1", "same"),
    ("not-equal", T, "select id from stdin where priority <> " + TOP + " order by id", "same"),
    ("is-distinct-from", T, "select id from stdin where lane is distinct from (select lane from stdin where id = 'b') order by id", "same"),
    ("a-query-inside-the-query", T, "select id from stdin where priority = (select max(priority) from stdin where lane = (select lane from stdin where id = 'b')) order by id", "same"),
    ("over-a-query-in-from", T, "select id from stdin where priority = (select max(p) from (select priority as p from stdin where lane = 'done') as t) order by id", "same"),
    ("reads-a-query-of-with-of-the-query-around-it", T, "with m as (select max(priority) as p from stdin) select id from stdin where priority = (select p from m)", "same"),
    ("with-inside", T, "select id from stdin where priority = (with m as (select max(priority) as p from stdin) select p from m)", "same"),
    ("inside-a-query-in-from", T, "select id from (select id, priority = " + TOP + " as top from stdin) as t where top", "same"),
    ("inside-a-query-of-with", T, "with t as (select id, " + TOP + " as top from stdin) select id, top from t order by id", "same"),
    ("beside-an-unnest-of-from", T, "select id, l from stdin, unnest(labels) as t(l) where priority = " + TOP + " order by l", "same"),
    ("beside-an-unnest-of-the-select-list", T, "select id, unnest(labels) as l, (select count(*) from stdin) as n from stdin order by id, l", "same"),
    ("beside-a-query-over-the-lists-of-the-row", T, "select id, (select count(*) from unnest(labels) as t(l)) as own, (select count(*) from stdin) as every from stdin order by id", "same"),
    ("in-both-queries-of-a-union", H, "select id from stdin where id = (select max(id) from stdin) union all select id from stdin where id = (select min(id) from stdin)", "order", [[3], [1]]),

    # The query inside.
    ("inside-order-by-and-limit-1", T, "select id, (select id from stdin order by priority desc, id limit 1) as top from stdin order by id", "same"),
    ("inside-limit-1-offset-1", T, "select id, (select id from stdin order by priority desc, id limit 1 offset 1) as next from stdin order by id", "same"),
    ("inside-distinct", T, "select id from stdin where lane = (select distinct lane from stdin where lane = 'done') order by id", "same"),
    ("inside-group-by-and-having", T, "select id from stdin where lane = (select lane from stdin group by lane having count(*) > 1) order by id", "same"),
    ("inside-an-unnest-of-its-own-table", T, "select id, (select count(*) from stdin, unnest(labels) as t(l)) as n from stdin order by id", "same"),
    ("inside-a-count-of-no-row", T, "select id, (select count(*) from stdin where lane = 'zz') as n from stdin order by id", "same"),
    ("inside-a-union", T, "select id, (select count(*) from (select id from stdin union all select id from stdin) as u) as n from stdin order by id", "same"),
    ("value-is-a-list", T, "select id, (select labels from stdin where id = 'a') as l from stdin order by id", "same"),
    ("value-is-a-list-of-every-row", T, "select id, (select list(id order by id) from stdin where done) as l from stdin order by id", "same"),

    # The name of the column without an alias is the text that DuckDB makes of the query.
    ("name-without-an-alias", T, "select " + TOP + " from stdin limit 1", "same"),
    ("name-with-a-condition", T, "select (select priority from stdin where lane = 'done' and id <> 'b') from stdin limit 1", "same"),
    ("name-of-an-expression-around-it", T, "select " + TOP + " + 1 from stdin limit 1", "same"),
    ("name-of-a-comparison", T, "select priority = " + TOP + " from stdin order by id", "same"),
    ("name-with-an-alias-inside", T, "select (select max(priority) as top from stdin) from stdin limit 1", "same"),
    ("name-with-an-alias-of-the-table", T, "select (select max(priority) from stdin b) from stdin limit 1", "same"),
    ("name-with-order-by-and-limit", T, "select (select priority from stdin order by priority desc, id limit 1 offset 1) from stdin limit 1", "same"),
    ("name-with-group-by-and-having", T, "select (select lane from stdin group by lane having count(*) > 1) from stdin limit 1", "same"),
    ("name-with-distinct", T, "select (select distinct lane from stdin where lane = 'done') from stdin limit 1", "same"),
    ("name-over-a-query-in-from", T, "select (select count(*) from (select id from stdin) t) from stdin limit 1", "same"),
    ("name-with-with-inside", T, "select (with m as (select max(priority) as p from stdin) select p from m) from stdin limit 1", "same"),
    ("name-with-a-union-inside", T, "select (select max(priority) from stdin union all select 1 from stdin where false) from stdin limit 1", "same"),

    # How many rows and columns it gives.
    ("two-rows-stop", T, "select id from stdin where priority = (select priority from stdin)", "error", "too-many-rows"),
    ("two-rows-stop-in-the-select-list", T, "select id, (select priority from stdin where lane = 'done') as p from stdin", "error", "too-many-rows"),
    ("two-rows-of-one-value-stop", T, "select id from stdin where lane = (select lane from stdin where lane = 'done')", "error", "too-many-rows"),
    ("limit-2-stops", T, "select id from stdin where priority = (select priority from stdin order by id limit 2)", "error", "too-many-rows"),
    ("no-row-is-null", T, "select id, (select priority from stdin where id = 'zz') as p from stdin order by id", "same"),
    ("no-row-equals-nothing", T, "select id from stdin where priority = (select priority from stdin where id = 'zz')", "same"),
    ("no-row-is-not-distinct-from-null", T, "select id from stdin where lane is not distinct from (select lane from stdin where id = 'zz')", "same"),
    ("no-row-beside-not-equal-finds-nothing", T, "select id from stdin where priority <> (select priority from stdin where id = 'zz')", "same"),
    ("no-row-in-a-list-after-not-in-finds-nothing", T, "select id from stdin where priority not in ((select priority from stdin where id = 'zz'), 7)", "same"),
    ("null-of-the-one-row-equals-nothing", T, "select id from stdin where lane = (select lane from stdin where id = 'd')", "same"),
    ("max-of-no-row-is-null", T, "select id from stdin where priority = (select max(priority) from stdin where lane = 'zz')", "same"),
    ("two-columns-stop", T, "select id from stdin where priority = (select priority, id from stdin where id = 'a')", "error", "sql-syntax"),
    ("star-stops", T, "select id from stdin where priority = (select * from stdin where id = 'a')", "error", "sql-syntax"),

    # Its type is that of its column, as of a column of a query in FROM: a text
    # in quotes inside is a VARCHAR, and no longer takes the type of the other side.
    ("text-of-a-query-equals-a-number", T, "select id from stdin where priority = (select '100' from stdin limit 1)", "same"),
    ("text-of-a-query-does-not-order-a-number", T, "select id from stdin where priority > (select '50' from stdin limit 1)", "error", "type-mismatch"),
    ("text-column-of-a-query-beside-a-number-stops", T, "select id from stdin where priority = (select max(id) from stdin)", "error", "conversion"),
    ("text-column-of-a-query-does-not-order-a-number", T, "select id from stdin where priority > (select max(id) from stdin)", "error", "type-mismatch"),
    ("text-of-a-query-equals-a-date", T, "select id from stdin where due = (select '2026-12-20' from stdin limit 1)", "same"),
    ("text-of-a-query-does-not-order-a-date", T, "select id from stdin where due > (select '2026-12-15' from stdin limit 1)", "error", "type-mismatch"),
    ("date-of-a-query-orders-a-date", T, "select id from stdin where due > (select min(due) from stdin) order by id", "same"),
    ("coalesce-of-a-number-and-a-text-of-a-query-stops", T, "select coalesce(priority, (select '7' from stdin limit 1)) as v from stdin", "error", "type-mismatch"),
    ("coalesce-of-a-text-and-a-text-of-a-query", T, "select id, coalesce(lane, (select 'none' from stdin limit 1)) as l from stdin order by id", "same"),
    ("coalesce-of-a-text-and-a-number-of-a-query-stops", T, "select coalesce(lane, " + TOP + ") as v from stdin", "error", "type-mismatch"),
    ("value-of-a-column-that-is-null-in-every-row", T, "select id from stdin where priority = (select max(closed) from stdin)", "same"),
    ("value-of-a-column-that-is-null-in-every-row-in-coalesce", T, "select id, coalesce((select max(closed) from stdin), priority) as v from stdin order by id", "same"),
    ("value-of-a-column-that-mixes-types", H, "select id from stdin where note = (select note from stdin where id = 2)", "same"),
    ("number-of-a-column-that-mixes-types-orders-a-number", H, "select id from stdin where id > (select note from stdin where id = 2)", "same"),
    ("text-of-a-column-that-mixes-types-beside-a-number-stops", H, "select id from stdin where id > (select note from stdin where id = 1)", "error", "conversion"),
    ("number-past-64-bits-equals-the-largest", N, "select id from stdin where n = (select max(n) from stdin)", "same"),
    ("number-past-64-bits-keeps-its-digits", N, "select id, (select max(n) from stdin) as m from stdin where id = 2", "differs", "D-011",
     ["id", "m"], [[2, BIG]]),

    # It is computed once, before the rows of the query around it, also where no
    # row needs it. Not where DuckDB computes nothing of the clause it stands in.
    ("computed-where-no-row-reaches-it", H, "select id from stdin where id > 100 and id = " + FAILS, "error", "conversion"),
    ("computed-where-no-row-reaches-it-on-the-left", H, "select id from stdin where id = " + FAILS + " and id > 100", "error", "conversion"),
    ("computed-for-no-row-in-the-select-list", H, "select id, " + FAILS + " as m from stdin where id > 100", "error", "conversion"),
    ("computed-beside-or", H, "select id from stdin where id = 1 or id = " + FAILS, "error", "conversion"),
    ("computed-in-a-coalesce-that-never-needs-it", H, "select coalesce(id, " + FAILS + ") as v from stdin", "error", "conversion"),
    ("computed-in-a-case-that-no-row-takes", H, "select id, case when id > 100 then " + FAILS + " end as m from stdin", "error", "conversion"),
    ("computed-for-no-group", H, "select zone, count(*) as c from stdin group by zone having count(*) > 100 and count(*) = " + FAILS, "error", "conversion"),
    ("computed-beside-an-aggregate-of-no-row", H, "select count(*) as c, " + FAILS + " as m from stdin where id > 100", "error", "conversion"),
    ("computed-in-order-by-of-no-row", H, "select id from stdin where id > 100 order by " + FAILS + ", id", "error", "conversion"),
    ("computed-in-a-column-that-is-read", H, "select id from (select id, " + FAILS + " as m from stdin) as t where m > 0", "error", "conversion"),
    ("two-rows-stop-where-no-row-reaches-it", H, "select id from stdin where id > 100 and id = (select id from stdin)", "error", "too-many-rows"),
    ("not-computed-below-where-false", H, "select id, " + FAILS + " as m from stdin where false", "same"),
    ("not-computed-beside-false-and", H, "select id from stdin where false and id = " + FAILS, "same"),
    ("not-computed-beside-true-or", H, "select id from stdin where true or id = " + FAILS + " order by id", "same"),
    ("not-computed-below-limit-0", H, "select id, " + FAILS + " as m from stdin limit 0", "same"),
    ("not-computed-in-order-by-below-limit-0", H, "select id from stdin order by " + FAILS + ", id limit 0", "same"),
    ("not-computed-in-a-case-when-false", H, "select id, case when false then " + FAILS + " end as m from stdin order by id", "same"),
    ("not-computed-in-a-column-that-is-not-read", H, "select id from (select id, " + FAILS + " as m from stdin) as t order by id", "same"),
    ("not-computed-in-a-column-that-count-star-does-not-read", H, "select count(*) as c from (select id, " + FAILS + " as m from stdin) as t", "same"),
    ("not-computed-in-a-query-of-with-that-is-not-read", H, "with t as (select " + FAILS + " as m from stdin) select id from stdin order by id", "same"),
    ("two-rows-do-not-stop-beside-true-or", H, "select id from stdin where true or id = (select id from stdin) order by id", "same"),
    ("two-rows-do-not-stop-below-where-false", H, "select id, (select id from stdin) as m from stdin where false", "same"),
    ("row-that-fails-beside-a-side-that-drops-it", H, "select id from stdin where id = 1 and port::int = (select max(id) from stdin)", "same"),
    ("limit-cuts-before-the-select-list-beside-it", H, "select port::int as p, (select max(id) from stdin) as m from stdin limit 1", "same"),
    ("limit-cuts-before-the-select-list-below-a-condition-with-it", H, "select port::int as p from stdin where id <= (select max(id) from stdin) limit 1", "same"),
    ("select-list-is-computed-for-the-rows-that-it-keeps", H, "select id, port::int as p from stdin where id = (select max(id) from stdin)", "same"),
    ("select-list-is-not-computed-where-it-keeps-no-row", H, "select id, port::int as p from stdin where (select count(*) from stdin) > 100", "same"),
    ("side-without-it-goes-into-a-query-in-from", H, "select id, p from (select id, port::int as p from stdin) as t where id = 1 and 0 < (select max(id) from stdin)", "same"),
    ("conversion-that-fails-compared-with-it-beside-a-side-that-drops-the-row", H, "select id from stdin where port::int > (select min(id) from stdin) and id = 1", "same"),
    # The candidate 7: DuckDB tests the sides of an AND without such a query
    # first, for every row, so a row that the side with the query drops stops it.
    ("side-with-it-drops-the-row-that-fails", H, "select id from stdin where id = (select max(id) from stdin) and port::int > 0", "ahead", "D-029",
     "select id from stdin where id = (select max(id) from stdin) and try_cast(port as int) > 0"),
    ("side-with-it-drops-the-row-that-fails-written-last", H, "select id from stdin where port::int > 0 and id = (select max(id) from stdin)", "ahead", "D-029",
     "select id from stdin where try_cast(port as int) > 0 and id = (select max(id) from stdin)"),
    ("side-that-is-it-alone-drops-the-row-that-fails", H, "select id from stdin where (select count(*) from stdin) > 100 and port::int > 0", "ahead", "D-029",
     "select id from stdin where (select count(*) from stdin) > 100 and try_cast(port as int) > 0"),
    ("side-with-it-drops-the-row-that-fails-in-a-query-in-from", H, "select id, p from (select id, port::int as p from stdin) as t where id = (select max(id) from stdin)", "ahead", "D-049",
     "select id, p from (select id, try_cast(port as int) as p from stdin) as t where id = (select max(id) from stdin)"),
    ("inside-limit-1-computes-one-row", H, "select id, (select port::int from stdin limit 1) as p from stdin order by id", "same"),
    ("inside-where-drops-the-row-that-fails", H, "select id, (select port::int from stdin where id = 1) as p from stdin order by id", "same"),
    ("inside-order-by-computes-every-row", H, "select id, (select port::int from stdin order by id limit 1) as p from stdin", "error", "conversion"),
    ("inside-a-conversion-fails-before-the-rows-are-counted", H, "select id, (select port::int from stdin) as m from stdin", "error", "conversion"),
    ("no-row-of-the-input", E, "select (select count(*) from stdin) as n from stdin", "same"),
    ("no-row-of-the-input-beside-an-aggregate", E, "select count(*) as c, (select count(*) from stdin) as n from stdin", "same"),

    # What stays unsupported, and the SQL that its error is to point at.
    ("reads-the-row-around-it-stays-unsupported", T, "select id from stdin a where priority = (select max(priority) from stdin b where b.lane = a.lane) order by id", "never"),
    ("reads-the-row-around-it-written-with-a-join", T, "select a.id from stdin a join (select lane, max(priority) as top from stdin group by lane) b on b.lane = a.lane where a.priority = b.top order by a.id", "same"),
    ("reads-the-row-around-it-written-with-a-query-of-with", T, "with m as (select lane, max(priority) as top from stdin group by lane) select a.id from stdin a join m on m.lane = a.lane where a.priority = m.top order by a.id", "same"),
    ("count-for-the-row-around-it-stays-unsupported", T, "select id, (select count(*) from stdin b where b.lane = a.lane) as peers from stdin a order by id", "never"),
    ("count-for-the-row-around-it-written-with-a-left-join", T, "select a.id, coalesce(b.c, 0) as peers from stdin a left join (select lane, count(*) as c from stdin group by lane) b on b.lane = a.lane order by a.id", "same"),
    ("largest-for-the-row-around-it-stays-unsupported", T, "select id, (select max(priority) from stdin b where b.lane = a.lane) as top from stdin a order by id", "never"),
    ("largest-for-the-row-around-it-written-with-a-left-join", T, "select a.id, b.top from stdin a left join (select lane, max(priority) as top from stdin group by lane) b on b.lane = a.lane order by a.id", "same"),
    ("reads-the-table-around-it-by-its-name-stays-unsupported", T, "select id from stdin where priority = (select max(priority) from stdin b where b.lane = stdin.lane) order by id", "never"),
    ("column-of-the-row-around-it-without-from-stays-unsupported", T, "select id, (select priority) as p from stdin order by id", "never"),
    ("name-of-the-query-around-it-alone-stays-unsupported", T, "select id from (select id, priority as p from stdin) as t where p = (select max(priority) from stdin where priority < p) order by id", "never"),
    ("unnest-of-a-list-of-the-row-around-it-beside-the-table-stays-unsupported", T, "select id, (select count(*) from stdin b, unnest(a.labels) as t(l)) as n from stdin a order by id", "never"),
    ("exists-over-the-table-stays-unsupported", T, "select id from stdin where exists (select 1 from stdin where lane = 'ready') order by id", "never"),
    ("exists-over-the-table-written-with-a-count", T, "select id from stdin where (select count(*) from stdin where lane = 'ready') > 0 order by id", "same"),
    ("exists-that-reads-the-row-around-it-stays-unsupported", T, "select id from stdin a where exists (select 1 from stdin b where b.lane = a.lane and b.id <> a.id) order by id", "never"),
    ("all-of-a-query-stays-unsupported", T, "select id from stdin where priority >= all (select priority from stdin)", "never"),
    ("query-without-from-stays-unsupported", T, "select id from stdin where lane = (select 'done') order by id", "never"),
    ("limit-of-a-query-stays-unsupported", T, "select id from stdin order by id limit (select count(*) from stdin where done)", "never"),
    ("offset-of-a-query-stays-unsupported", T, "select id from stdin order by id offset (select count(*) from stdin where done)", "never"),
    ("query-in-a-lambda-stops", T, "select id, list_filter(labels, lambda x: x = (select min(id) from stdin)) as l from stdin", "error", "sql-syntax"),
]

UNION = [
    # UNION ALL and UNION.
    ("union-all-has-the-rows-of-the-first-query-and-then-of-the-second", T, "select id from stdin where lane = 'done' union all select id from stdin where priority > 30", "order",
     [["b"], ["c"], ["a"], ["b"], ["c"]]),
    ("union-leaves-each-row-once-where-it-comes-first", T, "select id from stdin where lane = 'done' union select id from stdin where priority > 30", "order",
     [["b"], ["c"], ["a"]]),
    ("union-distinct", T, "select id from stdin where lane = 'done' union distinct select id from stdin where priority > 30 order by id", "same"),
    ("union-of-one-query-with-itself", T, "select lane from stdin union select lane from stdin", "order", [["ready"], ["done"], [None]]),
    ("union-all-of-one-query-with-itself", T, "select id from stdin union all select id from stdin order by id", "same"),
    ("row-for-the-total", T, "select lane, count(*) as c from stdin group by lane union all select 'total', count(*) from stdin order by c, lane", "same"),
    ("two-columns", T, "select id, priority from stdin where lane = 'done' union all select id, value from stdin where lane = 'ready' order by id", "same"),
    ("names-are-those-of-the-first-query", T, "select id as a, lane as b from stdin where id = 'a' union all select lane, id from stdin where id = 'b'", "same"),
    ("two-columns-of-one-name", T, "select id, id from stdin where id = 'a' union all select lane, title from stdin where id = 'a'", "same"),
    ("name-without-an-alias-is-that-of-the-first-query", T, "select priority > 30 from stdin where id = 'a' union all select done from stdin where id = 'a'", "same"),
    ("columns-of-star", T, "select * from stdin where id = 'a' union all select * from stdin where id = 'b' order by id", "same"),
    ("other-numbers-of-columns-stop", T, "select id, lane from stdin union all select id from stdin", "error", "sql-syntax"),
    ("other-numbers-of-columns-stop-for-star", T, "select id from stdin union all select * from stdin", "error", "sql-syntax"),
    ("other-numbers-of-columns-stop-without-a-row", T, "select id, lane from stdin where false union select id from stdin where false", "error", "sql-syntax"),

    # ORDER BY, LIMIT and OFFSET at the end are of the whole.
    ("order-by-a-name-of-the-first-query", T, BOTH + "order by id, priority", "same"),
    ("order-by-an-alias-of-the-first-query", T, "select id as k from stdin where id < 'c' union all select lane from stdin order by k desc nulls first", "same"),
    ("order-by-a-name-in-other-case", T, "select id as k from stdin where id < 'c' union all select lane from stdin order by K", "same"),
    ("order-by-a-number", T, BOTH + "order by 2 desc, 1", "same"),
    ("order-by-a-number-past-the-columns-stops", T, BOTH + "order by 3", "error", "column-not-found"),
    ("order-by-a-number-below-1-stops", T, BOTH + "order by -1", "error", "column-not-found"),
    ("order-by-a-text-stops", T, BOTH + "order by 'id'", "error", "sql-syntax"),
    ("order-by-a-column-that-is-not-selected-stops", T, BOTH + "order by title", "error", "column-not-found"),
    ("order-by-of-a-union-that-drops-rows", T, "select lane from stdin union select lane from stdin order by lane desc", "same"),
    ("limit-cuts-the-whole", T, "select id from stdin union all select lane from stdin order by 1 limit 3", "same"),
    ("limit-and-offset-without-order-by", T, BOTH + "limit 2 offset 3", "order", [["d", 7], ["ready", 3]]),
    ("offset-without-order-by", T, BOTH + "offset 6", "order", [["done", 5], [None, 3]]),
    ("limit-of-a-union-that-drops-rows", T, "select lane from stdin union select lane from stdin limit 2", "order", [["ready"], ["done"]]),
    ("order-by-before-union-stops", T, "select id from stdin order by id union all select id from stdin", "error", "sql-syntax"),
    ("limit-before-union-stops", T, "select id from stdin limit 1 union all select id from stdin", "error", "sql-syntax"),
    ("order-by-and-limit-of-each-query-in-parentheses", T, "(select id from stdin order by priority desc, id limit 1) union all (select id from stdin order by priority, id limit 1)", "order",
     [["a"], ["d"]]),
    ("order-by-of-one-query-in-parentheses-and-of-the-whole", T, "(select id, priority from stdin order by priority desc, id limit 2) union all select id, value from stdin order by 2, 1", "same"),
    # DuckDB also sorts by a name that only a later query has, and by an
    # expression of the columns of the result. The decision 47 has the names of
    # the first query and the numbers alone.
    ("order-by-an-alias-of-a-later-query-stays-unsupported", T, "select id, priority as p from stdin union all select lane, value as v from stdin order by v desc, id", "never"),
    ("order-by-a-column-of-a-later-query-stays-unsupported", T, "select id as k from stdin where id < 'c' union all select lane from stdin order by lane", "never"),
    ("order-by-an-expression-stays-unsupported", T, BOTH + "order by length(id), id", "never"),
    ("order-by-an-expression-written-over-a-query-in-from", T, "select * from (" + BOTH.strip() + ") as u order by length(id), id", "same"),
    ("order-by-a-comparison-stays-unsupported", T, BOTH + "order by priority = 40, id", "never"),
    ("order-by-a-column-with-its-table-stays-unsupported", T, "select id from stdin where id < 'c' union all select lane from stdin order by stdin.id", "never"),
    ("order-by-all-stays-unsupported", T, BOTH + "order by all", "never"),

    # Three queries and more, parentheses, and WITH.
    ("three-queries", T, "select id from stdin where id = 'a' union all select id from stdin where id = 'b' union all select id from stdin where id = 'c'", "order",
     [["a"], ["b"], ["c"]]),
    ("union-after-union-all-drops-the-rows-of-all-three", T, "select lane from stdin union all select lane from stdin union select lane from stdin", "order",
     [["ready"], ["done"], [None]]),
    ("union-all-after-union-keeps-the-rows-of-the-third", T, "select lane from stdin union select lane from stdin union all select lane from stdin", "order",
     [["ready"], ["done"], [None], ["ready"], ["done"], ["done"], [None]]),
    ("parentheses-group-the-last-two", T, "select lane from stdin union all (select lane from stdin union select lane from stdin)", "order",
     [["ready"], ["done"], ["done"], [None], ["ready"], ["done"], [None]]),
    ("parentheses-around-each-query", T, "(select id from stdin where id = 'a') union all (select id from stdin where id = 'b')", "order", [["a"], ["b"]]),
    ("one-query-in-parentheses", T, "(select id from stdin where id = 'a')", "same"),
    ("one-query-in-two-parentheses", T, "((select id from stdin where id = 'a'))", "same"),
    ("order-by-after-one-query-in-parentheses", T, "(select id from stdin) order by id desc limit 1", "same"),
    ("with-in-front-is-of-the-whole", T, "with d as (select id from stdin where done) select id from d union all select id from d order by id", "same"),
    ("with-in-front-of-parentheses", T, "with d as (select id from stdin where done) (select id from d union all select id from d) order by id", "aside",
     "main stops with sql-syntax: expected SELECT after `done)`, found `(`"),
    ("with-of-a-later-query-in-parentheses", T, "select id from stdin where id = 'a' union all (with d as (select id from stdin where done) select id from d) order by id", "same"),
    ("with-of-a-later-query-without-parentheses-stops", T, "select id from stdin where id = 'a' union all with d as (select id from stdin where done) select id from d", "error", "sql-syntax"),

    # Where a union stands.
    ("in-from", T, "select v, count(*) as c from (select lane as v from stdin union all select id from stdin) as u group by v order by v", "same"),
    ("in-from-without-an-alias", T, "select count(*) as c from (select lane from stdin union select id from stdin)", "same"),
    ("in-with", T, "with u as (select id, priority as n from stdin union all select id, value from stdin) select id, sum(n) as s from u group by id order by id", "same"),
    ("in-a-list-after-in", T, "select id from stdin where id in (select id from stdin where lane = 'done' union all select id from stdin where priority > 90) order by id", "same"),
    ("in-the-place-of-a-value", T, "select id from stdin where priority = (select max(priority) from stdin where lane = 'done' union select max(priority) from stdin where lane = 'done')", "same"),
    ("in-a-query-of-from-of-one-of-its-queries", T, "select id from (select id from stdin where done union all select id from stdin where not done) as u union all select lane from stdin where id = 'a' order by id", "same"),
    ("distinct-over-a-union-all", T, "select distinct id from (select id from stdin union all select id from stdin) as u order by id", "same"),

    # The queries of a union.
    ("queries-that-group", T, "select id, count(*) as c from stdin group by id union all select lane, count(*) from stdin group by lane order by 1", "same"),
    ("queries-that-group-keep-their-own-order", T, "select lane from stdin group by lane union all select lane from stdin group by lane", "order",
     [["ready"], ["done"], [None], ["ready"], ["done"], [None]]),
    ("queries-with-distinct", T, "select distinct lane from stdin union all select distinct lane from stdin", "order",
     [["ready"], ["done"], [None], ["ready"], ["done"], [None]]),
    ("query-with-an-unnest-in-from", T, "select l from stdin, unnest(labels) as t(l) union all select id from stdin where id = 'a' order by 1", "same"),
    ("query-with-an-unnest-in-the-select-list", T, "select unnest(labels) as l from stdin union select id from stdin where id = 'a' order by 1", "same"),
    ("query-with-having", T, "select lane from stdin group by lane having count(*) > 1 union all select id from stdin where id = 'a' order by 1", "same"),
    ("query-that-mixes-a-column-and-an-aggregate-stops", T, "select id from stdin where id = 'a' union all select lane from stdin having count(*) > 0", "error", "sql-syntax"),

    # Which rows are one row for UNION: those of SELECT DISTINCT.
    ("rows-of-two-columns", T, "select lane, done from stdin union select lane, done from stdin order by lane, done", "same"),
    ("null-is-one-value", T, "select value from stdin union select value from stdin order by value", "same"),
    ("whole-number-and-decimal-number-of-one-value", T, "select value as v from stdin union select size from stdin order by v", "same"),
    ("one-and-one-point-zero", T, "select 1 as v from stdin union select 1.0 from stdin", "same"),
    ("texts-in-other-case-are-two", T, "select id as v from stdin where id = 'a' union select 'A' from stdin where id = 'a' order by v", "same"),
    ("lists", T, "select labels as v from stdin union select labels from stdin", "order", [[["cli", "web"]], [[]], [None], [["web"]]]),
    ("lists-of-objects", T, "select steps as v from stdin where id <> 'b' union select steps from stdin where id <> 'b'", "same"),
    ("dates", T, "select due as v from stdin union select due from stdin order by v", "same"),
    ("a-column-that-is-null-in-every-row", M, "select z as v from stdin union select z from stdin", "same"),

    # The type of a column is one that both take.
    ("number-and-text-are-a-text", T, "select priority as v from stdin union all select id from stdin", "same"),
    ("text-and-number-are-a-text", T, "select id as v from stdin union all select priority from stdin", "same"),
    ("number-and-text-sort-as-texts", T, "select priority as v from stdin union all select id from stdin order by v", "same"),
    ("whole-number-and-decimal-number", T, "select priority as v from stdin union all select size from stdin", "same"),
    ("decimal-number-and-text", T, "select size as v from stdin union all select lane from stdin", "same"),
    ("boolean-and-number-are-a-number", T, "select done as v from stdin union all select priority from stdin where id = 'a'", "same"),
    ("boolean-and-text-are-a-text", T, "select done as v from stdin union all select lane from stdin where id = 'a'", "same"),
    ("date-and-text-are-a-text", T, "select due as v from stdin union all select lane from stdin", "same"),
    ("date-and-time-with-an-offset", T, "select due as v from stdin union all select updated from stdin", "same"),
    ("date-and-time-without-an-offset", H, "select day as v from stdin union all select seen from stdin", "same"),
    ("time-without-an-offset-and-text-are-a-text", H, "select seen as v from stdin union all select host from stdin", "same"),
    ("time-of-day-and-text-are-a-text", H, "select clock as v from stdin union all select host from stdin", "same"),
    ("text-in-quotes-beside-a-number-is-a-text", T, "select priority as v from stdin union all select '5' from stdin where id = 'a'", "same"),
    ("text-in-quotes-beside-a-date-is-a-text", T, "select due as v from stdin union all select '2026-01-01' from stdin where id = 'a'", "same"),
    ("text-in-quotes-beside-a-count-is-a-text", T, "select count(*) as v from stdin union all select 'x' from stdin where id = 'a'", "same"),
    ("text-in-quotes-beside-a-boolean-is-a-text", T, "select done as v from stdin where id = 'a' union all select 'y' from stdin where id = 'a'", "same"),
    ("null-takes-the-type-of-the-other-query", T, "select priority as v from stdin where id = 'a' union all select null from stdin where id = 'a'", "same"),
    ("null-first-takes-the-type-of-the-other-query", T, "select null as v from stdin where id = 'a' union all select due from stdin where id = 'a'", "same"),
    ("null-and-null", T, "select null as v from stdin where id = 'a' union all select null from stdin where id = 'a'", "same"),
    ("whole-number-and-decimal-number-in-the-query", T, "select 1 as v from stdin where id = 'a' union all select 2.5 from stdin where id = 'a'", "same"),
    ("whole-numbers-and-a-decimal-number-in-the-query", T, "select priority as v from stdin union all select 2.5 from stdin where id = 'a'", "same"),
    ("decimal-numbers-and-a-decimal-number-in-the-query", T, "select size as v from stdin union all select 2.5 from stdin where id = 'a'", "same"),
    ("third-query-decides-the-type", T, "select priority as v from stdin where id = 'a' union all select value from stdin where id = 'a' union all select id from stdin where id = 'a'", "same"),
    ("objects-of-one-form", H, "select owner as v from stdin where id = 1 union all select owner from stdin where id = 2", "same"),
    ("an-object-and-a-column-that-mixes-types", H, "select owner as v from stdin where id = 1 union all select extra from stdin", "same"),
    ("a-column-that-is-null-in-every-row-takes-the-other-type", M, "select z as v from stdin union all select id from stdin", "same"),
    ("a-column-that-is-null-in-every-row-beside-a-text", M, "select z as v from stdin where id = 1 union all select t from stdin", "same"),
    ("a-column-that-is-null-in-every-row-beside-a-date", M, "select d as v from stdin union all select z from stdin where id = 1", "same"),
    ("a-column-that-mixes-types-and-a-number", M, "select p as v from stdin union all select id from stdin", "same"),
    ("a-column-that-mixes-types-and-a-decimal-number", M, "select p as v from stdin union all select f from stdin", "same"),
    ("a-column-that-mixes-types-and-a-date", M, "select p as v from stdin union all select d from stdin", "same"),
    ("two-columns-that-mix-types", M, "select p as v from stdin union all select q from stdin", "same"),
    ("a-column-that-mixes-types-and-null", M, "select p as v from stdin union all select null from stdin where id = 1", "same"),
    # Numbers past 64 bits: a HUGEINT in quern, and a DOUBLE in DuckDB.
    ("numbers-past-64-bits-keep-their-digits", N, "select n as v from stdin union all select id from stdin where id = 1", "differs", "D-011",
     ["v"], [[BIG], [1], [0], [18446744073709551617], [None], [1]]),
    ("numbers-past-64-bits-that-differ-stay-two-rows", N, "select o.k as v from stdin where id = 1 union select n from stdin where id = 4", "differs", "D-011",
     ["v"], [[18446744073709551616], [18446744073709551617]]),
    # A list that is empty in every row fits the other list (D-009).
    ("list-that-is-empty-in-every-row-fits-the-other-list", H, "select tags as v from stdin union all select refs from stdin", "differs", "D-009",
     ["v"], [[["b", "a"]], [["z"]], [["a", "c"]], [[]], [[]], [[]]]),

    # Types that DuckDB makes one of, and that quern has no conversion for. The
    # candidate 2 of the survey: DuckDB stops at the first value, and gives the
    # rows of a day without one.
    ("list-and-text-stop", T, "select labels as v from stdin union all select id from stdin", "error", "type-mismatch"),
    ("date-and-number-stop", T, "select due as v from stdin union all select priority from stdin", "error", "type-mismatch"),
    ("list-of-texts-and-list-of-objects-stop", T, "select labels as v from stdin union all select steps from stdin", "error", "type-mismatch"),
    ("date-and-number-without-a-row", T, "select due as v from stdin where id = 'zz' union all select priority from stdin where id = 'zz'", "open", 2),
    ("list-and-text-without-a-row-of-the-text", T, "select labels as v from stdin union all select id from stdin where id = 'zz'", "open", 2),
    ("list-and-text-that-reads-as-a-list", T, "select labels as v from stdin where id = 'a' union all select '[x, y]' from stdin where id = 'a'", "open", 2),
    # A column that mixes types beside a text. The candidate 1: DuckDB reads the
    # text as JSON. It stops at one that is none, and makes a number of '5'.
    ("a-column-that-mixes-types-and-a-text-that-is-no-json", M, "select p as v from stdin union all select t from stdin", "note", 1),
    ("a-column-that-mixes-types-and-a-text-in-quotes", M, "select p as v from stdin union all select 'x' from stdin where id = 1", "note", 1),
    ("a-column-that-mixes-types-and-a-text-that-is-a-number", M, "select p as v from stdin union all select t from stdin where id = 1", "open", 1),

    # What is computed.
    ("a-value-that-fails-stops", H, "select port::int as p from stdin union all select 0 from stdin", "error", "conversion"),
    ("a-value-that-fails-in-the-second-query-stops", H, "select id, 0 as p from stdin union all select id, port::int from stdin", "error", "conversion"),
    ("a-query-without-a-row-computes-nothing", H, "select id from stdin where id = 1 union all select port::int from stdin where id > 100", "same"),
    ("a-query-below-where-false-computes-nothing", H, "select id from stdin where id = 1 union all select port::int from stdin where false", "same"),
    ("where-of-each-query-drops-the-row-that-fails", H, "select port::int as p from stdin where id = 1 union all select port::int from stdin where id = 3", "order", [[8080], [443]]),
    ("limit-0-computes-nothing", H, "select 0 as p from stdin union all select port::int from stdin limit 0", "same"),
    ("order-by-and-limit-compute-every-row", H, "select 0 as p from stdin union all select port::int from stdin order by p limit 1", "error", "conversion"),
    ("column-that-is-not-read-is-not-computed", H, "select id from " + PORTS + " as u order by id", "same"),
    ("column-that-is-not-read-is-not-computed-for-a-count", H, "select count(*) as c from " + PORTS + " as u", "same"),
    ("column-that-is-not-read-is-not-computed-below-a-group", H, "select id, count(*) as c from " + PORTS + " as u group by id order by id", "same"),
    ("column-that-is-not-read-is-not-computed-in-with", H, "with u as " + PORTS + " select id from u where id = 1", "same"),
    ("column-that-is-not-read-is-computed-for-union", H, "select id from (select id, port::int as p from stdin union select id, 0 from stdin) as u order by id", "error", "conversion"),
    ("column-that-order-by-inside-reads-is-computed", H, "select id from (select id, port::int as p from stdin union all select id, 0 from stdin order by p) as u order by id", "error", "conversion"),
    ("where-around-it-drops-the-row-that-fails", H, "select * from " + PORTS + " as u where id = 1 order by p", "same"),
    ("where-around-it-keeps-the-row-that-fails", H, "select * from " + PORTS + " as u where id = 2", "error", "conversion"),
    ("where-around-it-drops-the-row-that-fails-below-union", H, "select * from (select id, port::int as p from stdin union select id, 0 from stdin) as u where id = 1 order by p", "same"),
    ("where-around-it-reads-the-column-that-fails", H, "select * from " + PORTS + " as u where p > 100", "error", "conversion"),
    ("where-around-it-with-a-side-that-drops-the-row", H, "select * from " + PORTS + " as u where p = 0 and id = 1", "same"),
    ("where-around-it-with-a-side-that-drops-the-row-first", H, "select * from " + PORTS + " as u where id = 1 and p = 0", "same"),
    ("where-false-around-it-computes-nothing", H, "select * from " + PORTS + " as u where false", "same"),
    ("limit-0-around-it-computes-nothing", H, "select * from " + PORTS + " as u limit 0", "same"),
    ("where-around-a-union-in-a-union", H, "select id from (select id, p from " + PORTS + " as u union all select id, 1 from stdin) as v where id = 1 order by id", "same"),
    # The candidate 4: below a LIMIT, DuckDB computes the first 2,048 rows of
    # every query of a UNION ALL, and then blocks of 2,048 until it has the rows.
    ("limit-stops-duckdb-at-a-row-that-it-cuts", H, "select port::int as p from stdin union all select 0 from stdin limit 1", "ahead", "D-049",
     "select try_cast(port as int) as p from stdin union all select 0 from stdin limit 1"),
    ("limit-stops-duckdb-at-a-row-of-a-query-that-it-does-not-reach", H, "select 0 as p from stdin union all select port::int from stdin limit 1", "ahead", "D-049",
     "select 0 as p from stdin union all select try_cast(port as int) from stdin limit 1"),
    # The candidate 5: DuckDB computes the first column of a UNION ALL that no
    # query around it reads.
    ("first-column-that-is-not-read-stops-duckdb", H, "select count(*) as c from (select port::int as p, id from stdin union all select 0, id from stdin) as u", "ahead", "D-049",
     "select count(*) as c from (select try_cast(port as int) as p, id from stdin union all select 0, id from stdin) as u"),
    ("only-column-that-is-not-read-stops-duckdb", H, "select count(*) as c from (select port::int as p from stdin union all select 0 from stdin) as u", "ahead", "D-049",
     "select count(*) as c from (select try_cast(port as int) as p from stdin union all select 0 from stdin) as u"),

    # What stays unsupported.
    ("except-stays-unsupported", T, "select id from stdin where lane = 'done' except select id from stdin where priority > 90", "never"),
    ("except-all-stays-unsupported", T, "select lane from stdin except all select lane from stdin where id = 'b'", "never"),
    ("intersect-stays-unsupported", T, "select id from stdin where lane = 'done' intersect select id from stdin where priority > 30", "never"),
    ("intersect-all-stays-unsupported", T, "select lane from stdin intersect all select lane from stdin where id = 'b'", "never"),
    ("intersect-after-union-all-stays-unsupported", T, "select id from stdin union all select id from stdin intersect select id from stdin where done", "never"),
    ("union-by-name-stays-unsupported", T, "select id, lane from stdin union by name select lane, id from stdin", "never"),
    ("union-all-by-name-stays-unsupported", T, "select id, lane from stdin union all by name select lane, id from stdin", "never"),
    ("query-without-from-stays-unsupported", T, "select id from stdin union all select 'x'", "never"),
    ("query-without-from-written-with-from", T, "select id from stdin union all (select 'x' from stdin limit 1)", "order", [["a"], ["b"], ["c"], ["d"], ["x"]]),
    ("values-stays-unsupported", T, "select id from stdin union all values ('x'), ('y')", "never"),
    ("table-stays-unsupported", T, "table stdin union all table stdin", "never"),
]


def duckdb(source, sql):
    """Returns (columns, rows, types, error) of sql over source on DuckDB."""
    if isinstance(source, str):
        path = os.path.join(ROOT, "testdata", source)
    else:
        path = os.path.join(TMP, "input.json")
        with open(path, "w") as f:
            json.dump(source, f)
    args = [DUCKDB, "-no-init", "-json", "-cmd", "set autoinstall_known_extensions=false", "-cmd", "set TimeZone='Asia/Tokyo'"]
    args += ["-cmd", "create view stdin as select * from read_json('%s', %s)" % (path, READER)]
    done = subprocess.run(args + ["-c", sql], capture_output=True, text=True)
    if done.returncode != 0 or done.stderr.strip():
        return None, None, None, done.stderr.strip().split("\n")[0]
    described = json.loads(subprocess.run(args + ["-c", "describe " + sql], capture_output=True, text=True).stdout)
    types = [c["column_type"] for c in described]
    out = done.stdout.strip()
    if out in ("", "[]"):
        return [c["column_name"] for c in described], [], types, None
    rows = json.loads(out, object_pairs_hook=Pairs)
    return [name for name, _ in rows[0]], [[plain(v) for _, v in row] for row in rows], types, None


class Pairs(list):
    """The keys and values of an object, which keep two columns of one name apart."""


def plain(v):
    """A value of a row, with a dict for an object inside it."""
    if isinstance(v, Pairs):
        return {k: plain(x) for k, x in v}
    if isinstance(v, list):
        return [plain(x) for x in v]
    return v


def cell(v):
    return json.dumps(v, ensure_ascii=False, separators=(", ", ": "))


def table(columns, rows):
    return '{"columns": [%s], "rows": [%s]}' % (
        ", ".join(cell(c) for c in columns),
        ", ".join("[" + ", ".join(cell(v) for v in row) + "]" for row in rows))


def make(topic, cases, answers):
    out, names = [], set()
    answers.append("# %s\n" % topic)
    for name, source, sql, mode, *rest in cases:
        if name in names:
            sys.exit("two cases are called " + name)
        names.add(name)
        columns, rows, types, err = duckdb(source, sql)
        keys = ['"name": ' + cell(name)]
        if isinstance(source, str):
            keys.append('"input": ' + cell(source))
        else:
            keys.append('"input": [' + ", ".join(json.dumps(row) for row in source) + "]")
        keys.append('"sql": ' + cell(sql))
        keys.append('"expect": "unsupported"')
        more = ""
        if mode in ("same", "never", "open", "aside"):
            if err:
                sys.exit("%s: DuckDB refuses it: %s" % (name, err))
        elif mode == "error":
            if not err:
                sys.exit("%s: DuckDB runs it: %s" % (name, rows))
            keys.append('"error": ' + cell(rest[0]))
        elif mode == "note":
            if not err:
                sys.exit("%s: DuckDB runs it: %s" % (name, rows))
        elif mode == "order":
            if err:
                sys.exit("%s: DuckDB refuses it: %s" % (name, err))
            if sorted(map(cell, rows)) != sorted(map(cell, rest[0])):
                sys.exit("%s: DuckDB has other rows: %s" % (name, rows))
            keys.append('"then": "differs: D-007"')
            keys.append('"returns": ' + table(columns, rest[0]))
        elif mode == "differs":
            keys.append('"then": "differs: %s"' % rest[0])
            keys.append('"returns": ' + table(rest[1], rest[2]))
        elif mode == "ahead":
            if not err:
                sys.exit("%s: DuckDB runs it: %s" % (name, rows))
            other = duckdb(source, rest[1])
            if other[3]:
                sys.exit("%s: DuckDB refuses the other SQL: %s" % (name, other[3]))
            keys.append('"then": "differs: %s"' % rest[0])
            keys.append('"duckdb": ' + cell(rest[1]))
            more = "  other  %s\n  DuckDB %s\n" % (rest[1], said(other))
        else:
            sys.exit("%s: the mode %s is not known" % (name, mode))
        if mode not in ("note", "aside"):
            out.append("  {\n    " + ",\n    ".join(keys) + "\n  }")
        label = " ".join([mode] + [str(r) for r in rest[:1] if isinstance(r, (str, int))])
        if mode in ("open", "note"):
            label = "%s: the candidate %d" % (mode, rest[0])
        if mode == "aside":
            label = "aside: " + rest[0]
        answers.append("%s [%s]\n  SQL    %s\n  DuckDB %s\n%s" % (name, label, sql, said((columns, rows, types, err)), more))
    with open(os.path.join(ROOT, "testdata", "parity", topic + ".json"), "w") as f:
        f.write("[\n" + ",\n".join(out) + "\n]\n")
    print(topic, len(out), "cases")


def said(answer):
    columns, rows, types, err = answer
    if err:
        return err
    head = ", ".join("%s %s" % pair for pair in zip(columns, types))
    if len(set(columns)) == len(columns):
        return "%s: %s" % (head, json.dumps([dict(zip(columns, row)) for row in rows], ensure_ascii=False))
    return "%s: %s" % (head, json.dumps(rows, ensure_ascii=False))


def main():
    answers = []
    make("scalar-subquery", SCALAR, answers)
    make("union", UNION, answers)
    with open(os.path.join(HERE, "answers.txt"), "w") as f:
        f.write("\n".join(answers))


main()
