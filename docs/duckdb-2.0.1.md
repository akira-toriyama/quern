# DuckDB 2.0.1, measured

What DuckDB 2.0.1 returns for the queries and inputs that the design of quern depends on.
[design.md](design.md) and [duckdb-differences.md](duckdb-differences.md) say what quern does.

Measured on 2026-12-22 and 2026-12-23 on macOS (arm64) with the binary that [`scripts/duckdb.sh`](../scripts/duckdb.sh)
provides. The inputs are made up. Rules that come from the source of DuckDB link to the tag `v2.0.1`.

## Run it again

Every block below is a transcript of a shell at the root of this repository, after these definitions. `q` runs
one query, and `on` runs it on a machine in another time zone or with a `TimeZone` setting. Both leave out the part of an
error that repeats the query.

```sh
duckdb="$(sh scripts/duckdb.sh)"
input="$(mktemp "${TMPDIR:-/tmp}/quern.XXXXXX")"

# on <time zone of the machine> <TimeZone setting, or ''> <json> <sql>
on() {
  printf '%s' "$3" > "$input"
  TZ="$1" "$duckdb" -no-init -json \
    -cmd "set autoinstall_known_extensions=false; ${2:+set TimeZone='$2'}" \
    -cmd "create view stdin as select * from read_json('$input', sample_size=-1)" \
    -c "$4" 2>&1 | sed -n '/^LINE /q; /./p'
}
q() { on UTC '' "$@"; }
types() { q "$1" "select column_name, column_type from (describe stdin)"; }
```

## Silent traps

```console
$ tasks='[{"id":"a","lane":"ready","value":3,"repos":["x","y"]},
>  {"id":"b","lane":"done","value":null,"repos":[]},
>  {"id":"c","lane":"done","value":5,"repos":null},
>  {"id":"d","value":3,"repos":["y"]}]'
```

`unnest` drops the row of an empty array and the row of a NULL. `left join unnest(…) on true` keeps both:

```console
$ q "$tasks" "select id, repo from stdin, unnest(stdin.repos) u(repo)"
[{"id":"a","repo":"x"},
{"id":"a","repo":"y"},
{"id":"d","repo":"y"}]
$ q "$tasks" "select id, unnest(repos) as repo from stdin"
[{"id":"a","repo":"x"},
{"id":"a","repo":"y"},
{"id":"d","repo":"y"}]
$ q "$tasks" "select id, repo from stdin left join unnest(stdin.repos) u(repo) on true order by id, repo"
[{"id":"a","repo":"x"},
{"id":"a","repo":"y"},
{"id":"b","repo":null},
{"id":"c","repo":null},
{"id":"d","repo":"y"}]
```

A negated comparison is NULL when one side is NULL, and the row drops out. This holds for `NOT` in front of any
condition that is NULL, not only for `!=`, `<>` and `NOT IN`:

```console
$ q "$tasks" "select id from stdin where value != 3"
[{"id":"c"}]
$ q "$tasks" "select id from stdin where value <> 3"
[{"id":"c"}]
$ q "$tasks" "select id from stdin where not (value = 3)"
[{"id":"c"}]
$ q "$tasks" "select id from stdin where value is distinct from 3"
[{"id":"b"},
{"id":"c"}]
$ q "$tasks" "select id from stdin where lane not in ('done')"
[{"id":"a"}]
$ q "$tasks" "select id from stdin where lane not in ('done', null)"
[]
$ q "$tasks" "select id from stdin where not list_contains(repos, 'x')"
[{"id":"b"},
{"id":"d"}]
```

A value that no row has gives zero rows and exit code 0:

```console
$ q "$tasks" "select id from stdin where lane = 'redy'"
[]
```

## Empty input and keys that no row has

A key that no row has is an error. Empty input has one column, `json`, so every key is one:

```console
$ q "$tasks" "select id, due from stdin"
Binder Error: Referenced column "due" not found in FROM clause!
Candidate bindings: "lane", "repos"
$ types '[]'
[{"column_name":"json","column_type":"JSON"}]
$ q '[]' "select * from stdin"
[]
$ q '[]' "select id, lane from stdin"
Binder Error: Referenced column "id" not found in FROM clause!
Candidate bindings: "json"
```

No input at all (zero bytes) gives the same results as `[]`.

## A column that is null in every row

Its type is `"NULL"`:

