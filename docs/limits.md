# Limits

quern is not a database. It reads JSON from standard input once and answers one query. This page lists what follows from
that, and from JSON itself: what happens, when, what quern says about it, and what to do.

A limit is never silent if quern can see it. If it changed something in this run, one line on stderr gives the number of
rows or values, the column and an example, or the query stops with an [error](design.md#errors). The limits that quern
cannot see are under [Silent limits](#silent-limits), each with the reason.

**This page describes the design.** Few of the messages exist yet, and `quern --help` says what this build runs. The
DuckDB behavior was measured on 2.0.1.

## What quern does not have

quern stops with an error at each of these.

| quern cannot | Instead |
|---|---|
| Open a file: `from 'a.json'` | `quern "select …" < a.json`. The error shows this command. |
| Read two inputs | Put both into one input with `cat` or `jq` first |
| Define tables or indexes, or write (`CREATE`, `INSERT`, `UPDATE`) | Change the data with the command that owns it |
| Know a user or a session | `user` and [the like](duckdb-differences.md#d-021-user-is-only-a-column-name) are column names |
| Take parameters: `$name` | Write the value into the query |
| Search JSON whose shape is unknown, or edit one part of a document | [`jq`](design.md#left-to-jq) |

## Input

| What happens | When | What quern says | What to do |
|---|---|---|---|
| The query stops | The values of the columns that it uses take more than 1.5 GB of memory. Each value takes at least 64 bytes besides its text, so small values reach the limit first: 10.9 million rows with one number of one digit, or 6.3 million rows with one text of 100 characters. The size of the input does not matter. | Error `input-too-large`: the row, the largest column and its share | Select fewer columns, or use DuckDB |
| The query stops | A row holds arrays and objects nested more than 126 levels deep, as in DuckDB | Error `input-too-large` | Flatten the input with `jq` |
| The query stops | Numbers, strings, arrays or nulls follow one another and are not one per line, as in `1 2`. Objects, and arrays of objects, can follow one another in any layout. DuckDB stops too. | Error `input-parse`: the line | Put `jq -c .` in front of quern |
| The query stops | A row is `NaN` or `Infinity` itself, as in `[1,NaN]`, and not a value in an object. DuckDB stops too. | Error `input-parse`: the row and the line | Put `null` in its place |
| Nothing is printed yet | The input is slow or never ends, as with `tail -f`. All of it is read before the first row is printed, also with `LIMIT`. | A line on stderr after 10 seconds | End the input, for example with `head` |
| The query stops | Nothing is piped in: standard input is a terminal or `/dev/null` | Error `usage` | Pipe the JSON in |
| Zero rows | The input has no bytes at all, often because the command before the pipe failed | That the input was empty, which `[]` is not | Run that command alone, or use `set -o pipefail` |
| `count(*)` is 1 | The input is one object with the rows inside it | That the input is one object, and where its arrays are | [`from stdin.tasks`](duckdb-differences.md#d-023-from-stdintasks-reads-one-place-in-the-input) |

## Numbers

| What happens | When | What quern says | What to do |
|---|---|---|---|
| Whole numbers lose digits, and different ids can become equal | The column has a number outside the range of a `HUGEINT` (2^127), or mixes whole and decimal numbers, so it is a `DOUBLE` | How many numbers were rounded and one of them, if the query compares, calculates, groups or sorts with them. A number that is only printed [keeps its digits](duckdb-differences.md#d-006-a-value-that-the-query-does-not-change-is-printed-as-the-input-wrote-it). | Have the producer write ids as strings |
| `1e400` is infinity, and `1e-400` is 0 | A number is outside the range of a `DOUBLE` | The same | The same |
| The next command loses digits | `--json`, or a nested value in TSV, has a number that a 64-bit float cannot hold, such as `9007199254740993`. JavaScript rounds it. | How many, and in which columns | `cast(id as varchar)` |
| A division gives infinity or NaN, and both pass `> 0.5` | The divisor is 0. DuckDB counts NaN as larger than every number. | How many rows | `ok / nullif(total, 0)` |
| NaN and infinity are strings in `--json` | A result has one. JSON has no number for them. | How many, and in which columns | The same |
| `n = '1.5'` is an error | A text with a fraction is compared with a column of whole numbers, whose type cannot hold it. DuckDB [rounds it](duckdb-differences.md#d-020-types-that-cannot-be-compared-stop-before-any-row-is-read) and finds the rows with 2. | Error `type-mismatch`, with the query without the quotes | `n = 1.5` |
| `max` of `"9"` and `"100"` is `"9"` | Numbers arrive as strings, so they are compared as text | That the column holds numbers written as strings | Convert the column to a number |

## Dates and times

| What happens | When | What quern says | What to do |
|---|---|---|---|
| Dates are compared as text | They are not in an [ISO form](duckdb-differences.md#d-014-only-iso-dates-are-read-as-dates), such as `22/12/2026`. JSON has no type for a date, and `01-02-2026` does not say which part is the month. | The query with the format in it, if the result differs from that of the dates. If two formats fit, both. | `strptime(d, '%d/%m/%Y') > '2026-01-15'` |
| A whole column of times is text | One value is not a time, such as `"unknown"` | The value and its row, if times are compared as text | `try_strptime`, which gives NULL for that value |
| "Today" is another day on another machine | The query uses a day or a time without an offset. The time zone is not in the JSON, so it comes from `TZ` or the machine. | `time zone: Asia/Tokyo, from this machine (set TZ to change it)` | `TZ=Asia/Tokyo quern "…"` |
| `done <= '2026-12-16'` leaves out most of that day | The column holds times, so the date in the query is its midnight, as in DuckDB. `=` and `in` find only midnight. | How many rows of that day did not match | `done < '2026-12-17'` |
| `due = '2026-12-16T23:00:00-10:00'` is an error | The column holds dates, which have no time and no offset. DuckDB [leaves both out](duckdb-differences.md#d-020-types-that-cannot-be-compared-stop-before-any-row-is-read) and finds the whole day. | Error `type-mismatch`, with the query and the date alone | `due = '2026-12-16'` |
| `build = 'nightly'` is an error | Every value of `build` looks like a date, so the column is not text | Error `type-mismatch`, with the reason why the column is a date | `build::varchar = 'nightly'`, or a [`--schema`](design.md#schema) |
| Two times become equal | They differ only below a microsecond. The rest is cut off, as in DuckDB. | How many values became equal | Pass a [`--schema`](design.md#schema) in which the column is a plain string |
| `d > '26-12-16'` is an error | The year in the query has fewer than four digits, and quern does not guess a century. DuckDB reads the year 26, which every row is after. | Error `type-mismatch`, with the query and four digits | `d > '2026-12-16'` |

## Missing values and types

| What happens | When | What quern says | What to do |
|---|---|---|---|
| A missing key and `null` are both NULL | Always. A table has every column in every row. | `--describe` counts them separately | Look at `--describe` |
| A column that is spelled correctly is an error | No row has the key, as when a producer leaves out empty values. quern cannot tell this from a typing mistake. | Error `column-not-found`, with the number of rows that were read and candidates | Pass [`--schema`](design.md#schema) |
| A misspelled field is NULL and not an error: `meta.onwer` | The object is NULL or empty in every row, so no row shows which keys it can have | That no row has the key | Look at `--describe` |
| `id` is NULL in some rows | Those rows spell the key `ID` | How many rows, and which spelling | `coalesce(id, "ID")` |
| Rows disappear from a condition | A value is NULL, so the condition is NULL | [How many rows](design.md#silent-traps), and the condition that keeps them | `lane is distinct from 'done'` |
| `n = null` is an error | A comparison with a written NULL is never true in SQL, and `not in (1, null)` is not either. [DuckDB finds nothing](duckdb-differences.md#d-044-a-comparison-with-a-written-null-is-an-error). | Error `sql-syntax`, with the query that tests for NULL | `n is null` |
| Numbers are compared as text, or the query stops | One column [mixes types](duckdb-differences.md#d-013-a-column-that-mixes-types-compares-by-the-other-side) | How many rows were compared as text, or the value that is not a number | `try_cast(v as double) > 50` |

## Output

| What happens | When | What quern says | What to do |
|---|---|---|---|
| The query stops | `--json`, and two columns have the same name. A JSON object can hold only one. | Error `duplicate-column`, with the query and an alias for each column | Run that query |
| Claude Code shows only the start | The output is longer than about 30,000 characters. It shows about 2,000 of them. | Before the first row: the [number of rows](design.md#stderr-everything-else), the size of the output, and the column that takes the most of it | Select fewer columns, use `--short` or `LIMIT` |

## Silent limits

quern says nothing about these, because it cannot tell them from what was meant, or because it would have to say it on
almost every run.

| What happens | Why quern cannot report it | What to do |
|---|---|---|
| Newline-delimited JSON that is cut off between two lines looks complete | The bytes are those of a complete input | Compare `read 1391` in the line with the number of rows, and use `set -o pipefail` |
| A number was already rounded by its producer | The input has no trace of it. Node prints `9007199254740993` as `9007199254740992`. | Have the producer write ids as strings |
| `0.1 + 0.2` is not `0.3` for values in the input: the sum is `0.30000000000000004` | It happens in almost every calculation with decimal numbers, so the notice would always be there | Compare with `round`, or with a range |
| `xs[1:3]` starts at the first element and includes the third | Nothing shows that the slice of `jq` was meant | Count from 1, and include the end |
| `count(distinct lane)` ignores NULL, and `like` respects case | Both are what SQL says | `count(distinct coalesce(lane, '-'))`, `ilike` |
| `'cl' in labels` searches inside a text if `labels` is a text and not a list | It is also the right way to search a text | `'cl' = any(labels)`, which stops if `labels` is a text |
| Everything after `--` on a line is a comment, also in `5--1` | It is a correct comment | Write `5 - -1` |
| The shell runs what is between backticks, and quern gets the result | quern sees only the finished query | Quote names with `"`, and the query with `'` if it has a backtick |
| Two strings look the same and are different, because of an invisible space or two ways to write `é` | Different text is not a mistake. If the result has zero rows, quern shows the nearest values. | Look at the value with `--json` |
