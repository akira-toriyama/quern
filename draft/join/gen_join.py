"""Makes testdata/parity/join.json: the draft cases of the join stage.

A draft for whoever builds the stage. It is not for main: take the cases, and
leave this folder on its branch.

Each case is run on the pinned DuckDB first. What DuckDB says decides the keys
of the case, and is written to answers.txt beside this file. From the root of
the checkout:

    python3 -I draft/join/gen_join.py . "$(sh scripts/duckdb.sh)"
    go test -count=1 -tags parity ./test/parity -run TestParity/join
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

L = "parity/inputs/linked.json"
P = "parity/inputs/two-places.json"
KEYS = [
    {"id": 1, "ref": "2", "k": "1", "f": 1.0},
    {"id": 2, "ref": "x", "k": "2", "f": 2.5},
    {"id": 3, "ref": None, "k": "03", "f": 3.0},
]
MIXED = [
    {"id": 1, "p": 8080, "q": "8080"},
    {"id": 2, "p": "8080", "q": 8080},
    {"id": 3, "p": 1, "q": 1.0},
    {"id": 4, "p": True, "q": "true"},
    {"id": 5, "p": None, "q": None},
]

AB = "select a.id, b.id as other from stdin a "
KK = "select a.id, b.id as other from stdin a "

# (name, input, sql, mode, ...). The modes:
#   same            DuckDB runs it, and quern is to give the same.
#   never           DuckDB runs it, and quern is to stay at unsupported-syntax.
#   error <kind>    DuckDB refuses it, and quern is to refuse it with the kind.
#   stops <kind>    DuckDB refuses it, and quern refuses it with the kind today.
#   place           two places of one input (D-023): "returns" is what DuckDB
#                   gives with a view for each place. The SQL ends in ORDER BY.
#   order <rows>    the order without ORDER BY (D-007): "returns" is written here.
#   differs <id> <columns> <rows>
#                   a listed difference that is proposed: "returns" is written here.
CASES = [
    # The kinds of join, over one input read twice.
    ("join-on-equality", L, AB + "join stdin b on a.epic = b.epic and a.id < b.id", "same"),
    ("inner-join", L, AB + "inner join stdin b on a.epic = b.epic and a.id < b.id", "same"),
    ("left-join-keeps-a-row-without-a-match", L, AB + "left join stdin b on a.epic = b.epic and a.id < b.id", "same"),
    ("left-outer-join", L, AB + "left outer join stdin b on a.epic = b.epic and a.id < b.id", "same"),
    ("right-join-keeps-a-row-without-a-match", L, AB + "right join stdin b on a.epic = b.epic and a.id < b.id", "same"),
    ("right-outer-join", L, AB + "right outer join stdin b on a.epic = b.epic and a.id < b.id", "same"),
    ("full-join-keeps-the-rows-of-both", L, AB + "full join stdin b on a.epic = b.epic and a.id < b.id", "same"),
    ("full-outer-join", L, AB + "full outer join stdin b on a.epic = b.epic and a.id < b.id", "same"),
    ("cross-join", L, AB + "cross join stdin b", "same"),
    ("two-tables-with-a-comma", L, AB[:-1] + ", stdin b where a.epic = b.epic and a.id < b.id", "same"),
    ("three-tables-with-commas", L, "select count(*) as c from stdin a, stdin b, stdin c", "same"),
    ("join-after-a-comma-reads-the-first-table", L, "select a.id, c.id as other from stdin a, stdin b join stdin c on c.epic = a.epic where b.id = 'a' and a.id < c.id", "same"),
    ("join-on-true", L, "select count(*) as c from stdin a join stdin b on true", "same"),
    ("left-join-on-false", L, AB + "left join stdin b on false", "same"),
    ("null-keys-do-not-match", L, AB + "join stdin b on a.n = b.n", "same"),
    ("is-not-distinct-from-matches-null-keys", L, AB + "join stdin b on a.n is not distinct from b.n", "same"),
    ("on-with-less-than", L, AB + "join stdin b on a.n < b.n", "same"),
    ("on-reads-a-list-of-the-left-row", L, "select a.id, b.title from stdin a join stdin b on list_contains(a.deps, b.id)", "same"),
    ("on-any-of-a-list", L, "select a.id, b.title from stdin a join stdin b on b.id = any(a.deps)", "same"),
    ("on-in-a-list", L, "select a.id, b.title from stdin a join stdin b on b.id in a.deps", "same"),
    ("on-an-element-of-a-list", L, "select a.id, b.title from stdin a left join stdin b on b.id = a.deps[1]", "same"),
    ("left-join-condition-in-on-keeps-the-row", L, AB + "left join stdin b on b.epic = a.epic and b.lane = 'done'", "same"),
    ("left-join-condition-in-where-drops-the-row", L, AB + "left join stdin b on b.epic = a.epic where b.lane = 'done'", "same"),
    ("left-join-not-equal-in-where-drops-the-added-nulls", L, AB + "left join stdin b on b.epic = a.epic and b.id <> a.id where b.lane <> 'ready'", "same"),
    ("left-join-is-null-finds-the-rows-without-a-match", L, "select a.id from stdin a left join stdin b on list_contains(b.deps, a.id) where b.id is null", "same"),
    ("three-tables", L, "select a.id, b.id as via, c.id as far from stdin a join stdin b on list_contains(a.deps, b.id) join stdin c on list_contains(b.deps, c.id)", "same"),
    ("left-join-twice", L, "select a.id, b.id as via, c.id as far from stdin a left join stdin b on list_contains(a.deps, b.id) left join stdin c on list_contains(b.deps, c.id)", "same"),

    # Other tables than the input.
    ("join-a-query", L, "select a.id, e.tasks from stdin a join (select epic, count(*) as tasks from stdin group by epic) e on e.epic = a.epic", "same"),
    ("join-a-query-without-an-alias", L, "select a.id, tasks from stdin a join (select epic as e, count(*) as tasks from stdin group by epic) on e = a.epic", "same"),
    ("join-a-name-of-with", L, "with e as (select epic, count(*) as tasks from stdin group by epic) select a.id, e.tasks from stdin a join e on e.epic = a.epic", "same"),
    ("name-of-with-joined-with-itself", L, "with e as (select epic, count(*) as tasks from stdin where epic is not null group by epic) select x.epic, y.epic as other from e x join e y on x.tasks > y.tasks", "same"),
    ("two-queries", L, "select x.id, y.id as other from (select * from stdin where lane = 'ready') x join (select * from stdin where lane = 'done') y on x.epic = y.epic", "same"),
    ("join-after-unnest", L, "select a.id, b.title from stdin a, unnest(a.deps) as u(d) join stdin b on b.id = u.d", "same"),
    ("left-join-after-left-unnest", L, "select a.id, u.d, b.title from stdin a left join unnest(a.deps) as u(d) on true left join stdin b on b.id = u.d", "same"),
    ("unnest-after-join", L, "select a.id, b.id as other, u.d from stdin a join stdin b on a.epic = b.epic and a.id <> b.id, unnest(b.deps) as u(d)", "same"),

    # Names and columns.
    ("star-has-the-columns-of-both", L, "select * from (select id, epic from stdin) a join (select id as other, title from stdin) b on a.id = b.other", "same"),
    ("star-of-one-table", L, "select b.* from stdin a join stdin b on list_contains(a.deps, b.id) where a.id = 'c'", "same"),
    ("star-of-one-table-with-exclude", L, "select a.id, b.* exclude (id, deps) from stdin a join stdin b on list_contains(a.deps, b.id)", "same"),
    ("column-of-one-table-alone-needs-no-table", L, "select a.id, tasks from stdin a join (select epic as e, count(*) as tasks from stdin group by epic) x on e = epic", "same"),
    ("order-by-a-name-of-the-select-list", L, "select a.id, b.title from stdin a join stdin b on list_contains(a.deps, b.id) order by id, title", "same"),
    ("join-in-a-query-of-from", L, "select id, title from (select a.id, b.title from stdin a join stdin b on list_contains(a.deps, b.id)) where id = 'a'", "same"),
    ("column-of-two-tables-stops", L, "select id from stdin a join stdin b on a.id = b.id", "error", "column-not-found"),
    ("column-of-two-tables-stops-in-on", L, "select a.id from stdin a join stdin b on a.epic = id", "error", "column-not-found"),
    ("column-of-two-tables-stops-in-order-by", L, "select a.id, b.id from stdin a join stdin b on a.id = b.id order by id", "error", "column-not-found"),
    ("column-of-two-tables-stops-in-group-by", L, "select count(*) as c from stdin a join stdin b on a.id = b.id group by epic", "error", "column-not-found"),
    ("column-of-two-tables-of-one-name-stops", L, "select stdin.id from stdin join stdin on true", "error", "sql-syntax"),
    ("column-of-two-tables-of-one-alias-stops", L, "select a.id from stdin a join stdin a on true", "error", "sql-syntax"),
    ("join-without-on-stops", L, "select a.id from stdin a join stdin b", "error", "sql-syntax"),
    ("left-join-without-on-stops", L, "select a.id from stdin a left join stdin b", "error", "sql-syntax"),
    ("cross-join-with-on-stops", L, "select a.id from stdin a cross join stdin b on true", "error", "sql-syntax"),
    ("using-and-on-stop", L, "select a.id from stdin a join stdin b using (id) on true", "error", "sql-syntax"),
    ("outer-join-without-a-side-stops", L, "select a.id from stdin a outer join stdin b on true", "stops", "sql-syntax"),
    ("on-names-a-table-that-comes-later", L, "select a.id from stdin a join stdin b on c.id = a.id join stdin c on true", "error", "column-not-found"),
    ("on-with-an-aggregate-stops", L, "select a.id from stdin a join stdin b on count(*) > 1", "error", "sql-syntax"),
    ("on-of-a-text-stops", L, "select a.id from stdin a join stdin b on a.epic", "error", "conversion"),

    # USING.
    ("using-one-column", L, AB + "join stdin b using (epic) where a.id < b.id", "same"),
    ("using-two-columns", L, "select a.id, b.title from stdin a join stdin b using (id, epic)", "same"),
    ("using-column-is-once-in-star", L, "select * from (select id, epic from stdin) a join (select epic, title from stdin) b using (epic)", "same"),
    ("using-column-needs-no-table", L, "select epic, a.id, b.id as other from stdin a join stdin b using (epic) where a.id < b.id", "same"),
    ("left-join-using", L, "select epic, a.id, b.title from stdin a left join (select epic, title from stdin where lane = 'done') b using (epic)", "same"),
    ("full-join-using-has-the-value-of-either-side", L, "select epic, a.id, b.id as other from (select * from stdin where lane = 'ready') a full join (select * from stdin where lane = 'done') b using (epic)", "same"),
    ("full-join-using-keeps-the-column-of-each-table", L, "select epic, a.epic as left_epic, b.epic as right_epic from (select * from stdin where lane = 'ready') a full join (select * from stdin where lane = 'done') b using (epic)", "same"),
    ("using-a-column-that-the-right-table-lacks", L, "select * from stdin a join (select id as other from stdin) b using (id)", "error", "column-not-found"),
    ("using-a-column-that-the-left-table-lacks", L, "select * from (select id as other from stdin) a join stdin b using (id)", "error", "column-not-found"),

    # After the join.
    ("count-after-left-join-skips-the-added-nulls", L, "select a.id, count(b.id) as used_by from stdin a left join stdin b on list_contains(b.deps, a.id) group by a.id", "same"),
    ("list-after-left-join-holds-the-added-null", L, "select a.id, list(b.title order by b.id) as needs from stdin a left join stdin b on list_contains(a.deps, b.id) group by a.id", "same"),
    ("distinct-after-join", L, "select distinct b.lane from stdin a join stdin b on list_contains(a.deps, b.id)", "same"),
    ("order-and-limit-after-join", L, AB + "cross join stdin b order by a.id desc, b.id limit 3", "same"),

    # IN with a query.
    ("in-a-query", L, "select id from stdin where id in (select unnest(deps) from stdin)", "same"),
    ("not-in-a-query", L, "select id from stdin where id not in (select unnest(deps) from stdin)", "same"),
    ("in-a-query-with-where", L, "select id from stdin where epic in (select epic from stdin where id = 'c')", "same"),
    ("not-in-a-query-with-a-null-finds-no-row", L, "select id from stdin where epic not in (select epic from stdin where lane = 'ready')", "same"),
    ("not-in-a-query-drops-the-row-with-a-null", L, "select id from stdin where epic not in (select epic from stdin where id = 'c')", "same"),
    ("in-a-query-as-a-value", L, "select id, epic in (select epic from stdin where lane = 'ready') as x from stdin", "same"),
    ("not-in-a-query-as-a-value", L, "select id, epic not in (select epic from stdin where lane = 'ready') as x from stdin", "same"),
    ("in-a-query-without-rows", L, "select id, epic in (select epic from stdin where lane = 'none') as x, epic not in (select epic from stdin where lane = 'none') as y from stdin", "same"),
    ("in-a-query-beside-another-condition", L, "select id from stdin where lane = 'done' and id in (select unnest(deps) from stdin)", "same"),
    ("in-a-query-below-not", L, "select id from stdin where not id in (select unnest(deps) from stdin)", "same"),
    ("in-a-query-in-having", L, "select lane, count(*) as c from stdin group by lane having lane in (select lane from stdin where id = 'a')", "same"),
    ("in-a-query-with-order-and-limit", L, "select id from stdin where id in (select id from stdin order by id desc limit 2)", "same"),
    ("in-a-query-of-a-name-of-with", L, "with open as (select id from stdin where lane = 'ready') select id, title from stdin where id in (select id from open)", "same"),
    ("in-a-query-in-on", L, AB + "join stdin b on a.epic = b.epic and b.id in (select unnest(deps) from stdin)", "same"),
    ("in-a-query-of-two-columns-stops", L, "select id from stdin where id in (select id, n from stdin)", "error", "sql-syntax"),
    ("in-a-query-of-star-stops", L, "select id from stdin where id in (select * from stdin)", "error", "sql-syntax"),
    ("in-a-query-of-another-type-stops", L, "select id from stdin where n in (select id from stdin)", "error", "type-mismatch"),

    # What stays out of this stage.
    ("two-tables-of-one-name-stay-unsupported", L, "select count(*) as c from stdin join stdin on true", "never"),
    ("natural-join-stays-unsupported", L, "select a.id from stdin a natural join (select id, title from stdin) b", "never"),
    ("semi-join-stays-unsupported", L, "select a.id from stdin a semi join stdin b on list_contains(b.deps, a.id)", "never"),
    ("anti-join-stays-unsupported", L, "select a.id from stdin a anti join stdin b on list_contains(b.deps, a.id)", "never"),
    ("asof-join-stays-unsupported", L, AB + "asof join stdin b on a.n >= b.n", "never"),
    ("positional-join-stays-unsupported", L, AB + "positional join stdin b", "never"),
    ("join-lateral-stays-unsupported", L, "select a.id, b.title from stdin a join lateral (select * from stdin b where b.epic = a.epic and b.id <> a.id) b on true", "never"),
    ("query-that-reads-the-table-beside-it-stays-unsupported", L, "select a.id, b.title from stdin a, (select * from stdin b where b.epic = a.epic and b.id <> a.id) b", "never"),
    ("join-in-parentheses-stays-unsupported", L, "select a.id, b.id as other from (stdin a join stdin b on a.epic = b.epic and a.id < b.id)", "never"),
    ("row-in-a-query-stays-unsupported", L, "select id from stdin where (id, epic) in (select id, epic from stdin)", "never"),
    ("in-a-query-that-reads-the-outer-row-stays-unsupported", L, "select id from stdin a where id in (select b.id from stdin b where b.epic = a.epic and b.lane = 'done')", "never"),

    # Keys of two types.
    ("keys-of-a-number-and-a-text", KEYS, KK + "join stdin b on a.id = b.k", "same"),
    ("keys-of-a-whole-number-and-a-double", KEYS, KK + "join stdin b on a.f = b.id", "same"),
    ("key-that-is-no-number-stops", KEYS, KK + "join stdin b on a.id = b.ref", "error", "conversion"),
    ("key-with-try-cast", KEYS, KK + "join stdin b on a.id = try_cast(b.ref as bigint)", "same"),
    ("keys-of-a-column-that-mixes-types", MIXED, KK + "join stdin b on a.p = b.q order by a.id, b.id", "differs", "D-013",
     ["id", "other"], [[1, 2], [2, 1], [3, 3]]),

    # A conversion that fails beside the other sides of ON.
    ("on-conversion-fails-in-a-pair-that-the-other-sides-keep", KEYS, KK + "join stdin b on a.id = b.id and b.ref::int > 1", "error", "conversion"),
    ("on-conversion-beside-a-side-of-the-same-table", KEYS, KK + "join stdin b on a.id = b.id and a.ref::int > 1 and a.k = '1'", "same"),
    ("on-conversion-in-the-key-beside-a-side-of-the-same-table", KEYS, KK + "join stdin b on a.ref::int = b.id and a.k = '1'", "same"),
    ("left-join-on-conversion-after-a-side-of-the-left-table", KEYS, KK + "left join stdin b on a.id = b.id and a.k = '1' and a.ref::int > 1", "same"),
    ("left-join-on-conversion-beside-a-side-of-the-right-table", KEYS, KK + "left join stdin b on a.id = b.id and b.ref::int > 1 and b.k = '1'", "same"),
    ("on-conversion-beside-a-side-of-the-other-table", KEYS, KK + "join stdin b on a.id = b.id and a.ref::int > 1 and b.k = '1'", "differs", "D-029",
     ["id", "other"], [[1, 1]]),
    ("where-conversion-beside-a-side-of-the-other-table", KEYS, KK + "join stdin b on a.id = b.id where a.ref::int > 1 and b.k = '1'", "differs", "D-029",
     ["id", "other"], [[1, 1]]),
    ("left-join-on-conversion-before-a-side-of-the-left-table", KEYS, KK + "left join stdin b on a.id = b.id and a.ref::int > 1 and a.k = '1'", "differs", "D-029",
     ["id", "other"], [[1, 1], [2, None], [3, None]]),

    # The order of the rows without ORDER BY.
    ("rows-follow-the-left-table-and-then-the-right", L, AB + "join stdin b on a.epic = b.epic", "order",
     [["a", "a"], ["a", "b"], ["b", "a"], ["b", "b"], ["c", "c"]]),
    ("left-join-keeps-a-row-without-a-match-in-its-place", L, AB + "left join stdin b on list_contains(a.deps, b.id)", "order",
     [["a", "b"], ["a", "c"], ["b", None], ["c", "b"], ["d", None]]),
    ("right-join-follows-the-left-table-first", L, AB + "right join stdin b on a.id = b.deps[1]", "order",
     [["b", "a"], ["b", "c"], [None, "b"], [None, "d"]]),
    ("full-join-has-the-rows-of-the-right-table-alone-last", L, "select a.id, b.id as other from (select * from stdin where lane = 'ready') a full join (select * from stdin where lane = 'done') b on a.epic = b.epic", "order",
     [["a", "b"], ["d", None], [None, "c"]]),
    ("two-tables-with-a-comma-follow-the-left-table-first", L, AB[:-1] + ", stdin b where a.lane = 'ready' and b.lane = 'done'", "order",
     [["a", "b"], ["a", "c"], ["d", "b"], ["d", "c"]]),

    # Two places of one input.
    ("two-places", P, "select t.id, e.title from stdin.tasks t join stdin.epics e on t.epic = e.id order by t.id", "place"),
    ("two-places-left-join", P, "select t.id, e.title from stdin.tasks t left join stdin.epics e on t.epic = e.id order by t.id", "place"),
    ("two-places-right-join", P, "select t.id, e.title from stdin.tasks t right join stdin.epics e on t.epic = e.id order by e.title, t.id", "place"),
    ("two-places-full-join", P, "select t.id, e.id as epic from stdin.tasks t full join stdin.epics e on t.epic = e.id order by t.id, e.id", "place"),
    ("two-places-with-a-comma", P, "select t.id, e.title from stdin.tasks t, stdin.epics e where t.epic = e.id order by t.id", "place"),
    ("two-places-by-their-names", P, "select tasks.id, epics.title from stdin.tasks join stdin.epics on tasks.epic = epics.id order by tasks.id", "place"),
    ("two-places-by-their-whole-names", P, "select stdin.tasks.id, stdin.epics.title from stdin.tasks join stdin.epics on stdin.tasks.epic = stdin.epics.id order by stdin.tasks.id", "place"),
    ("two-places-star", P, "select * from stdin.tasks t join stdin.epics e on t.epic = e.id order by t.id", "place"),
    ("two-places-using", P, "select * from stdin.tasks t left join stdin.epics e using (n) order by t.id", "place"),
    ("two-places-count-for-each-row", P, "select e.title, count(t.id) as tasks from stdin.epics e left join stdin.tasks t on t.epic = e.id group by e.title order by e.title", "place"),
    ("two-places-rows-without-a-match", P, "select e.id from stdin.epics e left join stdin.tasks t on t.epic = e.id where t.id is null order by e.id", "place"),
    ("place-beside-the-whole-input", P, "select t.id, s.total from stdin.tasks t cross join stdin s order by t.id", "place"),
    ("place-joined-with-a-query-over-a-place", P, "select t.id, x.title from stdin.tasks t join (select id, title from stdin.epics where n > 10) x on x.id = t.epic order by t.id", "place"),
    ("place-joined-with-a-name-of-with", P, "with e as (select * from stdin.epics where n is not null) select t.id, e.title from stdin.tasks t left join e on e.id = t.epic order by t.id", "place"),
    ("in-a-query-over-another-place", P, "select t.id from stdin.tasks t where t.epic in (select id from stdin.epics where n >= 20) order by t.id", "place"),
    ("not-in-a-query-over-another-place", P, "select e.id from stdin.epics e where e.id not in (select epic from stdin.tasks where epic is not null) order by e.id", "place"),
    ("not-in-a-query-over-another-place-with-a-null", P, "select e.id from stdin.epics e where e.id not in (select epic from stdin.tasks) order by e.id", "place"),
]


def duckdb(source, sql):
    """Returns (columns, rows, error) of sql over source on DuckDB."""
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
    done = subprocess.run(args + ["-c", sql], capture_output=True, text=True)
    if done.returncode != 0 or done.stderr.strip():
        return None, None, done.stderr.strip().split("\n")[0]
    out = done.stdout.strip()
    if out in ("", "[]"):
        described = subprocess.run(args + ["-c", "describe " + sql], capture_output=True, text=True)
        return [c["column_name"] for c in json.loads(described.stdout)], [], None
    rows = json.loads(out, object_pairs_hook=lambda pairs: pairs)
    return [name for name, _ in rows[0]], [[v for _, v in row] for row in rows], None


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
        keys = ['"name": ' + cell(name)]
        if isinstance(source, str):
            keys.append('"input": ' + cell(source))
        else:
            keys.append('"input": [' + ", ".join(json.dumps(row) for row in source) + "]")
        keys.append('"sql": ' + cell(sql))
        keys.append('"expect": "same"' if mode == "stops" else '"expect": "unsupported"')
        if mode == "stops":
            if not err:
                sys.exit("%s: DuckDB runs it" % name)
            keys.append('"error": ' + cell(rest[0]))
        elif mode in ("same", "never"):
            if err:
                sys.exit("%s: DuckDB refuses it: %s" % (name, err))
        elif mode == "error":
            if not err:
                sys.exit("%s: DuckDB runs it" % name)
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
            keys.append('"then": "differs: %s"' % rest[0])
            keys.append('"returns": ' + table(rest[1], rest[2]))
        else:
            sys.exit("%s: the mode %s is not known" % (name, mode))
        out.append("  {\n    " + ",\n    ".join(keys) + "\n  }")
        said = err if err else json.dumps([dict(zip(columns, row)) if len(set(columns)) == len(columns) else row for row in rows], ensure_ascii=False)
        if not err and len(set(columns)) != len(columns):
            said = "columns " + ", ".join(columns) + ": " + said
        answers.append("%s [%s]\n  SQL    %s\n  DuckDB %s\n" % (name, " ".join([mode] + [str(r) for r in rest[:1] if isinstance(r, str)]), sql, said))
    with open(os.path.join(ROOT, "testdata", "parity", "join.json"), "w") as f:
        f.write("[\n" + ",\n".join(out) + "\n]\n")
    with open(os.path.join(HERE, "answers.txt"), "w") as f:
        f.write("\n".join(answers))
    print(len(out), "cases")


main()