```console
$ open='[{"id":"a","closed":null,"n":2},{"id":"b","closed":null,"n":1}]'
$ types "$open"
[{"column_name":"id","column_type":"VARCHAR"},
{"column_name":"closed","column_type":"\"NULL\""},
{"column_name":"n","column_type":"BIGINT"}]
```

A comparison with any type is NULL, and so are most functions and operators. None of these is an error:

```console
$ q "$open" "select id from stdin where closed = 'x'"
[]
$ q "$open" "select id from stdin where closed >= '2026-12-14'"
[]
$ q "$open" "select id from stdin where closed != 3"
[]
$ q "$open" "select id from stdin where closed is null"
[{"id":"a"},
{"id":"b"}]
$ q "$open" "select id from stdin where closed is distinct from 3"
[{"id":"a"},
{"id":"b"}]
$ q "$open" "select upper(closed) as a, closed + 1 as b, closed.x as c, closed[1] as d from stdin limit 1"
[{"a":null,"b":null,"c":null,"d":null}]
$ q "$open" "select count(closed) as n, max(closed) as m, sum(closed) as s from stdin"
[{"n":0,"m":null,"s":null}]
```

`coalesce` takes the type of its other argument, and sorting treats the rows as equal:

```console
$ q "$open" "select id, coalesce(closed, '-') as a, coalesce(closed, 0) as b, coalesce(closed, n) as c from stdin"
[{"id":"a","a":"-","b":0,"c":2},
{"id":"b","a":"-","b":0,"c":1}]
$ q "$open" "select id from stdin order by closed, n"
[{"id":"b"},
{"id":"a"}]
$ q "$open" "select id from stdin order by closed desc, n"
[{"id":"b"},
{"id":"a"}]
```

`unnest` in `FROM` stops with an error. So does a call that fits several overloads of a function or an operator equally
well, and most of those take dates and times:

```console
$ q "$open" "select id, t from stdin, unnest(closed) u(t)"
Binder Error: UNNEST requires a single list or array as input
$ q "$open" "select id, unnest(closed) as t from stdin"
[]
$ q "$open" "select date_trunc('day', closed) as d from stdin" | head -1
Binder Error: Could not choose a best candidate function for the function call "date_trunc(STRING_LITERAL, "NULL")". In order to select one, please add explicit type casts.
$ q "$open" "select closed + interval 1 day as d from stdin" | head -1
Binder Error: Could not choose a best candidate function for the function call "+("NULL", INTERVAL)". In order to select one, please add explicit type casts.
```

`year`, `date_part`, `extract` and `at time zone` stop in the same way as `date_trunc`. `date_diff` stops too, unless its
other argument has the type of a date or a time. `strftime` and a cast are NULL:

```console
$ q "$open" "select date_diff('day', closed, '2026-12-16') as n from stdin" | head -1 | cut -c1-80
Binder Error: Could not choose a best candidate function for the function call "
$ q "$open" "select date_diff('day', closed, now()) as a, strftime(closed, '%Y') as b, closed::date as c from stdin limit 1"
[{"a":null,"b":null,"c":null}]
```

DuckDB chooses the overload whose parameter costs it least to convert a `"NULL"` to, and stops where two cost the same.
A `BIGINT` costs least, then a `DOUBLE`, then a `DATE`, a `TIME` and an `INTERVAL` alike, a `TIMESTAMP`, a
`TIMESTAMP WITH TIME ZONE`, and a `VARCHAR` (`TargetTypeCost` in `src/function/cast_rules.cpp`). `last_day`, `julian`,
`dayname` and `monthname` have no overload for a `TIME` or an `INTERVAL`, so they are those of a `DATE`. `epoch_ms` is
that of a `BIGINT`, which gives a `TIMESTAMP`. The call is a NULL of the type that the chosen overload declares, and
DuckDB makes it before it reads a row. Such a NULL of the type `VARCHAR` takes the type of what stands beside it, as a
text in quotes does (measured on 2027-01-01):

