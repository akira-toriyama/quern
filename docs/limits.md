# Limits

quern is not a database. It reads JSON from standard input once and answers one query. This page lists what follows from
that, and from JSON itself: what happens, when, what quern says about it, and what to do.

Every run writes [a few lines](design.md#stderr-everything-else) to stderr: the number of rows, and where it applies the
time zone of the run, the size of a long output, and after 10 seconds that quern is still reading. About a limit, quern
says one of three things:

- An [error](design.md#errors) stops the query. It says what cannot be done, and usually what to type.
- One of nine [warnings](design.md#warnings) comes with the result. They cover what most often leads to a wrong answer.
- **Nothing**, for everything else. The result looks like any other, and only this page has the limit.

A mistake in a condition often leaves no row. Then the warning `no-rows-matched` says which condition no row met and
which values its columns hold, also for the limits that have "Nothing" below. If a value differs from the one in the
query only in case or in a character that does not show, it says so.

`quern --help` says what this build runs. The behavior of DuckDB was measured on 2.0.1.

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
| Match one byte with `\C` in a regular expression, or read a group whose name is not in ASCII letters, as `(?P<é>a)`. A pattern in quotes stops the query before any row, wherever the call is ([D-058](duckdb-differences.md#d-058-a-pattern-in-quotes-that-is-not-valid-stops-the-query-wherever-the-call-is)) | `.` for one whole character, and a name of ASCII letters |

## Input

| What happens | When | What quern says | What to do |
|---|---|---|---|
| The query stops | The values of the columns that it uses take more than 1.5 GB of memory. Each value takes at least 64 bytes besides its text, so small values reach the limit first: 10.9 million rows with one number of one digit, or 6.3 million rows with one text of 100 characters. The size of the input does not matter. `--describe` uses every column. | Error `input-too-large`: the row, the largest column and its share | Select fewer columns, or use DuckDB. For `--describe`, name the place of the rows, keep fewer rows, or query fewer columns. |
| quern takes more memory than that | The rows have different keys, as in an object with an id for each key. The names of the columns that the query does not use take memory and are not counted: 100 MB of such input took 1.1 GB. | Nothing | Pick the columns with `jq` in front of quern |
| The query stops | A row holds arrays and objects nested more than 126 levels deep, as in DuckDB | Error `input-too-large` | Flatten the input with `jq` |
| The query stops | Numbers, strings, arrays or nulls follow one another and are not one per line, as in `1 2`. Objects, and arrays of objects, can follow one another in any layout. DuckDB stops too. | Error `input-parse`: the line | Put `jq -c .` in front of quern |
| The query stops | A row is `NaN` or `Infinity` itself, as in `[1,NaN]`, and not a value in an object. DuckDB stops too. | Error `input-parse`: the row and the line | Put `null` in its place |
| Nothing is printed yet | The input is slow or never ends, as with `tail -f`. All of it is read before the first row is printed, also with `LIMIT`. An error in the query can wait for the end of the input too: quern reads the input to check the query in the hint. | After 10 seconds, a line with the number of bytes that came | End the input, for example with `head` |
| The query stops | Nothing is piped in: standard input is a terminal or `/dev/null` | Error `usage` | Pipe the JSON in |
| Zero rows | The input has no bytes at all, often because the command before the pipe failed | Warning `input-empty`, which `[]` does not give | Run that command alone, or use `set -o pipefail` |
| Zero rows | The input is only `null`, which some commands print for an empty list | Warning `input-null` | Run that command alone if you expected rows |
| A misspelled column is not an error | The input has no rows, so quern knows no column | Warning `columns-unchecked`, or only `input-empty` or `input-null` if the input is empty or null | Try the query on an input that has rows |
| One row, or a column is not found | The input is one object with the rows inside it, such as `{"total":2,"tasks":[…]}` | `read 1` in the line with the number of rows, or error `column-not-found` | [`from stdin.tasks`](duckdb-differences.md#d-023-from-stdintasks-reads-one-place-in-the-input). `quern --describe` shows the rows inside as `tasks[]`, and its line `places:` ends with `quern --describe stdin.tasks`. |
| Rows are missing | Newline-delimited JSON was cut off between two lines | Nothing: the bytes are those of a complete input | Compare `read 1391` in the line with the number of rows, and use `set -o pipefail` |

## Numbers

| What happens | When | What quern says | What to do |
|---|---|---|---|
| Different whole numbers become equal | The column has a number outside the range of a `HUGEINT` (2^127), or mixes whole and decimal numbers, so it is a `DOUBLE`. This is about comparing and sorting. A number that is only printed [keeps its digits](duckdb-differences.md#d-006-a-value-that-the-query-does-not-change-is-printed-as-the-input-wrote-it). | Nothing | Have the producer write ids as strings |
| `1e400` counts as infinity, and `1e-400` as 0 | A number is outside the range of a `DOUBLE` | Nothing | The same |
| The next command loses digits | `--json`, or a nested value in TSV, has a number that a 64-bit float cannot hold, such as `9007199254740993`. JavaScript rounds it. | Nothing: the output has every digit, and quern does not know who reads it | `cast(id as varchar)` |
| A number was already rounded by its producer | The producer stores numbers as 64-bit floats. Node prints `9007199254740993` as `9007199254740992`. | Nothing: the input has no trace of it | Have the producer write ids as strings |
| NaN passes `> 0.5` | The input has a `NaN`. DuckDB counts it as larger than every number, and quern does too. | Nothing | `x > 0.5 and x <> 'NaN'::double` |
| NaN and infinity are strings in `--json` | A result has one. JSON has no number for them, and `jq` sorts every string after every number. | Nothing | Filter them out, for example with `x <> 'NaN'::double` |
| `n = '1.5'` is an error | A text with a fraction is compared with a column of whole numbers, whose type cannot hold it. DuckDB [rounds it](duckdb-differences.md#d-020-types-that-cannot-be-compared-stop-before-any-row-is-read) and finds the rows with 2. A column with a number of 2^64 or more, or below -2^63, is a `DOUBLE` in DuckDB: there the text is compared as 1.5, and it is no error. | Error `type-mismatch`, with the query without the quotes | `n = 1.5` |
| `try_cast(x as decimal(5, 1)) = '1.54'` finds 1.5 | A number in quotes has more digits than the `DECIMAL` keeps. It is rounded first, as in DuckDB. | Nothing | Write the number without quotes: `= 1.54` finds nothing |
| `"9"` is larger than `"100"` | Numbers arrive as strings, so they are compared as text | Warning `compared-as-text`, for `<` and the like if the conversion changes the answer, and for `order by` if every text is a number. It has the conversion, or the reason why the query stops with it. One `"n/a"` in the column, and `order by` says nothing. | `try_cast(s as double) > 50`, and `order by try_cast(s as double)` |

## Dates and times

| What happens | When | What quern says | What to do |
|---|---|---|---|
| Dates are compared as text | They are not in an [ISO form](duckdb-differences.md#d-014-only-iso-dates-are-read-as-dates), such as `22/12/2026`. JSON has no type for a date, and `01-02-2026` does not say which part is the month. | Warning `compared-as-text` if the answer can be wrong: for `<` and the like with a date in digits, and for `order by` if every value is written like `22/12/2026`. It says how to name a format, with an example in the form of the values, and does not choose one. Otherwise nothing, as for `order by` over `22 Dec 2026`. | `strptime(d, '%d/%m/%Y') > '2026-01-15'`. The note of `quern --describe` names the columns of such dates before a query. |
| A whole column of times is text | One value is not a time, such as `"unknown"`. Or only some have an offset. Or they have a fraction of a second after a `T` and no offset, as in `2026-12-16T10:00:00.5`, which Python's `isoformat()` writes. | Warning `compared-as-text`, with the conversion, if `<` or the like gave another answer. For `order by`, nothing. | `try_cast(updated as timestamptz)`, which gives NULL for that value |
| "Today" is another day on another machine | The query uses a day or a time without an offset. The time zone is not in the JSON, so it comes from `TZ` or the machine. | `time zone: Asia/Tokyo, from this machine (set TZ to change it)` | `TZ=Asia/Tokyo quern "…"` |
| A time in the past has another offset than in DuckDB | quern takes the time zone database of the machine, or else its own, and DuckDB the one it was built with. The two can be of different versions. With version 2026d of the time zone database in macOS, quern ends the summer time of `America/Sao_Paulo` in 1965 a day earlier than DuckDB 2.0.1. | Nothing | `TZ=UTC quern "…"`, in which the clocks never change |
| `done <= '2026-12-16'` leaves out most of that day | The column holds times, so the date in the query is the first instant of that day. `=` and `in` find only midnight. | Nothing | `done < '2026-12-17'`, or `done::date = '2026-12-16'` |
| `due = '2026-12-16T23:00:00-10:00'` is an error | The column holds dates, which have no time and no offset. DuckDB [leaves both out](duckdb-differences.md#d-020-types-that-cannot-be-compared-stop-before-any-row-is-read) and finds the whole day. | Error `type-mismatch`, with the query and the date alone | `due = '2026-12-16'` |
| `t = '2026-12-16T10:00:00+05:00'` is an error | The times in the column have no offset, and the one in the query has one. DuckDB [leaves it out](duckdb-differences.md#d-020-types-that-cannot-be-compared-stop-before-any-row-is-read) and finds `2026-12-16T10:00:00`. | Error `type-mismatch`, which names both ways to write it | `t = '2026-12-16T10:00:00'` for the time as it is written, or `t::timestamptz = '2026-12-16T10:00:00+05:00'` for the instant. The times of the column are then in the [time zone](design.md#dates-and-times) of the run. |
| `build = 'nightly'` is an error | Every value of `build` looks like a date, so the column is not text | Error `type-mismatch`, with the reason why the column is a date | `build::varchar = 'nightly'` |
| Two times become equal | They differ only below a microsecond, in the input or in the query. The rest is cut off, as in DuckDB. | Nothing | Compare them in the next command: the output has every digit |
| `d > '26-12-16'` is an error | The year in the query has fewer than four digits, and quern does not guess a century. DuckDB reads the year 26, which every row is after. | Error `type-mismatch`, with the query and four digits | `d > '2026-12-16'` |

## Missing values and types

| What happens | When | What quern says | What to do |
|---|---|---|---|
| Rows disappear from a condition | A value is NULL, so the condition is NULL | Warning `rows-dropped-by-null`: [how many rows](design.md#rows-that-a-null-drops), and the condition that keeps them | `lane is distinct from 'done'` |
| Rows disappear after `unnest` | The list is `[]` or NULL, so it has no element to make a row of, as in DuckDB | Warning `rows-dropped-by-unnest`: how many rows had `[]` and how many NULL, and the table that keeps them. Not where the result reads only the elements, as `select distinct unnest(tags)`, and not for the rows that the `WHERE` drops then. | `left join unnest(tags) as t(tag) on true` |
| A row that the first of two `unnest` left out is not counted | The second one opens a list of its elements, as in `from stdin, unnest(steps) as s(step), unnest(step.tags) as t(tag)`. With `left join` for the first alone, the second leaves the row out again. | Nothing about the first `unnest`: the warning counts only the rows of the second | `left join unnest(…) on true` for both |
| With the table that the warning names, the result does not grow by the number of the warning | The query has a `LIMIT`, so fewer rows come back, or an `unnest` of `FROM` after it, which makes several rows of one that came back | Warning `rows-dropped-by-unnest`, which counts rows of the input | Count the rows of the result with `count(*)` |
| A query that reads only the elements has no such warning | `select distinct unnest(tags)`, or `select unnest(tags) as tag, count(*) from stdin group by tag`: a list of elements misses no row. With `left join`, it has one more row or group, in which `tag` is NULL. | Nothing | `left join unnest(tags) as t(tag) on true`, if the rows without an element count |
| Rows disappear, and there is no warning | An empty value (`0`, `''`, `[]`) in place of the NULL would not have kept them either, or the NULL is a date | Nothing: most such rows were meant to go | `due is null or due < '2027-01-01'` |
| The same | No condition that quern can suggest brings back exactly these rows. Most often, two elements that are lists are compared, as in `a[1] <> a[2]`. | Nothing | Add `or a[2] is null` |
| `n = null` is an error | A comparison with a written NULL is never true in SQL, and neither `not in (1, null)` nor `in (null)` is. [DuckDB finds nothing](duckdb-differences.md#d-044-a-comparison-with-a-written-null-is-an-error). | Error `sql-syntax`, with the query that tests for NULL | `n is null` |
| `due is null` does not find an empty text | The producer writes `""` for a value that it does not have | Nothing: an empty text is a value | `coalesce(due, '') = ''` |
| A missing key and `null` are both NULL | Always. A table has every column in every row. | Nothing | `quern --describe` counts them apart, as `missing` and `nulls`. A query tells them apart inside an object with `list_contains(json_keys(meta), 'due')`, and `jq 'map(has("due"))'` does it for a column. |
| A column that is spelled correctly is an error | No row has the key, as when a producer leaves out empty values. quern cannot tell this from a typing mistake. | Error `column-not-found`, with the names that are close | Put `jq 'map({due: null} + .)'` in front of quern |
| A misspelled field is NULL and not an error: `meta.onwer` | The object is NULL or empty in every row | Nothing: no row shows which keys it can have | `quern --describe` shows that `meta` has no key. Try the query on an input in which the object has keys. |
| `id` is NULL in some rows | Those rows spell the key `ID`, which is another column | Nothing | `coalesce(id, "ID")`. `select *` shows both, and the note of `quern --describe` names the other spelling. |
| A call stops, and DuckDB gives NULL in every row | An argument is NULL whatever the row is, and quern does not take it for NULL before it reads the rows. It is a NULL that the query computes from values that are not NULL, as `try_cast('x' as date)` in `date_part('foo', …)`, or a call of a text that is NULL, as `lower(null)`, where a number or a date goes, as in `substring(s, lower(null), 2)`. Or it is a column that is null in every row, in a call that quern checks before it reads the rows, as `split_part(closed, ',', 0)` or `strptime(closed, '%Y-%M-%d')`. DuckDB computes such arguments first, and makes such a call NULL. | Error `sql-syntax`, `type-mismatch` or `zero-index`, as for an argument that is not NULL | Leave the call out, since it is NULL in every row, or write what the error asks for |
| `epoch_ms(closed) > 1700000000000` is an error on a day when no row has a value | `closed` is null in every row, and nothing says whether it holds times or numbers of milliseconds. quern reads numbers then, as DuckDB does, so [the call is a `TIMESTAMP`](duckdb-differences.md#d-010-a-column-that-is-null-in-every-row-fits-every-function) and not the `BIGINT` that it is of a time. DuckDB stops there too. | Error `type-mismatch`, which names the two types | `epoch_ms(closed::timestamptz)`, with the type that the column has on a day with values: a cast says which it is |
| Numbers are compared as text, or the query stops | One column [mixes types](duckdb-differences.md#d-013-a-column-that-mixes-types-compares-by-the-other-side) | Warning `compared-as-text` for `v > '50'`, and error `conversion` with the row for `v > 50` | `try_cast(v as double) > 50` |

## Names and texts in the query

| What happens | When | What quern says | What to do |
|---|---|---|---|
| `select id lane` prints the ids under the name `lane` | A comma is missing. SQL reads the second name as an alias. | Nothing: it is correct SQL | Write `as` before every alias, and read the header |
| A condition does not use the alias: `select upper(lane) as lane … where lane = 'READY'` | A column of the input has the name of the alias, and goes first in `WHERE`, as in DuckDB. In `order by`, the alias goes first. | Nothing | Give the alias a name that no column has |
| `lane = "ready"` compares two columns | The input also has a column `ready`. Double quotes make a name. | Nothing. Without such a column, error `column-not-found`. | `lane = 'ready'` |
| `select 'lane'` prints the word lane in every row | Single quotes make a text. In a condition, `'lane' = 'ready'` [is an error](duckdb-differences.md#d-046-a-column-name-in-single-quotes-is-an-error). | Nothing | `select lane` |
| `'\n'` does not find a line break | SQL reads it as two characters, a backslash and an `n`. A pattern of `regexp_matches` reads it as a line break. | Nothing | `regexp_matches(body, '\n')`, or a real line break between the quotes |
| `like 'fix%'` does not find `Fix` | `like` and `=` respect case | Nothing | `ilike 'fix%'` |
| Two texts look the same and are different | One has an invisible space, or `é` is written in two ways | Nothing | `quern --json "…" \| jq -a .` shows such characters as `\u200b` |
| The end of a line is missing from the query | Everything after `--` is a comment, so `n = 5--1` compares `n` with 5 | Nothing: it is a correct comment | Put a space between two minus signs |
| The query is not the one that was typed | The shell ran what is between backticks | Nothing: quern sees only the finished query | Quote names with `"`, and the query with `'` if it has a backtick |
| `xs[1:3]` has the first three elements, and `jq` gives two with `.[1:3]` | A slice counts from 1 and includes its end, as in DuckDB. `xs[-2:]` is the last two. | Nothing | Count from 1, and include the end |
| `unnest(tags)` after `unnest(steps) as s` opens the list of the row, and not that of the step | A name without a table is a column of the input first, as in DuckDB, also where each step has a key `tags` too. quern does not tell: a query that means the column of the input is written the same way. | Nothing | `unnest(s.tags)` |

## Output

| What happens | When | What quern says | What to do |
|---|---|---|---|
| The query stops | `--json`, and two columns have the same name. A JSON object can hold only one. | Error `duplicate-column`, with the query and an alias for each column. Where an alias would change what `ORDER BY` sorts by, or stop the query, the error has no query, and says to give all but one of the columns another name with `AS`. | Run that query, or write the aliases |
| Two columns have the same name in TSV | The query selects `before.value, after.value` | Nothing: the columns are in the order of the query | Give each an alias |
| Claude Code shows only the start | The output is longer than about 30,000 characters. It shows about 2,000 of them. | Before the first row: the [number of rows](design.md#stderr-everything-else), the size of the output, and the column that takes the most of it | Select fewer columns, use `--short` or `LIMIT` |
| A terminal changes color, or characters do not show | A text in TSV has a control character, such as ESC | Nothing | `--json` writes ESC as `\u001b` |
| The warning `no-rows-matched` does not name every close value | It stops looking after 200,000 pairs of a value and a text of the query, as with 50 titles over 100,000 rows. It also counts the characters, each one of a value with each one of the text, and stops at 400 million: 2,000 texts of 5,000 characters are too long to look among for a text of that length. | The warning says how many of the texts it looked for, or that it did not look | Look for one text at a time, or compare a part: `left(body, 100) = '…'` |

## Counting and grouping

| What happens | When | What quern says | What to do |
|---|---|---|---|
| `count(*)` is 1 | The input is one object with the rows inside it, such as `{"total":2,"tasks":[…]}` | `read 1` in the line with the number of rows, and warning `single-object` with the list of objects in it. Nothing for an array of one such object. | `count(*) from stdin.tasks` |
| `count(*)` is 0, in one row | The `WHERE` kept no row. An aggregate over all rows gives one row also of no rows, as in DuckDB. | Warning `no-rows-matched`: what the aggregates are in that row, which condition no row met and the values of its columns | Correct the condition |
| `sum(n)` is NULL and not 0 | No row is left, or `n` is NULL in every row, as in DuckDB | Warning `no-rows-matched` if the `WHERE` kept no row, and nothing if `n` is NULL in every row | `coalesce(sum(n), 0)` |
| `avg(n)` leaves out the NULLs: the average of 10 and NULL is 10 | Always, as in DuckDB | Nothing | `avg(coalesce(n, 0))` if a NULL means 0 |
| `max(s)` of the texts `"9"` and `"100"` is `"9"` | Numbers arrive as strings, so they are compared as text | Warning `compared-as-text`, if every text of a group is a number and the answer as a number is another one, or if every text is a date like `22/12/2026`. One `"n/a"` in the group, and it says nothing. A text of another group that is no number, or no such date, and it gives no hint: `try_cast` would make that text NULL, and `strptime` would stop at it. | `max(try_cast(s as double))`, if every text is a number |
| `count(distinct lane)` does not count NULL | Always, as in DuckDB | Nothing | `count(distinct coalesce(lane, '-'))` |
| `arg_max(ok, day)` is not the `ok` of the last day | It skips the rows where `ok` is NULL, as in DuckDB. That is also what "the last known value" means. | Warning `arg-skipped-null`, if the row with the last day is one of them | `arg_max_null(ok, day)` |
| `count_if(ok)` is NULL and not 0 | No row has a value for `ok`, or there are no rows, as in DuckDB | Warning `no-rows-matched` if the `WHERE` kept no row, and nothing if `ok` is NULL in every row | `count(*) filter (where ok)`, which is 0 |
| Groups disappear from `HAVING`, or rows from `filter (where …)` | A value is NULL, so the condition is NULL | Warning `rows-dropped-by-null`, as for `WHERE` | The condition in the warning, such as `coalesce(sum(n), 0) < 2` or `filter (where done is not true)` |
| A value that does not convert stops the query, in a row whose group `HAVING` drops | `HAVING` has an `or`, as in `select kind, count(v::int) from stdin group by kind having kind = 'x' or kind = 'day' and count(*) > 1`. DuckDB tests what the `or` says of `kind` alone, `kind = 'x' or kind = 'day'`, before it groups, and never converts `v` in the other rows. quern does the same where every side of the `or` tests what the query groups by, and one of them tests an aggregate beside it with `and`. It stops where it is not sure that DuckDB does: the `or` holds a `null`, a part that reads no column, such as `1 = 2` or `true`, a value to compute, such as `lower('X')`, a query or `= any`; a test of `kind` can fail itself, as `kind::int = 1`; the query groups by a call or a conversion that can fail, as `left(kind, 1)` or `v::int`, and the `or` tests that; or the value fails in a `where` with `= any`. | Error `conversion`, with the row | Test the keys in `WHERE` too: `where kind in ('x', 'day')` |
| `group by lane` groups by the column, and not by an alias `lane` | A column of the input has the name of the alias, as in DuckDB. In `order by`, the alias goes first. | Nothing | Give the alias a name that no column has |
| `select distinct (lane), state` is distinct over both columns | The parentheses are those of an expression, and not of `distinct on`, as in DuckDB | Nothing | `select distinct lane` for one column |
| `sum(x)` of `0.1` and `0.2` is `0.30000000000000004` | The column is a `DOUBLE`, whose sums are not exact, as in DuckDB | Nothing | Compare with a range: `having sum(x) between 0.29 and 0.31` |

## A lambda

`list_filter(labels, lambda x: x.name = 'bug')` and `list_transform(labels, lambda x: x.name)` compute an expression
for each element of a list. The lambda reads its parameter, the place of the element (`lambda x, i:`) and the columns
of the row, as in DuckDB.

A list comprehension, `[x.name for x in labels if x.n > 1]`, is the two in one piece: the value before `for` of each
element that the condition after `if` is true for, or of every element without an `if`. `for x, i in` also names the
place of the element. DuckDB reads a comprehension as lambdas, so what the table below says about a lambda and its
parameter holds for a comprehension and the names after `for` too.

| What happens | When | What quern says | What to do |
|---|---|---|---|
| `x.name` after `lambda x:` is an error | The query has a column or a table `x`, which DuckDB [reads in some clauses in the place of the element](duckdb-differences.md#d-055-a-parameter-of-a-lambda-with-the-name-of-a-column-is-an-error-before-a-dot) | Error `sql-syntax`, with the parameter renamed | Run the hint |
| A lambda with an arrow stops | `list_filter(tags, x -> x = 'web')` is the older way to write one, which DuckDB 2.0.1 refuses too | Error `sql-syntax`, with the query rewritten with `lambda x:` | Run the hint |
| Another name of the two functions stops | `filter` and `array_filter` for `list_filter`; `apply`, `list_apply`, `array_apply` and `array_transform` for `list_transform`. DuckDB runs them. | Error `unsupported-syntax`, with the query rewritten | Run the hint |
| A lambda stops for what it holds | A query (`exists (select …)`), an `unnest`, or an aggregate that reads the parameter, as in DuckDB. `x = any(tags)` does not stop it, though DuckDB [counts it as a query](duckdb-differences.md#d-051--any-runs-in-a-lambda). | Error `sql-syntax` | Open the list in `FROM` with `unnest`, where each element is a row |
| No warning about what a lambda compares | The warnings take a call with a lambda as one value, and do not look into the lambda: not at a text compared with a number there, nor at a condition that is true for no element | Nothing | Open the list in `FROM` with `unnest` to see the warnings for its elements |
| `list_reduce` does not run | quern has `list_filter` and `list_transform` only | Error `unsupported-syntax` | `list_sum`, `list_min`, `list_max` and `array_to_string` compute one value from a list |
| `[x::int for x in codes if x <> 'n/a']` runs, and the same comprehension stops in another place | The value before `for` is computed for the elements that the condition keeps. It is computed for every element, so that an element that the condition drops can stop the query, where the comprehension stands in a lambda or in the value or the condition of another comprehension, and where it names the place (`for x, i in`) and its value reads `i` or holds a call with a lambda. DuckDB 2.0.1 does the same: its optimizer writes only the other comprehensions as a `list_filter` under a `list_transform`. | Error `conversion`, with the query rewritten with `try_cast` | Run the hint, or write the condition so that the value converts for every element |
| A list comprehension over a list that the query writes stops | `[x for x in [1, 2]]`: quern cannot make a list (`[1, 2]`) in this version | Error `unsupported-syntax` | A comprehension over a column, or over another comprehension |
| A comprehension is not the same group as the call that it stands for | `select [x for x in tags] … group by list_transform(tags, lambda x: x)` stops, as in DuckDB, which writes a comprehension with another name of that function. Two comprehensions are one group if they are written with the same names. | Error `sql-syntax` | Write the same comprehension in both places, or `group by all` |

## Keys that are data

`from stdin, json_each(deps)` has a row for each key of an object.

| What happens | When | What quern says | What to do |
|---|---|---|---|
| A row of the input is not in the result | Its object is `{}` or null, so it has no key to make a row of, as a list without elements under `unnest`, and as in DuckDB | Warning `rows-dropped-by-unnest`, with the table that keeps the row | `from stdin left join json_each(deps) on true`, which has the row once, with NULL as its key |
| A key has no row for some rows of the input | The object of that row does not have the key. [DuckDB has a row with `null` there](duckdb-differences.md#d-024-json_each-types-its-values-and-skips-missing-keys). | Nothing | A key whose value is `null` has a row, with `NULL` as its `type` |
| `value` is printed in quotes, as `"web"` | The values are not of one shape: a text under one key, and a number or an object under another. `value` is then a column that [mixes types](duckdb-differences.md#d-013-a-column-that-mixes-types-compares-by-the-other-side). | Nothing | `value = 'web'` compares the text. `type` tells what each value is. |
| The query stops | The value is a text that is no JSON, as `json_each(title)`. A text has to hold JSON, as for the other JSON functions and as in DuckDB. | Error `conversion`, with the row | Open an object or a list |
| The query stops | `json_each(meta, '$.deps')`, `from json_each(stdin)`, a column of DuckDB that says where a value is in the document, such as `fullkey`, or the table as one value, as `select j from stdin, json_each(deps) as j` | Error `unsupported-syntax`, which says what to write | `json_each(meta.deps)`, `from stdin, json_each(stdin)`, and the columns `key`, `value` and `type` |

## A JSON that the query makes

`meta->'owner'`, `json_extract(meta, 'owner')` and `to_json(meta)` give a JSON, as in DuckDB. `meta->>'owner'` and
`json_extract_string` give a text.

| What happens | When | What quern says | What to do |
|---|---|---|---|
| The query stops | A JSON is compared, sorted, grouped, given to a function of texts or of lists, converted to anything but a text, used as a condition, or read with `.key` or `[n]`. DuckDB answers most of these by the text of the JSON: the string `x` is `"x"` there, with its quotes, and `10` sorts before `9`. | Error `unsupported-syntax`. Its message ends with the query that reads a text, after `As a text:`. For `.key` and `[n]` the hint is the query with `->`, which DuckDB reads them as: `(meta->'tags')[1]` is `meta->'tags'->1` there, the second element. | `->>` reads the value as a text, which compares, sorts and converts: `meta->>'owner' = 'kim'`, `(meta->>'n')::int`. `::varchar` is the text of the whole JSON. |
| The query stops | A comparison, `is null`, `in`, `like`, `and` or `or` follows the key of the last `->`, as in `meta->'owner' = 'kim'`. `->` takes all of it as its right side. DuckDB stops too. | Error `sql-syntax`, with the query | `meta->>'owner' = 'kim'`, or parentheses: `(meta->'owner') is null` |
| `(meta->'owner') is null` does not find a row whose `owner` is `null` | The value is the `null` of JSON, which is a value, as in DuckDB. It is NULL where the row has no such key ([D-031](duckdb-differences.md#d-031-the-json-functions-see-the-keys-of-the-row)). | Nothing | `meta->>'owner' is null` and `meta.owner is null` find both |
| A text is printed in quotes, as `"web"` | It is a JSON, and TSV prints a JSON as it is. `--json` prints it as the value. | Nothing | `->>` gives the text |
| A number is printed as `1.5` where the input has `1.50` | `->` and `to_json` write a JSON as DuckDB spells it, and `->>` reads that text. A value that the query does not change [keeps the digits of the input](duckdb-differences.md#d-006-a-value-that-the-query-does-not-change-is-printed-as-the-input-wrote-it). | Nothing | `meta.n` prints the number as the input wrote it |
| The query stops | `meta->'owner.name'`: a path without `$` ([D-032](duckdb-differences.md#d-032-a-json-path-without--is-an-error)) | Error `sql-syntax`, with the path | `meta->'$.owner.name'`, or `meta->'owner'->'name'` |

## A query in a query

`from (select …) as t` and `with t as (select …)` make the result of one query the table of another. DuckDB computes of
the inner query only what the outer one uses, and quern does the same wherever it can.
`exists (select … from unnest(tags) …)` and `(select … from unnest(tags) …)` run a query over the lists of each row.

| What happens | When | What quern says | What to do |
|---|---|---|---|
| A value that does not convert stops the query, in a row that the outer `WHERE` drops | The outer condition that drops the row is none that quern knows to be safe, as in `from (select v::int as n, kind, day from stdin order by id) where year(day) = 2026`, and the value is in the `WHERE` of the inner query, or that query sorts, groups, is `select distinct` or has an `unnest` in its select list. DuckDB tests the outer `WHERE` first there, and gives a result. quern does so for a condition between the `and`s of the outer `WHERE` that cannot fail by its form: comparisons, `in`, `like` without `escape`, `is null`, `and`, `or`, `not`, a field, an element of a list, a character of a text, `try_cast`, a cast to a text or to a wider number, and the functions `coalesce`, `lower`, `upper`, `trim`, `ltrim`, `rtrim`, `length`, `len`, `starts_with`, `ends_with`, `contains`, `replace`, `split_part`, `string_split`, `concat`, `concat_ws`, `list_contains`, `list_sort`, `list_distinct` and `try_strptime`. Some functions count only in the form that DuckDB knows to be safe: `substring`, `regexp_extract` and `regexp_replace` where every argument but the first is a number or a text that the query writes; `regexp_matches` with a pattern of plain ASCII characters, with `^` before them or `$` after them or neither, and without options; `left` in `left(x, 2) = 'ab'` alone; and `hour`, `minute`, `second`, `millisecond`, `microsecond`, `nanosecond`, `epoch`, `dayname`, `monthname` and `julian` of a date or a time without a zone. The columns must not [mix types](duckdb-differences.md#d-013-a-column-that-mixes-types-compares-by-the-other-side), nor be an object without keys or a list without elements in every row, nor a key or an element of such a value, as `meta.gh`: DuckDB reads all of these as JSON, converts them in each row, and stops in such a row too, but for an element counted from the end under `is not null`, as `meta[-1] is not null`. The exceptions are a column, a field that an object has or an element of a list under `is null`, a list under `len`, and a column that mixes types in `json_type` and `json_keys` without a path. So `where kind = 'port'` gives the result of DuckDB, and so does `where closed = 1` or `where closed::date > '2026-01-01'` for a column that is null in every row. Beside a `TIMESTAMP`, a number with a decimal point that the query writes, a list or an object, DuckDB stops for such a column too. DuckDB also tests first what it makes a range of dates of, as `year(day) = 2026` and `date_trunc('month', day) = date '2026-12-01'`, and what it knows to be NULL before it reads a row: most calls with a column that is null in every row among their arguments, as `right(closed, 1) = 'x'`, a `like` of one, and a comparison with a key of one, as `port::int = closed.gh`. It tests those first from above a `LIMIT` too. quern tests such a call first only for the functions above, such a comparison only where its other side cannot fail, and neither from above a `LIMIT`. It also leaves `list_contains` of a list that holds only nulls, and an element of a column that is null in every row that the inner query gives a name, as `closed[1] as c`, where the outer `WHERE` compares it with a text. Where the inner query has an `unnest` in its `from`, both test the conditions of its `WHERE` that do not read the elements before an outer comparison with a value: an outer `where id <> 2` stops at a value that does not convert there, in the row with the id 2, as it does in DuckDB. DuckDB tests first an outer condition that is no such comparison, cannot fail as the query writes it, and comes to that `WHERE` through select lists alone. quern does so for `in` with a list, `or`, `like` and `ilike` with a wildcard, `is null`, `is distinct from`, `starts_with`, `ends_with`, `contains` and `list_contains`, each of a column as it is and values that the query writes, also with `not`, and for a `BOOLEAN` column alone: `id in (1, 3)` and `kind not like 'p%'` give the result of DuckDB. It stops with any other form, as `lower(kind) in ('port')` or `id in (1.0, 3)`, and with an outer comparison of what the inner `WHERE` compares before the conversion, as `id <> 2` around `where id <> 9 and v::int > 0`: DuckDB gives a result for those. An inner `WHERE` with both a query inside an expression and `= any` is left too: a second row of that query, or a cast around it, stops quern in a row that the outer `WHERE` drops. An inner `WHERE` with a query inside an expression in another side of its `AND` than the conversion, as `where v::date > '2025-01-01' and exists (select 1 from unnest(tags) as e)`, takes no outer condition either: an outer `where ok` or `where id = 1` stops there, as it does in DuckDB. | Error `conversion` or `too-many-rows`, with the row | Move the condition into the inner query, or write `try_cast(v as integer)` |
| `not (a or b)` stops at a value that does not convert, in a row that `a` or `b` drops | Both sides read a column of the inner query that converts a value, as `n` and `k` in `from (select v::int as n, w::int as k, id from stdin) where not (n > 0 or k = 2)`. DuckDB makes `n <= 0 and k <> 2` of the `not`, and tests the two in an order of its own. quern does not know that order, so it computes both sides for each row. With one such side, as in `not (n > 0 or id = 2)`, and for `not (a and b)`, it gives the result of DuckDB. | Error `conversion`, with the row | `try_cast(v as integer)` in the inner query, or the two as `n <= 0 and k <> 2` |
| A condition with `not` stops at a value that does not convert, in a row for which no side of its `or` needs the value | Every side of an `or` tests the same thing, and one of the sides comes from a `not`, as in `from (select v::int as n, kind, id from stdin) where id = 9 or not ((kind = 'x' or n > 100) and (id = 2 or n > 100))`. DuckDB makes `(kind <> 'x' and n <= 100) or (id <> 2 and n <= 100)` of the `not`, and of that `n <= 100 and (kind <> 'x' or id <> 2)`, which converts `n` in every row that reaches the `or`. quern converts it in the same rows. It also stops in five forms in which DuckDB does not: the sides share two such tests; they write one as `n is not null` and the other as `not (n is null)`; a side reads no column, as `or 1 = 2`; each side of what DuckDB makes of a `not` at the top of `WHERE` tests the same column alone; or a side converts a value before the shared test, in a row that the shared test decides. [D-029](duckdb-differences.md#d-029-an-error-in-one-side-of-and-counts-only-if-the-other-side-keeps-the-row) has them. | Error `conversion`, with the row | `try_cast(v as integer)` in the inner query |
| A warning counts rows that the outer query drops | Each query has its own warnings, and those of the inner one do not know the `WHERE` or the `LIMIT` around it. `rows-dropped-by-unnest` then counts a row that the outer `WHERE` would drop also with `left join`. | The warning of the inner query, whose position is in that query | Nothing, if the outer query is right |
| A warning of the outer `WHERE` does not count a row | A value does not convert in the row, in the inner query, and the outer `WHERE` drops the row. quern leaves the row out where the value fails, before the outer `WHERE` reads it, and DuckDB does not compute it either. `rows-dropped-by-null` and the values that `no-rows-matched` lists are then about the rows that reached the outer `WHERE`. | Nothing about that row | Run the inner query alone to see the value that does not convert |
| A message names `row 2 of t`, and not a row of the input | The rows of `t` are groups, or come from a query that groups: no single row of the input stands behind one. Without an alias, it is `row 2 of the query in FROM`. | The number counts the rows of that query, in its order | Run the inner query alone to see the row |
| `select *` has two columns of one name | The inner query selects one name twice, as `from (select id, id from stdin)`. A name means the first of them, as in DuckDB. [DuckDB calls the second one `id_1`](duckdb-differences.md#d-015-a-key-with-the-same-spelling-is-found-first). | Nothing in TSV. `--json` stops with `duplicate-column`, and so does the row of that query as one value, `select t from (…) as t`. | Give each column its own name with `as` |
| A query of `WITH` with a mistake runs | No `FROM` names that query, so it is not read, as in DuckDB | Nothing | Read it, or remove it |
| `unnest.unnest.tags` stops in the `WHERE` of a query inside an expression | The outer `FROM` has an `unnest` without a name, and the inner one names only its table, as `from unnest(l) as e`, so its column is called `unnest` too. quern reads `unnest.unnest` as the field `unnest` of that column in every clause, as DuckDB does in the select list. In the `WHERE`, DuckDB reads it as the column of the outer `unnest`. | Error `type-mismatch` | Name the outer column, as `unnest(steps) as s(step)` and `s.step.tags`, or the inner one, as `unnest(l) as e(x)` |
| A query in the place of a value stops the query | It gives a second row for a row, as `(select t from unnest(tags) as t)` for two tags, as in DuckDB | Error `too-many-rows`, with the row | A condition that keeps one row, `limit 1`, or an aggregate: `list(t)`, `string_agg(t, ', ')` |
| A query inside an expression stops the query in a row that does not need its value | DuckDB computes it for every row that reaches the clause where it stands, also where `coalesce` or `or` has a value already, or the `LIMIT` drops the row. quern does the same. Its inner `WHERE` and its select list are computed for each element before its own `LIMIT`; `exists` computes no select list. In a column of a query in `FROM` or of `WITH` that no query reads, it still runs for each row, as in DuckDB: a second row stops the query, and so does a value that does not convert in its `WHERE`. Its select list and the expression around it are not computed there. | Error `too-many-rows` or `conversion`, with the row of the outer query | Move a condition on the row around it into the `WHERE` of the outer query, joined with `and`, or write `try_cast` |
| No warning about the rows of a query inside an expression | The warnings of the query around it take its value as any other value of the row, and do not look into it: not at the elements that its `WHERE` drops for a NULL, nor at an inner `WHERE` that keeps no element in any row. | Nothing | Run it as `from stdin, unnest(tags) as t where …` to see its rows |

## SQL that this build does not run

Each query on the left stops with `unsupported-syntax` in this build. DuckDB runs it, and quern is made to give the same
answer when it can run it.

| What the answer is in DuckDB | What to write then |
|---|---|
| A division by 0 gives infinity or NaN, and both pass `> 0.5` | `ok / nullif(total, 0)` |
| `0.1 + 0.2` is `0.30000000000000004` for values of the input, and not `0.3` | Compare with `round`, or with a range |
| `with recursive t as (…)`, whose query does not read `t`, gives the rows of `with t as (…)` | Leave out the word. A query of `WITH` that reads its own rows stays with DuckDB. |
| `with t as materialized (…)` gives the rows of `with t as (…)`, and computes more of them: a value that does not convert stops it also in a row after the `LIMIT` of the outer query | Leave out the word |
| `from ((select …))` reads the query as with one pair of parentheses | Write one pair |
