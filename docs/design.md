# Design

What quern is designed to do, and why. `quern --help` says what this build does.

The date beside a decision is the day it was made. The user made every decision here except the
[error format](#errors), which the planning session set. Five pages hold the rest:

- [duckdb-differences.md](duckdb-differences.md) lists every place where quern gives a different result from DuckDB.
- [CLAUDE.md](../CLAUDE.md) holds the rule for adding one.
- [limits.md](limits.md) lists what quern cannot do, what it says when that happens, and what to do instead.
- [examples.md](examples.md) shows the queries that are easy to get wrong, each with all that it prints.
- [duckdb-2.0.1.md](duckdb-2.0.1.md) holds what DuckDB returns for the queries that the decisions rest on, with the
  commands that measure it again.

## What quern is

quern is one command that runs SQL over JSON from a pipe (2026-12-16). Picking out values and counting them are both
SQL. It stands in for `jq` and for the query part of DuckDB. Its user is Claude Code (2026-12-18), and every choice
below is measured against that reader.

### What it keeps

Decided on 2026-12-24.

**The goal**: Claude Code writes the SQL that it already knows, and uses what comes back as it is, which is the answer
or the next step that an error names.

**The base: quern only reads.** It reads standard input and the file that `--schema` names. It writes no file, opens no
network connection, runs no other command, and has no configuration file and no dependency. So it can be allowed
without a prompt, as `jq` is. Changing data belongs to the command that owns the data.

That base always holds. On it quern keeps three rules, and where two of them conflict, the earlier one wins:

1. **It does not give a wrong answer silently.** Broken input and SQL that it cannot run are errors. The table below
   says what happens where a query is easy to get wrong.
2. **SQL that it can run gives the result of DuckDB.** Every exception is on
   [the list of differences](duckdb-differences.md), with its reason. SQL that quern cannot run yet stops with
   `unsupported-syntax`, so it can be released while its range is still growing.
3. **An error says what quern cannot do, what happened in this run, and what to type next**, which is SQL or a command.

| What is easy to get wrong | What quern does | Example |
|---|---|---|
| The SQL and the types of the columns show it, hardly anyone means it, and there is one way to correct it (all three) | Stops with an error | `lane in 'ready'` |
| Only the values in the rows show it, and it often leads to a wrong answer | Gives the answer of DuckDB, and a [warning](#warnings) on stderr | A row that a NULL dropped |
| Anything else | Has an entry in [limits.md](limits.md) | `select id lane` |

Where quern could either stop or warn, it stops and says what to type (2026-12-23).

### What it does not keep

Decided on 2026-12-24.

| What quern does not promise | What it gives instead |
|---|---|
| Full compatibility with DuckDB. It is enough that 90 to 95% of the usual operations are easy. | The traps of JSON do not stop it. On a day when `tags` is empty in every row, `list_contains(tags, 'web')` returns no rows, and DuckDB stops with an error. |
| The features of a database, such as writing and defining tables. For now, it does not read two inputs either. | It goes into a pipe without preparation. The arrays that `cat a.json b.json` prints are one table. |
| Very large inputs, and rows that are printed as they arrive | It reads all of the input before it decides a type, so no later row can break the type. |
| Changing one part of a document. For now, searching at every depth is left to `jq` too. | `--describe`, in v0.2.0, lists every place with its type and its values. |
| The output format of DuckDB, and a layout for people | A value that the query does not change is printed as the input wrote it, and `--json` is standard JSON. The next command can read both as they are. |

Before v1.0.0, what a query does can change.

### What follows from that

Decided on 2026-12-16, except where a date is given.

- **quern borrows SQL and adds no language.** Claude has already learned SQL. Compatibility with `jq` has no value
  here.
- **A shorthand may be added, but never changes what existing SQL means.** `quern --help` lists each one. The
  paths of `jq` (`.[0].title`) wait until someone asks for them. They could be told apart by the first
  character, because no SQL statement starts with `.` or `[`. Only following a path would be added, not the
  filters and pipes of `jq`.
- **It is one binary**, and it should start about as fast as `jq` (median 31 ms, measured on 2026-12-16). It does:
  [Speed](#speed).
- **The SQL engine is a library.** Other commands can call it without the command line.
- **A schema is optional.** JSON without one, such as the output of `gh --json`, works too.
- **It is neutral to every producer of JSON** (2026-12-22). No code looks at the name, the keys or the output of one
  command. A difference from DuckDB has a reason that the shape of the JSON alone explains, such as "an array that is
  empty in every row".
- **A limit is never implicit** (2026-12-22). quern is not a database, so it has limits, and they are a premise and
  not a defect. [limits.md](limits.md) has all of them. `quern --help` has those that change how a query is written, and
  a run tells the ones that stop it or that a [warning](#warnings) covers.

### The engine is written here

quern is written in Go, has no runtime dependency and does not use cgo. The alternatives were compared from their
documentation and not tried:

| Alternative | Why not |
|---|---|
| Embed DuckDB | Needs cgo from Go, which makes the binary hard to distribute. Counting the rows that an `unnest` drops would mean rewriting the user's SQL. |
| `modernc.org/sqlite`, `go-mysql-server` | The dependency stays, and they do less than embedding DuckDB. SQLite has no array type. |
| Borrow the SQL parser of Vitess | It ties the dialect to MySQL. |

DuckDB 2.0 has an agent mode that also prints JSON errors, row counts and a notice when it cuts output. The
overlap is accepted (2026-12-18): what matters is a command that does queries and nothing else.

### Left to `jq`

- Searching JSON whose shape is unknown (`..`, `paths`).
- Building arbitrary nested JSON.
- Changing one part of a document and printing all of it (`.foo = 1`, `del(.x)`).

## Dialect

quern follows **DuckDB 2.0.1**, a release of the 2.0 LTS line (2026-12-18). The same SQL gives the same result,
except where [duckdb-differences.md](duckdb-differences.md) says otherwise. DuckDB is the reference because the
tests can then compare arrays, nested values and `unnest` with a real engine.

These DuckDB behaviours are kept although they surprise people. Each comes back to the user if it causes
trouble in tests or in use (2026-12-18):

- A comparison between a string and a number converts one of them: `n = ' 2.0 '` finds the number 2. A text that the
  conversion would change [is an error](duckdb-differences.md#d-020-types-that-cannot-be-compared-stop-before-any-row-is-read).
- `lane < null` and `not (lane in ('done', null))` are never true. Only `=`, `<>` and `not in` with a written `NULL`,
  and `in` with it alone, [are errors](duckdb-differences.md#d-044-a-comparison-with-a-written-null-is-an-error).
- `n!=-1`, without a space, is an error.
- In `WHERE` and `GROUP BY`, a column goes before an alias of the same name. In `ORDER BY`, the alias goes first.
- `limit 1.5` gives two rows, because the number is rounded.
- `sum` over zero rows is NULL.
- `count(*)` without an alias is a column named `count_star()`.

## Input

Decided on 2026-12-18.

- Standard input is a table named `stdin`. The name also works in front of a column:
  `from stdin, unnest(stdin.repos)`.
- `FROM` is required. If it were optional, `select 1` and a subquery without `FROM` would change meaning.
- Another table name, or a missing `FROM`, is an error that shows how to fix the query. For a missing `FROM`, the hint
  adds `from stdin`, and also `limit 1` where the query reads no column: DuckDB computes such a query over one row. A
  name that a query, a lambda or a list comprehension inside it defines, as `u` in `exists (select 1 from
  unnest(string_split('a,b', ',')) as u where u = 'b')`, is no column (2026-12-31).
  A query that aggregates, groups, opens a list with `unnest` or has a `LIMIT` of its own, or an input without rows,
  has no hint, because no query over the input gives that answer (2026-12-27).
- quern detects the same input shapes as DuckDB: a JSON array, newline-delimited JSON, and a single object. It also
  reads [arrays of objects one after another](duckdb-differences.md#d-016-arrays-of-objects-one-after-another-give-all-their-elements)
  as one table (2026-12-22).
- `from stdin.tasks` reads [one place in the input](duckdb-differences.md#d-023-from-stdintasks-reads-one-place-in-the-input)
  as the table (2026-12-23), and `tasks.id` is then a column of it. quern never opens an outer object without being
  asked.
- An input of any size is read, also as one object. The query stops with `input-too-large` when the values of the
  columns that it uses take more than 1.5 GB of memory, or when a row holds arrays and objects nested more than 126
  levels deep, which is the limit of DuckDB (2026-12-23). With 1.5 GB, reading most inputs takes about 2 GB. Printing a
  large result takes about as much, because it is written in pieces. One value of more than a gigabyte takes more. The
  comments on `maxKept` in [`load.go`](../internal/load/load.go) and in [`size.go`](../internal/load/size.go) say what
  was measured and what is counted.
- Reading a file (`from 'a.json'`) waits until someone asks for it. The error shows `quern "select …" < a.json`
  (2026-12-22).

### Types

- quern reads all of the input before it infers a type. The result is that of DuckDB with `sample_size=-1`.
- A key that is in no row is an error with candidates, as in DuckDB: it cannot be told from a typing mistake. If
  the [schema](#schema) lists the key, it is a column of NULLs.
- Empty input is not an error, and neither is an input that is only `null` (2026-12-22). The query returns zero rows.
  Without a schema, quern says on stderr that it could not check the column names.
- A column that is null in every row has the type `"NULL"`, as in DuckDB. It can be compared, sorted and passed to
  `coalesce` with a value of any type
  ([measured](duckdb-2.0.1.md#a-column-that-is-null-in-every-row) on 2026-12-22), and in quern
  [to every function](duckdb-differences.md#d-010-a-column-that-is-null-in-every-row-fits-every-function).
- Types are inferred as in DuckDB, except for these (2026-12-22):
  - [whole numbers](duckdb-differences.md#d-011-whole-numbers-keep-every-digit-below-2127) of 2^64 or more, or below -2^63
  - [objects with rare or many keys, or the empty key](duckdb-differences.md#d-012-an-object-always-has-fields)
  - [keys that differ only in case](duckdb-differences.md#d-015-a-key-with-the-same-spelling-is-found-first)
  - [columns that mix types](duckdb-differences.md#d-013-a-column-that-mixes-types-compares-by-the-other-side)
  - [dates that are not in an ISO form](duckdb-differences.md#d-014-only-iso-dates-are-read-as-dates)
  - [arrays and objects that are empty in every row](duckdb-differences.md#d-009-a-place-in-an-array-or-object-that-is-empty-in-every-row-matches-any-type)

## The range of SQL

Decided on 2026-12-18, and widened on 2026-12-23 and 2026-12-24. Each stage is a release: stage 1 is v0.1.0 and stage 2 is
v0.2.0. Stage 3 came in two, v0.3.0 and v0.4.0, the second with list comprehensions and the JSON functions, and with
`first` and `last` of stage 2 (2027-01-02). The order follows how often past `jq` expressions needed each feature.

| Stage | What it adds |
|---|---|
| 1. Filter and print | `SELECT` (columns, `*`, `* exclude (…)`, aliases, any value or condition), `FROM stdin` and `FROM stdin.<place>`, `WHERE` (comparisons, `AND`, `OR`, `NOT`, `IN`, `IS NULL`, `IS [NOT] TRUE`, `IS [NOT] FALSE`, `IS DISTINCT FROM`, `LIKE`, `ILIKE`, and a number, which is true unless it is 0), `ORDER BY` with `NULLS FIRST` and `NULLS LAST`, `LIMIT`, `OFFSET`, `coalesce`. `.field` and `[1]` reach into nested values, and a nested value can be printed as it is. For lists: `= any(list)`, `list_contains`, `len`. For types: `cast`, `::` and `try_cast` to `varchar`, `boolean`, `integer`, `bigint`, `hugeint`, `double`, `decimal(w, s)`, `date`, `time`, `timestamp`, `timestamptz` and `uuid` and their other names, `date '…'`, `time '…'` and `timestamp '…'`, and `strptime` and `try_strptime`. |
| 2. Count and group | `count`, `sum`, `min`, `max`, `avg`, `list`, `string_agg`, `first`, `last`, the last four also with `order by` inside, `arg_max`, `arg_min`, `arg_max_null`, `arg_min_null`, `any_value`, `count_if`, `bool_or`, `bool_and`, `median`, `filter (where …)`, `GROUP BY`, `GROUP BY ALL`, `HAVING`, `DISTINCT`, `ORDER BY ALL` |
| 3. Unnest and reach inside | `unnest`, also as `lateral unnest(…)` and `unnest(…) as t(a)`, `left join unnest(…) on true`, `from (select …)`, `WITH`, `exists` and scalar subqueries that read an `unnest`, slices (`tags[1:3]`), list comprehensions, `list_filter` and `list_transform` with `lambda x: …`, `list_sum`, `list_min`, `list_max`, `list_sort`, `list_distinct`, `array_to_string`, `json_each`, `json_keys`, `json_type`, `json_extract`, `json_extract_string`, `->`, `->>`, `to_json` |
| 4. Strings and conditions | `CASE`, `+`, `-`, `*`, `/`, `//` and `%`, `\|\|`, a list written as `[1, 2]`, `between`, `~`, `round`, `abs`, `floor`, `ceil`, the other forms of `T '…'`, string functions, regular expressions, date and time arithmetic |
| 5. Combine rows | `JOIN`, `in (select …)`, scalar subqueries that use no column of the outer query, `union` and `union all`, `distinct on`, `row_number() over`, `qualify` |

- A function can come before its stage. Many of those in stages 3 and 4, such as `list_sort`, `json_keys`,
  `split_part` and `date_trunc`, are already there. `quern --help` lists the functions of a build, and is made from
  the code.
- The warnings and errors for the [silent traps](#silent-traps) are part of the stage that adds the SQL they are about.
- A query in `FROM` or in `WITH` computes what DuckDB computes of it (2026-12-27): a column that the outer query does
  not use is not computed, through every query between (2026-12-31), and neither is a row that the outer `WHERE`
  drops, where DuckDB tests that `WHERE` first.
  It does below the `ORDER BY`, the `DISTINCT`, the `GROUP BY` and an `unnest` of the inner select list too
  (2026-12-31), and not below a `LIMIT`, nor where the outer query opens a list in `FROM` or has a query inside its
  `WHERE`. So a value that does not convert stops the query only where the result needs it.
  [A few forms](limits.md#a-query-in-a-query) still stop quern alone. `with recursive` and
  `as materialized` stop with `unsupported-syntax`.
- A query inside an expression, `exists (select … from unnest(tags) …)` or `(select … from unnest(tags) …)`, reads the
  lists of the row around it, and its other columns by their names, as in DuckDB (2026-12-27): a name of the inner
  query comes first. Its `FROM` starts with an `unnest`; one that reads `stdin` stops with `unsupported-syntax`. It is
  computed for each row that reaches the clause around it, also where `coalesce` or `or` has a value already or a
  `LIMIT` drops the row, as DuckDB does: a second row in the place of a value stops the query with `too-many-rows`
  there. `exists` computes no select list. In an aggregate, beside an `unnest` of the select list, in the list of an
  `unnest`, and outside the `WHERE` of a query that groups, it stops with `unsupported-syntax`, which shows how to
  compute it in a query in `FROM`.
- The other way to write a lambda, `x -> …`, stops with a hint that shows `lambda x: …`. DuckDB 2.0.1 refuses it
  too, so the error is `sql-syntax`.
- A name alone in a lambda is the parameter before a column, as in DuckDB 2.0.1 (2026-12-27). `x.k` is an error where
  `x` is the parameter and also a column or a table of the query, in every clause (2026-12-31): DuckDB reads one or the
  other by the clause ([D-055](duckdb-differences.md#d-055-a-parameter-of-a-lambda-with-the-name-of-a-column-is-an-error-before-a-dot)). The other names of
  `list_filter` and `list_transform` stop with the query rewritten, as the other names of `list_contains` do.
- A list comprehension, `[x.name for x in labels if x.n > 1]`, is what DuckDB 2.0.1 makes of it (2026-12-31): a
  `list_transform`, over a `list_filter` if it has an `if`. So its names mean what the names of a lambda mean, a
  column that the query does not name has the name that DuckDB writes for those calls, and the value is computed for
  the elements that the condition keeps. Where DuckDB computes the value for every element, quern does too:
  [docs/limits.md](limits.md#a-lambda) says where. A list that the query writes, `[1, 2]`, comes with stage 4.
- `json_each` is a table of `FROM` after the table of the input, as an `unnest` there is (2027-01-01):
  `from stdin, json_each(deps)` has a row for each key of `deps`, with the columns `key`, `value` and `type`. It takes
  the joins of such an `unnest`, leaves out a row whose value has no key with the same warning, and
  `left join json_each(deps) on true` keeps it. It opens what DuckDB opens: a list has a row for each element, with its
  place from 0 as the key, any other value has one row without a key, and NULL has none. A text has to hold JSON.
  What differs from DuckDB is in [D-024](duckdb-differences.md#d-024-json_each-types-its-values-and-skips-missing-keys).
  With a path as a second argument, and as the first table of `FROM`, it stops with `unsupported-syntax`.
  A key that no row has, but the object under each key of one object has, is an error that names `json_each` of that
  object (2027-01-02): over `{"2026-12-16": {"open": 3}, "2026-12-17": {"open": 5}}`, the hint of `select open from
  stdin` is `select key, value.open from stdin, json_each(stdin)`, and `deps.version` becomes `value.version` after
  `json_each(deps)`. The hint is only for a simple query, whose select list reads `value` and whose rows each come
  from one row of the input and are the rows of the result. `json_each` makes a row of each key, and an aggregate,
  `GROUP BY`, `HAVING`, `DISTINCT`, `LIMIT`, `OFFSET` or an `unnest` in the select list would count, merge or cut those
  rows as rows of the input: `sum(n)` would add `n` of a row once for each of its keys, and `select name from stdin
  where deps.version = '1'` would repeat `name` for two keys of version 1. So would the query around a query in its
  `FROM` or of `WITH`, as `count(*)` in `select count(*) from (select name, version from stdin)`. An alias in the
  select list, a lambda, a list comprehension or a query inside gives a name that a column of `json_each` could hide,
  or that `value.open` could take. Those queries, and a query that reads another name that the rows lack, have the
  message without a hint (2027-01-02). The column `key` goes in front of the first item that reads `value`, unless
  ORDER BY counts the columns, as `order by 1` and `order by all` do. `len` of a column that is a list in some rows and
  a text in others counts with `json_each` in its hint: `(select count(*) from json_each(needs))`.
- The name of the table in the place of a value is its row as one object, with a key for each column, as in DuckDB
  (2027-01-01): `select s from stdin as s where s.n > 1`, `json_each(stdin)`, `json_keys(stdin)`. A column of that
  name goes first, as in DuckDB. A row of the input has the keys that the row has: it is printed without the others
  ([D-006](duckdb-differences.md#d-006-a-value-that-the-query-does-not-change-is-printed-as-the-input-wrote-it)), in
  the order of the columns, and the JSON functions see only them
  ([D-031](duckdb-differences.md#d-031-the-json-functions-see-the-keys-of-the-row)). A row of a query in `FROM` has
  every column of that query.
- `->` reads a key, a path or the place of an element as a JSON, and `->>` reads it as a text, as in DuckDB
  (2027-01-01): `meta->'owner'->>'name'`, `tags->>0` for the first element and `tags->>-1` for the last,
  `meta->>'$.a[0].b'`. `json_extract(meta, 'owner')` is another way to write the `->`, and `json_extract_string` the
  `->>`. `to_json(value)` makes a JSON of any value. The arrows bind as in DuckDB: `->>` binds tighter than a
  comparison, and the last `->` of a chain takes all that follows as its right side. So `meta->'owner' = 'kim'` and
  `meta->'owner' is null` stop in both, in quern with `sql-syntax` and the query with `->>` or with parentheses:
  `meta->>'owner' = 'kim'`, `(meta->'owner') is null`.
- A JSON that the query makes with `->`, `json_extract` or `to_json` has the type `JSON`, as in DuckDB (2027-01-01). It
  is no column that [mixes types](duckdb-differences.md#d-013-a-column-that-mixes-types-compares-by-the-other-side), and
  the rules of such a column do not apply to it. The `null` of JSON is a value and no NULL: `(meta->'owner') is null`
  is false where `owner` is `null`. Its text is spelled as DuckDB spells it, so `1.50` is `1.5`. quern runs the uses
  that give the answer of DuckDB, and stops at every other one with `unsupported-syntax`. The message ends with the
  query that reads the text with `->>`. That query is no hint, because DuckDB answers the query that was typed by the
  JSON (2027-01-02):
  - It runs: printing it, `is null`, `->`, `->>` and the JSON functions over it, `json_each`, whose `value` is then a
    JSON too, `::varchar`, and `coalesce`, `list`, `first`, `last`, `any_value`, `arg_max`, `arg_min` and `count`,
    which pass it on. A path with a `*` gives a list of them, which `len`, `unnest`, `[n]`, a slice, `list_filter`,
    `list_transform` and a list comprehension take.
  - It stops: a comparison, `in`, `like`, `order by`, `group by`, `distinct`, `min`, `max`, a function of texts or of
    lists, a cast to anything but a text, a condition, `.key` and `[n]`. DuckDB answers most of these by the text of
    the JSON, in which a string keeps its quotes and `10` sorts before `9`, and converts the value of the JSON itself,
    so the number `2.5` becomes 2 where the text `2.5` becomes 3. The text that `->>` reads compares, sorts and
    converts as any text: `meta->>'owner' = 'kim'`, `(meta->>'n')::int`. DuckDB reads `json.key`, `json['key']` and
    `json[n]` as `json -> …`, which counts an element from 0, and that arrow is the hint.
- A path such as `$.a[*].b` can have a `*`, and the result is then a list, as in DuckDB (2026-12-23). One that looks at
  every depth, `$..b`, stops with `unsupported-syntax`: searching JSON of an unknown shape stays with `jq`.
- **Added when someone asks**: map functions, reading files, a second input.
- **Never added**:
  - `INSERT` and `UPDATE`
  - `NATURAL JOIN` and a named `WINDOW`
  - `except`, `intersect`, `union by name` and `union all by name`
  - `fetch first 5 rows only`, for which `limit 5` does the same, and `limit 10%`
  - `columns('…')`: the query names the columns
  - `json_tree`, which searches at every depth

## Output

Decided on 2026-12-18. The output is not part of the database, so it may have things that DuckDB does not.

Claude Code needs five things from it, and an output choice is judged by them:

1. The number of rows is always known, even when the output is cut on its way to the reader, and even when it
   is zero.
2. A first look is cheap, and the rows that matter can then be read in full.
3. Whatever is left out is reported: what, and how many.
4. Nothing can be misread. There is a header, NULL differs from an empty string, and there is no padding and no
   color.
5. A warning or an error says what to do next, down to a fragment of corrected SQL.

### stdout: only the data

| Form | Rules |
|---|---|
| TSV (default) | A header line, then one line per row. NULL is `\N`, an empty string is nothing, and the string `NULL` is `NULL` (2026-12-23). An array or a struct is JSON on one line, where NULL is `null`. So is a value of a column that mixes types, and a JSON that the query makes with `->` or `to_json`: their strings keep their quotes, so `8080` and `"8080"` differ. Any other string is escaped as `@tsv` of `jq` does it: tab, newline, carriage return and backslash become `\t`, `\n`, `\r` and `\\`. |
| `--json` | One JSON array, as in `furrow --json`. It is always [standard JSON](duckdb-differences.md#d-025---json-is-always-standard-json): every number is a number, NaN and the infinities are strings, and NULL is `null`. Two columns of one name are the error `duplicate-column` (2026-12-22). |

- **A value that the query does not change is printed as the input wrote it.** This covers
  [numbers, nested values and every type that is inferred from a string](duckdb-differences.md#d-006-a-value-that-the-query-does-not-change-is-printed-as-the-input-wrote-it)
  (2026-12-22). A computed date or time is printed
  [in RFC 3339](duckdb-differences.md#d-008-a-computed-time-is-printed-in-rfc-3339), and any other computed value in the
  form of DuckDB.
- The form does not depend on whether stdout is a terminal.
- `--short` cuts each long cell to a fixed number of characters and ends it with `…`. It never drops a row: that
  is what `LIMIT` is for. Nothing is cut without `--short`. The width is
  [40 characters](#the-width-of---short) (2026-12-26).
- Output without a header, CSV and drawn tables wait until someone asks for them.

### stderr: everything else

**It is written before stdout** (2026-12-23). Claude Code shows only about the first 2,000 characters of an output that
is longer than about 30,000, so a line after the rows would not be seen.

| Line | When |
|---|---|
| `rows: 232 (read 1391)` | Always: the number of rows of the result, and the number that was read |
| `rows: 5 of 232, cut by limit 5 (read 1391)`, `rows: 2 of 9, cut by limit 2 offset 4 (read 9)` | In its place, if `LIMIT` or `OFFSET` cut the result |
| `time zone: Asia/Tokyo, from TZ` | The result depends on [the time zone](#dates-and-times) |
| `output: 143 KB, 72% of it in title; to read less, …` | The output is longer than 30,000 characters |
| `still reading after 10 s: 12.0 MB so far; …` | The input has not ended after 10 seconds |

Everything else is one line of JSON (2026-12-23): a [warning](#warnings) or an [error](#errors).

### The width of `--short`

Measured on 2026-12-26 on real JSON: a task board of 1,931 tasks (`furrow ls`, `epic ls`, `search` and `next` with
`--json`) and `gh pr list --json` (51 pull requests). A character is a code point.

| Width | `select id, title` over 578 open tasks | `select *` over 1,931 tasks | Cells of JSON that it cuts there |
|---|---|---|---|
| 30 | 22,385 characters | 321,329 | 769 |
| **40** | **27,789** | **345,921** | **541** |
| 50 | 32,592 | 367,991 | 370 |
| 60 | 36,694 | 386,307 | 241 |
| none | 49,578 | 482,465 | 0 |

- **It keeps the values that a first look reads whole.** Ids have 6 characters, lanes at most 11, times 20, a list of
  labels at most 37, a branch name at most 29 and a list of one repository about 25.
- **It cuts the text.** 94% of the titles of tasks are longer than 40 (median 80), and at 60 still 74% are, so no
  width keeps them. 40 keeps the part of a title before its first ` — ` in a third of them.
- **A wider cut loses the point.** Beyond about 30,000 characters Claude Code shows only the start of an output. At 40,
  the id and title of every open task stay under that; at 50 they do not.
- What 40 gives up: a list of two repositories has 49 characters, so 14% of the lists of repositories are cut, and so
  are long lists of ids.

## Silent traps

Decided on 2026-12-18. **The result stays that of DuckDB, and quern reports the rows that went missing.** A warning
appears only when this run dropped rows, not on every run. The traps that stop the query are of the kind `stop` in the
[list of differences](duckdb-differences.md#all-of-them).

| Trap | What quern does |
|---|---|
| A condition is NULL for a row, and the row drops out | Prints one line for each condition: the number of rows, the column, and the condition that keeps them, such as `lane is distinct from 'done'` or `done is not true`. It [counts only](#rows-that-a-null-drops) the rows that were probably meant to stay. |
| `unnest` of an empty array or of NULL drops its row | Prints the number of rows, and the form that keeps them: `left join unnest(…) on true` |
| The result has zero rows | Besides `rows: 0`, prints each condition that no row met, the values that its column does hold, and the nearest ones |
| Numbers or dates are in strings, and the query compares or sorts them (2026-12-23) | Says that it compared texts, and how to convert the column. It does not choose the format of a date. |
| `list[0]`, with the 0 written in the query | Stops with an error that says lists start at 1 |

The hint for "does not contain" is `list_contains(tags, 'web') is not true` (2026-12-23). `not ('web' = any(tags))`
drops a row whose list has a NULL. For "contains", the hint is `'web' = any(tags)`.

Without `ORDER BY`, rows keep the order of the input, and groups and distinct values keep the order in which they
first appear ([D-007](duckdb-differences.md#d-007-rows-have-a-fixed-order-without-order-by)).

### Rows that a NULL drops

Decided on 2026-12-23. Most rows that a NULL drops were meant to go: `priority > 50` is not about a row without a
priority. So quern counts a dropped row only if it would have stayed with an empty value in place of the NULL: `false`,
`0`, `''`, `[]`, or a struct whose fields are all empty. A type without an empty value, such as a date or a UUID, counts
as equal to nothing.

This covers `WHERE`, `HAVING` and `filter (where …)`. Of three rows with `done` as `true`, `false` and missing,
`where not done` returns the second, and quern reports the third. `HAVING` counts groups, and names the first by what
the query groups by: `the group where lane is NULL`. A group that an item of the select list shows under an alias goes
by the alias, as the column of the result does: `the group where tag = 'a'` for `unnest(tags) as tag` (2026-12-31). `count(*) filter (where not done)` counts the rows that it did not
count.

quern tries the condition that it suggests on every row first. If no form of it brings back exactly the rows that were
counted, there is [no warning](limits.md#missing-values-and-types).

## Dates and times

Decided on 2026-12-18, and confirmed on 2026-12-22 by [measuring DuckDB 2.0.1](duckdb-2.0.1.md#dates-and-times).

- Types follow DuckDB. A string with an offset is a `TIMESTAMPTZ`, so comparing, sorting and subtracting work on
  the instant. If only some of the strings in a column have an offset, the column is a `VARCHAR`.
- **The time zone comes from the environment variable `TZ`, or else from the machine** (2026-12-22), as in DuckDB. It is
  not in the JSON: an offset in the input says which instant is meant, and not where the reader is.
- The time zone decides more than how a time is printed. A literal without an offset is read in that time zone:
  `updated >= '2026-12-14'` compares with the start of that day there, so the same query can return different rows on
  different machines. A run in which the result depends on it says so on stderr:
  `time zone: Asia/Tokyo, from this machine (set TZ to change it)`.
- `date_trunc`, `date_diff`, `strftime` and the functions for a part of a time calculate with a `TIMESTAMPTZ` in this
  time zone, and with a `DATE` or a `TIMESTAMP` as written. A query that uses the time zone in this way has the line
  `time zone:` too. `strftime` with the format first is an error for a `TIMESTAMPTZ`, which DuckDB writes in UTC
  ([D-053](duckdb-differences.md#d-053-strftime-with-the-format-first-is-an-error-for-a-timestamptz)).
- **`date_trunc` gives the first instant of the unit, and `date_diff` counts those starts** (2026-12-31,
  [D-054](duckdb-differences.md#d-054-date_trunc-gives-the-first-instant-of-the-unit-and-date_diff-counts-those)). A
  start is never after the time, and every time of a unit has the same one, in every time zone and for every unit: a
  day starts at the first instant at which the clocks show it, and an hour that the clocks show twice is two hours.
  DuckDB gives another start where the clocks change in the unit or at its start, and before the year 1. A date or a
  time without an offset beside a `TIMESTAMPTZ` is the first instant at which the clocks show it or a later time
  (2027-01-01): a date, a `DATE` or a text such as `'2026-12-14'`, is the start of its day, a time that the clocks show
  twice is the earlier of the two instants, and one that they skip is the change of the clocks that skips it.
- A name in `TZ` that quern does not know is a `usage` error. DuckDB 2.0.1 then uses the time zone of the machine and
  says nothing (measured on 2026-12-24).
- A computed `TIMESTAMPTZ` is printed in RFC 3339 with the offset of this time zone. A computed `TIMESTAMP` has no
  offset and is printed without one.
- Only ISO dates are [read as dates](duckdb-differences.md#d-014-only-iso-dates-are-read-as-dates) (2026-12-22). For any
  other form the query names the format: `strptime(d, '%d/%m/%Y')`. There is no flag for it. If such dates are
  compared as text, the [warning](#warnings) `compared-as-text` says how a query names a format. quern does not choose
  one, because `01/02/2026` does not say which part is the month (2026-12-23). The example of a format in the warning
  has the form of the values, such as `%y-%m-%d` for `26-12-16`: of the formats of that form, the one that reads the
  most of them (2026-12-27).

## Schema

Decided on 2026-12-18. The first form is one flag, `--schema <file>`:

```sh
furrow ls --json | quern --schema <(furrow schema ls) "select id from stdin where lane = 'ready'"
```

- quern does not run the command that produced the data to get its schema. It only reads.
- It reads a part of JSON Schema: `type`, `properties`, `required`, `items`, `enum`, `format`, and `$ref` within
  the same file. `--describe` lists the keywords that it does not check, such as `minimum`, `maximum` and
  `pattern`. An ordinary run does not mention them.
- A schema has an effect in four places:
  - **Columns**: a key that is missing from the data can be read as a column of NULLs.
  - **Types**: the schema wins over inference.
  - **Values**: a comparison with a value that `enum` does not list is an error. Only the command that writes the
    data knows which values are possible.
  - **Empty input**: the columns are known.
- If `--schema <(…)` proves too long or is often forgotten, there are two ideas to weigh: the producer puts the
  schema in its output, or furrow builds in the engine of quern and passes the schema within the process.

## `--describe`

Lists the columns, their types and their values, so that a query can be written without guessing (2026-12-16). It
also stands in for `json_tree`, which quern does not add. It is part of v0.2.0 (2026-12-27):

```sh
gh pr list --json number,title,author | quern --describe
gh api repos/cli/cli/actions/runs | quern --describe stdin.workflow_runs
quern --describe --json < tasks.json
```

- **The argument is the place of the rows**, as `FROM` writes it: `stdin`, which is the default, or
  `stdin.workflow_runs`. Nothing else may follow it, such as an alias or `WHERE`, and a whole query is not one: both
  are the error `usage`, with the command that describes the place. A place that the input does not have is the error
  of a query that reads it, `column-not-found` with the keys that are there, and another table is `table-not-found`.
  Their position is in the argument. Everything but a missing place stops before the input is read.
- **It reads every column.** The list is a table, printed as the result of a query: TSV, or JSON with `--json`, and
  `--short` cuts its cells. `quern --describe --json | quern "…"` queries it.
- **One row for each place**, in the order in which the places first appear, each followed by those inside it. A
  place that only some objects have is there, and so is one that is null in every row. The name of a place goes into
  a query as it is, with quotes where it needs them, except for two marks:
  - `tags[]` is any element of the list `tags`. In a query it is `tags[1]`.
  - `days{}` is the value of any key of the object `days`, where one row stands for all keys because they are data,
    such as the paths in a lock file or the days of a report. Its note has the keys. A name with `{}` is no SQL.
    [`keysAreData`](../internal/describe/keys.go) says when the keys are data. Keys of one shape that look like names
    each keep a row, because a query needs their names.

| Column | What it holds |
|---|---|
| `name` | The place |
| `type` | Its type. A `STRUCT` has no fields here, because they have rows of their own. Under `{}`, the types of all keys: `DATE or VARCHAR`. |
| `count` | How many values there can be: the rows for a column, the objects for a key in them, the elements for `[]`, and the entries for `{}` |
| `missing`, `nulls`, `empty` | Of those, how many have no such key, are `null`, or are `''`, `[]` or `{}`. A row that is `null` has no key at all. |
| `values` | The values that are no lists or objects, as SQL writes them, each with how often it is there, the most frequent first: `'done' (12)`. Where they are many, how many different ones there are, and for numbers, dates and times the smallest and the largest, or else 3 of them. |
| `note` | What the type does not say and the next query may depend on: the format of the dates, why a column of dates or times is text, which types are mixed and where that began, a key that differs from another only in case, and whole numbers that a `DOUBLE` rounds |

None of the column names needs quotes in a query over the list. `null` is a keyword, so the column is `nulls`.

- **A note on dates names no format.** For texts that look like dates or times in a form that quern does not read, it
  says so and names `strptime(due, '…')`, as the warning `compared-as-text` does. It does not choose a format,
  because `01/02/2026` does not say which part is the month.
- **A cell is short.** Claude Code shows only the start of an output of more than about 30,000 characters. A text in a
  cell has at most 40 characters, and the values of a place about 400. The values are all there if they fit and are 5
  or fewer, or occur twice or more on average. A place counts up to 10,000 different values, and then says
  `over 10000 different`. The number of rows has no limit, because a place that is left out would be taken for one
  that does not exist. The package comment of [`describe.go`](../internal/describe/describe.go) has the rules.
- **On stderr** are the lines of a query, with two changes. The line with the counts is
  `places: 29 (read 1391 rows)`: the rows of the list, one for each place, and the rows of the input, in other words
  than those of a query so that neither is taken for the other. For an input of one row with a list of objects in it,
  the line goes on with the command that describes the objects of the longest one, whose nulls do not count:
  `places: 18 (read 1 row; the 300 objects inside may be the rows: quern --describe stdin.tasks)`. And the next steps
  of `output:` and of the warning `clipped` are those of `--describe`: to describe a place inside the rows, or to leave
  out `--short`. An input without
  bytes or with only `null` has its warning, `input-empty` or `input-null`, and an empty array lists nothing without
  one. No line names the time zone, because nothing in the list depends on it.
- **An input that is too large** stops with `input-too-large` as a query does. `--describe` keeps every column, so the
  hint is to name the place of the rows, to keep fewer rows before the pipe, or to run a query that leaves out the
  column that takes the most: `quern "select * exclude (body) from stdin"`.
- It does not change a result, so it is not on [the list of differences](duckdb-differences.md).

Measured on 2026-12-23, after the input is read: a task board of 1,557 rows gives a list of 3,900 characters in
0.01 s, and an array of 100 MB with the same keys (416,741 rows) one of 1,100 characters in 0.20 s.

With [`--schema`](#schema), the list will also have the values that `enum` allows, and the keywords that quern does not
check.

## Errors

Set on 2026-12-22. An error is one line of JSON on stderr, in the form that furrow uses:

```json
{"error":{"kind":"column-not-found","retryable":false,"exit":2,"message":"…","position":{"offset":7,"length":6},"candidates":["priority"],"hint":"select priority from stdin"}}
```

| Key | Meaning |
|---|---|
| `kind` | One of the kinds below |
| `retryable` | `true` if running the same command again is the way to recover |
| `exit` | The exit code of the process |
| `message` | What went wrong |
| `position` | Where in the SQL, in bytes, as DuckDB counts it. `offset` starts at 0. |
| `candidates` | What may have been meant |
| `hint` | What to do next, as corrected SQL where possible |

`position`, `candidates` and `hint` are left out when there is nothing to put in them. Candidates for a column
name are chosen as DuckDB chooses them (2026-12-16).

A `hint` for an error in the SQL is something to type as it is, and it runs in this version: the whole query,
or the whole command line where the correction is outside the query (`quern "…" < tasks.json`). Where the parser
or the binder stops a query, quern puts the query of the hint through both before it prints it (`suggest.go`).
Where that query stops with an error of the same kind that has a hint of its own, that hint takes its place,
so that a mistake made twice is corrected at once. Where it stops for another reason, quern leaves the hint out
and `message` goes on with that reason, after `After that,`. The hint of an error that a value raised
(`conversion`) goes through both too, and so does the hint of a [warning](#warnings) of `rows-dropped-by-null`,
`no-rows-matched`, `compared-as-text` or `arg-skipped-null`: the query with the hint in the place of its
`position`. A warning whose hint would stop there keeps its message, without the hint (2026-12-28). The hints of
`rows-dropped-by-unnest` and `single-object` do not go through them. A value of a row can still stop the query of a
hint. Where there is more
than one way to correct the query, `message` names them and there is no `hint`. For `unsupported-syntax`, the
query of a hint gives the rows that DuckDB gives for the query that was typed. A query that gives other rows is no
hint, and `message` ends with it: `concat` for `||` after `With it:`, and the query with `->>` in the place of `->`
after `As a text:`, which goes through the parser and the binder first, as a hint does (2027-01-02). A hint for the
input or the command line is a command or a sentence (2026-12-24).

A column that has no value for a group comes after every other mistake of its query, wherever it stands
(2027-01-02): in `select id, count(*), n = '2.5' from stdin group by n`, quern tells `'2.5'` first, and `id` after
`After that,`. A mistake with one correction comes before the one with two (`any_value` or `GROUP BY`), which no
hint can choose for the reader, so the hint of the first one shows both. DuckDB 2.0.1 looks for such a column after
it binds the select list and `ORDER BY`, and tells a mistake of a name, of a function or of the type of an argument
there first too. It tells such a column in `HAVING` at once, before the select list. What the column itself makes is
no other mistake: an unnest of it, which quern cannot open after the query groups, is told as the column.

The hint for two columns of one name (`duplicate-column`) goes through the binder too, and is left out where its
alias would change what ORDER BY sorts by. A hint of the parser can stop at a name that no column has, as `lane = nul`
does for `lane is nul`. The parser then reads the query again as one without that column, and says that `nul` is close
to NULL. A word one letter away from a keyword is named even if another mistake follows it, without a hint (2026-12-24).

The list of kinds is closed. A new kind is added here in the same pull request as its constant in
`internal/diag/diag.go`. `value-not-in-schema` and `schema-parse` come with [`--schema`](#schema).

| `kind` | Exit code | Meaning |
|---|---|---|
| `unsupported-syntax` | 2 | DuckDB runs this SQL and quern does not support it yet |
| `sql-syntax` | 2 | This is not valid SQL |
| `table-not-found` | 2 | The query names a table other than `stdin` |
| `column-not-found` | 2 | No such column, or no such field in a nested value |
| `function-not-found` | 2 | No such function |
| `duplicate-column` | 2 | Two columns have the same name where an object is made of them: the result with `--json`, and a row of a query in `FROM` as one value |
| `type-mismatch` | 2 | The types do not fit the operation. A comparison stops with it before any row is read. |
| `zero-index` | 2 | A place in a list or a text is written as `0` |
| `value-not-in-schema` | 2 | A comparison uses a value that the schema does not list |
| `conversion` | 2 | A value could not be converted to the type it needs |
| `too-many-rows` | 2 | A query in the place of a value gave more than one row for a row of the query around it |
| `input-parse` | 2 | The input is not valid JSON |
| `input-too-large` | 2 | The values that the query uses, or their nesting, exceed a [limit](limits.md#input) |
| `schema-parse` | 2 | The schema could not be read |
| `usage` | 2 | The command line is wrong |
| `internal` | 3 | A defect in quern, or a failed read or write |

`unsupported-syntax` and `sql-syntax` are separate because the next step differs. For the first, the SQL is
right and quern does not run it: the error gives another way to write it where quern has one, and names `jq` or
DuckDB where it has none. For the second, the SQL is to be corrected (2026-12-18, the other way to write it
2026-12-24). A query that matches no row is not an error and exits 0.

### Warnings

Set on 2026-12-23. A warning is one line of JSON on stderr. It never changes the result or the exit code:

```json
{"warning":{"kind":"rows-dropped-by-null","message":"…","position":{"offset":27,"length":14},"rows":3,"hint":"lane is distinct from 'done'"}}
```

| Key | Meaning |
|---|---|
| `kind` | One of the kinds below |
| `message` | What quern did, and an example from this run |
| `position` | As in an error |
| `rows`, `cells` | How many rows, or how many cells of the output, it is about |
| `columns` | The columns it is about |
| `candidates`, `hint` | As in an error |

Only `kind` and `message` are always there.

This list of kinds is closed too. The user set it to seven on 2026-12-23, and added `arg-skipped-null` on 2026-12-24.
`single-object` was decided with them, and came with `count(*)` in [stage 2](#the-range-of-sql) (2026-12-27). A warning
is for what most often leads to a wrong answer. The other surprises are errors, or are in [limits.md](limits.md) alone.
`rows-dropped-by-unnest` was decided with them too, and came with `unnest` in stage 3 (2026-12-27).

A query inside an expression has no warnings of its own: those of the query around it take its value as any other value
of the row (2026-12-27).

A query in `FROM` or in `WITH` has its own warnings, which come before those of the query around it (2026-12-27). Each
is about the `WHERE` and the rows of its own query, and the line with the number of rows is about the outermost one. A
message names a row by its place in the input, also through such a query. Only where no single row of the input stands
behind a row, as behind a group, it is `row 2 of t`, by the name of the inner query, or `row 2 of the query in FROM`.

| `kind` | Meaning |
|---|---|
| `input-empty` | Standard input held no bytes |
| `input-null` | The input is only `null`, which counts as no rows |
| `columns-unchecked` | The input has no rows, so nothing checked the names in the query. Not after `input-empty` or `input-null`: those say that there are no rows, and one cause has one warning (2026-12-27) |
| `rows-dropped-by-null` | A condition of `WHERE`, `HAVING` or `filter (where …)` was NULL and [dropped rows](#rows-that-a-null-drops), or groups, that were probably meant to stay |
| `rows-dropped-by-unnest` | `unnest` left out rows whose list is `[]` or NULL, as DuckDB does. The message counts each, and names the table that keeps them, `left join unnest(…) on true`; for an `unnest` of the select list, that table and the column to select in its place. Only where the result reads more of such a row than the elements, so not for `select distinct unnest(tags)`, and only the rows that the table brings back: not those that the `WHERE`, or a second `unnest` of FROM, drops then. Calls of `unnest` side by side in the select list have no such table, and the message says only how many rows (2026-12-27). |
| `no-rows-matched` | No row met the `WHERE`, or no group the `HAVING`. The message has the values that the columns do hold. Where the query aggregates all rows, its one row is of no rows, and the message begins with what the aggregates are there: `count(*)` is 0 and `sum(n)` is NULL. |
| `compared-as-text` | A column of texts was sorted, compared with a number or a date in quotes, or passed to `min` or `max`, and as numbers or dates the answer can be another one |
| `arg-skipped-null` | `arg_max` or `arg_min` skipped the row with the largest or the smallest order, because its value is NULL, and took another row. The message names `arg_max_null`, which keeps it. Not where every value of the group is NULL, or where the row that it skipped has the same order as the one it took. |
| `single-object` | `count(*)` counted all rows of an input that is one object, which is one row, and a list in the object holds objects: the longest such list, in it or in an object inside it, as `tasks` or `meta.runs`. The message names `from stdin.tasks`, which reads those objects as rows, and so does the hint if the query reads no column. Not with `GROUP BY`, and not for an array of one object, whose array says what the rows are. |
| `clipped` | `--short` cut cells |

## Speed

Measured on 2026-12-26 for v0.1.0 on an Apple silicon Mac, against `jq` 1.8.2. Each run is the whole command, with
stdout to `/dev/null`.

Start-up: quern and `jq` take turns, 200 runs each. The median, and the 10th and 90th percentiles.

| Input | Query | quern | `jq` |
|---|---|---|---|
| 2 rows | `select a from stdin`, `.[].a` | 10.5 ms (6.9–17.2) | 11.1 ms (7.2–17.6) |
| 1 task, 7 KB | `select id, title … where lane = …` | 9.6 ms (6.3–16.1) | 10.5 ms (6.6–15.9) |
| 578 tasks, 356 KB | `select id, lane … where lane = 'ready'` | 14.2 ms (9.1–35.8) | 23.5 ms (15.9–52.1) |
| 1,931 tasks, 1.2 MB | the same | 15.2 ms (10.4–25.5) | 40.5 ms (29.6–69.4) |

100 MB of rows (333,749 objects of 10 keys, made up), every id printed. The median of 3 runs: time, CPU time and the
peak memory footprint of `/usr/bin/time -l`.

| Input | quern | `jq` | DuckDB 2.0.1 |
|---|---|---|---|
| An array: `select id from stdin`, `.[].id` | 0.44 s, 0.37 s, 82 MB | 2.05 s, 1.46 s, 799 MB | 1.19 s, 0.78 s, 171 MB |
| `{"items": […]}`: `select id from stdin.items`, `.items[].id` | 0.39 s, 0.36 s, 81 MB | 2.36 s, 1.53 s, 800 MB | 15.76 s, 2.66 s, 668 MB |

DuckDB read the second with `select unnest(items).id`.

## DuckDB in the tests

Decided on 2026-12-18, except where a date is given.

- DuckDB is the reference for the tests only. It is not in the binary, and not among the Go dependencies.
- [`scripts/duckdb.sh`](../scripts/duckdb.sh) fetches DuckDB 2.0.1 from its GitHub release, pinned by SHA-256.
  Local runs and CI use the same script.
- It always runs with `-json`, and with `sample_size=-1` in `read_json`. The header of the script gives the other
  options, and the reason for each.
- Three settings follow from decisions of 2026-12-22 and 2026-12-23. [`oracle.go`](../test/oracle/oracle.go) holds them:
  - `TimeZone` and the `TZ` of quern name the same time zone, `Asia/Tokyo`.
  - `field_appearance_threshold=0, map_inference_threshold=-1` in `read_json`, so that DuckDB reads
    objects as quern does. The cases of
    [D-012](duckdb-differences.md#d-012-an-object-always-has-fields) leave this out, because it is their difference.
  - `maximum_object_size` in `read_json` is 1 GiB, so that DuckDB reads large objects.
- A case of a listed difference can give other SQL for DuckDB, which has the result of quern: `v->>'$' = '10'` for
  `v = '10'` (2026-12-23). The package comment of [`parity_test.go`](../test/parity/parity_test.go) describes the cases.
- The types of the columns are compared for the inputs in `testdata/infer/`, without a query (2026-12-23). The package
  comment of [`infer_test.go`](../test/infer/infer_test.go) describes those cases.
- A comparison test fails when DuckDB is missing. It does not skip.
- Tests taken from the DuckDB repository (tag `v2.0.1`, MIT) keep their license notice, and only those in use are
  copied (2026-12-22).