```console
$ q "$open" "select typeof(last_day(closed)) as a, typeof(julian(closed)) as b, typeof(dayname(closed)) as c, typeof(epoch_ms(closed)) as d from stdin limit 1"
[{"a":"DATE","b":"DOUBLE","c":"VARCHAR","d":"TIMESTAMP"}]
$ q "$open" "select coalesce(last_day(closed), '2026-01-05') > '2026-01-1' as a, coalesce(dayname(closed), 1) as b from stdin limit 1"
[{"a":true,"b":1}]
$ q "$open" "select hour(closed) as h from stdin" | head -4
Binder Error: Could not choose a best candidate function for the function call "hour("NULL")". In order to select one, please add explicit type casts.
	Candidate functions:
	"hour"(ts INTERVAL) -> BIGINT
	"hour"(ts TIME) -> BIGINT
```

## Dates and times

### Types and printing

A string with an offset is a `TIMESTAMP WITH TIME ZONE`. DuckDB keeps the instant and not the offset, and prints it in
the time zone of the session, which is that of the machine unless `TimeZone` is set:

```console
$ times='[{"id":"a","updated":"2026-12-16T17:10:00+09:00"},
>  {"id":"b","updated":"2026-12-14T00:00:00+09:00"},
>  {"id":"c","updated":"2026-12-13T20:00:00+09:00"}]'
$ types "$times"
[{"column_name":"id","column_type":"VARCHAR"},
{"column_name":"updated","column_type":"TIMESTAMP WITH TIME ZONE"}]
$ on Asia/Tokyo '' "$times" "select id, updated from stdin"
[{"id":"a","updated":"2026-12-16 17:10:00+09"},
{"id":"b","updated":"2026-12-14 00:00:00+09"},
{"id":"c","updated":"2026-12-13 20:00:00+09"}]
$ on UTC '' "$times" "select id, updated from stdin"
[{"id":"a","updated":"2026-12-16 08:10:00+00"},
{"id":"b","updated":"2026-12-13 15:00:00+00"},
{"id":"c","updated":"2026-12-13 11:00:00+00"}]
```

### A literal without an offset

It is read in the time zone of the session, so the same query returns different rows on different machines:

```console
$ on Asia/Tokyo '' "$times" "select id from stdin where updated >= '2026-12-14'"
[{"id":"a"},
{"id":"b"}]
$ on UTC '' "$times" "select id from stdin where updated >= '2026-12-14'"
[{"id":"a"}]
$ on UTC '' "$times" "select id from stdin where updated >= '2026-12-14T00:00:00+09:00'"
[{"id":"a"},
{"id":"b"}]
```

A cast to a date, `date_trunc`, `extract` and a cast to a string depend on the time zone too:

```console
$ days="select id, updated::date as d, date_trunc('day', updated) as t, extract(hour from updated) as h from stdin"
$ on Asia/Tokyo '' "$times" "$days"
[{"id":"a","d":"2026-12-16","t":"2026-12-16 00:00:00+09","h":17},
{"id":"b","d":"2026-12-14","t":"2026-12-14 00:00:00+09","h":0},
{"id":"c","d":"2026-12-13","t":"2026-12-13 00:00:00+09","h":20}]
$ on UTC '' "$times" "$days"
[{"id":"a","d":"2026-12-16","t":"2026-12-16 00:00:00+00","h":8},
{"id":"b","d":"2026-12-13","t":"2026-12-13 00:00:00+00","h":15},
{"id":"c","d":"2026-12-13","t":"2026-12-13 00:00:00+00","h":11}]
```

### A fixed offset as the time zone

`TimeZone` takes a fixed offset with `GMT` in front, as in `GMT+09:00`. An offset alone is an error. With `UTC` in front
the minutes are dropped without an error:

```console
$ show="select current_setting('TimeZone') as zone, updated from stdin limit 1"
$ on UTC 'GMT+09:00' "$times" "$show"
[{"zone":"GMT+09:00","updated":"2026-12-16 17:10:00+09"}]
$ on UTC 'GMT-03:30' "$times" "$show"
[{"zone":"GMT-03:30","updated":"2026-12-16 04:40:00-03:30"}]
$ on UTC '+09:00' "$times" "$show"
Not implemented Error: Unknown TimeZone '+09:00'!
Candidate time zones: "GMT0"
$ on UTC 'UTC+09:00' "$times" "$show"
[{"zone":"Etc/GMT-9","updated":"2026-12-16 17:10:00+09"}]
$ on UTC 'UTC+05:30' "$times" "$show"
[{"zone":"Etc/GMT-5","updated":"2026-12-16 13:10:00+05"}]
```

In the `Etc` names the sign is reversed: `Etc/GMT-9` is nine hours ahead of UTC.

