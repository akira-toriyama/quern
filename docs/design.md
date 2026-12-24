# Design

What quern is designed to do, and why. `quern --help` says what this build does.

The date beside a decision is the day it was made. The user made every decision here except the
[error format](#errors), which the planning session set. Four pages hold the rest:

- [duckdb-differences.md](duckdb-differences.md) lists every place where quern gives a different result from DuckDB.
- [CLAUDE.md](../CLAUDE.md) holds the rule for adding one.
- [limits.md](limits.md) lists what quern cannot do, what it says when that happens, and what to do instead.
- [duckdb-2.0.1.md](duckdb-2.0.1.md) holds what DuckDB returns for the queries that the decisions rest on, with the
  commands that measure it again.

## What quern is

Decided on 2026-12-16, except where a date is given.

- **One command that runs SQL over JSON from a pipe.** Picking out values and counting them are both SQL. It
  stands in for `jq` and for the query part of DuckDB.
- **Its user is Claude Code** (2026-12-18). Every choice below is measured against that reader.
- **It borrows SQL and adds no language.** Claude has already learned SQL. Compatibility with `jq` has no value
  here.
- **A shorthand may be added, but never changes what existing SQL means.** `quern --help` lists each one. The
  paths of `jq` (`.[0].title`) wait until someone asks for them. They could be told apart by the first
  character, because no SQL statement starts with `.` or `[`. Only following a path would be added, not the
  filters and pipes of `jq`.
- **What quern does not support is an error, never a wrong answer.** That is why it can be released while its
  range is still growing.
- **It only reads.** It has no `INSERT` or `UPDATE`, writes no file, opens no network connection and runs no
  other command, so it can be allowed without a prompt, as `jq` is. Changing data belongs to the command that
  owns the data.
- **It is one binary with no configuration**, and it should start about as fast as `jq` (median 31 ms, measured
  on 2026-12-16).
- **The SQL engine is a library.** Other commands can call it without the command line.
- **A schema is optional.** JSON without one, such as the output of `gh --json`, works too.
- **It is neutral to every producer of JSON** (2026-12-22). No code looks at the name, the keys or the output of one
  command. A difference from DuckDB has a reason that the shape of the JSON alone explains, such as "an array that is
  empty in every row".
- **A limit is never implicit** (2026-12-22). quern is not a database, so it has limits, and they are a premise and
  not a defect. They are told in three places: `quern --help` before the query is written, stderr in the run where one
  changes something, and [limits.md](limits.md). A message says plainly what quern cannot do, then what happened in this
  run, then what to type next.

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

- A comparison between a string and a number converts one of them. For a column of whole numbers, `'2.5'` is rounded to
  3 first.
- A comparison with a written `NULL`, as in `due = null` and `lane not in ('done', null)`, is never true.
- `n!=-1`, without a space, is an error.
- An alias loses to a column of the same name.
- `sum` over zero rows is NULL.
- `count(*)` without an alias is a column named `count_star()`.

## Input

Decided on 2026-12-18.

- Standard input is a table named `stdin`. The name also works in front of a column:
  `from stdin, unnest(stdin.repos)`.
- `FROM` is required. If it were optional, `select 1` and a subquery without `FROM` would change meaning.
- Another table name, or a missing `FROM`, is an error that shows how to fix the query.
- quern detects the same input shapes as DuckDB: a JSON array, newline-delimited JSON, and a single object. It also
  reads [arrays of objects one after another](duckdb-differences.md#d-016-arrays-of-objects-one-after-another-give-all-their-elements)
  as one table (2026-12-22).
- `from stdin.tasks` reads [one place in the input](duckdb-differences.md#d-023-from-stdintasks-reads-one-place-in-the-input)
  as the table (2026-12-23), and `tasks.id` is then a column of it. quern never opens an outer object without being
  asked.
- An input of any size is read, also as one object. The query stops with `input-too-large` when the values of the
  columns that it uses take more than 1.5 GB of memory, or when a row holds arrays and objects nested more than 126
  levels deep, which is the limit of DuckDB (2026-12-23). With 1.5 GB, reading most inputs takes about 2 GB. Printing a
  large result takes more, because quern puts the whole output together before it writes. The comments on `maxKept` in
  [`load.go`](../internal/load/load.go) and in [`size.go`](../internal/load/size.go) say what was measured and what is
  counted.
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
  - [arrays and objects that are empty in every row](duckdb-differences.md#d-009-an-array-or-object-that-is-empty-in-every-row-matches-any-type)

## The range of SQL

Decided on 2026-12-18, and widened on 2026-12-23. Each stage is a release: stage 1 is v0.1.0, stage 2 is v0.2.0 and
stage 3 is v0.3.0. The order follows how often past `jq` expressions needed each feature.

| Stage | What it adds |
|---|---|
| 1. Filter and print | `SELECT` (columns, `*`, `* exclude (…)`, aliases, a condition as a column), `FROM stdin` and `FROM stdin.<place>`, `WHERE` (comparisons, `AND`, `OR`, `NOT`, `IN`, `IS NULL`, `IS [NOT] TRUE`, `IS [NOT] FALSE`, `IS DISTINCT FROM`, `LIKE`, `ILIKE`), `ORDER BY`, `LIMIT`, `coalesce`. `.field` and `[1]` reach into nested values, and a nested value can be printed as it is. For lists: `= any(list)`, `list_contains`, `len`. For types: `cast`, `::` and `try_cast` to `date`, `timestamp`, `timestamptz` and `varchar`, and `strptime` and `try_strptime`. |
| 2. Count and group | `count`, `sum`, `min`, `max`, `avg`, `list`, `string_agg`, `filter (where …)`, `GROUP BY`, `GROUP BY ALL`, `HAVING`, `DISTINCT`, `ORDER BY ALL` |
| 3. Unnest and reach inside | `unnest`, `left join unnest(…) on true`, `from (select …)`, `WITH`, `exists` and scalar subqueries that read an `unnest`, list comprehensions, `list_filter` and `list_transform` with `lambda x: …`, `list_sum`, `list_min`, `list_max`, `list_sort`, `list_distinct`, `array_to_string`, `json_each`, `json_keys`, `json_type`, `json_extract_string`, `->`, `->>`, `to_json` |
| 4. Strings and conditions | `CASE`, string functions, regular expressions, date and time arithmetic |
| 5. Combine rows | `JOIN`, `in (select …)`, `distinct on`, `row_number() over` |

- The notices and errors for the [silent traps](#silent-traps) are part of the stage that adds the SQL they are about.
- The other way to write a lambda, `x -> …`, stops with a hint that shows `lambda x: …`.
- A path such as `$.a[*].b` can have a `*`, and the result is then a list, as in DuckDB (2026-12-23). One that looks at
  every depth, `$..b`, stops with `unsupported-syntax`: searching JSON of an unknown shape stays with `jq`.
- **Added when someone asks**: map functions, reading files, a second input.
- **Never added**: `INSERT`, `UPDATE`.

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
| TSV (default) | A header line, then one line per row. NULL is `\N`, an empty string is nothing, and the string `NULL` is `NULL` (2026-12-23). An array or a struct is JSON on one line, where NULL is `null`. So is a value of a column that mixes types, and its strings keep their quotes: `8080` and `"8080"` differ. Any other string is escaped as `@tsv` of `jq` does it: tab, newline, carriage return and backslash become `\t`, `\n`, `\r` and `\\`. |
| `--json` | One JSON array, as in `furrow --json`. It is always [standard JSON](duckdb-differences.md#d-025---json-is-always-standard-json): every number is a number, NaN and the infinities are strings, and NULL is `null`. Two columns of one name are the error `duplicate-column` (2026-12-22). |

- **A value that the query does not change is printed as the input wrote it.** This covers
  [numbers, nested values and every type that is inferred from a string](duckdb-differences.md#d-006-a-value-that-the-query-does-not-change-is-printed-as-the-input-wrote-it)
  (2026-12-22). A computed date or time is printed
  [in RFC 3339](duckdb-differences.md#d-008-a-computed-time-is-printed-in-rfc-3339), and any other computed value in the
  form of DuckDB.
- The form does not depend on whether stdout is a terminal.
- `--short` cuts each long cell to a fixed number of characters and ends it with `…`. It never drops a row: that
  is what `LIMIT` is for. Nothing is cut without `--short`. The width is 40 characters until it is measured on
  real output.
- Output without a header, CSV and drawn tables wait until someone asks for them.

### stderr: everything else

**It is written before stdout** (2026-12-23). Claude Code shows only about the first 2,000 characters of an output that
is longer than about 30,000, so a line after the rows would not be seen.

- The number of rows of the result, and the number that was read, always: `rows: 232 (read 1391)`. If `LIMIT` cut the
  result: `rows: 5 of 232, cut by limit 5 (read 1391)`.
- With `--short`, the number of cells that were cut and their columns, as the warning `clipped`.
- The time zone, if the result depends on [it](#dates-and-times).
- The notices under [Silent traps](#silent-traps) and in [limits.md](limits.md), and [errors](#errors).

The number of rows, the time zone, the size of the output and the line that says quern still waits for its input are
plain text. Every other notice is a [warning](#warnings), one line of JSON (2026-12-23).

## Silent traps

Decided on 2026-12-18. **The result stays that of DuckDB, and quern reports the rows that went missing.** A notice
appears only when this run dropped rows, not on every run. The traps that stop the query are of the kind `stop` in the
[list of differences](duckdb-differences.md#all-of-them).

| Trap | What quern does |
|---|---|
| A condition is NULL for a row, and the row drops out | Prints one line for each condition: the number of rows, the column, and the condition that keeps them, such as `lane is distinct from 'done'` or `done is not true`. It [counts only](#rows-that-a-null-drops) the rows that were probably meant to stay. |
| `unnest` of an empty array drops its row | Prints the number of rows, and the form that keeps them: `left join unnest(…) on true` |
| The result has zero rows | Besides `rows: 0`, prints each condition that no row met, the values that its column does hold, and the nearest ones |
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
`where not done` returns the second, and quern reports the third.

## Dates and times

Decided on 2026-12-18, and confirmed on 2026-12-22 by [measuring DuckDB 2.0.1](duckdb-2.0.1.md#dates-and-times).

- Types follow DuckDB. A string with an offset is a `TIMESTAMPTZ`, so comparing, sorting and subtracting work on
  the instant. If only some of the strings in a column have an offset, the column is a `VARCHAR`.
- **The time zone comes from the environment variable `TZ`, or else from the machine** (2026-12-22), as in DuckDB. It is
  not in the JSON: an offset in the input says which instant is meant, and not where the reader is.
- The time zone decides more than how a time is printed. A literal without an offset, as in `updated >= '2026-12-14'`,
  is midnight in that time zone, so the same query can return different rows on different machines. A run in which the
  result depends on it says so on stderr: `time zone: Asia/Tokyo, from this machine (set TZ to change it)`.
- A computed `TIMESTAMPTZ` is printed in RFC 3339 with the offset of this time zone. A computed `TIMESTAMP` has no
  offset and is printed without one.
- Only ISO dates are [read as dates](duckdb-differences.md#d-014-only-iso-dates-are-read-as-dates) (2026-12-22). For any
  other form the query names the format: `strptime(d, '%d/%m/%Y')`. There is no flag for it. If comparing such dates as
  text changed the result, quern prints the query with the format in it.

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

Lists the columns, their types and their values, so that a query can be written without guessing (2026-12-16).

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

The list of kinds is closed. No code raises `duplicate-column` yet. A new kind is added here in
the same pull request as its constant in `internal/diag/diag.go`.

| `kind` | Exit code | Meaning |
|---|---|---|
| `unsupported-syntax` | 2 | DuckDB runs this SQL and quern does not support it yet |
| `sql-syntax` | 2 | This is not valid SQL |
| `table-not-found` | 2 | The query names a table other than `stdin` |
| `column-not-found` | 2 | No such column, or no such field in a nested value |
| `function-not-found` | 2 | No such function |
| `duplicate-column` | 2 | Two columns of the result have the same name, with `--json` |
| `type-mismatch` | 2 | The types do not fit the operation. A comparison stops with it before any row is read. |
| `zero-index` | 2 | A place in a list or a text is written as `0` |
| `value-not-in-schema` | 2 | A comparison uses a value that the schema does not list |
| `conversion` | 2 | A value could not be converted to the type it needs |
| `input-parse` | 2 | The input is not valid JSON |
| `input-too-large` | 2 | The values that the query uses, or their nesting, exceed a [limit](limits.md#input) |
| `schema-parse` | 2 | The schema could not be read |
| `usage` | 2 | The command line is wrong |
| `internal` | 3 | A defect in quern, or a failed read or write |

`unsupported-syntax` and `sql-syntax` are separate because the next step differs: use `jq` for the first, and
correct the SQL for the second (2026-12-18). A query that matches no row is not an error and exits 0.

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

Only `kind` and `message` are always there. This list of kinds is closed too. The kinds of the first
[stage](#the-range-of-sql) were set together, and code raises only `columns-unchecked` so far.

| `kind` | Meaning |
|---|---|
| `input-empty` | Standard input held no bytes |
| `input-null` | The input is only `null`, which counts as no rows |
| `columns-unchecked` | No row shows whether a name in the query exists |
| `null-comparison` | A comparison with a written `NULL` is never true |
| `substring-search` | `lane in 'ready'` searched inside the text |
| `literal-changed` | A literal was converted to another value than it shows: `'2.5'` became 3 |
| `string-is-a-key` | A string in single quotes has the name of a column |
| `missing-comma` | An alias without `AS` has the name of a column: `select id lane` |
| `alias-not-used` | A condition read a column of the input, not the alias with the same name |
| `minutes-in-date` | A date format has `%M`, the minutes, in the place of the month |
| `rows-dropped-by-null` | A condition was NULL and [dropped rows](#rows-that-a-null-drops) that were probably meant to stay |
| `no-rows-matched` | The result has no rows, and this condition matched none |
| `key-case` | Some rows spell the key with other upper and lower case |
| `missing-key` | A test for NULL met both a missing key and a `null` |
| `empty-text` | A test for NULL did not match an empty text |
| `column-is-a-value` | A name in double quotes is a column, and the other side holds it as a value |
| `compared-as-text` | Dates or numbers were compared as text, which gave another answer |
| `date-read-as-midnight` | A date stood for its midnight, which dropped rows from later that day |
| `time-rounded` | Times that differ below a microsecond became equal |
| `number-rounded` | Numbers that a `DOUBLE` cannot hold were compared or sorted |
| `like-backslash` | A `\` in a pattern without `ESCAPE` is an ordinary character |
| `clipped` | `--short` cut cells |
| `number-precision` | The output has numbers that a reader with 64-bit floats rounds |
| `non-finite-number` | A number is NaN or an infinity |
| `hidden-characters` | The output has characters that do not show |
| `duplicate-column` | Two columns have the same name in TSV. With `--json` it is an error. |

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
