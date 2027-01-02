# Examples

Queries over JSON that are easy to get wrong. Each section starts with its input, and each example shows all that a
command prints. As in a terminal, stderr comes first: the number of rows, and any warning or error. The rows on stdout
follow.

DuckDB 2.0.1 gives the same rows for these queries, or stops at them too, except in three cases:

- The text of an example links to a difference, such as D-014, on [the list of differences](duckdb-differences.md).
- The result has a time (D-006) or, in TSV, a NULL (D-027). DuckDB prints them in another form.
- quern [cannot run the query yet](#sql-that-this-build-does-not-run), and DuckDB can.

[limits.md](limits.md) has more surprises that have no line on stderr. `go test ./test/examples` runs every `$` command
on this page and compares what it prints, and `sh scripts/parity.sh` runs the queries on DuckDB.

## Missing values

```console
$ cat tasks.json
[{"id":"a","lane":"ready","done":false,"note":"call Kim"},
 {"id":"b","lane":"done","done":true,"note":""},
 {"id":"c","lane":null,"done":null,"note":null},
 {"id":"d"}]
```

### What does a missing value look like?

A key that a row does not have and `null` are both NULL, which is written `\N`. An empty text is a value, and nothing is
written for it.

```console
$ quern "select id, note, lane from stdin" < tasks.json
rows: 4 (read 4)
id	note	lane
a	call Kim	ready
b		done
c	\N	\N
d	\N	\N
$ quern --json "select id, note, lane from stdin" < tasks.json
rows: 4 (read 4)
[{"id":"a","note":"call Kim","lane":"ready"},
{"id":"b","note":"","lane":"done"},
{"id":"c","note":null,"lane":null},
{"id":"d","note":null,"lane":null}]
```

### Which rows have no value?

A comparison with NULL is never true, so quern stops at `= null`. DuckDB finds no row
([D-044](duckdb-differences.md#d-044-a-comparison-with-a-written-null-is-an-error)).

```console
$ quern "select id from stdin where note = null" < tasks.json
{"error":{"kind":"sql-syntax","retryable":false,"exit":2,"message":"note = null is never true, because a comparison with NULL gives NULL: note is null finds the rows without a value","position":{"offset":27,"length":11},"hint":"select id from stdin where note is null"}}
$ quern "select id from stdin where note is null" < tasks.json
rows: 2 (read 4)
id
c
d
```

An empty text is not NULL. This finds both:

```console
$ quern "select id from stdin where coalesce(note, '') = ''" < tasks.json
rows: 3 (read 4)
id
b
c
d
```

### Which rows are not in a lane?

`<>` leaves out the rows without a lane, because the comparison is NULL for them. `is distinct from` keeps them. `!=` and
`not in` behave like `<>`.

```console
$ quern "select id from stdin where lane <> 'done'" < tasks.json
rows: 1 (read 4)
{"warning":{"kind":"rows-dropped-by-null","message":"WHERE dropped 2 rows because of a NULL in lane, which makes the condition NULL and not true. The first is row 3 of the input.","position":{"offset":27,"length":14},"rows":2,"columns":["lane"],"hint":"lane is distinct from 'done'"}}
id
a
$ quern "select id from stdin where lane is distinct from 'done'" < tasks.json
rows: 3 (read 4)
id
a
c
d
```

### Which rows are not done?

`not done` is NULL for a row without the key, so the row is left out. `is not true` is never NULL.

```console
$ quern "select id from stdin where not done" < tasks.json
rows: 1 (read 4)
{"warning":{"kind":"rows-dropped-by-null","message":"WHERE dropped 2 rows because of a NULL in done, which makes the condition NULL and not true. The first is row 3 of the input.","position":{"offset":27,"length":8},"rows":2,"columns":["done"],"hint":"done is not true"}}
id
a
$ quern "select id from stdin where done is not true" < tasks.json
rows: 3 (read 4)
id
a
c
d
```

### Where does a missing value sort?

Last, with `asc` and with `desc`.

```console
$ quern "select id, lane from stdin order by lane desc" < tasks.json
rows: 4 (read 4)
id	lane
a	ready
b	done
c	\N
d	\N
$ quern "select id, lane from stdin order by lane desc nulls first" < tasks.json
rows: 4 (read 4)
id	lane
c	\N
d	\N
a	ready
b	done
```

## Lists

```console
$ cat tags.json
[{"id":"a","tags":["web","api"]},
 {"id":"b","tags":["docs"]},
 {"id":"c","tags":[]},
 {"id":"d","tags":null}]
```

### Which rows have a tag?

`=` compares the whole list, so it cannot look for one element.

```console
$ quern "select id from stdin where tags = 'web'" < tags.json
{"error":{"kind":"type-mismatch","retryable":false,"exit":2,"message":"tags is a list, and 'web' is not: list_contains(tags, value) looks for a value in the list, and len(tags) counts its elements","position":{"offset":27,"length":12},"hint":"select id from stdin where list_contains(tags, 'web')"}}
$ quern "select id from stdin where 'web' = any(tags)" < tags.json
rows: 1 (read 4)
id
a
```

### Which rows do not have a tag?

`list_contains` is NULL for a list that is NULL, and `not` leaves it NULL. `is not true` keeps such a row.

```console
$ quern "select id from stdin where not list_contains(tags, 'web')" < tags.json
rows: 2 (read 4)
{"warning":{"kind":"rows-dropped-by-null","message":"WHERE dropped 1 row because of a NULL in tags, which makes the condition NULL and not true. It is row 4 of the input.","position":{"offset":27,"length":30},"rows":1,"columns":["tags"],"hint":"list_contains(tags, 'web') is not true"}}
id
b
c
$ quern "select id from stdin where list_contains(tags, 'web') is not true" < tags.json
rows: 3 (read 4)
id
b
c
d
```

### Which rows have no tags at all?

`[]` is a list with 0 elements, and is not NULL. The length of NULL is NULL.

```console
$ quern "select id from stdin where tags is null" < tags.json
rows: 1 (read 4)
id
d
$ quern "select id from stdin where len(tags) = 0" < tags.json
rows: 1 (read 4)
{"warning":{"kind":"rows-dropped-by-null","message":"WHERE dropped 1 row because of a NULL in tags, which makes the condition NULL and not true. It is row 4 of the input.","position":{"offset":27,"length":13},"rows":1,"columns":["tags"],"hint":"coalesce(len(tags), 0) = 0"}}
id
c
$ quern "select id from stdin where coalesce(len(tags), 0) = 0" < tags.json
rows: 2 (read 4)
id
c
d
```

### What is the first element?

Lists start at 1, and `[-1]` is the last element. quern stops at `[0]`, for which DuckDB gives NULL
([D-005](duckdb-differences.md#d-005-a-place-0-is-an-error)). An element that is not there is NULL.

```console
$ quern "select id, tags[0] as first_tag from stdin" < tags.json
{"error":{"kind":"zero-index","retryable":false,"exit":2,"message":"tags[0] is no element: a list starts at [1], and [-1] is the last element","position":{"offset":16,"length":1},"hint":"select id, tags[1] as first_tag from stdin"}}
$ quern "select id, tags[1] as first_tag, tags[-1] as last_tag from stdin" < tags.json
rows: 4 (read 4)
id	first_tag	last_tag
a	web	api
b	docs	docs
c	\N	\N
d	\N	\N
```

### What if every list is empty today?

The query finds no row. DuckDB stops at it, because no element shows the type of the list
([D-009](duckdb-differences.md#d-009-a-place-in-an-array-or-object-that-is-empty-in-every-row-matches-any-type)).

```console
$ cat quiet.json
[{"id":"a","tags":[]},
 {"id":"b","tags":[]}]
$ quern "select id from stdin where list_contains(tags, 'web')" < quiet.json
rows: 0 (read 2)
{"warning":{"kind":"no-rows-matched","message":"No row matches list_contains(tags, 'web'). tags has no element in any row.","position":{"offset":27,"length":26},"columns":["tags"]}}
id
```

## Dates and times

```console
$ cat events.json
[{"id":"a","updated":"2026-12-15T20:00:00Z","due":"2026-12-20"},
 {"id":"b","updated":"2026-12-16T09:00:00Z","due":"2026-12-31"},
 {"id":"c","updated":"2026-12-16T18:00:00Z","due":null}]
```

### Which rows changed on a day?

A day beside a time is the first instant of that day, so `=` finds only that moment, and `<=` leaves out the rest of
the day. `::date` is the day of a time.

```console
$ TZ=UTC quern "select id, updated from stdin where updated <= '2026-12-16'" < events.json
rows: 1 (read 3)
time zone: UTC, from TZ
id	updated
a	2026-12-15T20:00:00Z
$ TZ=UTC quern "select id, updated from stdin where updated::date = '2026-12-16'" < events.json
rows: 2 (read 3)
time zone: UTC, from TZ
id	updated
b	2026-12-16T09:00:00Z
c	2026-12-16T18:00:00Z
```

### Why does another machine find other rows?

A day starts at another moment in another time zone. The zone comes from `TZ`, or from the machine if `TZ` is not set,
and not from the `Z` in the input. If the zone can change the result, stderr names it. The times are printed as the input
wrote them.

```console
$ TZ=Asia/Tokyo quern "select id, updated from stdin where updated::date = '2026-12-16'" < events.json
rows: 2 (read 3)
time zone: Asia/Tokyo, from TZ
id	updated
a	2026-12-15T20:00:00Z
b	2026-12-16T09:00:00Z
```

### Which rows changed today?

This build does not run `current_date`. The shell can write the day into the query. `date` and quern use the same time
zone, unless `TZ` is set for only one of them.

```sh
quern "select id from stdin where updated::date = '$(date +%F)'" < events.json
```

### Which rows are due before a day?

A row without a date is left out, and no warning says so, because most such rows are meant to go.

```console
$ quern "select id, due from stdin where due < '2026-12-25'" < events.json
rows: 1 (read 3)
id	due
a	2026-12-20
$ quern "select id, due from stdin where due is null or due < '2026-12-25'" < events.json
rows: 2 (read 3)
id	due
a	2026-12-20
c	\N
```

### How is a missing date printed as a text?

With `coalesce`. DuckDB stops here, because `-` is not a date
([D-022](duckdb-differences.md#d-022-coalesce-of-a-date-and-a-text-is-a-text)).

```console
$ quern "select id, coalesce(due, '-') as due from stdin" < events.json
rows: 3 (read 3)
id	due
a	2026-12-20
b	2026-12-31
c	-
```

That text is for printing. quern stops where a query compares or sorts it, because DuckDB compares the date there. To
read it as a text, make a text of the date first, which DuckDB runs too.

```console
$ quern "select id, coalesce(due::varchar, '-') as due from stdin order by due desc" < events.json
rows: 3 (read 3)
id	due
b	2026-12-31
a	2026-12-20
c	-
```

### Why are dates like `22/12/2026` in the wrong order?

They are texts, and sort as texts. Only the form `2026-12-22` is read as a date.
`strptime` reads any other with the format that the query names. DuckDB also reads some of the others as dates, such as
`22-12-2026` ([D-014](duckdb-differences.md#d-014-only-iso-dates-are-read-as-dates)).

```console
$ cat trips.json
[{"id":"a","day":"05/01/2027"},
 {"id":"b","day":"22/12/2026"},
 {"id":"c","day":"31/12/2025"}]
$ quern "select id, day from stdin order by day" < trips.json
rows: 3 (read 3)
{"warning":{"kind":"compared-as-text","message":"day is a text, so ORDER BY day compared texts, character by character, and not dates: '05/01/2027' is before '31/12/2025'. To sort by date, name the format: strptime(day, '…'), with a format such as '%d/%m/%Y'.","rows":3,"columns":["day"]}}
id	day
a	05/01/2027
b	22/12/2026
c	31/12/2025
$ quern "select id, day from stdin order by strptime(day, '%d/%m/%Y')" < trips.json
rows: 3 (read 3)
id	day
c	31/12/2025
b	22/12/2026
a	05/01/2027
$ quern "select id, day from stdin where strptime(day, '%d/%m/%Y') >= '2026-12-22'" < trips.json
rows: 2 (read 3)
id	day
a	05/01/2027
b	22/12/2026
```

## Numbers

```console
$ cat prices.json
[{"id":"a","price":"9","rate":12.50},
 {"id":"b","price":"100","rate":8},
 {"id":"c","price":"n/a","rate":0.1}]
```

### Why is `"9"` larger than `"50"`?

The producer wrote the numbers as strings, and texts are compared character by character. `try_cast` makes a number of a
text, and NULL of a text that is not a number.

```console
$ quern "select id, price from stdin where price > '50'" < prices.json
rows: 2 (read 3)
{"warning":{"kind":"compared-as-text","message":"price is a text, so price > '50' compared texts, character by character, and not numbers. As a number, the answer is another one in 3 rows. The first is row 1 of the input, with '9'.","position":{"offset":34,"length":12},"rows":3,"columns":["price"],"hint":"try_cast(price as double) > 50"}}
id	price
a	9
c	n/a
$ quern "select id, price from stdin where try_cast(price as double) > 50" < prices.json
rows: 1 (read 3)
id	price
b	100
```

With `order by` there is no warning if a text such as `n/a` is among them:

```console
$ quern "select id, price from stdin order by price" < prices.json
rows: 3 (read 3)
id	price
b	100
a	9
c	n/a
$ quern "select id, price from stdin order by try_cast(price as double)" < prices.json
rows: 3 (read 3)
id	price
a	9
b	100
c	n/a
```

### Is `12.50` printed as `12.5`?

No. A value that the query does not change is printed as the input wrote it. DuckDB prints `12.5` and `8.0`
([D-006](duckdb-differences.md#d-006-a-value-that-the-query-does-not-change-is-printed-as-the-input-wrote-it)).

```console
$ quern "select id, rate from stdin order by rate desc" < prices.json
rows: 3 (read 3)
id	rate
a	12.50
b	8
c	0.1
```

### Does a long id keep its digits?

Yes, in the comparison and in the output. JavaScript and other readers of the output round a number of more than about 16
digits, and a text keeps them all.

```console
$ cat ids.json
[{"id":1234567890123456788,"name":"Kim"},
 {"id":1234567890123456789,"name":"Lee"}]
$ quern "select id, name from stdin where id = 1234567890123456789" < ids.json
rows: 1 (read 2)
id	name
1234567890123456789	Lee
$ quern --json "select id::varchar as id, name from stdin" < ids.json
rows: 2 (read 2)
[{"id":"1234567890123456788","name":"Kim"},
{"id":"1234567890123456789","name":"Lee"}]
```

### What if a column holds numbers and strings?

The comparison follows the other side: `'8080'` finds the number and the string. In DuckDB it finds only the number
([D-013](duckdb-differences.md#d-013-a-column-that-mixes-types-compares-by-the-other-side)). In such a column, TSV keeps
the quotes of a string.

```console
$ cat ports.json
[{"name":"web","port":8080},
 {"name":"api","port":"8080"},
 {"name":"db","port":"auto"},
 {"name":"ssh","port":22}]
$ quern "select name, port from stdin where port = '8080'" < ports.json
rows: 2 (read 4)
name	port
web	8080
api	"8080"
```

Beside a number, every value has to be one:

```console
$ quern "select name, port from stdin where port > 1000" < ports.json
{"error":{"kind":"conversion","retryable":false,"exit":2,"message":"row 3 of the input: in port, the string 'auto' cannot be converted to a number: try_cast(port as double) is NULL where the value is no number","position":{"offset":35,"length":4}}}
$ quern "select name, port from stdin where try_cast(port as double) > 1000" < ports.json
rows: 2 (read 4)
name	port
web	8080
api	"8080"
```

## Names and texts

```console
$ cat pages.json
[{"id":1,"ID":"x-1","lane":"ready","title":"Fix the login page","order":2,"created-at":"2026-12-16"},
 {"id":2,"ID":"x-2","lane":"done","title":"Prefix every key","order":1,"created-at":"2026-12-17"}]
```

### Which quotes does a text have?

Single quotes. Double quotes make a name.

```console
$ quern 'select id from stdin where lane = "ready"' < pages.json
{"error":{"kind":"column-not-found","retryable":false,"exit":2,"message":"\"ready\" in double quotes is a name, and none of the 2 rows of stdin has the key \"ready\". A text is in single quotes","position":{"offset":34,"length":7},"hint":"select id from stdin where lane = 'ready'"}}
```

### How is a key named that is a word of SQL or has a hyphen?

In double quotes. In the shell, put a `\` before each of them, because the query itself is in double quotes.

```console
$ quern "select id, order from stdin" < pages.json
{"error":{"kind":"sql-syntax","retryable":false,"exit":2,"message":"ORDER is a keyword: a column with this name needs double quotes","position":{"offset":11,"length":5},"hint":"select id, \"order\" from stdin"}}
$ quern "select id, \"order\", \"created-at\" from stdin where lane = 'ready'" < pages.json
rows: 1 (read 2)
id	order	created-at
1	2	2026-12-16
```

### What if a key is misspelled?

The query stops, and the error lists the keys. A key that no row has is an error too, even if it is spelled correctly.

```console
$ quern "select id, titel from stdin" < pages.json
{"error":{"kind":"column-not-found","retryable":false,"exit":2,"message":"none of the 2 rows of stdin has the key \"titel\". Its keys are: id, ID, lane, title, \"order\", \"created-at\"","position":{"offset":11,"length":5},"candidates":["title","id"]}}
```

### What if two keys differ only in case?

Each is found by its own spelling. DuckDB returns the value of `id` for both
([D-015](duckdb-differences.md#d-015-a-key-with-the-same-spelling-is-found-first)).

```console
$ quern "select id, ID from stdin" < pages.json
rows: 2 (read 2)
id	ID
1	x-1
2	x-2
```

### Where did the column go?

A comma is missing. The second name is then another name for the first column, and nothing on stderr says so.

```console
$ quern "select id lane from stdin" < pages.json
rows: 2 (read 2)
lane
1
2
$ quern "select id, lane from stdin" < pages.json
rows: 2 (read 2)
id	lane
1	ready
2	done
```

### Why does a text not match?

`=` and `like` respect case. If no row matches, a warning names the values that the column has. If a row does match, as
with `like` here, nothing says that `Fix` was left out. `ilike` ignores case.

```console
$ quern "select id from stdin where lane = 'Ready'" < pages.json
rows: 0 (read 2)
{"warning":{"kind":"no-rows-matched","message":"No row matches lane = 'Ready'. lane has 2 values: 'ready', 'done'. 'ready' differs from 'Ready' only in upper and lower case.","position":{"offset":27,"length":14},"columns":["lane"],"candidates":["ready"],"hint":"lane = 'ready'"}}
id
$ quern "select id, title from stdin where title like '%fix%'" < pages.json
rows: 1 (read 2)
id	title
2	Prefix every key
$ quern "select id, title from stdin where title ilike '%fix%'" < pages.json
rows: 2 (read 2)
id	title
1	Fix the login page
2	Prefix every key
```

### Does `in` need parentheses?

Yes. DuckDB takes `lane in 'ready'` for a search inside the text `ready`, which also finds the lane `read`
([D-033](duckdb-differences.md#d-033-in-without-parentheses-needs-a-list)).

```console
$ quern "select id from stdin where lane in 'ready'" < pages.json
{"error":{"kind":"sql-syntax","retryable":false,"exit":2,"message":"lane in 'ready' looks for lane inside the text 'ready', where a part of it and an empty text are found too: a list of values is in parentheses, and contains('ready', lane) is the search","position":{"offset":27,"length":15},"hint":"select id from stdin where lane in ('ready')"}}
```

### Why does the condition not see the alias?

In `where`, a column of the input goes before an alias of the same name. An alias with a name of its own works.

```console
$ quern "select id, upper(lane) as lane from stdin where lane = 'READY'" < pages.json
rows: 0 (read 2)
{"warning":{"kind":"no-rows-matched","message":"No row matches lane = 'READY'. lane has 2 values: 'ready', 'done'. 'ready' differs from 'READY' only in upper and lower case.","position":{"offset":48,"length":14},"columns":["lane"],"candidates":["ready"],"hint":"lane = 'ready'"}}
id	lane
$ quern "select id, upper(lane) as big from stdin where big = 'READY'" < pages.json
rows: 1 (read 2)
id	big
1	READY
```

## The shape of the input

```console
$ cat list.json
{"total":2,
 "tasks":[{"id":"a","owner":{"name":"Kim"}},
          {"id":"b","owner":null}]}
```

### What if the rows are inside an object?

`from stdin.tasks` reads them. `stdin` alone is one row, the outer object. DuckDB does not have this form of `from`
([D-023](duckdb-differences.md#d-023-from-stdintasks-reads-one-place-in-the-input)).

```console
$ quern "select id from stdin" < list.json
{"error":{"kind":"column-not-found","retryable":false,"exit":2,"message":"the one row of stdin has no key \"id\". 2 of the 2 objects in tasks have it, and from stdin.tasks reads those objects as rows","position":{"offset":7,"length":2},"hint":"select id from stdin.tasks"}}
$ quern "select id, owner, owner.name from stdin.tasks" < list.json
rows: 2 (read 2)
id	owner	name
a	{"name":"Kim"}	Kim
b	\N	\N
```

### What if the keys are data?

`json_each` has a row for each key of an object, with the columns `key`, `value` and `type`. `json_each(stdin)` opens
the row itself, for an input that is one object with such keys. `value` has a type as a column has one, so it sorts as
a number, and `value.open` reads inside it. In DuckDB it is JSON, which sorts `12` before `3` as a text, and a key that
a row does not have is a row with `null`
([D-024](duckdb-differences.md#d-024-json_each-types-its-values-and-skips-missing-keys)).

```console
$ cat days.json
{"2026-12-16":{"open":3,"closed":1},
 "2026-12-17":{"open":12}}
$ quern "select key, value.open from stdin, json_each(stdin) order by value.open desc" < days.json
rows: 2 (read 1)
key	open
2026-12-17	12
2026-12-16	3
$ cat sizes.json
[{"repo":"app","bytes":{"Go":1200,"Shell":40}},
 {"repo":"site","bytes":{"CSS":300}}]
$ quern "select repo, key, value from stdin, json_each(bytes) order by value desc" < sizes.json
rows: 3 (read 2)
repo	key	value
app	Go	1200
site	CSS	300
app	Shell	40
$ quern "select key, sum(value) as bytes from stdin, json_each(bytes) group by key order by bytes desc" < sizes.json
rows: 3 (read 2)
key	bytes
Go	1200
CSS	300
Shell	40
```

### What if a text holds JSON?

`->>` reads a key, a path or the place of an element as a text, also out of a text that holds JSON. That text compares,
sorts and converts as any text. `->` reads the same as a JSON, which is printed or read further with another arrow: a
string keeps its quotes there, and quern does not compare it. The place of an element counts from 0 after an arrow.

```console
$ cat payloads.json
[{"id":1,"payload":"{\"kind\":\"push\",\"files\":[\"a.go\",\"b.go\"]}"},
 {"id":2,"payload":"{\"kind\":\"tag\",\"files\":[]}"}]
$ quern "select id, payload->>'kind' as kind, payload->'files'->>0 as first from stdin where payload->>'kind' = 'push'" < payloads.json
rows: 1 (read 2)
id	kind	first
1	push	a.go
$ quern "select id, payload->'kind' as kind, payload->'files' as files from stdin" < payloads.json
rows: 2 (read 2)
id	kind	files
1	"push"	["a.go","b.go"]
2	"tag"	[]
$ quern "select id from stdin where (payload->'kind') = 'push'" < payloads.json
{"error":{"kind":"unsupported-syntax","retryable":false,"exit":2,"message":"quern cannot compare a JSON in this version: DuckDB reads the other side as a JSON there and compares the two texts, so it finds the string x with '\"x\"' and stops at 'x'. ->> reads a value of a JSON as a text, which compares as any text. As a text: select id from stdin where (payload->>'kind') = 'push'","position":{"offset":27,"length":26}}}
```

### What if the input has no rows?

The result has none either, and the exit code is 0. Without a row no key is known, so a misspelled name is no error. An
input without a single byte often means that the command before the pipe failed. DuckDB stops at all three inputs,
because it finds no column ([D-001](duckdb-differences.md#d-001-empty-input-gives-zero-rows)).

```console
$ cat none.json
[]
$ quern "select id from stdin where lane = 'ready'" < none.json
rows: 0 (read 0)
{"warning":{"kind":"columns-unchecked","message":"the input has no rows, so its columns are unknown and the column names in the query were not checked"}}
id
$ cat null.json
null
$ quern "select id from stdin where lane = 'ready'" < null.json
rows: 0 (read 0)
{"warning":{"kind":"input-null","message":"the input is null, which quern reads as no rows"}}
id
$ cat empty.json
$ quern "select id from stdin where lane = 'ready'" < empty.json
rows: 0 (read 0)
{"warning":{"kind":"input-empty","message":"the input is empty, not even an empty JSON array: the command before the pipe found nothing or failed","hint":"run that command alone and check its exit code"}}
id
```

### What if the input is several arrays?

Their elements are the rows of one table, as after `cat a.json b.json` or a loop over several commands. DuckDB makes one
row of each array ([D-016](duckdb-differences.md#d-016-arrays-of-objects-one-after-another-give-all-their-elements)).

```console
$ cat runs.json
[{"id":"a"},{"id":"b"}]
[]
[{"id":"c"}]
$ quern "select id from stdin" < runs.json
rows: 3 (read 3)
id
a
b
c
```

## The output

```console
$ cat posts.json
[{"id":1,"body":"first line\nsecond\tline","before":{"votes":4},"after":{"votes":5}},
 {"id":2,"body":"This text has more than forty characters in it.","before":{"votes":7},"after":{"votes":7}}]
```

### Did `limit` leave rows out?

The first line on stderr says how many rows there were.

```console
$ quern "select id from stdin limit 1" < posts.json
rows: 1 of 2, cut by limit 1 (read 2)
id
1
```

### What does a line break look like?

In TSV a line break is `\n`, a tab is `\t` and a backslash is `\\`, so that each row is one line. `--short` cuts long
cells, and says how many.

```console
$ quern "select id, body from stdin" < posts.json
rows: 2 (read 2)
id	body
1	first line\nsecond\tline
2	This text has more than forty characters in it.
$ quern --short "select id, body from stdin" < posts.json
rows: 2 (read 2)
{"warning":{"kind":"clipped","message":"--short cut 1 cell to its first 40 characters","cells":1,"columns":["body"],"hint":"to read a cell in full, select its column and row without --short"}}
id	body
1	first line\nsecond\tline
2	This text has more than forty characters…
```

### What if two columns have the same name?

TSV has both. `--json` stops, because an object holds one value for each name
([D-026](duckdb-differences.md#d-026---json-stops-at-two-columns-of-one-name)). The query of the hint runs.

```console
$ quern "select id, before.votes, after.votes from stdin" < posts.json
rows: 2 (read 2)
id	votes	votes
1	4	5
2	7	7
$ quern --json "select id, before.votes, after.votes from stdin" < posts.json
{"error":{"kind":"duplicate-column","retryable":false,"exit":2,"message":"--json cannot write two columns named votes: a JSON object keeps one value for each name, and most readers keep only the last","position":{"offset":25,"length":11},"hint":"select id, before.votes as before_votes, after.votes as after_votes from stdin"}}
```

## Counting and grouping

```console
$ cat lanes.json
[{"id":"a","lane":"ready"},
 {"id":"b","lane":"done"},
 {"id":"c","lane":"ready"}]
```

### How many rows are there?

```console
$ quern "select count(*) from stdin where lane = 'ready'" < lanes.json
rows: 1 (read 3)
count_star()
2
```

### How many rows does each lane have?

```console
$ quern "select lane, count(*) as n from stdin group by lane order by n desc" < lanes.json
rows: 2 (read 3)
lane	n
ready	2
done	1
```

### Which lanes are there?

`distinct` leaves out the rows that repeat. Without `order by`, the values keep the order in which they first appear,
where DuckDB gives them in any order ([D-007](duckdb-differences.md#d-007-rows-have-a-fixed-order-without-order-by)).
`order by all` sorts by every column of the result.

```console
$ quern "select distinct lane from stdin" < lanes.json
rows: 2 (read 3)
lane
ready
done
$ quern "select distinct lane from stdin order by all" < lanes.json
rows: 2 (read 3)
lane
done
ready
```

### What is the latest value in each group?

`last(status order by day)` is the status of the row with the latest `day`. A row without `day` sorts last, as in any
`order by`, so its status wins: `nulls first` puts such a row first. Of the rows that sort alike at the end, `last`
takes the first one, as DuckDB does.

```console
$ cat changes.json
[{"id":"a","status":"ready","day":"2026-12-01"},
 {"id":"a","status":"done","day":"2026-12-03"},
 {"id":"b","status":"ready","day":"2026-12-02"},
 {"id":"b","status":"blocked","day":null}]
$ quern "select id, last(status order by day) as status from stdin group by id order by id" < changes.json
rows: 2 (read 4)
id	status
a	done
b	blocked
$ quern "select id, last(status order by day nulls first) as status from stdin group by id order by id" < changes.json
rows: 2 (read 4)
id	status
a	done
b	ready
```

## SQL that this build does not run

`quern --help` lists what it runs. At other SQL of DuckDB it stops with `unsupported-syntax`, and the message has another
way to write the query if there is one.

```console
$ quern "select id, count(*) over (partition by lane) from stdin" < lanes.json
{"error":{"kind":"unsupported-syntax","retryable":false,"exit":2,"message":"quern cannot compare a row with the rows around it (OVER) in this version: use jq or DuckDB. The rows of a group are next to each other if the query sorts by it","position":{"offset":20,"length":4}}}
```