With `TimeZone` set, the time zone of the machine has no effect. These are the results of the machine in Tokyo:

```console
$ on America/New_York 'GMT+09:00' "$times" "select id from stdin where updated >= '2026-12-14'"
[{"id":"a"},
{"id":"b"}]
$ on America/New_York 'GMT+09:00' "$times" "$days"
[{"id":"a","d":"2026-12-16","t":"2026-12-16 00:00:00+09","h":17},
{"id":"b","d":"2026-12-14","t":"2026-12-14 00:00:00+09","h":0},
{"id":"c","d":"2026-12-13","t":"2026-12-13 00:00:00+09","h":20}]
```

### Values with several offsets, or none

Several offsets still give one `TIMESTAMP WITH TIME ZONE`, which sorts by the instant:

```console
$ mixed='[{"id":"a","due":"2026-12-16T17:10:00+09:00"},{"id":"b","due":"2026-12-16T09:00:00Z"}]'
$ types "$mixed"
[{"column_name":"id","column_type":"VARCHAR"},
{"column_name":"due","column_type":"TIMESTAMP WITH TIME ZONE"}]
$ q "$mixed" "select id, due from stdin order by due desc"
[{"id":"b","due":"2026-12-16 09:00:00+00"},
{"id":"a","due":"2026-12-16 08:10:00+00"}]
```

Strings without an offset are a `TIMESTAMP`. A comparison with a string literal ignores the offset in the literal. A
comparison with a `timestamptz` reads the column in the time zone of the session:

```console
$ naive='[{"id":"a","ts":"2026-12-16T17:10:00"}]'
$ types "$naive"
[{"column_name":"id","column_type":"VARCHAR"},
{"column_name":"ts","column_type":"TIMESTAMP"}]
$ q "$naive" "select id from stdin where ts = '2026-12-16T17:10:00+09:00'"
[{"id":"a"}]
$ on Asia/Tokyo '' "$naive" "select id from stdin where ts = timestamptz '2026-12-16 17:10:00+09'"
[{"id":"a"}]
$ on UTC '' "$naive" "select id from stdin where ts = timestamptz '2026-12-16 17:10:00+09'"
[]
```

### Arithmetic and text

The difference of two times is an `INTERVAL`, and a time plus an `INTERVAL` is a time:

```console
$ q "$mixed" "select max(due) - min(due) as d from stdin"
[{"d":"00:50:00"}]
$ q "$times" "select updated + interval 1 day as d from stdin limit 1"
[{"d":"2026-12-17 08:10:00+00"}]
```

A string literal is converted to the type of the column, and a literal that does not convert is an error. In `coalesce`
that error appears only if a row is NULL:

```console
$ dues='[{"id":"a","due":"2026-12-16"},{"id":"b","due":null}]'
$ q "$times" "select id from stdin where updated > 'x'"
Conversion Error: invalid timestamp field format: "x", expected format is (YYYY-MM-DD HH:MM[:SS[.US]][±HH[:MM[:SS]]| ZONE])
$ q "$dues" "select id, coalesce(due, '-') as due from stdin"
Conversion Error: invalid date field format: "-", expected format is (YYYY-MM-DD)
$ q "$dues" "select id, coalesce(due, '-') as due from stdin where due is not null"
[{"id":"a","due":"2026-12-16"}]
$ q "$dues" "select id, coalesce(due::varchar, '-') as due from stdin"
[{"id":"a","due":"2026-12-16"},
{"id":"b","due":"-"}]
```

String functions and `LIKE` do not take a date or a time. `||` and `concat` do:

```console
$ q "$times" "select left(updated, 10) as d from stdin" | head -1
Binder Error: No function matches the given name and argument types 'left(TIMESTAMP WITH TIME ZONE, INTEGER_LITERAL)'. You might need to add explicit type casts.
$ q "$times" "select id from stdin where updated like '2026-12-16%'" | head -1
Binder Error: No function matches the given name and argument types '~~(TIMESTAMP WITH TIME ZONE, STRING_LITERAL)'. You might need to add explicit type casts.
$ q "$times" "select updated[1:10] as d from stdin"
Binder Error: ARRAY_SLICE can only operate on LISTs and VARCHARs
$ q "$times" "select updated || '' as s from stdin limit 1"
[{"s":"2026-12-16 08:10:00+00"}]
```

### A column of times that is a string

One value that is not a time, or a mix of values with and without an offset, makes the column a `VARCHAR`. A
comparison with a string literal compares text. A comparison with a date or a time is an error:

```console
$ text='[{"id":"a","due":"2026-12-16T17:10:00+09:00"},{"id":"b","due":"2026-12-16T09:00:00Z"},{"id":"c","due":""}]'
$ types "$text"
[{"column_name":"id","column_type":"VARCHAR"},
{"column_name":"due","column_type":"VARCHAR"}]
$ q "$text" "select id from stdin where due > '2026-12-16T10:00:00Z'"
[{"id":"a"}]
$ q "$text" "select id from stdin where due >= timestamptz '2026-12-14 00:00:00+09'"
Binder Error: Cannot compare values of type VARCHAR and type TIMESTAMP WITH TIME ZONE - an explicit cast is required
$ q "$text" "select id from stdin where try_cast(due as timestamptz) > '2026-12-16T08:30:00Z'"
[{"id":"b"}]
```

The first comparison returns `a`, which is the instant `08:10:00Z` and so before the literal.

## Shapes that furrow and facet print

### An array whose elements are not objects

`facet query --tags` prints one. The column is named `json`, and its type comes from the elements:

```console
$ types '["web","190"]'
[{"column_name":"json","column_type":"VARCHAR"}]
$ q '["web","190"]' "select * from stdin"
[{"json":"web"},
{"json":"190"}]
$ q '["web","190"]' "select json from stdin where json = '190'"
[{"json":"190"}]
$ q '["web","190"]' "select tag from stdin as t(tag)"
[{"tag":"web"},
{"tag":"190"}]
$ types '["web",1]'
[{"column_name":"json","column_type":"JSON"}]
```

### An object that is null in some rows

`facet` is NULL in `facet query --windows` for a window that facet does not manage. A field of a NULL object is NULL:

```console
$ windows='[{"id":1,"facet":{"floating":false,"mark":null,"tags":["web"]}},
>  {"id":2,"facet":{"floating":true,"mark":null,"tags":[]}},
>  {"id":3,"facet":null}]'
$ types "$windows"
[{"column_name":"id","column_type":"BIGINT"},
{"column_name":"facet","column_type":"STRUCT(floating BOOLEAN, mark \"NULL\", tags VARCHAR[])"}]
$ q "$windows" "select id, facet.tags as tags from stdin"
[{"id":1,"tags":["web"]},
{"id":2,"tags":[]},
{"id":3,"tags":null}]
$ q "$windows" "select id from stdin where list_contains(facet.tags, 'web')"
[{"id":1}]
$ q "$windows" "select id from stdin where not facet.floating"
[{"id":1}]
$ q "$windows" "select id from stdin where facet.floating is not true"
[{"id":1},
{"id":3}]
```

If the object is null in every row, its type is `"NULL"` and any field of it is NULL, even one that never exists.
[`unnest` in `FROM`](#a-column-that-is-null-in-every-row) stops with an error:

```console
$ unmanaged='[{"id":1,"facet":null},{"id":2,"facet":null}]'
$ q "$unmanaged" "select id, facet.tags as a, facet.nope as b from stdin"
[{"id":1,"a":null,"b":null},
{"id":2,"a":null,"b":null}]
$ q "$unmanaged" "select id, t from stdin, unnest(facet.tags) u(t)"
Binder Error: UNNEST requires a single list or array as input
```

### An array that is empty in every row

Its type is `JSON[]`. A string that is compared with an element is then parsed as JSON, and a string that is not JSON
is an error. A query that turns the elements into rows first, such as `= any(…)`, compares nothing and does not stop.
Every one of these queries works as soon as one row has an element that makes the type `VARCHAR[]`:

```console
$ untagged='[{"id":1,"tags":[]},{"id":2,"tags":[]}]'
$ types "$untagged"
[{"column_name":"id","column_type":"BIGINT"},
{"column_name":"tags","column_type":"JSON[]"}]
$ q "$untagged" "select id from stdin where list_contains(tags, 'web')"
Conversion Error: Malformed JSON at byte 0 of input: unexpected character.  Input: "web"
$ q "$untagged" "select id from stdin where tags[1] = 'web'"
Conversion Error: Malformed JSON at byte 0 of input: unexpected character.  Input: "web"
$ q "$untagged" "select id from stdin where 'web' = any(tags)"
[]
$ q "$untagged" "select id from stdin where list_contains(tags, '190')"
[]
$ q "$untagged" "select id, t from stdin, unnest(tags) u(t)"
[]
$ q '[{"id":1,"tags":[]},{"id":2,"tags":["cli"]}]' "select id from stdin where list_contains(tags, 'web')"
[]
```

### An empty object

`meta` in `furrow epic ls --json` can be one. An object that is empty in every row is a `MAP(VARCHAR, JSON)`. Any key of it
is NULL. A comparison with a string stops as it does for an empty array, but only if the input has more than one row:

```console
$ empty='[{"id":"a","meta":{}},{"id":"b","meta":{}}]'
$ q "$empty" "select typeof(meta) as t, meta, meta.gh as v from stdin limit 1"
[{"t":"MAP(VARCHAR, JSON)","meta":{},"v":null}]
$ q "$empty" "select id from stdin where meta.gh = 'x'"
Conversion Error: Malformed JSON at byte 0 of input: unexpected character.  Input: "x"
$ q '[{"id":"a","meta":{}}]' "select id from stdin where meta.gh = 'x'"
[]
```

If one row has a key, the object is a `STRUCT`. A key that no row has is then an error, and an empty object is printed
with every key:

```console
$ metas='[{"id":"a","meta":{}},{"id":"b","meta":{"gh":"x"}}]'
$ q "$metas" "select typeof(meta) as t, meta from stdin"
[{"t":"STRUCT(gh VARCHAR)","meta":{"gh":null}},
{"t":"STRUCT(gh VARCHAR)","meta":{"gh":"x"}}]
$ q "$metas" "select id from stdin where meta.nope = 'x'"
Binder Error: Could not find key "nope" in struct
Candidate Entries: "gh"
```

If the keys are rare it is a `MAP` again, and a key that no row has is NULL. Rare means that a key is, on average, in
less than a tenth of the objects. `sparse` prints one object with a key after the given number of empty ones:

```console
$ sparse() { awk -v n="$1" 'BEGIN { printf "["; for (i = 1; i <= n; i++) printf "{\"meta\":{}},"; print "{\"meta\":{\"gh\":\"x\"}}]" }'; }
$ q "$(sparse 9)" "select typeof(meta) as t from stdin limit 1"
[{"t":"STRUCT(gh VARCHAR)"}]
$ q "$(sparse 10)" "select typeof(meta) as t, meta.nope as v from stdin limit 1"
[{"t":"MAP(VARCHAR, VARCHAR)","v":null}]
```

## Which type a string gets

DuckDB tries `TIME`, `DATE`, `TIMESTAMP WITH TIME ZONE`, `TIMESTAMP` and `UUID` in this order
([source](https://github.com/duckdb/duckdb/blob/v2.0.1/extension/json/json_schema_inference.cpp#L144-L145)). The
first type that reads every value of the column wins, and a NULL counts for every type. If none does, the column is a
`VARCHAR`.

- `DATE` and `TIMESTAMP` are read with a fixed list of formats
  ([source](https://github.com/duckdb/duckdb/blob/v2.0.1/extension/json/json_scan.cpp#L38-L43)), and one format has to
  read every value. The list has no format for `T` with a fraction and no offset, and none without seconds.
- `TIMESTAMP WITH TIME ZONE` needs an offset or a `Z` in every value. It has no list of formats, so one column can mix
  spellings.
- `DATE`, `TIMESTAMP` and `TIMESTAMP WITH TIME ZONE` ignore spaces around a value. They also read the words `epoch`,
  `infinity` and `-infinity` in any case, next to a value in any format.

`t` prints the type and the values, and the table holds its results. Values that belong to one column are separated by a
comma:

```console
$ t() { q "[$1]" "select typeof(json) as t, json as v from stdin"; }
$ t '"2026-9-1"'
[{"t":"DATE","v":"2026-09-01"}]
$ t '" 2026-12-16 ","Epoch"'
[{"t":"DATE","v":"2026-12-16"},
{"t":"DATE","v":"1970-01-01"}]
$ t '"2026-12-16T17:10:00Z","infinity"'
[{"t":"TIMESTAMP WITH TIME ZONE","v":"2026-12-16 17:10:00+00"},
{"t":"TIMESTAMP WITH TIME ZONE","v":"infinity"}]
```

| Values | Type | Printed by DuckDB, in UTC |
|---|---|---|
| `"17:10"` | `TIME` | `"17:10:00"` |
| `"7:10"` | `TIME` | `"07:10:00"` |
| `"24:00"` | `TIME` | `"24:00:00"` |
| `"17:10:00.123"` | `TIME` | `"17:10:00.123"` |
| `"07:1"` | `VARCHAR` | `"07:1"` |
| `"25:00"` | `VARCHAR` | `"25:00"` |
| `"17:10:00+09:00"` | `VARCHAR` | `"17:10:00+09:00"` |
| `"5:10 PM"` | `VARCHAR` | `"5:10 PM"` |
| `"2026-12-16"` | `DATE` | `"2026-12-16"` |
| `"2026-9-1"` | `DATE` | `"2026-09-01"` |
| `"26-12-16"` | `DATE` | `"2026-12-16"` |
| `"12-16-2026"` | `DATE` | `"2026-12-16"` |
| `"01-02-2026"` | `DATE` | `"2026-02-01"` |
| `"13-01-2026"`, `"01-13-2026"` | `VARCHAR` | `"13-01-2026"`, `"01-13-2026"` |
| `"epoch"` | `DATE` | `"1970-01-01"` |
| `"infinity"` | `DATE` | `"infinity"` |
| `"2026/12/16"` | `VARCHAR` | `"2026/12/16"` |
| `"20261216"` | `VARCHAR` | `"20261216"` |
| `"2026-12"` | `VARCHAR` | `"2026-12"` |
| `"2026-02-30"` | `VARCHAR` | `"2026-02-30"` |
| `"2026-12-16"`, `""` | `VARCHAR` | `"2026-12-16"`, `""` |
| `"2026-12-16"`, `null` | `DATE` | `"2026-12-16"`, `null` |
| `"2026-12-16"`, `3` | `JSON` | `"2026-12-16"`, `3` |
| `"2026-12-16T17:10:00+09:00"` | `TIMESTAMP WITH TIME ZONE` | `"2026-12-16 08:10:00+00"` |
| `"2026-12-16T17:10:00Z"` | `TIMESTAMP WITH TIME ZONE` | `"2026-12-16 17:10:00+00"` |
| `"2026-12-16T17:10Z"` | `TIMESTAMP WITH TIME ZONE` | `"2026-12-16 17:10:00+00"` |
| `"2026-12-16 17:10:00+09"` | `TIMESTAMP WITH TIME ZONE` | `"2026-12-16 08:10:00+00"` |
| `"2026-1-6T09:05:00Z"` | `TIMESTAMP WITH TIME ZONE` | `"2026-01-06 09:05:00+00"` |
| `"26-12-16T10:00:00Z"` | `TIMESTAMP WITH TIME ZONE` | `"0026-12-16 10:00:00+00"` |
| `"2026-12-16T17:10:00.123456+0900"` | `TIMESTAMP WITH TIME ZONE` | `"2026-12-16 08:10:00.123456+00"` |
| `"2026-12-16T17:10:00Z"`, `"2026-12-16 17:10:00+09"` | `TIMESTAMP WITH TIME ZONE` | `"2026-12-16 17:10:00+00"`, `"2026-12-16 08:10:00+00"` |
| `"2026-12-16T17:10:00+9"` | `VARCHAR` | `"2026-12-16T17:10:00+9"` |
| `"2026-12-16T17:10:00 +09:00"` | `VARCHAR` | `"2026-12-16T17:10:00 +09:00"` |
| `"2026-12-16T17:10:00z"` | `VARCHAR` | `"2026-12-16T17:10:00z"` |
| `"2026-12-16T17:10:00Z"`, `"2026-12-16T17:10:00"` | `VARCHAR` | `"2026-12-16T17:10:00Z"`, `"2026-12-16T17:10:00"` |
| `"2026-12-16T17:10:00Z"`, `"2026-12-16"` | `VARCHAR` | `"2026-12-16T17:10:00Z"`, `"2026-12-16"` |
| `"2026-12-16T17:10:00"` | `TIMESTAMP` | `"2026-12-16 17:10:00"` |
| `"2026-12-16 17:10:00"` | `TIMESTAMP` | `"2026-12-16 17:10:00"` |
| `"2026-1-6T9:05:00"` | `TIMESTAMP` | `"2026-01-06 09:05:00"` |
| `"2026-12-16 17:10:00.123"` | `TIMESTAMP` | `"2026-12-16 17:10:00.123"` |
| `"2026-12-16T17:10:00.123"` | `VARCHAR` | `"2026-12-16T17:10:00.123"` |
| `"2026-12-16T17:10"` | `VARCHAR` | `"2026-12-16T17:10"` |
| `"2026-12-16T17:10:00"`, `"2026-12-16 17:10:00"` | `VARCHAR` | `"2026-12-16T17:10:00"`, `"2026-12-16 17:10:00"` |
| `"2026-12-16T17:10:00"`, `"2026-12-16"` | `VARCHAR` | `"2026-12-16T17:10:00"`, `"2026-12-16"` |
| `"12-16-2026 05:10:00 PM"` | `TIMESTAMP` | `"2026-12-16 17:10:00"` |
| `"550e8400-e29b-41d4-a716-446655440000"` | `UUID` | `"550e8400-e29b-41d4-a716-446655440000"` |
| `"550E8400-E29B-41D4-A716-446655440000"` | `UUID` | `"550e8400-e29b-41d4-a716-446655440000"` |
| `"550e8400e29b41d4a716446655440000"` | `VARCHAR` | `"550e8400e29b41d4a716446655440000"` |
| `"{550e8400-e29b-41d4-a716-446655440000}"` | `VARCHAR` | `"{550e8400-e29b-41d4-a716-446655440000}"` |
| `"190"` | `VARCHAR` | `"190"` |
| `"1.5"` | `VARCHAR` | `"1.5"` |
| `"true"` | `VARCHAR` | `"true"` |
| `""` | `VARCHAR` | `""` |

### The format of each value

One format has to read all values before the column is a `DATE` or a `TIMESTAMP`. To read the values, DuckDB then picks
a format for each of them again, and tries the list from the last format to the first
([source](https://github.com/duckdb/duckdb/blob/v2.0.1/extension/json/json_functions/json_transform.cpp#L470-L497)). The
first value starts at the end of the list, and every other value at the format of the first. So one column can mix
formats, and the order of the rows changes a date:

```console
$ t '"01-02-2026","12-16-2026"'
[{"t":"DATE","v":"2026-02-01"},
{"t":"DATE","v":"2026-12-16"}]
$ t '"12-16-2026","01-02-2026"'
[{"t":"DATE","v":"2026-12-16"},
{"t":"DATE","v":"2026-01-02"}]
$ t '"2026-12-16","26-12-16"'
[{"t":"DATE","v":"2026-12-16"},
{"t":"DATE","v":"0026-12-16"}]
$ t '"26-12-16","2026-12-16"'
[{"t":"DATE","v":"2026-12-16"},
{"t":"DATE","v":"2026-12-16"}]
```

A text in the query is not read with these formats. A cast takes the first number as the year, so the same text can be
another date than in the input:

```console
$ q '[{"v":"26-12-16"}]' "select v, '26-12-16'::date as w from stdin"
[{"v":"2026-12-16","w":"0026-12-16"}]
```

### Input of more than 2,048 rows

DuckDB infers the types in batches of 2,048 rows, and one format has to read every value of a batch, not of the
column. So the type depends on where a value stands. A value of another type in a later batch can also stop the query:

```console
$ rows() { awk -v n="$1" -v a="$2" -v b="$3" 'BEGIN { printf "["; for (i = 1; i <= n; i++) printf "\"%s\",", a; printf "\"%s\"]", b }'; }
$ kind="select typeof(json) as t, count(*) as n, min(json) as v from stdin group by all"
$ q "$(rows 2047 '2026-12-16 17:10:00' '2026-12-16T17:10:00')" "$kind"
[{"t":"VARCHAR","n":2048,"v":"2026-12-16 17:10:00"}]
$ q "$(rows 2048 '2026-12-16 17:10:00' '2026-12-16T17:10:00')" "$kind"
[{"t":"TIMESTAMP","n":2049,"v":"2026-12-16 17:10:00"}]
$ q "$(rows 2047 '17:10' '2026-12-16')" "$kind"
[{"t":"VARCHAR","n":2048,"v":"17:10"}]
$ q "$(rows 2048 '17:10' '2026-12-16')" "$kind" | head -1 | cut -c1-41
Invalid Input Error: JSON transform error
```

A NULL gives the same result in any batch, and so does a value that no type reads.
