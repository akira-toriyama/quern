# Differences from DuckDB

quern gives the result of DuckDB 2.0.1 for the same SQL, except in the places on this page. A difference that is not
here is a bug in quern. A difference stays here only while it has a reason and a gain, which the column Why of
[the table](#all-of-them) gives in one line, and all of them are reviewed again before v1.0.0. Each one was
decided on the date in its entry, by the user or by the rules for deciding that
the user set on 2026-12-31. Those rules choose what is consistent and of high quality, a rule that does not change with
how or where the query is written; leave no debt, even at the cost of a breaking change while quern is at v0.x; and
weigh most that Claude Code can use quern: no wrong answer in silence, an error and a hint that tell the SQL to type
next, and short rules that it can foresee. When in doubt, quern does what DuckDB does. The rule for adding one is in
[CLAUDE.md](../CLAUDE.md). One kind is added without asking, as the user decided on 2026-12-26: a form that people
seldom write, in which a conversion that fails stops only one of the two, and both give the same rows whenever both
answer.

SQL that quern cannot run stops with `unsupported-syntax` and never gives another result. `quern --help` lists what it
runs. What no JSON tool can do, and what quern leaves out on purpose, is in [limits.md](limits.md).

## All of them

A different result is a **change**. Look at those first. The column Why says why quern differs, with one of the four
labels under the table, and a new entry writes its Why too.

| Id | What quern does | Kind | It applies when | Why |
|---|---|---|---|---|
| [D-001](#d-001-empty-input-gives-zero-rows) | Empty input, or only `null`, gives zero rows | change | the producer found nothing | JSON input: a command that found nothing prints `[]` or `null`, which is an answer. DuckDB makes it an error about a column that is spelled right |
| [D-002](#d-002-a-key-that-only-the-schema-lists-is-a-column-of-nulls) | A key that only the schema lists is NULL | add | you pass `--schema` | JSON input: a producer may leave out a key that has no value. The schema proves the key, so the query runs on a day when no row has it |
| [D-003](#d-003-the-type-in-the-schema-wins-over-the-inferred-type) | The type in the schema wins | change | you pass `--schema` | JSON input: the producer knows the type. Inference only guesses it from the values that happen to be in this input |
| [D-004](#d-004-a-comparison-with-a-value-outside-the-schemas-list-is-an-error) | A value outside the schema's list is an error | stop | you pass `--schema` | CLI and agents: a misspelled value matches no row, and zero rows looks like an answer |
| [D-005](#d-005-a-place-0-is-an-error) | `list[0]`, `text[0]`, `list_extract(…, 0)`, `split_part(…, 0)` and `substr(text, 0, n)` are errors | stop | the query has the place `0` | CLI and agents: JSON tools such as `jq` count from 0, and in DuckDB `[0]` silently gives NULL, an empty text or one character less |
| [D-006](#d-006-a-value-that-the-query-does-not-change-is-printed-as-the-input-wrote-it) | A value that the query does not change is printed as the input wrote it | change | you print a time, a UUID, a decimal number or a nested value | CLI and agents: the next command copies the value, so it comes out as it went in, and not in the form of the inferred type or in the time zone of the machine |
| [D-007](#d-007-rows-have-a-fixed-order-without-order-by) | Rows have a fixed order without `ORDER BY` | add | you group or open a list in `from`, leave out `ORDER BY`, call `list_distinct`, or sort `select distinct` by a column that it leaves out | CLI and agents: the same input and SQL print the same output. DuckDB promises no order there, so no promise of DuckDB changes |
| [D-008](#d-008-a-computed-time-is-printed-in-rfc-3339) | A computed time is printed in RFC 3339 | change | you calculate a time | CLI and agents: JSON tools read RFC 3339, and the `17:10:00+09` of DuckDB, with a space before it, is not in that form |
| [D-009](#d-009-a-place-in-an-array-or-object-that-is-empty-in-every-row-matches-any-type) | A place in an array or object that is empty in every row matches any type, and a value written beside it keeps its type. The object itself is an object, and stops where an object does | add, stop, change | no row has a tag, for example, and you write `coalesce(tags[1], '1')`, or `meta` is `{}` in every row and you write `meta = '1'` | JSON input: on a day when no row has an element or a key, the same query answers, or stops, as it does on the other days |
| [D-010](#d-010-a-column-that-is-null-in-every-row-fits-every-function) | A column that is null in every row, an element of it, and the `min`, `max`, `any_value`, `first`, `last` and `median` of the element, fit every function, and every list after `in`. A function of it, or of a NULL in the query, has the type of the function, and a path with `*` of the column gives a list | add, stop | no row has a value today, or you give a text function a NULL | JSON input: on a day when no row has a value, the same query means what it means on the other days. DuckDB cannot choose between the forms of a function, and gives a text of a NULL the type beside it |
| [D-011](#d-011-whole-numbers-keep-every-digit-below-2127) | Whole numbers keep every digit below 2^127 | change, add | an id is 2^64 or more | JSON input: large whole numbers are ids. DuckDB rounds the whole column once one of them is 2^64 or more, and different ids become equal |
| [D-012](#d-012-an-object-always-has-fields) | An object always has fields, and never becomes a map | change | keys are rare, or there are 200 or more | JSON input: DuckDB reads an object as a `MAP` when its keys are rare, when there are 200 or more, or when one is `""`, and the result of a row then depends on the other rows |
| [D-013](#d-013-a-column-that-mixes-types-compares-by-the-other-side) | A column that mixes types compares by the type of the other side | change, add, stop | one column holds `"10"` and `9` | JSON input: in DuckDB, one row of another type silently changes the result for all rows: `port = '10'` stops finding `"10"` |
| [D-014](#d-014-only-iso-dates-are-read-as-dates) | Only ISO dates are read as dates | change | a date does not begin with a year of four digits: `22-12-2026`, `26-12-16`, or a space stands before a time with an offset | JSON input: JSON has no dates, and DuckDB guesses the format of `01-02-2026` from the rows before it. quern does not guess: `strptime` names the format |
| [D-015](#d-015-a-key-with-the-same-spelling-is-found-first) | A key with the same spelling is found first | change, add, stop | two names differ only in case | JSON input: keys that differ only in case are different keys. DuckDB gives the first one for both, and refuses every query when a nested object has such keys |
| [D-016](#d-016-arrays-of-objects-one-after-another-give-all-their-elements) | Arrays of objects one after another give all their elements | change | you concatenate the output of several commands | JSON input: a loop over several commands, or `cat a.json b.json`, prints one array after another, and DuckDB makes each array one row of one column, `json` |
| [D-017](#d-017-an-array-that-is-cut-off-is-an-error) | An array that is cut off after a comma is an error | stop | the producer was cut off | DuckDB defect: it stops at every place where an array can be cut, except right after a comma, where `head` cuts one. A count over a part looks like an answer |
| [D-018](#d-018-a-byte-order-mark-before-an-array-is-skipped) | A byte order mark before an array is skipped | add, change | the input starts with one | DuckDB defect: it skips the mark before an object, and before an array it reads the whole array as one row of one column, `json` |
| [D-019](#d-019-a-key-that-an-object-has-twice-is-always-an-error) | A key that an object has twice is always an error | stop | the column also mixes types | DuckDB defect: it stops at a key that an object has twice, but in a column that mixes types it silently takes the first. Tools disagree on which one counts |
| [D-020](#d-020-types-that-cannot-be-compared-stop-before-any-row-is-read) | Types that cannot be compared stop before any row is read, and so does a text that the type of the column would change | stop | you write `priority = 'high'` or `priority > '2.5'` for a whole number, `due > '26-12-16'`, or a time with an offset for times without one | CLI and agents: DuckDB stops only when a row reaches the comparison, so where no row does, the mistake looks like nothing found |
| [D-021](#d-021-user-is-only-a-column-name) | `user` is only a column name | stop, change, add | no row has the key `user`, or you write `= any(user)` | JSON input: `user` is a common key, and quern has no session with a user. In DuckDB, a `user` that no row has silently compares the name `duckdb` |
| [D-022](#d-022-coalesce-of-a-date-and-a-text-is-a-text) | `coalesce(due, '-')` prints the date or the text, and stops where the query reads it | add, stop | you give a date a default that is not a date | JSON input: in the JSON the date is a string, and `'-'` is a common default. DuckDB stops, but only on a day when a row is NULL. Read as a text, the date gives other rows than the date of DuckDB, so a read of it stops on every day |
| [D-023](#d-023-from-stdintasks-reads-one-place-in-the-input) | `from stdin.tasks` reads one place in the input | add | the rows are inside an outer object | JSON input: many commands put their rows inside an outer object, next to a count or a cursor. DuckDB needs an unnest there, and `count(*)` is 1 |
| [D-024](#d-024-json_each-types-its-values-and-skips-missing-keys) | `json_each` types its values and skips missing keys | change, add | the keys of an object are data | JSON input: `json_each` turns keys that are data into rows, and in DuckDB its `value` is JSON text, which sorts 123 before 4 |
| [D-025](#d-025---json-is-always-standard-json) | `--json` is always standard JSON | change | a sum, a negative number, NaN or an infinity is printed | CLI and agents: the next command has to read it. `NaN`, `Infinity` and `NULL` are not JSON, and `jq` compares a number in quotes as text without an error |
| [D-026](#d-026---json-stops-at-two-columns-of-one-name) | `--json` stops at two columns of one name | stop | you select `before.value, after.value` | CLI and agents: a JSON object holds one value for each name, and `jq`, Python and JavaScript keep the last without an error, so a column disappears |
| [D-027](#d-027-null-is-n-in-tsv) | NULL is `\N` in TSV | change | a result has a NULL | CLI and agents: the string `NULL` and a NULL must not look the same. PostgreSQL's `COPY` writes the same form |
| [D-028](#d-028-one-object-may-be-larger-than-16-mib) | One object may be larger than 16 MiB, and the used values may take 1.5 GB of memory | add, stop | the input is large | JSON input: rows inside an outer object make the input one object, and DuckDB refuses it above 16 MiB, although it is only long |
| [D-029](#d-029-an-error-in-one-side-of-and-counts-only-if-the-other-side-keeps-the-row) | An error in one side of `AND` counts only if the other side keeps the row | add, stop | one side of an `AND` in `WHERE` or `HAVING` cannot be computed for a row or a group that the other side drops, also where the other side is in the `WHERE` of a query around a query in `from` or of `with`; or every side of an `OR` has the same part, one of the sides comes from a `NOT`, and the query is in one of five forms that hardly anyone writes | CLI and agents: one side of `and` often says which rows the other can read. DuckDB runs such a query for some forms of that side and stops for others |
| [D-030](#d-030-a-group-that-the-pattern-lacks-and-the-options-m-and-n-are-errors) | A group that the pattern lacks, and the options `m` and `n`, are errors | stop | you count the groups of `regexp_extract` wrong, or pass `'m'` to match at every line | CLI and agents: DuckDB reports neither mistake, and the result looks like a pattern that does not match |
| [D-031](#d-031-the-json-functions-see-the-keys-of-the-row) | The JSON functions see only the keys that the object of the row has | change | the objects of a column have different keys | JSON input: DuckDB makes one type with the keys of all rows, so `json_keys` gives the same list for every row |
| [D-032](#d-032-a-json-path-without--is-an-error) | A JSON path without `$` is an error | stop | you write `'owner.name'` for `'$.owner.name'` | CLI and agents: DuckDB reads `'owner.name'`, and the `jq` form `'.owner.name'`, as one key with a dot in it, and gives NULL for every row |
| [D-033](#d-033-in-without-parentheses-needs-a-list) | `in` without parentheses needs a list | stop | you write `lane in 'ready'`, or `'web' in title` for a column of texts | CLI and agents: without the parentheses, DuckDB looks inside the text: `lane in 'ready'` also finds `read`, and `'web' in title` finds `cobweb` |
| [D-034](#d-034-a-format-that-mixes-up-the-month-and-the-minute-is-an-error) | A format that mixes up the month and the minute is an error | stop | you write `'%Y-%M-%d'` in `strptime` or `strftime` | CLI and agents: `%m` is the month and `%M` the minute. DuckDB takes either in the place of the other, and gives a wrong time or text without an error |
| [D-035](#d-035-where-types-are-mixed-a-number-in-a-list-is-found-by-its-value) | Where types are mixed, a number or a boolean in a list is found by its value, and never stops the query | change, add | you look for `10` in `["a",10.0]`, or for the values of a column that mixes types in `[10]` | JSON input: `10` should find `10.0` and `1e1`. Where types are mixed, DuckDB compares JSON text and misses them |
| [D-036](#d-036-order-by-2-counts-only-the-columns-of-the-result) | `ORDER BY 2` counts only the columns of the result | stop | the number is larger than the number of columns | DuckDB defect: it counts a column that only `ORDER BY` has, so `order by lane, 2` sorts by `lane` twice, where `order by 2` alone is out of range |
| [D-037](#d-037-the-time-zones-of-systemv-are-unknown) | The time zones of `SystemV/` are unknown | stop, change | you read `SystemV/EST5EDT` with `%Z` | Not copied: the time zone database dropped these 13 names in 2020, and quern would have to carry their rules itself |
| [D-038](#d-038-a-condition-is-not-simplified-before-it-runs) | A condition is not simplified before it runs | stop | a part of the condition cannot change the result, and a conversion fails in it | Not copied: DuckDB takes out a part of a condition that cannot change the result. There is no reason to write such a part, so quern does not look for one |
| [D-039](#d-039-a-key-that-is-empty-or-has-a-quote-can-be-read) | A key that is empty or has a `"` in it can be read | add | the column also mixes types | DuckDB defect: in a column that mixes types it reads every other key through a JSON path, and stops at a key that is empty or has a `"` in it |
| [D-040](#d-040-letters-and-patterns-follow-go) | Letters and patterns follow Go | change, add | a text has a letter of Unicode 16 or 17, or a pattern has `\B` or is very large | Not copied: quern uses the regular expressions and the Unicode tables of Go. To match DuckDB, it would carry older tables, and a `\B` that cuts a character in two |
| [D-041](#d-041-an-alias-of-a-condition-with-any-can-be-used-again) | An alias of a condition with `any` can be used again | add | you write `'x' = any(tags) as hit, not hit as miss` | CLI and agents: DuckDB takes the alias in `where`, and says that it is "not yet supported" in another item of the select list. quern takes it in each place |
| [D-042](#d-042-avg-of-a-decimal-does-not-depend-on-group-by) | `avg` of a `DECIMAL` does not depend on `GROUP BY` | change | you calculate with a number such as `0.1` inside `avg` | Not copied: DuckDB calculates this `avg` in two ways, and the last digit can differ. quern always calculates it in the way of a plain `avg(x)` |
| [D-043](#d-043-the-json-functions-read-a-list-that-mixes-types-and-has-a-null) | The JSON functions read a list that mixes types and has a null | add | a list is `[1,"a",null]` | DuckDB defect: it writes the null as `NULL` when it turns the list into JSON, and then stops because that is not JSON |
| [D-044](#d-044-a-comparison-with-a-written-null-is-an-error) | `=`, `<>` and `not in` with a written `NULL`, and `in` with it alone, are errors | stop | you write `lane = null` or `lane in (null)` for `lane is null` | CLI and agents: a comparison with NULL is NULL, so `lane = null` keeps no row, which looks like nothing found |
| [D-045](#d-045-a-backslash-before-a-wildcard-needs-escape) | A `\` before `_` or `%` in a pattern needs `ESCAPE` | stop | you write `title like 'a\_b'` | CLI and agents: in PostgreSQL `\_` is the character `_`. DuckDB has no escape character without `ESCAPE`, so `\_` is a backslash and then any character |
| [D-046](#d-046-a-column-name-in-single-quotes-is-an-error) | A column name in single quotes is an error in a condition | stop | you write `'lane' = 'ready'` | CLI and agents: single quotes make a text, so `'lane' = 'ready'` keeps no row or every row, whatever the column holds |
| [D-047](#d-047-a-date-is-not-looked-for-among-values-that-mix-types) | A date or a time is not looked for among values that mix types | stop | you write `due = any(marks)`, and `marks` holds `["2026-12-16",1]` | JSON input: DuckDB compares the JSON texts here, and finds a date only where the input writes it as DuckDB prints it. `= any` and `list_contains` disagree too |
| [D-048](#d-048-a-_-between-digits-never-counts-as-a-digit) | A `_` between the digits of a number never counts as a digit | change, add | a text such as `'123456789012345678901_2'` or `'93.85371564_5'` becomes a `DOUBLE` | DuckDB defect: a `_` after the twentieth digit counts as one more digit, so the number is ten times too large, and one after the eighth digit of the fraction is an error |
| [D-049](#d-049-a-conversion-that-duckdb-computes-ahead-stops-only-duckdb) | A conversion that DuckDB computes ahead stops only DuckDB, and one after `offset`, or in a few forms below an aggregate with `distinct`, only quern | add, stop | a conversion fails in an item or a `coalesce` default written twice, beside a run of `or` with two sides that read no column, in a long list after `in` or one inside an aggregate, beside a list after `in` of five constants, in `= any`, in a query inside an expression beside `1 = 1 or` or before another one in the select list of a query in `from`, in a `where` beside an unnest or a `having` beside a `group by` of one, in a query in `from` or `with` whose rows or columns the outer query does not need, or near the rows that a `limit` of 8192 or more keeps | Not copied: where DuckDB computes ahead depends on its plan. quern computes a part only where the result needs it, and gives the rows that `try_cast` gives. Below an aggregate with `distinct` it computes what DuckDB does, and more where it cannot tell, so that it stops wherever DuckDB does |
| [D-050](#d-050-sum-and-avg-of-a-constant-double-can-differ-in-the-last-digits) | `sum` and `avg` of a constant `DOUBLE` can differ in the last digits | change | you sum a value that reads no column, such as `0.3::double`, with `group by` over at least 128 rows, `left join unnest(…)` or a query in `from`, or over more than 2,048 rows | Not copied: the blocks of DuckDB there depend on its plan, its hash tables or its threads, and with another number of threads DuckDB itself answers otherwise |
| [D-051](#d-051--any-runs-in-a-lambda) | `= any` runs in a lambda | add | you write `lambda x: x = any(tags)` or `[s for s in steps if 'web' = any(s.tags)]` | CLI and agents: `x in tags` and `list_contains` run in a lambda, and `= any` asks the same. A condition should not stop for the way in which it is written |
| [D-052](#d-052-a-field-of-the-element-of-a-lambda-can-be-read-in-having) | A field of the element of a lambda can be read in `HAVING` | add | you write `having len(list_filter(labels, lambda x: x.n > 1)) > 0` | DuckDB defect: it reads the field of the element in every other clause, and in `HAVING` a column, where it stops. The same lambda should mean the same in every clause |
| [D-053](#d-053-strftime-with-the-format-first-is-an-error-for-a-timestamptz) | `strftime` with the format first is an error for a `TIMESTAMPTZ` | stop | you write `strftime('%H:%M', at)` for a time with an offset | DuckDB defect: it takes the time and the format in either order, and with the format first it writes a `TIMESTAMPTZ` in UTC, without saying so |
| [D-054](#d-054-date_trunc-gives-the-first-instant-of-the-unit-and-date_diff-counts-those) | `date_trunc` gives the first instant of the unit, which is never after the time, `date_diff` counts those starts, and a date or a time without an offset is the first instant at which the clocks show it or a later time | change | the clocks of the time zone change in the unit or at its start: you cut a time to the hour in the first of two hours that they show alike, or to the day on a day that they start twice; or you compare a time with a date on such a day; or you count the days from a day that starts at 01:00; or you write a time without an offset that the clocks show twice or skip, as `'2026-11-01 01:30'` in `America/New_York`; or the year is before the year 1; or the unit is `'era'` | DuckDB defect: where the clocks change, its start of a unit can come after the time, or differ between two times of one unit, and nothing reports it |
| [D-055](#d-055-a-parameter-of-a-lambda-with-the-name-of-a-column-is-an-error-before-a-dot) | A parameter of a lambda with the name of a column is an error before a dot | stop | you write `lambda x: x.k`, and the query has a column `x` or reads `from stdin as x` | DuckDB defect: it reads `x.k` as a field of the column in some clauses and of the element in others, so the same lambda gives other values, and nothing says so |
| [D-056](#d-056-an-aggregate-with-a-lambda-in-it-runs-inside-another-lambda) | An aggregate with a lambda in it runs inside another lambda | add | you write `[sum(len([y for y in tags])) for x in max(tags)]` | DuckDB defect: it stops with an internal error, which follows no rule of SQL. The query has one natural answer |
| [D-057](#d-057-an-arrow-runs-as-the-list-of-a-lambda) | `->` runs as the list of a lambda or of a list comprehension | add | you write `list_transform(meta->'$.tags[*]', lambda x: x->>'$')` | DuckDB defect: it takes the `->` there for the older form of a lambda and stops, where the same list written with `json_extract` runs. An arrow should mean the same wherever it is written |
| [D-058](#d-058-a-pattern-in-quotes-that-is-not-valid-stops-the-query-wherever-the-call-is) | A pattern in quotes that is not valid stops the query wherever the call is | stop | you write such a pattern below `LIMIT 0`, beside `false and`, or in an item that the outer query does not read | CLI and agents: one rule where DuckDB has several. DuckDB stops at such a pattern before it reads a row, except where its optimizer has taken the call out first |

The three kinds say what a difference costs a reader who knows SQL. The further down this table, the more it costs, and
the stronger the reason has to be:

| Kind | What quern does |
|---|---|
| add | Gives a meaning to something that DuckDB rejects or leaves undefined. No existing SQL changes its meaning. |
| stop | Makes an error of something that DuckDB accepts silently. It costs one more round trip, and never gives a wrong answer. |
| change | Returns a different result for the same SQL. |

The column Why starts with one of four labels, the kind of reason for the difference, and then says in one line what is
wrong in DuckDB or what quern gains. The line comes from the reason in the entry:

| Why | The reason |
|---|---|
| DuckDB defect | DuckDB breaks in this place a rule that it keeps elsewhere, gives a value that is wrong on its face, or stops with an internal error. A DuckDB that corrects it takes away the reason for the difference. |
| JSON input | The input is JSON that a command printed: it may have no rows, a key may be missing or rare, a whole number may be an id, and the values of one place may have several types. |
| CLI and agents | The next command reads the output, or an agent writes the query: no wrong answer in silence, the same output for the same input, and one rule where DuckDB has several. |
| Not copied | quern does not copy a part of DuckDB, such as its plan or its tables, which it would have to build and carry itself. The results differ only where that part shows. |

## What is not listed

- Anything on stderr, and `--describe`. They do not change a result.
- The wording and the form of an error. Those of quern are in [design.md](design.md#errors).
- An `unsupported-syntax` error. It goes away as the range of SQL grows.
- The table name `stdin`. DuckDB is given the input under that name.

## The examples

The quern lines are what `quern --json` prints, measured on 2026-12-24, 2026-12-26, 2026-12-27, 2026-12-28,
2026-12-29, 2026-12-31, 2027-01-01 and 2027-01-02. For a query that quern does not run yet, the line follows from the rules
instead, and quern stops with `unsupported-syntax`. The examples of D-002, D-003 and D-004 follow from the rules too:
they need [`--schema`](design.md#schema), which is not in this version.

Each entry has cases in `testdata/parity/`, which the comparison tests check as soon as quern runs the query. The
exceptions are D-025, D-026, D-027 and D-028: the tests compare values, read quern's TSV and keep their inputs in the
repository, so they cannot show a form of the output or an input of 16 MiB. For each of the four, the list
`withoutCase` in [`cases_test.go`](../test/parity/cases_test.go) names the package that has to test it instead. The
tests give DuckDB [settings](design.md#duckdb-in-the-tests) with which it reads objects as quern does. Only the cases of
D-012 leave them out.

The type of a column is compared as well, for the inputs in `testdata/infer/`. A type that differs names its entry on
this page.

The DuckDB lines are the output of DuckDB 2.0.1, measured on 2026-12-23, 2026-12-24, 2026-12-26, 2026-12-27,
2026-12-28, 2026-12-29, 2026-12-31, 2027-01-01 and 2027-01-02 in the time zone `Asia/Tokyo`, or in the one that the
entry names, without its line breaks or the stack trace of an internal error. Both sides are shown as
JSON, and `…` stands for rows left out. An `input` that starts with `$` is a command that prints the input. With the
input in `input.json`, this runs an example on DuckDB. The header of [`scripts/duckdb.sh`](../scripts/duckdb.sh)
explains the options:

```sh
TZ=Asia/Tokyo "$(sh scripts/duckdb.sh)" -no-init -json \
  -cmd "set autoinstall_known_extensions=false" \
  -cmd "create view stdin as select * from read_json('input.json', sample_size=-1)" \
  -c "select id from stdin"
```

## D-001 Empty input gives zero rows

- Kind: change
- Date: 2026-12-18, and 2026-12-22 for `null`
- Reason: a command that found nothing prints `[]`, which is a normal answer. DuckDB turns it into an error about
  a column that is spelled correctly. Some commands print `null` for the same answer: Go writes an empty list that was
  never filled that way. quern says on stderr that it read `null` as no rows.

```text
input   []
query   select id, lane from stdin
DuckDB  Binder Error: Referenced column "id" not found in FROM clause!
quern   []

input   null
query   select count(*) as n from stdin
DuckDB  [{"n":1}]
quern   [{"n":0}]
```

## D-002 A key that only the schema lists is a column of NULLs

- Kind: add
- Date: 2026-12-18
- Reason: a producer may leave out a key that has no value. When no row has the key, the query is still right, and
  the schema proves it. Without a schema quern stops with candidates, as DuckDB does.
- quern looks for the key in the data first, in any case, and only then in the schema.

With a schema that lists `due`:

```text
input   [{"id":"a"},{"id":"b"}]
query   select id, due from stdin
DuckDB  Binder Error: Referenced column "due" not found in FROM clause!
quern   [{"id":"a","due":null},{"id":"b","due":null}]
```

## D-003 The type in the schema wins over the inferred type

- Kind: change
- Date: 2026-12-18
- Reason: the producer knows the type. Inference guesses it from the values that happen to be in this input.

With a schema in which `code` is a string. DuckDB infers a date, and gives the row too when `read_json` is told that
`code` is a `VARCHAR`:

```text
input   [{"id":"a","code":"2026-12-16"}]
query   select id from stdin where code < '2026-9-1'
DuckDB  []
quern   [{"id":"a"}]
```

## D-004 A comparison with a value outside the schema's list is an error

- Kind: stop
- Date: 2026-12-18
- Reason: a misspelled value matches no row, and zero rows looks like an answer.

With a schema whose `enum` for `lane` is `ready` and `done`:

```text
input   [{"id":"a","lane":"ready"},{"id":"b","lane":"done"}]
query   select id from stdin where lane = 'redy'
DuckDB  []
quern   error value-not-in-schema, candidate ready
```

## D-005 A place `0` is an error

- Kind: stop
- Date: 2026-12-18, 2026-12-22 for a column that mixes types, 2026-12-23 for texts, and 2027-01-01 for `list_extract`
- Reason: lists and texts start at 1 in DuckDB, and at 0 in JSON tools such as `jq`. In DuckDB the mistake silently
  gives NULL, an empty text, or one character less.
- It covers `list[0]`, `text[0]`, `list_extract(list, 0)`, `list_extract(text, 0)`, `split_part(text, separator, 0)`,
  and `substr` and `substring` with a start of `0` and a length. `substr(title, 0)` without a length is the whole text,
  as in DuckDB.
- Only a `0` written in the query is an error. DuckDB counts from 0 on a column that
  [mixes types](#d-013-a-column-that-mixes-types-compares-by-the-other-side). quern counts from 1 there too, so `[0]` is
  the same error.
- A call of `split_part`, `substr`, `substring` or `list_extract` with an argument that the query makes NULL before any
  row is read, such as `NULL::VARCHAR` or `lower(NULL)`, is NULL as in DuckDB, and the `0` is no error there.

```text
input   [{"id":"a","repos":["x","y"]},{"id":"b","repos":[]}]
query   select id, repos[0] as first_repo from stdin
DuckDB  [{"id":"a","first_repo":null},{"id":"b","first_repo":null}]
quern   error zero-index
query   select id, list_extract(repos, 0) as first_repo from stdin
DuckDB  [{"id":"a","first_repo":null},{"id":"b","first_repo":null}]
quern   error zero-index

input   [{"title":"abcdefghijklmnopqrstuvwxyz"}]
query   select substr(title, 0, 20) as s from stdin
DuckDB  [{"s":"abcdefghijklmnopqrs"}]
quern   error zero-index

input   [{"title":"fix: tab"}]
query   select split_part(title, ': ', 0) as s from stdin
DuckDB  [{"s":""}]
quern   error zero-index
```

## D-006 A value that the query does not change is printed as the input wrote it

- Kind: change
- Date: 2026-12-18 for a value inferred from a string, 2026-12-22 for numbers and nested values
- Reason: a value that the query did not touch should come out as it went in, because the next command copies it.
  DuckDB prints it in the form of the inferred type, prints a time in the time zone of the machine, and adds keys that
  the input did not have.
- The rule covers columns, fields and list elements, and values that pass through `distinct`, `group by`, `min`, `max`,
  `arg_max`, `arg_min`, `arg_max_null`, `arg_min_null`, `any_value`, `first`, `last`, `median` of anything but numbers
  and times, or `coalesce`. A value that is calculated, or converted to text, has the form of DuckDB. In a column that
  mixes types, [D-013](#d-013-a-column-that-mixes-types-compares-by-the-other-side) applies instead: a number becomes
  text as the input wrote it. Comparing, sorting and grouping use the value and not its spelling, as in DuckDB. A group
  of equal values is printed in the spelling that comes first.
- A nested object keeps its own keys. A column at the top level is NULL in a row without the key, because every row of a
  table has every column. A row of the input as one value, as `stdin` in `select stdin from stdin`, is an object, and
  keeps its own keys too, in the order of the columns (2027-01-01).
- An object keeps its own keys also where `coalesce`, or `concat` of lists, puts it beside objects with other keys
  (2027-01-02). DuckDB gives all of them one type, and so adds each key of the others as null, in an object inside
  another one or inside a list too. In quern the keys of an object do not depend on what stands beside it.
- Two things are rewritten in a nested value. White space between its parts is left out. An escape in a string becomes
  the character, so `\u65e5` is printed as `日` and `\/` as `/`.

```text
input   [{"id":"a","updated":"2026-12-16T17:10:00Z"}]
query   select updated from stdin
DuckDB  [{"updated":"2026-12-17 02:10:00+09"}]
quern   [{"updated":"2026-12-16T17:10:00Z"}]

input   [{"id":"a","price":12.50,"meta":{"owner":"ann"}},{"id":"b","price":8,"meta":{}}]
query   select id, price, meta from stdin
DuckDB  [{"id":"a","price":12.5,"meta":{"owner":"ann"}},{"id":"b","price":8.0,"meta":{"owner":null}}]
quern   [{"id":"a","price":12.50,"meta":{"owner":"ann"}},{"id":"b","price":8,"meta":{}}]

input   [{"u":"550E8400-E29B-41D4-A716-446655440000"}]
query   select u from stdin
DuckDB  [{"u":"550e8400-e29b-41d4-a716-446655440000"}]
quern   [{"u":"550E8400-E29B-41D4-A716-446655440000"}]

input   [{"id":"a","price":12.50},{"id":"b"}]
query   select stdin from stdin
DuckDB  [{"stdin":{"id":"a","price":12.5}},{"stdin":{"id":"b","price":null}}]
quern   [{"stdin":{"id":"a","price":12.50}},{"stdin":{"id":"b"}}]

input   [{"id":"a","st":{"k":1},"st2":{"j":"x"}},{"id":"b","st":null,"st2":{"j":"y"}}]
query   select id, coalesce(st, st2) as r from stdin
DuckDB  [{"id":"a","r":{"k":1,"j":null}},{"id":"b","r":{"k":null,"j":"y"}}]
quern   [{"id":"a","r":{"k":1}},{"id":"b","r":{"j":"y"}}]
```

## D-007 Rows have a fixed order without `ORDER BY`

- Kind: add
- Date: 2026-12-18, 2026-12-23 for `list_distinct`, 2026-12-27 for an unnest of `from`, and 2027-01-01 for an aggregate
  with `distinct`
- Reason: the same input and SQL should print the same output. DuckDB
  [guarantees no order](https://duckdb.org/docs/2.0/sql/dialect/order_preservation.html) for a join or for
  `GROUP BY`, so no order that it promises is changed.
- Rows keep the order of the input. Groups and distinct values keep the order in which they first appear, also inside a
  list: `list_distinct` leaves out the NULLs, as DuckDB does, and DuckDB
  [does not keep the order](https://duckdb.org/docs/2.0/sql/functions/list) of the rest. An aggregate with `distinct`
  takes the values in that order too: `last(distinct x)` of `[2, null, 1, null]` is `1`, where DuckDB gives `null`.
- With `ORDER BY`, rows of equal rank keep the order of the input as well. DuckDB can return them in another order when
  the query has a `LIMIT`.
- `select distinct lane from stdin order by due` sorts each lane by the `due` of the first row that has it. DuckDB takes
  the `due` of one of those rows, and leaves open which one: on a small input it is the first one, as in quern.
- After an unnest of `from`, the rows keep the order of the input, and the elements of each list their order in it.
  DuckDB puts the rows that `left join … on true` gives without an element last, and can turn the elements of a list
  around and mix them with those of the next row.

DuckDB gives this order on most runs, and the reverse on about 1 run in 20:

```text
input   [{"id":"a","lane":"ready"},{"id":"b","lane":"done"}]
query   select lane, count(*) as n from stdin group by lane
DuckDB  [{"lane":"done","n":1},{"lane":"ready","n":1}]
quern   [{"lane":"ready","n":1},{"lane":"done","n":1}]

input   [{"tags":["b","a",null,"b"]}]
query   select list_distinct(tags) as t from stdin
DuckDB  [{"t":["a","b"]}]
quern   [{"t":["b","a"]}]
```

An aggregate with `distinct`. DuckDB gave this answer on each of 20 runs:

```text
input   [{"x":2},{"x":null},{"x":1},{"x":null}]
query   select first(distinct x) as f, last(distinct x) as l from stdin
DuckDB  [{"f":2,"l":null}]
quern   [{"f":2,"l":1}]
```

After an unnest of `from`, DuckDB gave this order on each of 20 runs:

```text
input   [{"id":1,"t":null},{"id":2,"t":["a","b"]}]
query   select id, p from stdin left join unnest(t) as u(p) on true
DuckDB  [{"id":2,"p":"b"},{"id":2,"p":"a"},{"id":1,"p":null}]
quern   [{"id":1,"p":null},{"id":2,"p":"a"},{"id":2,"p":"b"}]

input   [{"id":1,"o":{"c":["a","b","c"]}},{"id":2,"o":{"c":["d"]}}]
query   select id, p from stdin, unnest(o.c) as u(p)
DuckDB  [{"id":1,"p":"c"},{"id":2,"p":"d"},{"id":1,"p":"b"},{"id":1,"p":"a"}]
quern   [{"id":1,"p":"a"},{"id":1,"p":"b"},{"id":1,"p":"c"},{"id":2,"p":"d"}]
```

## D-008 A computed time is printed in RFC 3339

- Kind: change
- Date: 2026-12-18
- Reason: JSON tools read RFC 3339, and `17:10:00+09` with a space before it is not in that form. The value is that of
  DuckDB, in the [same time zone](design.md#dates-and-times).
- A computed `TIMESTAMP` has no offset, so it is printed without one: `2026-12-17T17:10:00`. A time that is converted to
  text has the form of DuckDB.
- RFC 3339 has no form for three kinds of time, and quern prints them as follows. A year before the year 1 has a minus
  and counts the year 0: `-0043-03-15T10:00:00` is `0044-03-15 (BC) 10:00:00` in DuckDB. A year after 9999 has all its
  digits. Where the offset of the time zone has seconds, as `+09:18:59` in Asia/Tokyo before 1888, the time is printed
  in UTC with a `Z`. `infinity` and `-infinity` are those words, as in DuckDB.

```text
input   [{"id":"a","updated":"2026-12-16T17:10:00+09:00"},{"id":"b","updated":null}]
query   select id, updated + interval 1 day as next from stdin
DuckDB  [{"id":"a","next":"2026-12-17 17:10:00+09"},{"id":"b","next":null}]
quern   [{"id":"a","next":"2026-12-17T17:10:00+09:00"},{"id":"b","next":null}]
query   select id, coalesce(updated, '2026-01-01') as updated from stdin
DuckDB  [{"id":"a","updated":"2026-12-16 17:10:00+09"},{"id":"b","updated":"2026-01-01 00:00:00+09"}]
quern   [{"id":"a","updated":"2026-12-16T17:10:00+09:00"},{"id":"b","updated":"2026-01-01T00:00:00+09:00"}]
```

## D-009 A place in an array or object that is empty in every row matches any type

- Kind: add, stop, change
- Date: 2026-12-22, 2026-12-26 for a conversion beside a place in such a value, and 2027-01-01 for a value that the
  query writes beside such a place, and for the object itself
- Reason: the same query should not stop on the day when no row has an element, and should not give another answer
  on that day either. The type of the elements is then unknown. DuckDB reads them as JSON, and stops because the text
  in the query is not JSON. quern gives them the type `"NULL"`, which can be compared with anything. It is the type
  that DuckDB gives the elements of an empty list written in SQL.
- The value itself is not NULL. It is a list or an object, as on a day when a row has an element or a key. An empty
  object is printed as `{}`, and `meta is null` is false, as in DuckDB.
- A place in such a value, as `meta.gh`, `tags[1]` or `tags[1].name`, is NULL in every row. A comparison of it with a
  conversion after it is NULL, and quern does not convert, as both do beside a column that is null in every row. DuckDB
  converts here, and stops at a row that fails.
- quern reads a place in such a value in each row, as DuckDB does, although it is NULL in every row (2027-01-01). A
  condition on it is not decided before a row is read, so a conversion that fails below it, in a query in `FROM` or on
  the other side of an `or`, stops quern as it stops DuckDB, on a day when no row has a key, where the same query gives
  a result on another day.
- `unnest` of a place in an object that is empty in every row, as `unnest(meta.tags)`, gives no rows, in `FROM` and in
  the select list (2026-12-27). DuckDB reads such a value as JSON, and stops.
- A value that the query writes beside such a place keeps the type that the query gave it: `coalesce(tags[1], '1')` is
  the text `"1"`, as it is in both on a day when a row has a tag. This is a change. DuckDB reads the text as JSON,
  because it has the place as JSON: `'1'` is the number `1` there and `'null'` is a `null`, and `'[1,2]'` is a list, so
  `coalesce(tags[1], '[1,2]')[1]` is `2` there, its second element, and in quern `"["`, the first character of the
  text. DuckDB stops at a text that is no JSON, as `'web'`.
- The `min`, `max`, `any_value`, `first`, `last` and `median` of such a place, as `median(tags[1])`, are one rule with
  the place: each has its type `"NULL"`, and a value written beside it keeps its type in the same way.
  `coalesce(median(tags[1]), '10') > '9'` compares two texts and is false in both.
- An object that is empty in every row is an object without a key (2027-01-01). What takes an object takes it, and
  answers as DuckDB does, but for the equality of the next point: `=` and `<` beside another object, `in`, `coalesce`
  with an object or a NULL, `json_keys`, `json_type`, `group by`, `order by`, `distinct`, `count`, `min`, `max` and
  `list`. What takes no object stops, with the error of a day when a row has a key. This is the stop. It stops a
  comparison with a text, a number, a date, a boolean or a list, `like`, `len`, a part `[a:b]`, a position `[n]` and
  `list_extract`, `coalesce` with a value that is no object, a cast, the functions of texts, of times and of lists,
  `sum`, `meta.*`, and `unnest` of the object itself, which gave no rows until then. DuckDB has such an object as the
  JSON text `{}`, and answers from that text: `meta = '1'` is false, `meta like '{%'` is true, `len(meta)` is `2`,
  `coalesce(meta, 1)` is `{}`, `lower(meta)` and `meta[1:2]` are the text `"{}"`, and `list_extract(meta, 1)` is `"{"`.
  None of these answers holds on a day when one row has a key: DuckDB stops at each of them then. Until 2027-01-01 quern
  gave a third answer in silence, that of a value that matches any type: `meta = '1'` was NULL, `len(meta)` was `0` and
  `coalesce(meta, 1)` was `1`.
- Such an object is equal to an object of another place that has no value at any key, as `{}` and `{"k":null}` are
  in both when the two are of one place, or on a day when a row has a key (2027-01-01). This is a change too. DuckDB
  compares the JSON text `{}` with the text of the other object, which has each key of its place, and so finds the
  empty object greater than every other one, also than one that the input wrote as `{}`.

```text
input   [{"id":1,"tags":[]},{"id":2,"tags":[]}]
query   select id from stdin where list_contains(tags, 'web')
DuckDB  Conversion Error: Malformed JSON at byte 0 of input: unexpected character.  Input: "web"
quern   []

input   [{"id":1,"meta":{}},{"id":2,"meta":{}}]
query   select id from stdin where meta.gh = 'x'
DuckDB  Conversion Error: Malformed JSON at byte 0 of input: unexpected character.  Input: "x"
quern   []

input   [{"id":1,"x":"no","meta":{}},{"id":2,"x":"2026-01-08","meta":{}}]
query   select id, meta.gh = x::date as r from stdin
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column x
quern   [{"id":1,"r":null},{"id":2,"r":null}]

input   [{"id":1,"tags":[],"meta":{}},{"id":2,"tags":[],"meta":{}}]
query   select coalesce(min(tags[1]), '1') as v, coalesce(median(meta.gh[1]), 'null') as n from stdin
DuckDB  [{"v":1,"n":null}]
quern   [{"v":"1","n":"null"}]
query   select id, coalesce(tags[1], '[1,2]')[1] as v from stdin
DuckDB  [{"id":1,"v":2},{"id":2,"v":2}]
quern   [{"id":1,"v":"["},{"id":2,"v":"["}]
```

A place in such a value is read in each row. The second input has a key in one row, and both answer:

```text
input   [{"id":1,"x":"no","meta":{}},{"id":2,"x":"2026-01-08","meta":{}}]
query   select id from (select * from stdin where x::date is null) t where meta.gh is not null
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column x
quern   error conversion

input   [{"id":1,"x":"no","meta":{"gh":null}},{"id":2,"x":"2026-01-08","meta":{"gh":"a"}}]
query   select id from (select * from stdin where x::date is null) t where meta.gh is not null
DuckDB  []
quern   []
```

The object itself. On a day when `meta` has a key in one row, DuckDB stops at each of the first four queries too:

```text
input   [{"id":"a","meta":{},"other":{}},{"id":"b","meta":{},"other":{"k":1}}]
query   select id from stdin where meta = '1'
DuckDB  []
quern   error type-mismatch
query   select id from stdin where meta like '{%'
DuckDB  [{"id":"a"},{"id":"b"}]
quern   error type-mismatch
query   select len(meta) as n, coalesce(meta, 1) as v from stdin
DuckDB  [{"n":2,"v":{}},{"n":2,"v":{}}]
quern   error type-mismatch
query   select id, u from stdin, unnest(meta) as t(u)
DuckDB  Binder Error: UNNEST requires a single list or array as input
quern   error type-mismatch
query   select id, meta = other as same, json_keys(meta) as keys from stdin
DuckDB  [{"id":"a","same":false,"keys":[]},{"id":"b","same":false,"keys":[]}]
quern   [{"id":"a","same":true,"keys":[]},{"id":"b","same":false,"keys":[]}]
```

## D-010 A column that is null in every row fits every function

- Kind: add, stop
- Date: 2026-12-23, 2026-12-24 for a list after `in`, 2026-12-31 for an element, 2027-01-01 for the `median`, the
  `first` and the `last` of an element, and for the type of a function of such a column, and 2027-01-02 for a NULL in
  the query and for a path with `*`
- Reason: the same query should not stop on the day when no row has a value, and should mean what it means on a day
  when a row has one. DuckDB cannot choose between the forms of a function, most of which take dates and times.
- One rule covers every function: an argument of the type `"NULL"` fits any parameter. If several forms of the function
  fit, the result is NULL, and it has the type that every one of them gives: `year(closed)` is a `BIGINT`,
  `last_day(closed)` a `DATE` and `dayname(closed)` a `VARCHAR`, as of a date. The forms of `date_trunc` give two
  types, a `TIMESTAMPTZ` of a `TIMESTAMPTZ` and a `TIMESTAMP` of any other, so its NULL has none. `unnest` of such a
  column in `FROM` gives no rows, and `left join unnest(closed) as u(t) on true` keeps each row once, with NULL in `t`,
  as for an empty list (2026-12-27).
- The type of a NULL shows beside a text in quotes, which is read as that type:
  `coalesce(last_day(closed), '2026-01-05') > '2026-01-1'` compares two dates and is true. A NULL without a type
  compares two texts there and is false, which quern answered until 2027-01-01. Where DuckDB can choose a form, quern
  gives the type of DuckDB: the form of a `DATE` costs it least for `last_day`, `julian`, `dayname` and `monthname`, and
  that of a `BIGINT` for `epoch_ms`. So `epoch_ms(closed)` is a `TIMESTAMP` in both, as of a number of milliseconds,
  and not the `BIGINT` that `epoch_ms` gives of a time: `epoch_ms(closed) > 0` stops in both, and a cast of the column
  [says which it is](limits.md#missing-values-and-types). Of an element, as `epoch_ms(closed[1])`, which DuckDB
  refuses, it is that `BIGINT`.
- `date_part` reads its unit for the type, as it does of a date: `date_part('year', closed)` is a `BIGINT`,
  `date_part('epoch', closed)` is a `DOUBLE`, and a unit that does not exist is the error `sql-syntax`.
- A text that a function makes of such a column is a text, as it is on a day when a row has a value:
  `coalesce(dayname(closed), 1)` and `coalesce(lower(closed), 1)` are the error `type-mismatch`. So is a text that a
  function makes of a NULL in the query, as `lower(null)` or `dayname(null::date)`, because one rule gives a function its
  type, whether its argument is NULL or not: `coalesce(lower(null), 1)`, `lower(null) > 5` and
  `list_extract(tags, lower(null))` are the error `type-mismatch` too. DuckDB computes such a call before it reads a
  row, and the NULL that it gets takes the type of what stands beside it, as a text in quotes does: it answers `1`, NULL
  and NULL. Where the argument has a value, as in `coalesce(lower(title), 1)`, DuckDB refuses each of them as well. This
  is the stop, in a form that people seldom write (the rule of 2026-12-26). A cast, as `null::varchar`, is a text in
  both: DuckDB makes such a NULL only of a call of a function. Beside a date of the input, as in
  `coalesce(lower(closed), due)`, the text makes the `coalesce` the text of
  [D-022](#d-022-coalesce-of-a-date-and-a-text-is-a-text), which a query prints and does not read:
  `coalesce(lower(closed), due) > '2026-01-1'` stops, where DuckDB compares the date (2027-01-02).
- A path with `*` gives a list, as it does on a day when a row has a value: `json_extract_string(closed, '$.*')` is a
  `VARCHAR[]`, so `json_extract_string(closed, '$.*') = 'x'` is the error `type-mismatch`, and
  `'x' = any(json_extract_string(closed, '$.*'))` is false. DuckDB does not read the path of a NULL, so its NULL there
  is a `VARCHAR`, and it gives NULL and an error. On a day when a row has a value, DuckDB cannot convert `'x'` to a list
  and stops at the first, and gives false for the second. `coalesce(json_type(closed, '$.*'), 'x')` is `x` in DuckDB.
  quern cannot convert a text to a list in this version, and stops with `unsupported-syntax`. On a day when one row has
  a value and another is NULL, DuckDB cannot convert `'x'` either. This is the stop, in a form that people seldom write
  (the rule of 2026-12-26). Of a NULL in the query, as in `json_type(null, '$.*')`, and of a place in such a column,
  as in `json_type(closed[1], '$.*')`, quern does not read the path, as DuckDB does not: the NULL is a `VARCHAR`, and a
  wrong path is no error.
- An element of such a column, as `closed[1]`, has the type `"NULL"` too, and so do its fields and its elements, as
  `closed[1].owner`. DuckDB gives the element the type `VARCHAR`, so it cannot choose between the forms of a function
  for dates and times there either, cannot read a field of it, and cannot open it with `unnest`. A cast of the element,
  as `closed[1]::date`, is NULL in both.
- The `min`, `max`, `any_value`, `first`, `last` and `median` of such an element, as `median(closed[1])`, are one
  rule: each has the type `"NULL"` of the element, and fits every function and every other type. Beside a text it is a
  text, as the `VARCHAR` of DuckDB is: `coalesce(median(closed[1]), '10') > '9'` is false in both. DuckDB stops where it
  cannot make one type of it and a number, a date, a boolean or a list, as in `coalesce(median(closed[1]), 1.5)` and
  `median(closed[1]) > 1.5`, which quern answers with `1.5` and NULL, and as in `coalesce(first(closed[1]), 1.5)` and
  `last(closed[1]) > 1.5`. The `median` of the column itself, as `median(closed)`, is a `DOUBLE` in both, because
  DuckDB gives the same query an answer: `coalesce(median(closed), '01')` is `1.0`. So is the `median` of every other
  NULL that DuckDB has as a `"NULL"` too: a written `null`, a field of the column, as `closed.owner`, and what a
  function of a list makes of them, as `list_min(closed)`.
- `closed in (1, 'a')` is NULL in every row, although the list mixes types. In DuckDB it depends on the place of the
  condition: at the right of an `or`, DuckDB converts `'a'` to a number and stops.

```text
input   [{"id":"a","closed":null},{"id":"b","closed":null}]
query   select id, date_trunc('day', closed) as d from stdin
DuckDB  Binder Error: Could not choose a best candidate function for the function call "date_trunc(STRING_LITERAL, "NULL")".
quern   [{"id":"a","d":null},{"id":"b","d":null}]
query   select id, coalesce(year(closed), 0) as y from stdin
DuckDB  Binder Error: Could not choose a best candidate function for the function call "year("NULL")".
quern   [{"id":"a","y":0},{"id":"b","y":0}]
query   select id, coalesce(last_day(closed), '2026-01-05') > '2026-01-1' as late from stdin
DuckDB  [{"id":"a","late":true},{"id":"b","late":true}]
quern   [{"id":"a","late":true},{"id":"b","late":true}]
query   select id, coalesce(dayname(closed), 1) as d from stdin
DuckDB  [{"id":"a","d":1},{"id":"b","d":1}]
quern   error type-mismatch
query   select id, t from stdin, unnest(closed) as u(t)
DuckDB  Binder Error: UNNEST requires a single list or array as input
quern   []
query   select id from stdin where id = 'a' or closed in (1, 'x')
DuckDB  Conversion Error: Could not convert string 'x' to INT32
quern   [{"id":"a"}]
query   select id, date_part('month', closed[1]) as m from stdin
DuckDB  Binder Error: Could not choose a best candidate function for the function call "date_part(STRING_LITERAL, STRING_LITERAL)".
quern   [{"id":"a","m":null},{"id":"b","m":null}]
query   select id from stdin where closed[1].owner = 'x'
DuckDB  Binder Error: Cannot extract field 'owner' from expression "NULL::VARCHAR" because it is not a struct, union, map, json or geometry
quern   []
query   select coalesce(median(closed[1]), 1.5) as m from stdin
DuckDB  Binder Error: Cannot mix values of type VARCHAR and DECIMAL(2,1) in COALESCE operator - an explicit cast is required
quern   [{"m":1.5}]
query   select coalesce(first(closed[1]), 1.5) as f, last(closed[1]) > 1.5 as g from stdin
DuckDB  Binder Error: Cannot mix values of type VARCHAR and DECIMAL(2,1) in COALESCE operator - an explicit cast is required
quern   [{"f":1.5,"g":null}]
query   select id, coalesce(lower(null), 1) as d from stdin
DuckDB  [{"id":"a","d":1},{"id":"b","d":1}]
quern   error type-mismatch
query   select id, json_extract_string(closed, '$.*') = 'x' as x from stdin
DuckDB  [{"id":"a","x":null},{"id":"b","x":null}]
quern   error type-mismatch
```

## D-011 Whole numbers keep every digit below 2^127

- Kind: change, add
- Date: 2026-12-22, 2026-12-23 for the comparison with a decimal number, and 2026-12-25 for the two kinds of `HUGEINT`
- Reason: large whole numbers in JSON are ids. DuckDB rounds the whole column when one value is 2^64 or more, or below
  -2^63, and different ids become equal.
- A column of whole numbers is a `BIGINT` in the same cases as in DuckDB, and otherwise a `HUGEINT`. A column with a
  number outside the range of `HUGEINT`, or with a decimal number, is a `DOUBLE`, as in DuckDB. There, different ids can
  [become equal](limits.md#numbers).
- A `HUGEINT` and a `DECIMAL`, such as `0.5` in the query, are compared without rounding. DuckDB converts both to a
  `DECIMAL` of 38 digits, and stops if a value does not fit.
- A `HUGEINT` column is one of two kinds: a `HUGEINT` in DuckDB too, or a `DOUBLE` in DuckDB, because a value is 2^64
  or more, or below -2^63. A column of the second kind follows that `DOUBLE` where it is compared, and in `coalesce`
  and `list_contains`. A text with a fraction beside it is not rounded to a whole number: `n > '0.5'` compares with 0.5,
  and `n = s` compares a text of the input as the number that it shows. `coalesce(n, 0.5)` and `coalesce(n, '0.5')`
  are a `DOUBLE`. `n < ok` and `coalesce(n, ok)` are errors for a `BOOLEAN`. Beside a whole number, both kinds keep
  every digit. An `in` with a text of the input is the exception, if such a column is only among its entries, as in
  `m in (n, s)`: every side is a `DOUBLE` there, as in DuckDB. The text of a value keeps every digit too: `n::varchar`
  is `1`, and `1.0` in DuckDB. `n = '0x10'` still looks for 16, where DuckDB stops: no `DOUBLE` is written that way.

```text
input   [{"n":10000000000000000000000000000000000000},{"n":1},{"n":0}]
query   select n from stdin where n > '0.5'
DuckDB  [{"n":1e37},{"n":1.0}]
quern   [{"n":10000000000000000000000000000000000000},{"n":1}]
query   select n::varchar as s from stdin
DuckDB  [{"s":"1e+37"},{"s":"1.0"},{"s":"0.0"}]
quern   [{"s":"10000000000000000000000000000000000000"},{"s":"1"},{"s":"0"}]
query   select n from stdin where n::varchar = '1'
DuckDB  []
quern   [{"n":1}]

input   [{"id":18446744073709551617,"x":1},{"id":18446744073709551616,"x":2},{"id":5,"x":3}]
query   select x from stdin where id = 18446744073709551617
DuckDB  [{"x":1},{"x":2}]
quern   [{"x":1}]
query   select count(distinct id) as n from stdin
DuckDB  [{"n":2}]
quern   [{"n":3}]

input   [{"n":1},{"n":9223372036854775808},{"n":9007199254740992}]
query   select n from stdin where n > 0.00000000000000000001
DuckDB  Conversion Error: Could not cast value 9223372036854775808 to DECIMAL(38,20) when casting from source column n
quern   [{"n":1},{"n":9223372036854775808},{"n":9007199254740992}]
```

## D-012 An object always has fields

- Kind: change
- Date: 2026-12-22
- Reason: DuckDB reads an object as a `MAP` when its keys are rare (on average in less than a tenth of the objects),
  when there are 200 or more of a similar type, or when one of them is the empty key `""`. The result for one row then
  depends on the other rows. A `MAP` finds a key only in the same case, and gives NULL for a misspelled one. When the
  rows themselves become a `MAP`, all columns are gone.
- In quern each key of a row is a column and each key of an object is a field, also the empty key `""`. A key that no
  object has is an error with candidates. An object that is empty in every row is
  [the exception](#d-009-a-place-in-an-array-or-object-that-is-empty-in-every-row-matches-any-type), because it has no key to offer.

30 rows with an empty `meta`, and one with a key:

```text
input   $ jq -cn '[range(30) | {id: ., meta: {}}] + [{id: 30, meta: {env: "prod"}}]'
query   select id from stdin where meta.Env = 'prod'
DuckDB  []
quern   [{"id":30}]
```

30 log records that share `type` and `ts`, each with three keys of its own:

```text
input   $ jq -cn '[range(30) | {type: "t\(. % 3)", ts: ., "a\(.)": 1, "b\(.)": 2, "c\(.)": 3}]'
query   select type, count(*) as n from stdin group by type order by type
DuckDB  Binder Error: Referenced column "type" not found in FROM clause!
quern   [{"type":"t0","n":10},{"type":"t1","n":10},{"type":"t2","n":10}]
```

One key that is empty:

```text
input   [{"":1,"a":"x"}]
query   select a from stdin
DuckDB  Binder Error: Referenced column "a" not found in FROM clause!
quern   [{"a":"x"}]
```

## D-013 A column that mixes types compares by the other side

- Kind: change, add, stop
- Date: 2026-12-22, 2026-12-23 for a null inside a value, 2026-12-24 for a time without an offset, and 2027-01-01 for
  `list_extract`
- Reason: one row of another type changes the result for all rows. DuckDB makes the column `JSON` and compares strings
  as JSON text, with their quotes. So `port = '10'` finds the string `"10"` until one row holds a number, and then
  silently does not.

A value keeps its own type, and a comparison follows the type of the other side. The rule also covers a field and an
element such as `v[1]`. In a list, it covers a text that is looked for, and a value of the column that is looked for
among texts. Numbers and booleans in a list have
[a rule of their own](#d-035-where-types-are-mixed-a-number-in-a-list-is-found-by-its-value):

| The other side | How quern compares |
|---|---|
| A text: `=`, `in`, `like`, `<`, `case`, `\|\|`, `coalesce(v, '…')`, text functions | As text: a number as the input wrote it, and a string without the quotes and escapes of JSON. `1.50` equals `'1.50'` and not `'1.5'`. The number `10` and the string `"10"` both equal `'10'`. |
| A number or a boolean | As numbers, without rounding. A string is converted. If one cannot be, the query stops, as in DuckDB. |
| Another value of the column: `order by`, `min`, `max`, `arg_max` and the like, `median`, `group by`, `distinct` | By type first: false, true, numbers, strings, arrays, objects. `1` and `1.0` are one value. `10` and `"10"` are two. |

`v[1]` is the first element, as in a list. `len` and `length` are the error `type-mismatch`: DuckDB counts the
characters of the JSON text. `list_extract(v, 1)` is the error `type-mismatch` too, with `v[1]` as the hint: DuckDB
takes a character of the JSON text, as `[` of `["x","y"]`.

A null inside such a value is NULL, as it is in a column that does not mix types. In DuckDB, `v.o` of `{"o":null}` is a
JSON value that is not NULL, so `v.o is null` finds the row only as long as no row of the column has another type. A
whole value is compared as it is: `{"o":null}` and `{}` are two values.

The rule is for the values of the input. A JSON that the query makes, with `->`, `json_extract` or `to_json`, is the
`JSON` of DuckDB and no such column: [design.md](design.md#the-range-of-sql) says which uses of it quern runs.

A time without an offset is in the time zone of the query when such a value becomes a `timestamptz`, as in a column of
strings alone. That holds for a cast and for a comparison with a time. DuckDB takes it for UTC, so in `Asia/Tokyo` one
number in the column moves every such time by nine hours.

```text
input   [{"id":1,"port":"10"},{"id":2,"port":9},{"id":3,"port":"http"},{"id":4,"port":100},{"id":5,"port":10},{"id":6,"port":2.5}]
query   select id from stdin where port = '10'
DuckDB  [{"id":5}]
quern   [{"id":1},{"id":5}]
query   select id from stdin where port = 'http'
DuckDB  Conversion Error: Malformed JSON at byte 0 of input: unexpected character.  Input: "http"
quern   [{"id":3}]
query   select id from stdin where port like 'h%'
DuckDB  []
quern   [{"id":3}]
query   select port from stdin order by port
DuckDB  [{"port":"10"},{"port":"http"},{"port":10},{"port":100},{"port":2.5},{"port":9}]
quern   [{"port":2.5},{"port":9},{"port":10},{"port":100},{"port":"10"},{"port":"http"}]
query   select max(port) as m from stdin
DuckDB  [{"m":9}]
quern   [{"m":"http"}]

input   [{"id":1,"v":10.5},{"id":2,"v":"10"},{"id":3,"v":10},{"id":4,"v":9.5}]
query   select id from stdin where v = 10
DuckDB  [{"id":1},{"id":2},{"id":3},{"id":4}]
quern   [{"id":2},{"id":3}]
query   select id from stdin where v > 10
DuckDB  []
quern   [{"id":1}]

input   [{"v":10},{"v":"10"},{"v":10.0}]
query   select count(distinct v) as n from stdin
DuckDB  [{"n":3}]
quern   [{"n":2}]

input   [{"id":1,"needs":["x","y"]},{"id":2,"needs":"z"}]
query   select id, needs[1] as n from stdin
DuckDB  [{"id":1,"n":"y"},{"id":2,"n":null}]
quern   [{"id":1,"n":"x"},{"id":2,"n":null}]
query   select id, len(needs) as n from stdin
DuckDB  [{"id":1,"n":9},{"id":2,"n":3}]
quern   error type-mismatch
query   select id, list_extract(needs, 1) as n from stdin
DuckDB  [{"id":1,"n":"["},{"id":2,"n":"\""}]
quern   error type-mismatch

input   [{"id":1,"v":{"o":null}},{"id":2,"v":"s"},{"id":3,"v":{"o":"x"}}]
query   select id from stdin where v.o is null
DuckDB  [{"id":2}]
quern   [{"id":1},{"id":2}]
query   select max(v.o) as m from stdin
DuckDB  [{"m":null}]
quern   [{"m":"x"}]

input   [{"id":1,"seen":"2026-12-16 10:00:00"},{"id":2,"seen":5}]
query   select id, try_cast(seen as timestamptz) as t from stdin
DuckDB  [{"id":1,"t":"2026-12-16 19:00:00+09"},{"id":2,"t":null}]
quern   [{"id":1,"t":"2026-12-16T10:00:00+09:00"},{"id":2,"t":null}]
```

## D-014 Only ISO dates are read as dates

- Kind: change
- Date: 2026-12-22, and 2026-12-23 for a time with an offset
- Reason: JSON has no type for dates, and a date such as `01-02-2026` does not say which part is the month. DuckDB
  [picks a format for each value](duckdb-2.0.1.md#the-format-of-each-value), so the rows before it decide whether it is
  in January or in February, and whether `26-12-16` is in the year 2026 or 26. quern does not guess: the query names the
  format with `strptime`.
- **The year comes first and has four digits.** A column is a `DATE` if every value is written `YYYY-MM-DD`. It is a
  `TIMESTAMP` if every value has the same one of three forms: `YYYY-MM-DD HH:MM:SS`, that form with a fraction, or
  `YYYY-MM-DDTHH:MM:SS`. As in DuckDB, the other numbers can have one digit: `2026-1-6` is a date. Any other date is a
  string.
- A time with an offset is a string if its year does not have four digits. Any other is read as in DuckDB, except in a
  column where every value has a space in front and a month of one digit. quern keeps the offset there. DuckDB reads
  `" 2026-1-6T09:05:00+09:00"` as `00:05:00` without an offset, and as a string if it has a space in place of the `T`
  or no seconds.
- Times without a date, and UUIDs, are read as in DuckDB.
- quern decides the type and the format from all rows at once, and DuckDB from
  [2,048 rows at a time](duckdb-2.0.1.md#input-of-more-than-2048-rows).
- When such dates are compared as text, quern says on stderr that they are texts, and how a query names a format. It does
  not choose the format. [Limits](limits.md#dates-and-times) has the details.

```text
input   [{"id":"a","d":"22-12-2026"},{"id":"b","d":"05-01-2027"},{"id":"c","d":"31-12-1999"}]
query   select id from stdin where d > '2000-12-31'
DuckDB  [{"id":"a"},{"id":"b"}]
quern   [{"id":"a"},{"id":"c"}]
query   select id from stdin where strptime(d, '%d-%m-%Y') > '2000-12-31'
DuckDB  Binder Error: No function matches the given name and argument types 'strptime(DATE, STRING_LITERAL)'.
quern   [{"id":"a"},{"id":"b"}]

input   [{"d":"01-02-2026"},{"d":"12-16-2026"}]
query   select d from stdin
DuckDB  [{"d":"2026-02-01"},{"d":"2026-12-16"}]
quern   [{"d":"01-02-2026"},{"d":"12-16-2026"}]

input   [{"d":"12-16-2026"},{"d":"01-02-2026"}]
query   select d from stdin
DuckDB  [{"d":"2026-12-16"},{"d":"2026-01-02"}]
quern   [{"d":"12-16-2026"},{"d":"01-02-2026"}]

input   [{"id":"a","v":"26-12-16"},{"id":"b","v":"26-12-17"}]
query   select id from stdin where v = '26-12-16'
DuckDB  []
quern   [{"id":"a"}]

input   [{"id":"a","updated":"26-12-16T10:00:00Z"}]
query   select id from stdin where updated >= '2026-01-01'
DuckDB  []
quern   [{"id":"a"}]

input   [{"id":1,"t":" 2026-1-6T09:05:00+09:00"}]
query   select id from stdin where t > '2026-01-06 08:00:00'
DuckDB  []
quern   [{"id":1}]
```

## D-015 A key with the same spelling is found first

- Kind: change, add, stop
- Date: 2026-12-22, 2026-12-23 for an alias of an earlier item, and 2026-12-26 for a column in another case after it
- Reason: keys that differ only in case are different keys in JSON. DuckDB gives the value of the first one for both,
  and refuses every query when a nested object has such keys. Its
  [documentation](https://duckdb.org/docs/2.0/sql/dialect/keywords_and_identifiers) promises no particular one.
- quern takes the key with the same spelling. If there is none, it ignores case and takes the one key that is left. If
  several are left, the query stops and the candidates name them all. As in DuckDB, only the case of ASCII letters is
  ignored, and the column keeps the spelling of the key.
- The same order applies to fields, to the objects in a column that mixes types, and to the output names that `order by`
  looks at. The last one changes a result even when no keys collide, as the example with `order by` shows.
- If the input has both `id` and `ID`, a query that groups by `id` alone does not group by `ID`. Where the select list,
  `having` or `order by` names `ID`, the query stops, as for any column that it does not group by. DuckDB reads `ID` as
  `id` there, and runs.
- It also applies to an alias that `where` or a later item of the select list uses, so `a` finds the same alias there as
  in `order by`. If several aliases differ from the name only in case, the last one counts there, as in DuckDB, and
  `order by` stops.
- DuckDB also counts a column that an item names in another case than its key as an alias, as `ID` for the key `id`. If
  such an item comes after `alias.id`, as in `select ID, alias.id, ID`, it is the last one, and DuckDB stops because it
  comes later. quern counts only the aliases written as such there, and takes the item before (add).
- `* exclude (id, ID)` leaves out both keys if the input has both (add). If it has only one of them, the second name is
  a duplicate, which is an error as in DuckDB.
- The columns of a query in `FROM` and of a query of `WITH` are found in the same order, and keep their names. DuckDB
  gives the second of two columns that differ at most in case another name, as `id_1` or `LANE_1`. In both, a name that
  two columns have in the same spelling means the first of them. The row of such a query as one value, as `t` in
  `select t from (select id, id from stdin) as t`, would be an object with one key twice, and stops with
  `duplicate-column` (stop, 2027-01-01). In DuckDB that object has the key `id_1`.
- If rows spell a key differently, `id` is NULL in the rows that have `ID`, and quern
  [says nothing about it](limits.md#missing-values-and-types).

```text
input   [{"id":1,"ID":2}]
query   select id, ID from stdin
DuckDB  [{"id":1,"id":1}]
quern   [{"id":1,"ID":2}]
query   select Id from stdin
DuckDB  [{"id":1}]
quern   error column-not-found, candidates id, ID
query   select * from stdin
DuckDB  [{"id":1,"ID_1":2}]
quern   [{"id":1,"ID":2}]

input   [{"id":1,"ID":2,"x":3}]
query   select * exclude (id, ID) from stdin
DuckDB  Parser Error: Duplicate entry "ID" in EXCLUDE list
quern   [{"x":3}]

input   [{"id":1,"o":{"http_proxy":"a","HTTP_PROXY":"b"}}]
query   select id from stdin
DuckDB  Not implemented Error: Duplicate name "HTTP_PROXY" in struct auto-detected in JSON, try ignore_errors=true
quern   [{"id":1}]

input   [{"n":2,"id":1},{"n":1,"id":2}]
query   select n as ID, id from stdin order by id
DuckDB  [{"ID":1,"id":2},{"ID":2,"id":1}]
quern   [{"ID":2,"id":1},{"ID":1,"id":2}]

input   [{"id":1,"x":"q"},{"id":2,"x":"p"}]
query   select x as a, id as "A", a as z from stdin order by id
DuckDB  [{"a":"q","A":1,"z":1},{"a":"p","A":2,"z":2}]
quern   [{"a":"q","A":1,"z":"q"},{"a":"p","A":2,"z":"p"}]

input   [{"id":1,"n":5},{"id":2,"n":6}]
query   select n as Id, alias.id as v, ID from stdin
DuckDB  Binder Error: Column "id" referenced that exists in the SELECT clause - but this column cannot be referenced before it is defined
quern   [{"Id":5,"v":5,"id":1},{"Id":6,"v":6,"id":2}]

input   [{"id":1,"lane":"ready"}]
query   select * from (select lane, id as LANE from stdin)
DuckDB  [{"lane":"ready","LANE_1":1}]
quern   [{"lane":"ready","LANE":1}]
query   select LANE from (select lane, id as LANE from stdin)
DuckDB  [{"lane":"ready"}]
quern   [{"LANE":1}]
query   select * from (select id, id from stdin)
DuckDB  [{"id":1,"id_1":1}]
quern   the columns id and id, and with --json the error duplicate-column (D-026)
query   select t from (select id, id from stdin) as t
DuckDB  [{"t":{"id":1,"id_1":1}}]
quern   error duplicate-column
```

## D-016 Arrays of objects one after another give all their elements

- Kind: change
- Date: 2026-12-22
- Reason: a loop over several commands, or `cat a.json b.json`, prints one array after another. DuckDB makes each array
  one row with one column, `json`, so no key can be selected.
- It applies when every value of the input is an object, an empty array, or an array that holds only objects. A line
  break between them makes no difference. If an array holds anything else, each array is one row, as in DuckDB.

```text
input   $ printf '[{"n":1}]\n[]\n[{"n":2},{"n":3},{"n":4}]'
query   select n from stdin
DuckDB  Binder Error: Referenced column "n" not found in FROM clause!
quern   [{"n":1},{"n":2},{"n":3},{"n":4}]
query   select count(*) as rows from stdin
DuckDB  [{"rows":3}]
quern   [{"rows":4}]
```

## D-017 An array that is cut off is an error

- Kind: stop
- Date: 2026-12-22
- Reason: a count or a sum over a part of the input looks like an answer. DuckDB stops at every other place where an
  array can be cut, but not right after a comma. `head` cuts an array with one object per line exactly there.

```text
input   [{"a":1},{"a":2},
query   select count(*) as n from stdin
DuckDB  [{"n":2}]
quern   error input-parse
```

## D-018 A byte order mark before an array is skipped

- Kind: add, change
- Date: 2026-12-22
- Reason: the mark says nothing about the data. DuckDB skips it before an object. Before an array, it reads the whole
  array as one row with one column, `json`.

```text
input   $ printf '\357\273\277[{"id":1},{"id":2}]'
query   select id from stdin
DuckDB  Binder Error: Referenced column "id" not found in FROM clause!
quern   [{"id":1},{"id":2}]
query   select count(*) as n from stdin
DuckDB  [{"n":1}]
quern   [{"n":2}]
```

## D-019 A key that an object has twice is always an error

- Kind: stop
- Date: 2026-12-22
- Reason: tools disagree on which value counts, the first or the last. DuckDB stops too, except in a column that mixes
  types, where it silently takes the first.

```text
input   [{"o":{"a":1,"a":2}},{"o":3}]
query   select o.a as a from stdin
DuckDB  [{"a":1},{"a":null}]
quern   error input-parse
```

## D-020 Types that cannot be compared stop before any row is read

- Kind: stop
- Date: 2026-12-22, and 2026-12-24 for a text that changes
- Reason: DuckDB stops only when a row reaches the comparison. If no row does, the mistake looks like "nothing found".
  A text that changes never stops DuckDB: it compares with another value than the query shows.
- It covers two types without a conversion between them (`repos = 3`), and a text that cannot be converted to the type
  of the column (`n = 'high'`).
- It covers a text in the query that the conversion changes: one with a fraction beside whole numbers (`n > '2.5'`), a
  year with fewer than four digits beside dates or times (`due > '26-12-16'`), and, beside dates, a time that is not
  midnight or any time with an offset. The rule is one for `=`, `<`, `in`, `= any(…)` and the like.
- It covers a time with an offset or the name of a time zone beside times without an offset, also `Z` and `+00:00`:
  DuckDB leaves the offset out and compares the times as they are written. The query can mean that, or the instant, so
  the error has no hint and names both: the time without the offset, and `t::timestamptz`, which reads the times of the
  column in the [time zone](design.md#dates-and-times) of the query.
- `'2.0'`, `' 2 '`, `'2026/12/16'`, `'2026-1-6'` and `'2026-12-16 00:00:00'` pass, and so does a date beside times:
  `t <= '2026-12-16'`. So do texts with more digits than the type keeps, such as a time with nanoseconds, and an offset
  beside times that have one. A text with a fraction passes beside whole numbers that DuckDB reads as a `DOUBLE`
  ([D-011](#d-011-whole-numbers-keep-every-digit-below-2127)): it is compared as that fraction.
- It does not cover a column that is
  [null in every row](#d-010-a-column-that-is-null-in-every-row-fits-every-function), a column that
  [mixes types](#d-013-a-column-that-mixes-types-compares-by-the-other-side), empty input, a text that comes from the
  input, or the arguments of a function, as in `list_contains(ns, '2.5')`.

```text
input   [{"id":1,"lane":"done","n":5,"repos":["x"]}]
query   select id from stdin where lane = 'ready' and n = 'high'
DuckDB  []
quern   error type-mismatch
query   select id from stdin where lane = 'ready' and repos = 3
DuckDB  []
quern   error type-mismatch

input   [{"id":"a","n":2},{"id":"b","n":3}]
query   select id from stdin where n > '2.5'
DuckDB  []
quern   error type-mismatch
query   select id from stdin where n > 2.5
DuckDB  [{"id":"b"}]
quern   [{"id":"b"}]

input   [{"id":"a","due":"2026-12-16"},{"id":"b","due":"1999-12-31"}]
query   select id from stdin where due > '26-12-16'
DuckDB  [{"id":"a"},{"id":"b"}]
quern   error type-mismatch
query   select id from stdin where due >= '2026-12-16T23:00:00Z'
DuckDB  [{"id":"a"}]
quern   error type-mismatch

input   [{"id":"a","t":"2026-12-16T10:00:00"},{"id":"b","t":"2026-12-16T14:00:00"}]
query   select id from stdin where t = '2026-12-16T10:00:00+05:00'
DuckDB  [{"id":"a"}]
quern   error type-mismatch
query   select id from stdin where t::timestamptz = '2026-12-16T10:00:00+05:00'
DuckDB  [{"id":"b"}]
quern   [{"id":"b"}]
```

## D-021 `user` is only a column name

- Kind: stop, change, add
- Date: 2026-12-23
- Reason: `user` is a common key, and quern has no session with a user. In DuckDB, a query for a `user` that no row has
  silently compares the name `duckdb`.
- If the key is in the data, both read the key, except in `= any(user)`, in a function in `FROM`, such as `unnest(user)`
  or `json_each(user)`, and in a subquery whose own `FROM` does not have the key, such as `(select user)`. There DuckDB
  reads the session, even if the name has double quotes, and quern reads the key. `stdin.user` is the key in both.
- The same holds for `session_user`, `current_user`, `current_role`, `current_schema` and `current_catalog`.
  `current_date`, `current_timestamp` and the like are not affected.

```text
input   [{"id":1}]
query   select user from stdin
DuckDB  [{"user":"duckdb"}]
quern   error column-not-found
query   select id from stdin where user = 'bob'
DuckDB  []
quern   error column-not-found

input   [{"id":1,"user":"web"},{"id":2,"user":"b"}]
query   select id from stdin where 'web' = any(string_split(user, ','))
DuckDB  []
quern   [{"id":1}]

input   [{"id":1,"user":["web"]},{"id":2,"user":["b"]}]
query   select id from stdin where 'web' = any(user)
DuckDB  Binder Error: UNNEST() can only be applied to lists, structs and NULL, not VARCHAR
quern   [{"id":1}]
```

## D-022 `coalesce` of a date and a text is a text

- Kind: add, stop
- Date: 2026-12-23, 2026-12-31 for a value that the query carries unchanged however it writes it, and 2027-01-02 for
  the stop where a query reads the text
- Reason: in the JSON the date is a string, and a default such as `'-'` is a common way to print it. DuckDB stops, but
  only if a row is NULL. Where a query reads the text, quern stops: DuckDB reads a date there, and the two give other
  rows without a word.
- The value is the string of the input, and the result is a `VARCHAR`. It applies to a date, a time or a UUID that was
  inferred from a string, together with a text that is not one, in `coalesce`.
- A query prints such a text, tests it with `is null` and passes it on. Every other use stops with `type-mismatch`
  before a row is read (2027-01-02):
  - It runs: the text as an item of the select list, `is null` and `is not null`, and what passes it on without
    looking at it: `coalesce`, `count`, `list`, `first`, `last`, `any_value`, the first argument of `arg_max` and
    `arg_min`, an alias, and a column of a query in FROM or WITH. A list of such texts is printed too, and `len`, `[n]`,
    a slice, `list_extract`, `list_filter`, `list_transform`, a list comprehension and `unnest` take it.
  - It stops: a comparison, `in`, `like`, a condition, `order by`, `group by`, `distinct`, `min`, `max`, the second
    argument of `arg_max`, every other function, of texts, of dates and of lists, a cast, also `::varchar`, and `[a:b]`
    of the text.
- DuckDB has a `DATE` in that place. On a day without a NULL it answers `coalesce(due, '-') > '2026-01-1'` by the
  dates, and a text compares letter by letter: `2026-01-05` is after `2026-01-1` as a date and before it as a text.
  The date of the input is also spelled as the input spells it, and a time with an offset or a UUID has more than one
  spelling: `2026-01-05T10:00:00+09:00` and `2026-01-05T01:00:00Z` are one instant, so as texts they sort apart, make
  two groups and count twice with `distinct`, and `max` gives the other one. `::varchar` and `concat` make DuckDB's
  spelling of the value, and not the input's. quern answered all of these by the text until 2027-01-02. Of 2,750
  queries, which are 55 uses of five forms of the `coalesce` over a `DATE`, a `TIMESTAMPTZ`, a `TIMESTAMP`, a `TIME`
  and a `UUID`, on a day with a NULL and on one without, the rows differed in 464. Now they differ in none: quern
  answers 550, with the rows of DuckDB in the 315 that DuckDB answers too, and stops at the other 2,200, of which
  DuckDB answers 1,038.
- The stop is one rule for every use. It does not look at the type, at the function or at the rows: a `DATE` sorts as
  its text does, and DuckDB refuses `upper(coalesce(due, '-'))` and the whole of `coalesce(due, title)` on every day,
  so a text there would be a wrong answer to no query. They stop too, so that the rule is the same wherever the text
  stands. It stops on every day, and not only on one where the two would differ, as
  [D-020](#d-020-types-that-cannot-be-compared-stop-before-any-row-is-read) does.
- The message names the two ways to write the query. The date by itself compares and sorts as a date: `due >
  '2026-01-1'`. `::varchar` after the date makes the `coalesce` a text in DuckDB too, which compares, sorts and converts
  as any text, with the same rows in both: `coalesce(due::varchar, '-')`. The message ends with that query, after
  `As a text:`. It is no hint, because DuckDB answers the query that was typed by the date. A `coalesce` in a query in
  FROM or WITH is not written again: the message says where to put the `::varchar`.
- The text that a function makes of a NULL is a text in quern
  ([D-010](#d-010-a-column-that-is-null-in-every-row-fits-every-function)), so `coalesce(lower(null), due)` and
  `coalesce(lower(closed), due)`, where `closed` is null in every row, are such texts too. DuckDB has a `DATE` there on
  every day, and a read of them stops in quern.
- It applies to such a value wherever the query carries it unchanged, whatever the form or the place: a column, a field,
  an element or a slice of one (`steps[2:]`), an element of a list that a list comprehension keeps, with or without
  `if`, also as a field of it (`[s.due for s in steps]`), a column of a query in FROM or WITH, or a query in the place
  of a value, that is one of these, and what a function returns of it without a change. Such a function returns one of
  the values (`coalesce`, `list_min`, `list_max`, and the aggregates `min`, `max`, `arg_min`, `arg_max`, `arg_min_null`,
  `arg_max_null`, `any_value`, `first` and `last`) or a list of them (`list_sort`, `list_distinct`, `list_filter`, `concat` of lists,
  `list_transform` where the lambda gives one of them, and the aggregate `list`). So
  `[coalesce(s.due, '-') for s in steps if s.n > 1]`, `[coalesce(t.due, '-') for t in [s for s in steps if s.n > 1]]`,
  `list_transform(list_filter(steps, lambda s: s.n > 1), lambda s: coalesce(s.due, '-'))`, and the same over a column
  `k` of `(select [s for s in steps if s.n > 1] as k from stdin)`, give the same answer, and so do
  `coalesce(max(due), '-')`, `coalesce(list_max(dues), '-')` and `coalesce(list_sort(dues)[1], '-')`.
- A value that the query makes is not the string of the input, and the query stops as in DuckDB, with a hint that
  converts the date with `::varchar`: what any other function returns, also of values of the input, such as
  `last_day(due)`, `avg(seen)` or `median(due)`, what a function above returns where one of the values that it can
  return is made or converted, as in `coalesce(due, start::date)`, and in `coalesce(due, seen)` where `seen` is a
  `TIMESTAMP`, a list whose elements the lambda of `list_transform` or a comprehension makes
  (`[s.due::date for s in steps]`), a cast, and a column of a query in FROM that is one of these.
- It does not apply to a number, to a column that a schema declares as a date or a time, to a comparison (`due = '-'` is
  an error), or to text functions.
- Without a NULL, DuckDB runs the query and gives a date. There many of the uses that quern stops at work in DuckDB, as
  a calculation with the result does: `year(coalesce(due, '-'))`. Others stop in DuckDB too, as
  `coalesce(due, '-') = '-'` and `upper(coalesce(due, '-'))` do.

```text
input   [{"id":"a","due":"2026-12-16"},{"id":"b","due":null}]
query   select id, coalesce(due, '-') as due from stdin
DuckDB  Conversion Error: invalid date field format: "-", expected format is (YYYY-MM-DD)
quern   [{"id":"a","due":"2026-12-16"},{"id":"b","due":"-"}]
query   select coalesce(first(due order by id desc), '-') as f, coalesce(last(due order by id desc), 'x') as l from stdin
DuckDB  Conversion Error: invalid date field format: "-", expected format is (YYYY-MM-DD)
quern   [{"f":"-","l":"2026-12-16"}]

input   [{"id":"a","due":"2026-01-05","closed":null},{"id":"b","due":"2026-02-01","closed":null}]
query   select id, coalesce(due, '-') > '2026-01-1' as late from stdin
DuckDB  [{"id":"a","late":true},{"id":"b","late":true}]
quern   error type-mismatch
query   select id, coalesce(lower(null), due) > '2026-01-1' as late from stdin
DuckDB  [{"id":"a","late":true},{"id":"b","late":true}]
quern   error type-mismatch
query   select id, coalesce(lower(closed), due) > '2026-01-1' as late from stdin
DuckDB  [{"id":"a","late":true},{"id":"b","late":true}]
quern   error type-mismatch
query   select id, coalesce(due::varchar, '-') > '2026-01-1' as late from stdin
DuckDB  [{"id":"a","late":false},{"id":"b","late":true}]
quern   [{"id":"a","late":false},{"id":"b","late":true}]
query   select id, due > '2026-01-1' as late from stdin
DuckDB  [{"id":"a","late":true},{"id":"b","late":true}]
quern   [{"id":"a","late":true},{"id":"b","late":true}]

input   [{"id":"a","seen":"2026-01-05T10:00:00+09:00"},{"id":"b","seen":"2026-01-05T00:30:00Z"},{"id":"c","seen":"2026-01-05T01:00:00Z"}]
query   select id from stdin order by coalesce(seen, '-'), id
DuckDB  [{"id":"b"},{"id":"a"},{"id":"c"}]
quern   error type-mismatch
query   select max(coalesce(seen, '-')) as last, count(distinct coalesce(seen, '-')) as n from stdin
DuckDB  [{"last":"2026-01-05 10:00:00+09","n":2}]
quern   error type-mismatch
query   select id from stdin order by coalesce(seen::varchar, '-'), id
DuckDB  [{"id":"b"},{"id":"a"},{"id":"c"}]
quern   [{"id":"b"},{"id":"a"},{"id":"c"}]
```

## D-023 `from stdin.tasks` reads one place in the input

- Kind: add
- Date: 2026-12-23
- Reason: many commands put their rows inside an outer object, next to a count or a cursor. DuckDB needs
  `from stdin, unnest(tasks) as u(t)`, and `count(*) from stdin` is 1.
- One rule covers it: quern reads the value at that place as if only that value had been piped in. The elements of an
  array are the rows, an object is one row, and `null` or an empty array gives zero rows. `stdin.data.items` goes
  deeper. If the input has several rows, their elements follow one another.
- A misspelled place is `column-not-found` with candidates. The outer object is never opened without being asked, so
  `count(*) from stdin` stays 1.
- In front of a column, the table has three names: `tasks.id`, `stdin.tasks.id` and `stdin.id`. If the rows have a key
  `tasks` as well, `tasks.id` is the column `id` of the table if there is one, and else the field of that key, as for a
  table called `tasks` in DuckDB. With an alias, only the alias is left, also as in DuckDB.

```text
input   {"total":2,"tasks":[{"id":"a"},{"id":"b"}]}
query   select id from stdin.tasks
DuckDB  Catalog Error: Table with name "stdin.tasks" does not exist because schema "stdin" does not exist.
quern   [{"id":"a"},{"id":"b"}]
query   select tasks.id from stdin.tasks where stdin.tasks.id <> 'a'
DuckDB  Catalog Error: Table with name "stdin.tasks" does not exist because schema "stdin" does not exist.
quern   [{"id":"b"}]
```

## D-024 `json_each` types its values and skips missing keys

- Kind: change, add
- Date: 2026-12-23, and 2027-01-01 for what the values share, for a null and for the row of the table
- Reason: `json_each` turns an object whose keys are data into rows. In DuckDB its `value` is JSON text, which sorts 123
  before 4.
- `value` gets its type from all the values, as a column does (change). Numbers share a number type, so they sort and
  add as numbers. Objects share an object with the keys of all of them, so `value.owner` reads inside one. Dates stay
  dates. Values of several shapes are a column that
  [mixes types](#d-013-a-column-that-mixes-types-compares-by-the-other-side). A null is NULL.
- `type` says what the value is under its own key, as in DuckDB: `UBIGINT` for the `1` of one key beside the `2.5` of
  another. `json_type(value)` says what it is in the column `value`, as for any column: `DOUBLE` for both.
- A key that the row does not have gives no row. DuckDB gives one with `null` (change).
- A `value` that is null is NULL, and a `json_each` of NULL has no row, as in DuckDB. So one `json_each` over the `value`
  of another has no row for a key that is null. DuckDB has one there, without a key (change).
- A `json_each` of a JSON that the query made, as `json_each(to_json(meta))` or `json_each(meta->'ports')`, has a
  `value` that is a JSON, as in DuckDB (2027-01-01): what is inside a JSON is a JSON. Its `null` is the `null` of JSON
  and no NULL. It has a row for each key that the JSON has, which for `to_json` are the keys of the row
  ([D-031](#d-031-the-json-functions-see-the-keys-of-the-row)).
- The only columns are `key`, `value` and `type`, so `id` means the `id` of `stdin` (add). The other columns of
  DuckDB, such as `id`, `parent` and `fullkey`, are `unsupported-syntax`, and so is the table as one value, as
  `select j from stdin, json_each(deps) as j`, which has those columns in DuckDB.

```text
input   {"Go":123,"Shell":4}
query   select key, value from stdin, json_each(stdin) order by value desc
DuckDB  [{"key":"Shell","value":4},{"key":"Go","value":123}]
quern   [{"key":"Go","value":123},{"key":"Shell","value":4}]

input   [{"id":"a","deps":{"x":10,"y":9}},{"id":"b","deps":{"x":2}}]
query   select stdin.id, key, value from stdin, json_each(deps) order by stdin.id, key
DuckDB  [{"id":"a","key":"x","value":10},{"id":"a","key":"y","value":9},{"id":"b","key":"x","value":2},{"id":"b","key":"y","value":null}]
quern   [{"id":"a","key":"x","value":10},{"id":"a","key":"y","value":9},{"id":"b","key":"x","value":2}]
query   select id, key, value from stdin, json_each(deps) order by id, key
DuckDB  Binder Error: Ambiguous reference to column name "id" (use: '"stdin".id' or 'json_each.id')
quern   [{"id":"a","key":"x","value":10},{"id":"a","key":"y","value":9},{"id":"b","key":"x","value":2}]

input   [{"id":"a","ports":{"web":{"n":80},"db":null}}]
query   select j.key as port, k.key, k.value from stdin, json_each(ports) as j, json_each(j.value) as k
DuckDB  [{"port":"web","key":"n","value":80},{"port":"db","key":null,"value":null}]
quern   [{"port":"web","key":"n","value":80}]
```

## D-025 `--json` is always standard JSON

- Kind: change
- Date: 2026-12-22
- Reason: the next command has to be able to read it. `NaN`, `Infinity` and `NULL` are not JSON. A number in quotes is
  worse, because `jq` compares it as text and gives a wrong result without an error.

| Value | DuckDB `-json` | quern `--json` |
|---|---|---|
| A `HUGEINT` (also the `sum` of whole numbers, and a column with both negative and non-negative numbers), a `DECIMAL` | A string: `"-1200"` | A number: `-1200` |
| NaN and the infinities | `NaN`, `Infinity`, `-Infinity` | `"NaN"`, `"Infinity"`, `"-Infinity"` |
| NULL in a list that mixes types | `NULL` | `null` |

```text
input   [{"x":-1200,"y":3},{"x":0,"y":0}]
query   select x, y / 0 as ratio from stdin
DuckDB  [{"x":"-1200","ratio":Infinity},{"x":"0","ratio":NaN}]
quern   [{"x":-1200,"ratio":"Infinity"},{"x":0,"ratio":"NaN"}]

input   [{"v":["a",1,null]}]
query   select v from stdin
DuckDB  [{"v":["a", 1, NULL]}]
quern   [{"v":["a",1,null]}]
```

## D-026 `--json` stops at two columns of one name

- Kind: stop
- Date: 2026-12-22
- Reason: a JSON object holds one value for each name. `jq`, Python and JavaScript keep the last one without an error,
  so a column disappears.
- The hint is the same query with an alias for each column. Names that differ in case are different names. TSV prints
  both columns.
- Where an alias would change what ORDER BY sorts by, or stop the query, there is no hint: the message says to give all
  but one of the columns another name with AS.

```text
input   [{"id":"a","before":{"value":4},"after":{"value":5}}]
query   select before.value, after.value from stdin
DuckDB  [{"value":4,"value":5}]
quern   error duplicate-column, hint select before.value as before_value, after.value as after_value from stdin
```

## D-027 NULL is `\N` in TSV

- Kind: change
- Date: 2026-12-23
- Reason: the string `NULL` and a NULL must not look the same. A backslash in a string is printed as `\\`, so nothing
  else is printed as `\N`. PostgreSQL's `COPY` writes the same form.
- `--json` prints `null`, and so does a nested value in TSV.

`select t from stdin`, with `.mode tabs` in DuckDB:

| Value in the input | DuckDB | quern |
|---|---|---|
| `null`, or no key | `NULL` | `\N` |
| `"NULL"` | `NULL` | `NULL` |
| `""` | nothing | nothing |
| `"\\N"`, the two characters `\N` | `\N` | `\\N` |

## D-028 One object may be larger than 16 MiB

- Kind: add, stop
- Date: 2026-12-23
- Reason: an outer object around the rows is one object, so DuckDB refuses an input that is only long. DuckDB stops
  above 16,777,216 bytes, or above about 33.5 million if a line break follows the object.
- quern reads an object of any size. It stops with `input-too-large` when the values of the columns that the query uses
  take more than [1.5 GB of memory](limits.md#input), before the system runs out of it.

```text
input   $ jq -cjn '{total: 1, tasks: [range(200000) | {id: ., title: ("x" * 80)}]}'
query   select total from stdin
DuckDB  Invalid Input Error: "maximum_object_size" of 16777216 bytes exceeded while reading file
quern   [{"total":1}]
```

## D-029 An error in one side of `AND` counts only if the other side keeps the row

- Kind: add, stop
- Date: 2026-12-23, 2026-12-27 for `HAVING`, 2026-12-28 for an `AND` that `HAVING` reads by an alias, 2026-12-31
  for a side of the query around a query in `from` or of `with`, and for a second row of a query in the place of a
  value, 2027-01-01 for a part that every side of an `OR` has, and 2027-01-02 for the sides around an `unnest` of
  `from`
- Reason: one side of an `AND` often says which rows the other side can read, as in
  `kind = 'day' and v::date > '2026-01-01'`. DuckDB runs such a query for some forms of the other side and stops for
  others, in either order of the two sides. With the input below it runs if the other side is `id = 1`,
  `len(tags) > 0` or `list_contains(tags, 'a')`, and stops if it is `'a' = any(tags)`.
- In `WHERE`, a conversion that fails in one side of an `AND` stops the query only for a row for which the other side is
  true. A row for which the other side is false or NULL is dropped, in either order of the two sides.
- A query in the place of a value that gives a second row counts as a conversion that fails: it stops the query only
  for a row that the other sides keep. With the second input below, DuckDB runs the query if the other side is
  `id = 1`, `len(tags) = 1` or `list_contains(tags, '1')`, or if `'1' = any(tags)` is written first. It stops if
  `'1' = any(tags)` or an `exists (…)` over the tags is written after the query in the place of a value.
- The `WHERE` of a query in `from` or of `with` has one more side for each side of the `WHERE` around it that quern
  tests in that query, also through the queries between the two. Those are the sides that
  [cannot fail by their form](limits.md#a-query-in-a-query), and the sides of the outer `HAVING` that the rule for
  `HAVING` below puts beside its `WHERE`. So a conversion that fails in the inner `WHERE` stops the query only for a
  row that these sides keep. DuckDB takes them into the inner query too, and tests them with the inner `WHERE` in its
  own order: with the third input below, it runs if the outer side is `ok` or `id = 1`, and stops if it is
  `ok::double = 1`.
- A side that reads a column does not come into a query from above its `LIMIT` or `OFFSET`, nor from above a select
  list or an `ORDER BY` with a query inside an expression. None goes on into the query that a query with an `unnest`
  in `from`, or with a query inside an expression in its `WHERE`, reads. Beside `= any` in a `WHERE`, only the sides
  of that `WHERE` go on. A side with `= any`, with a query inside an expression or with a lambda stays where it is.
  The sides that come into the inner `WHERE` do not count there either if it has both `= any` and a query inside an
  expression, or a query inside an expression in another side of its `AND` than the conversion, as in
  `where v::date > '2025-01-01' and exists (…)`. Both stop in these forms.
  Nor do they count for a side of the inner `WHERE` that does not read the elements of an `unnest` in its `from`: both
  test such a side below the unnest, before an outer comparison with a value, so
  `select id from (select id from stdin, unnest(tags) as u(t) where v::int > 0) where id <> 2` stops at a `v` that is
  no number in the row with the id 2. An outer side that DuckDB tests before that side still counts there, as
  `id in (1, 3)`: [limits.md](limits.md#a-query-in-a-query) has the forms for which quern does the same.
- In `HAVING`, the whole of it or a side of an `AND` at its top that reads only what the query groups by is one more
  side of the `AND` of `WHERE`, on the rows. quern tests the other sides on each group one after another, first those
  that are no comparison and then the comparisons, each in the order in which they are written, and the first side
  that is false or NULL drops the group before a later one is computed. DuckDB tests them in an order that is close to
  this one and not the same, so either of the two can stop at a conversion for a group that the other drops. In a query
  that groups by an unnest of the select list, quern tests every side on the groups, also one that reads only what the
  query groups by: its `WHERE` reads the rows of the input, from before the unnest makes its rows.
- It does not apply to an `AND` below `NOT` or in the select list, which stops as in DuckDB, but for an `AND` of the
  select list that `HAVING` reads by its alias. DuckDB takes the sides of that `AND` for sides of `HAVING`. quern
  computes it on each group as it is written, from the left, and the first side that is false or NULL drops the group
  before a later one is computed. So either of the two can stop at a conversion for a group that the other drops.
- An `OR` stops at the first side that is true, as in DuckDB, except beside an `= any` that fails
  ([D-049](#d-049-a-conversion-that-duckdb-computes-ahead-stops-only-duckdb)).
- DuckDB writes an `OR` every side of which has the same part as that part `AND` the `OR` of what is left, also an
  `OR` that it made of a `NOT`: `not ((v = 'web' or n > 100) and (id = 2 or n > 100))` is
  `(v <> 'web' and n <= 100) or (id <> 2 and n <= 100)`, and then `n <= 100 and (v <> 'web' or id <> 2)`. Below the top
  of a condition it computes that part first, in every row that reaches the `OR`, also in a row for which no side
  would compute it. quern computes the part in those rows too, where one of the sides is an `AND` that DuckDB made of
  a `NOT`, and then the sides as they are written. With `AND` and `OR` the other way round, the `AND` that DuckDB
  makes of `not ((id <> 9 and n <= 100) or (id <> 9 and v = 'web'))` is `id = 9 or (n > 100 and v <> 'web')` to it: one
  condition, and no two sides of `WHERE`. So quern tests the sides of that `AND` one after another, and a conversion
  that fails in one counts whatever the other says. Where every side of the `OR` is written in the query, as in
  `(v <> 'web' and n <= 100) or (id <> 2 and n <= 100)` below the top of a condition, the part is a side of an `AND`
  as any other: the rule above applies to it, and quern answers where DuckDB stops at the part in a row that the other
  side of each `AND` drops. Five forms that hardly anyone writes stop one of the two alone:
  - Two parts that every side has. DuckDB tests them in an order that is not known (it keeps them in a set without
    an order), and stops at the one that fails only in a row that the other keeps, or in every row. quern computes
    both in every row that reaches the `OR`, and stops where DuckDB may answer.
  - A part that the sides write in two ways. To quern two parts are the same where they are the same expression, with
    the `NOT` of a comparison for the opposite comparison and `is not null` for the `NOT` of `is null`. DuckDB
    compares them after its other rewrites. It takes `n is not null` and `not (n is null)` for two, where quern stops
    alone, and `(n > 100) = true` or `n::bigint > 100` for `n > 100`, where DuckDB stops alone.
  - A side that reads no column, as `or 1 = 2`, in an `OR` right below a `NOT`. DuckDB takes that side out, and does
    not look for a part in the `OR` that is left. quern looks, and stops alone.
  - A `NOT` at the top of `WHERE` that is one condition as above, and each side of it tests the same column alone, as
    `id` in `id = 9 or (n > 100 and id <> 2)`. DuckDB tests what the sides say of that column, `id = 9 or id <> 2`,
    before the rest. quern makes no such condition, and stops alone.
  - A side that writes something else before the part, as `n > 100` in
    `not ((n > 100 or v = 'web') and (v = 'web' or id = 2))`. DuckDB computes what is left of a side only in the rows
    that the part does not decide. quern computes each side as it is written, and stops alone at what fails before
    the part.

```text
input   [{"id":1,"v":"2026-01-02","tags":["a"]},{"id":2,"v":"web","tags":[]}]
query   select id from stdin where v::date > '2025-01-01' and 'a' = any(tags)
DuckDB  Conversion Error: invalid date field format: "web", expected format is (YYYY-MM-DD) when casting from source column v
quern   [{"id":1}]
query   select id from stdin where 'a' = any(tags) and v::date > '2025-01-01'
DuckDB  Conversion Error: invalid date field format: "web", expected format is (YYYY-MM-DD) when casting from source column v
quern   [{"id":1}]
query   select id from stdin where v::date > '2025-01-01' group by id, tags having 'a' = any(tags)
DuckDB  Conversion Error: invalid date field format: "web", expected format is (YYYY-MM-DD) when casting from source column v
quern   [{"id":1}]
query   select count(id) as n from stdin having n < 1 and 'zz'::date = date '2026-12-16'
DuckDB  Conversion Error: invalid date field format: "zz", expected format is (YYYY-MM-DD)
quern   []
query   select id, count(*) > 1 and v::date > '2025-01-01' as ok from stdin group by id, v having ok
DuckDB  Conversion Error: invalid date field format: "web", expected format is (YYYY-MM-DD) when casting from source column v
quern   []
query   select id, max(v)::date > '2000-01-01' and id = 1 as ok from stdin group by id having ok
DuckDB  [{"id":1,"ok":true}]
quern   error conversion

input   [{"id":1,"tags":["1"]},{"id":2,"tags":["x","y"]}]
query   select id from stdin where (select t from unnest(tags) as t) is not null and '1' = any(tags)
DuckDB  Invalid Input Error: More than one row returned by a subquery used as an expression - scalar subqueries can only return a single row.
quern   [{"id":1}]
query   select id from stdin where '1' = any(tags) and (select t from unnest(tags) as t) is not null
DuckDB  [{"id":1}]
quern   [{"id":1}]

input   [{"id":1,"v":"2026-01-02","ok":true},{"id":2,"v":"web","ok":false}]
query   select id from (select id, ok from stdin where v::date > '2025-01-01') as t where ok::double = 1
DuckDB  Conversion Error: invalid date field format: "web", expected format is (YYYY-MM-DD) when casting from source column v
quern   [{"id":1}]
query   with t as (select id, ok from stdin where v::date > '2025-01-01'), u as (select * from t) select id from u where ok::double = 1
DuckDB  Conversion Error: invalid date field format: "web", expected format is (YYYY-MM-DD) when casting from source column v
quern   [{"id":1}]
query   select ok, count(*) as n from (select id, ok from stdin where v::date > '2025-01-01') as t group by ok having ok::double = 1
DuckDB  Conversion Error: invalid date field format: "web", expected format is (YYYY-MM-DD) when casting from source column v
quern   [{"ok":true,"n":1}]
query   select id from (select id, ok from stdin where v::date > '2025-01-01') as t where ok
DuckDB  [{"id":1}]
quern   [{"id":1}]

input   [{"id":1,"v":"3","marks":["7"]},{"id":2,"v":"web","marks":["x"]}]
query   select id from (select id, v, marks[1]::int as n from stdin) as a where id = 9 or not ((v = 'web' or n > 100) and (id = 2 or n > 100))
DuckDB  Conversion Error: Could not convert string 'x' to INT32
quern   error conversion
query   select id from (select id, v, marks[1]::int as n from stdin) as a where id = 9 or (id > 0 and ((v <> 'web' and n <= 100) or (id <> 2 and n <= 100)))
DuckDB  Conversion Error: Could not convert string 'x' to INT32
quern   [{"id":1}]
query   select id from (select id, v, marks[1]::int as n from stdin) as a where id = 9 or not ((v = 'web' or n is not null) and (id = 2 or not (n is null)))
DuckDB  []
quern   error conversion
query   select id from (select id, v, marks[1]::int as n from stdin) as a where id = 9 or not ((v = 'web' or n > 100) and (id = 2 or (n > 100) = true))
DuckDB  Conversion Error: Could not convert string 'x' to INT32
quern   [{"id":1}]
query   select id from (select id, v, marks[1]::int as n from stdin) as a where not ((id <> 9 and n <= 100) or (id <> 9 and v = 'web') or 1 = 2)
DuckDB  []
quern   error conversion
query   select id from (select id, v, marks[1]::int as n from stdin) as a where not ((id <> 9 and n <= 100) or (id <> 9 and id = 2))
DuckDB  []
quern   error conversion
query   select id from (select id, v, marks[1]::int as n from stdin) as a where id = 9 or not ((n > 100 or v = 'web') and (v = 'web' or id = 2))
DuckDB  [{"id":1}]
quern   error conversion
```

## D-030 A group that the pattern lacks, and the options `m` and `n`, are errors

- Kind: stop
- Date: 2026-12-23
- Reason: DuckDB reports neither mistake, and the result looks like a pattern that does not match. Its
  `regexp_extract` gives an empty text for a group that is not there, where `regexp_extract_all` is an error. In
  PostgreSQL the options `m` and `n` make `^` and `$` match at every line. In DuckDB they only keep `.` from matching a
  line break, which is so without them.
- quern counts the groups if the query contains both the pattern and the number. A pattern from the input gives an empty
  text, as in DuckDB.
- `(?m)` at the start of the pattern matches at every line in both. The option `p` passes, because it leaves
  `^` and `$` as they are in PostgreSQL too.
- A call whose text, pattern or replacement the query makes NULL before any row is read, such as `NULL::VARCHAR` or
  `lower(NULL)`, is NULL as in DuckDB. The group and the options are no error there.

```text
input   [{"id":1,"title":"fix: tab"}]
query   select regexp_extract(title, '([a-z]+): ', 2) as s from stdin
DuckDB  [{"s":""}]
quern   error sql-syntax

input   [{"id":1,"body":"a\nb"}]
query   select id from stdin where regexp_matches(body, '^b', 'm')
DuckDB  []
quern   error sql-syntax
```

## D-031 The JSON functions see the keys of the row

- Kind: change
- Date: 2026-12-23, and 2027-01-01 for `->`, `->>`, `json_extract` and `to_json`
- Reason: DuckDB makes one type with all the keys out of the objects of a column. A function that looks into the object
  of a row then finds the keys of the other rows too, so `json_keys` gives the same list for every row.
- It holds for `json_keys`, `json_type`, `json_extract_string`, `json_extract`, `->`, `->>`, `to_json` and `$.*` in a
  path, and for the functions of this kind that quern gets later. A key whose value is `null` is there.
- `->` and `json_extract` give NULL for a key that the row does not have, and the `null` of JSON for a key whose
  value is `null`, so `(meta->'size') is null` tells the two apart. DuckDB gives the `null` of JSON for both.
  `to_json` writes the keys that the row has, in an object inside a list too, and so a `json_each` of it has a row for
  each of them.
- The object may be a row of the input as one value (2027-01-01): `json_keys(stdin)` has the keys that the row has. A
  row of a query in `FROM` has every column of that query.
- The object may come from `coalesce`, or from `concat` of lists, beside objects with other keys (2027-01-02):
  `json_keys(to_json(coalesce(st, st2)))` has the keys of the object that `coalesce` gives, which keeps its own keys
  ([D-006](#d-006-a-value-that-the-query-does-not-change-is-printed-as-the-input-wrote-it)). DuckDB has the keys of
  both `st` and `st2` in every row.
- It does not hold outside these functions: `meta.color` is NULL whether the key is `null` or missing, and
  `meta = other` and `distinct meta` compare the two as one value.

```text
input   [{"id":1,"meta":{"color":"red"}},{"id":2,"meta":{"size":null}}]
query   select id, json_keys(meta) as k from stdin
DuckDB  [{"id":1,"k":["color","size"]},{"id":2,"k":["color","size"]}]
quern   [{"id":1,"k":["color"]},{"id":2,"k":["size"]}]
query   select id, json_type(meta, '$.size') as t from stdin
DuckDB  [{"id":1,"t":"NULL"},{"id":2,"t":"NULL"}]
quern   [{"id":1,"t":null},{"id":2,"t":"NULL"}]
query   select id, to_json(meta) as j, (meta->'size') is null as none from stdin
DuckDB  [{"id":1,"j":{"color":"red","size":null},"none":false},{"id":2,"j":{"color":null,"size":null},"none":false}]
quern   [{"id":1,"j":{"color":"red"},"none":true},{"id":2,"j":{"size":null},"none":false}]
```

## D-032 A JSON path without `$` is an error

- Kind: stop
- Date: 2026-12-23
- Reason: DuckDB reads `'owner.name'` as one key with a dot in its name, finds none, and gives NULL for every row. It
  does the same with `'.owner.name'`, the form of `jq`.
- It covers a path in the query that starts with neither `$` nor `/` and has a `.` or a `[` in it, in a JSON function
  and after `->` and `->>` (2027-01-01). `'owner'` is a key, as in DuckDB, and so is any path from the input. For a key
  with a dot in its name, write `'$."k.x"'`.
- A call whose document the query makes NULL before any row is read, such as `NULL::VARCHAR` or `lower(NULL)`, is NULL
  as in DuckDB, whatever the path.

```text
input   [{"meta":{"owner":{"name":"bo"}}}]
query   select json_extract_string(meta, 'owner.name') as n from stdin
DuckDB  [{"n":null}]
quern   error sql-syntax
query   select meta->>'owner.name' as n from stdin
DuckDB  [{"n":null}]
quern   error sql-syntax
```

## D-033 `in` without parentheses needs a list

- Kind: stop
- Date: 2026-12-23, and 2026-12-31 for a text of the input and a column that mixes types
- Reason: without the parentheses, DuckDB looks for the value inside the text. `lane in 'ready'` then also finds `read`
  and an empty text, and `'web' in title` finds `website` and `cobweb`. In a column that mixes types, DuckDB looks
  inside the text of each value, and inside the JSON text of a list, such as `["web","x"]`. The same `in` should not
  stop one way beside a text in the query and another way beside a column of texts.
- After `in` and `not in` without parentheses, quern takes a list, such as `'web' in labels`, and a column that is
  empty or null in every row ([D-009](#d-009-a-place-in-an-array-or-object-that-is-empty-in-every-row-matches-any-type),
  [D-010](#d-010-a-column-that-is-null-in-every-row-fits-every-function)). It stops at a text: a text in the query, a
  column or an expression of texts, such as `lower(title)` or `n::varchar`, and a value of a column that mixes types
  ([D-013](#d-013-a-column-that-mixes-types-compares-by-the-other-side)). Beside a text in the query, the hint puts
  the text in parentheses, and `contains('ready', lane)` is the search. Beside any other text, `title = 'web'`
  compares the whole value, and `contains(title, 'web')` is the search.
- The word `NULL` after `in` and `not in` stops, as it does in parentheses
  ([D-044](#d-044-a-comparison-with-a-written-null-is-an-error)).

```text
input   [{"id":"a","lane":"ready"},{"id":"b","lane":"read"},{"id":"c","lane":""}]
query   select id from stdin where lane in 'ready'
DuckDB  [{"id":"a"},{"id":"b"},{"id":"c"}]
quern   error sql-syntax

input   [{"id":1,"title":"web"},{"id":2,"title":"website"},{"id":3,"title":"cobweb"},{"id":4,"title":"cli"}]
query   select id from stdin where 'web' in title
DuckDB  [{"id":1},{"id":2},{"id":3}]
quern   error sql-syntax

input   [{"id":1,"k":["web","x"]},{"id":2,"k":"website"},{"id":3,"k":["cli"]},{"id":4,"k":"web"}]
query   select id from stdin where 'web' in k
DuckDB  [{"id":1},{"id":2},{"id":4}]
quern   error sql-syntax
```

## D-034 A format that mixes up the month and the minute is an error

- Kind: stop
- Date: 2026-12-23, and 2026-12-31 for `strftime`
- Reason: `%m` is the month and `%M` the minute. DuckDB takes either in the place of the other and gives a wrong time,
  such as one in January, or a wrong text, such as `2026-00`. The same format should stop in `strptime` and in
  `strftime`.
- A format of `strptime`, `try_strptime` or `strftime` in the query is an error in two cases: it has a year and `%M`,
  and nothing that says the month (`%m`, `%b`, `%B`, the day of the year or a week), or it has an hour and two `%m`, and
  no `%M`. `'%M:%S'` alone is a format of minutes and seconds. The hint has the other letter. A format of a column is
  read in each row, as in DuckDB.
- A call whose text or time the query makes NULL before any row is read, such as `NULL::VARCHAR`, `lower(NULL)` or
  `NULL::DATE`, is NULL as in DuckDB, whatever the format.

```text
input   [{"d":"2026-12-16 09:05"}]
query   select strptime(d, '%Y-%M-%d %H:%M') as t from stdin
DuckDB  [{"t":"2026-01-16 09:05:00"}]
quern   error sql-syntax
query   select strptime(d, '%Y-%m-%d %H:%m') as t from stdin
DuckDB  [{"t":"2026-05-16 09:00:00"}]
quern   error sql-syntax

input   [{"d":"2026-12-16","t":"2026-12-16 09:05:00"}]
query   select strftime(d, '%Y-%M') as m from stdin
DuckDB  [{"m":"2026-00"}]
quern   error sql-syntax
query   select strftime(t::timestamp, '%d.%m %H:%m') as m from stdin
DuckDB  [{"m":"16.12 09:12"}]
quern   error sql-syntax
```

## D-035 Where types are mixed, a number in a list is found by its value

- Kind: change, add
- Date: 2026-12-24
- Reason: `10` should find `10.0`, and a text beside it is no reason to stop. DuckDB compares as JSON text here, so it
  misses `10.0` and `1e1`.
- It covers a list that mixes types, in `list_contains(tags, 10)` and `10 = any(tags)`, and a value of a column that
  mixes types, in `list_contains(nums, v)` and `v = any(nums)`.
- A number is compared with numbers, and a boolean with booleans. A value of another type does not match, and the string
  `"10"` is one. A null counts as in any other list.
- It is an exception to [D-013](#d-013-a-column-that-mixes-types-compares-by-the-other-side), under which a string that
  is no number stops `v = 10`. Where a text is looked for, or the list holds only texts, D-013 applies: `'10'` finds
  both `10` and `"10"`.
- A date or a time among such values
  [stops before any row is read](#d-047-a-date-is-not-looked-for-among-values-that-mix-types).

```text
input   [{"id":1,"tags":["a",10]},{"id":2,"tags":[1,10.0]},{"id":3,"tags":["10","b"]}]
query   select id from stdin where list_contains(tags, 10)
DuckDB  [{"id":1}]
quern   [{"id":1},{"id":2}]

input   [{"id":1,"v":10,"nums":[10]},{"id":2,"v":"10","nums":[10]},{"id":3,"v":10.0,"nums":[10]}]
query   select id from stdin where v = any(nums)
DuckDB  [{"id":1}]
quern   [{"id":1},{"id":3}]
```

## D-036 `ORDER BY 2` counts only the columns of the result

- Kind: stop
- Date: 2026-12-23
- Reason: the number is meant for a column of the result. DuckDB also counts what only `ORDER BY` has, a column or a
  calculation. In `select id from stdin order by lane, 2`, the `2` is `lane` once more, and with `order by 2 desc, lane`
  the rows come in descending order of `lane`.
- A number that is larger than the number of columns is an error. In DuckDB it is one too if everything else in
  `ORDER BY` is a column of the result.

```text
input   [{"id":1,"lane":"b"},{"id":2,"lane":"a"}]
query   select id from stdin order by lane, 2
DuckDB  [{"id":2},{"id":1}]
quern   error column-not-found
```

## D-037 The time zones of `SystemV/` are unknown

- Kind: stop, change
- Date: 2026-12-23
- Reason: the time zone database dropped these 13 names in 2020, such as `SystemV/EST5EDT`. DuckDB still has them, and
  quern would have to carry their rules itself.
- With `%Z`, `strptime` stops at such a name, and `try_strptime` gives NULL. For `SystemV/EST5EDT`, write `EST5EDT`:
  quern reads it, and in DuckDB both names give the same time.

```text
input   [{"d":"2026-07-06 09:05:00 SystemV/EST5EDT"}]
query   select strptime(d, '%Y-%m-%d %H:%M:%S %Z') as t from stdin
DuckDB  [{"t":"2026-07-06 22:05:00+09"}]
quern   error conversion
query   select try_strptime(d, '%Y-%m-%d %H:%M:%S %Z') as t from stdin
DuckDB  [{"t":"2026-07-06 22:05:00+09"}]
quern   [{"t":null}]
```

## D-038 A condition is not simplified before it runs

- Kind: stop
- Date: 2026-12-23, and 2026-12-26 for the parts after the first two
- Reason: DuckDB removes a part of a condition that cannot change the result, and never tries a conversion in it. There
  is no reason to write such a part, so quern does not look for one.
- quern stops with `conversion` if a row fails there. With `try_cast`, as the hint shows, the query gives the result of
  DuckDB. Where both give a result, it has the same rows.
- One such part is the `and` in `(a and b) or a`. Another is the rest of a list after `in`, if the value and one element
  are the same constant. If that `in` is the condition of `WHERE` and the constant stands before the conversion, quern
  runs the query too: `in` stops there at the first element that is equal, as in DuckDB.
- A NULL beside `or` at the top of `WHERE`, where it keeps the same rows as FALSE: `null`, `cast(null as boolean)`,
  `(null and true)`, and a comparison or a `like` of a column that is null in every row, as `nc like 'a%'` and `nc[1] <>
  'a'`. That `or` may also be a side of an `and` at the top. DuckDB takes the NULL out, so a list after `in` on the
  other side stops at the first element that is equal. quern leaves it, and computes every element. Below `not` and in
  the select list, DuckDB leaves it too.
- A side that a list after `in` makes the same in every row, as `(null in ('a', x)) is null`, where it decides an `or`
  or an `and` of the select list. DuckDB finds that out once it has written the `in` as comparisons.
- A comparison that is NULL whatever the row is: of a call with a column that is null in every row among its arguments,
  as `lower(nc) = x::date::varchar` and `contains(nc, x::date::varchar)`, or of a constant that is NULL once it is
  computed, as `x::date = try_cast('zz' as date)`. DuckDB does not compute the other side. With the conversion on the
  left, so is a comparison with a written `null` or with a place in a column that is null in every row, as
  `x::date < null` and `x::date::varchar = nc.owner`. With the NULL on the left, quern does not compute the other side
  either.
- A call that is NULL whatever the row is, because a field or an element among its arguments is null in every row, as
  `contains(o.p, x::date::varchar)`, or because the pattern of a `like` is, as `x::date::varchar like nc`.
- A test for NULL of a row as one value, as `t is null` (2027-01-01). A row is never NULL, so DuckDB does not compute
  its columns. quern makes the row, and a conversion in a column of a query in `FROM` stops it.
- The condition that both sides of an `or` begin with, as `id = 'r1'` in
  `(id = 'r1' and d in (…)) or (id = 'r1' and id = 'r2')`. DuckDB takes it out in front of the `or`. The `in` is then
  the first side of the `or` that is left, and stops at the first element that is equal. quern keeps the condition as it
  is written, where the `in` computes every element.
- A side of `and` or `or` that reads no column and is TRUE or FALSE is not such a part: quern takes it out as DuckDB
  does. If it decides the result, as in `x or true` and `x and false`, the other side is not computed, and a conversion
  in it does not stop the query. DuckDB takes only one such side out of a run of `or` or of `and`, and quern takes
  every one, and DuckDB computes a query inside an expression on the other side first:
  [D-049](#d-049-a-conversion-that-duckdb-computes-ahead-stops-only-duckdb).

```text
input   [{"id":"r1","x":"2026-01-08"},{"id":"r2","x":"no"}]
query   select id from stdin where (id = 'r2' and x::date = '2026-01-07') or id = 'r2'
DuckDB  [{"id":"r2"}]
quern   error conversion
query   select id, '2026-01-01'::date in ('2026-01-01'::date, x::date) as hit from stdin
DuckDB  [{"id":"r1","hit":true},{"id":"r2","hit":true}]
quern   error conversion

input   [{"id":"r1","x":"no","d":"2026-01-02","nc":null},{"id":"r2","x":"2026-01-08","d":"2026-01-01","nc":null}]
query   select id from stdin where null or id in ('r1', x::date::varchar)
DuckDB  [{"id":"r1"}]
quern   error conversion
query   select id, (null in (cast('zz' as date)::varchar, 'a')) is null or x::date = '2026-01-08' as r from stdin
DuckDB  [{"id":"r1","r":true},{"id":"r2","r":true}]
quern   error conversion
query   select id from stdin where lower(nc) = x::date::varchar
DuckDB  []
quern   error conversion
query   select id, x::date = try_cast('zz' as date) as r from stdin
DuckDB  [{"id":"r1","r":null},{"id":"r2","r":null}]
quern   error conversion
query   select id from stdin where (id = 'r1' and d in ('2026-01-02', x::date::varchar)) or (id = 'r1' and id = 'r2')
DuckDB  [{"id":"r1"}]
quern   error conversion
```

## D-039 A key that is empty or has a quote can be read

- Kind: add
- Date: 2026-12-23
- Reason: every key of an object is a field, whatever its name. In a column that mixes types, DuckDB turns the key into
  a JSON path, and stops if the key is empty or has a `"` in it.
- `j."a""b"` and `j['a"b']` are the field `a"b`, and `j['']` is the field with the empty key. `j.""` is an error in
  both, because a name in SQL cannot be empty.

```text
input   [{"id":1,"j":{"":1,"a\"b":2}},{"id":2,"j":"s"}]
query   select id, j."a""b" as v from stdin
DuckDB  Binder Error: JSON path error near 'b"'
quern   [{"id":1,"v":2},{"id":2,"v":null}]
query   select id, j[''] as v from stdin
DuckDB  Binder Error: JSON path error near '.""'
quern   [{"id":1,"v":1},{"id":2,"v":null}]
```

## D-040 Letters and patterns follow Go

- Kind: change, add
- Date: 2026-12-23
- Reason: quern uses the regular expressions and the Unicode tables of Go. To match DuckDB, it would have to carry older
  tables, and a `\B` that cuts a character in two.
- A letter that Unicode 16 or 17 added is a letter and has its other case, in `upper`, `lower`, `ilike` and patterns.
  DuckDB 2.0.1 does not know these letters. The first example has `ƛ` (U+019B), whose upper case `Ƛ` is U+A7DC.
- `\B` matches only between characters. In DuckDB it also matches between the bytes of one character, such as `é`, and
  `regexp_replace` then stops with an internal error.
- `\pL{1000}` runs. DuckDB refuses a pattern that is too large. A count above 1,000 is an error in both.

```text
input   [{"id":1,"s":"ƛ"}]
query   select upper(s) as u from stdin
DuckDB  [{"u":"ƛ"}]
quern   [{"u":"Ƛ"}]

input   [{"id":1,"s":"aéb"},{"id":2,"s":"b"}]
query   select id from stdin where regexp_matches(s, '\B')
DuckDB  [{"id":1}]
quern   []
query   select id, regexp_matches(s, '\pL{1000}') as m from stdin
DuckDB  Invalid Input Error: pattern too large - compile failed
quern   [{"id":1,"m":false},{"id":2,"m":false}]
```

## D-041 An alias of a condition with `any` can be used again

- Kind: add
- Date: 2026-12-23
- Reason: DuckDB reads `= any(…)` as a subquery, and says that an alias of one is "not yet supported" in another item of
  the select list and in a calculation in `order by`. In `where`, and alone in `order by`, it takes the alias.
- `list_contains(tags, 'x') as hit, not hit as miss` runs in both.

```text
input   [{"id":1,"tags":["x","y"]},{"id":2,"tags":["z"]}]
query   select id, 'x' = any(tags) as hit, not hit as miss from stdin
DuckDB  Binder Error: Alias "hit" referenced in a SELECT clause - but the expression has a subquery. This is not yet supported.
quern   [{"id":1,"hit":true,"miss":false},{"id":2,"hit":false,"miss":true}]
```

## D-042 `avg` of a `DECIMAL` does not depend on `GROUP BY`

- Kind: change
- Date: 2026-12-23
- Reason: DuckDB has two ways to calculate this average, and the last digit can differ. One is for a plain `avg(x)`
  without `GROUP BY`. The other is for `GROUP BY`, and for an `avg` with `distinct`, `order by`, `filter` or `over`.
  quern always calculates in the first way.
- A number with a decimal point in the query is a `DECIMAL`, and so is a calculation with it and whole numbers, such as
  `n * 0.1`. A column of the input is a `DOUBLE` if it has decimal numbers, and its average is that of DuckDB.
- The average of a `DOUBLE` that reads no column, such as `0.3::double`, can differ in the last digits for another
  reason: [D-050](#d-050-sum-and-avg-of-a-constant-double-can-differ-in-the-last-digits).

```text
input   [{"n":1},{"n":2},{"n":4}]
query   select avg(n * 0.1) as a from stdin group by n > 0
DuckDB  [{"a":0.23333333333333334}]
quern   [{"a":0.2333333333333333}]
```

The average of whole numbers whose sum has more than 53 bits depends on the machine in DuckDB (2027-01-01). It divides
the sum by the count in the `long double` of the machine, which has 80 bits on x86-64 and 64 bits on arm64, and the
last digit can differ between the two. quern divides the `DOUBLE` of the sum by the count on every machine, which is
DuckDB's answer on arm64.

```text
input   [{"n":9007199254740993},{"n":9007199254740993},{"n":9007199254740993}]
query   select avg(n) as a from stdin
DuckDB  [{"a":9007199254740992.0}] on x86-64, [{"a":9007199254740994.0}] on arm64
quern   [{"a":9007199254740994.0}]
```

## D-043 The JSON functions read a list that mixes types and has a null

- Kind: add
- Date: 2026-12-23
- Reason: DuckDB writes the null as `NULL` when it turns such a list into JSON, and then stops because that is not JSON.
  quern gives what DuckDB gives for `json_type(to_json(v))`.
- It holds for `json_type`, `json_keys` and `json_extract_string`, and for the functions of this kind that quern gets
  later. The list has to be the argument itself: DuckDB reads one that is deeper inside the argument, as in
  `json_type(v, '$.o')` for `{"o":[1,"a",null]}`.

```text
input   [{"id":1,"v":[1,"a",null]},{"id":2,"v":[2,"b"]}]
query   select id, json_type(v) as t from stdin
DuckDB  INTERNAL Error: Scalar function "json_type" threw an execution error, but the function is not marked as fallible
quern   [{"id":1,"t":"ARRAY"},{"id":2,"t":"ARRAY"}]
query   select id, json_extract_string(v, '$[0]') as t from stdin
DuckDB  Invalid Input Error: Malformed JSON at byte 9 of input: unexpected character.  Input: "[1, "a", NULL]"
quern   [{"id":1,"t":"1"},{"id":2,"t":"2"}]
```

## D-044 A comparison with a written `NULL` is an error

- Kind: stop
- Date: 2026-12-24, and 2027-01-01 for `not in null` without parentheses and for `in` with `NULL` alone
- Reason: a comparison with NULL is NULL, so `lane = null` keeps no row, and neither does `lane not in ('done', null)`.
  The result looks like "nothing found". `lane in (null)` is `lane = null`, and keeps no row either. The parentheses do
  not change that: `lane not in null` and `lane in null` keep no row.
- It covers `=`, `==`, `<>` and `!=` with the word `NULL` on either side; `not in` with it in the list or in place of
  the list, as in `lane not in (null)` and `lane not in null`; and `in` whose list is the word alone, as in
  `lane in (null)`, `lane in (null, null)` and `lane in null`. They stop wherever they stand: beside an `or`, and as a
  value in the select list, where DuckDB prints NULL in every row. Both forms of `in` and of `not in` stop with the same
  message, and the hint of `in` is `lane is null`, as that of `lane = null`.
- `in ('done', null)`, `is distinct from null` and `<` with `NULL` run as in DuckDB: `in` finds the other values. So
  does a comparison in which the NULL comes from the input, as in `lane not in closed` and `lane in (closed)` for a
  column that is null in every row, or from a cast, as in `lane = null::varchar` and `lane in (null::varchar)`.

```text
input   [{"id":"a","lane":"done"},{"id":"b","lane":null},{"id":"c","lane":"ready"}]
query   select id from stdin where lane = null
DuckDB  []
quern   error sql-syntax
query   select id from stdin where lane not in ('done', null)
DuckDB  []
quern   error sql-syntax
query   select id from stdin where lane not in null
DuckDB  []
quern   error sql-syntax
query   select id from stdin where lane in (null)
DuckDB  []
quern   error sql-syntax
```

## D-045 A backslash before a wildcard needs `ESCAPE`

- Kind: stop
- Date: 2026-12-24
- Reason: in PostgreSQL, `\_` in a pattern is the character `_`, because the backslash is
  [the default escape character](https://www.postgresql.org/docs/current/functions-matching.html#FUNCTIONS-LIKE). DuckDB
  has none without `ESCAPE`, so `\_` is a backslash and then any character.
- It covers `like` and `ilike`, also with `not`, if the query contains the pattern and has no `escape`, and a `\` stands
  directly before `_` or `%`.
- To look for the `_`, add `escape '\'`. To look for the backslash, write `starts_with(path, 'C:\')`, or `\\` in a
  pattern with `escape '\'`.

```text
input   [{"id":"a","path":"a_b"},{"id":"b","path":"a\\xb"}]
query   select id from stdin where path like 'a\_b'
DuckDB  [{"id":"b"}]
quern   error sql-syntax
query   select id from stdin where path like 'a\_b' escape '\'
DuckDB  [{"id":"a"}]
quern   [{"id":"a"}]
```

## D-046 A column name in single quotes is an error

- Kind: stop
- Date: 2026-12-24
- Reason: single quotes make a text, and double quotes a name. `'lane' = 'ready'` compares two texts, so it keeps no row
  or every row, whatever the column holds.
- It covers a condition (`=`, `<` and the like, `is distinct from`, `in`, `like`) with a text on the left and nothing
  but texts on the right, if the text on the left is the name of a column. Names are compared as in
  [D-015](#d-015-a-key-with-the-same-spelling-is-found-first).
- `'1' = '1'` runs if no column has the name `1`. `'web' = any(tags)` and `'web' in (a, b)` always run. Over input
  without rows no name is known, so nothing stops.

```text
input   [{"id":"a","lane":"done"},{"id":"b","lane":null},{"id":"c","lane":"ready"}]
query   select id from stdin where 'lane' = 'ready'
DuckDB  []
quern   error sql-syntax
query   select id from stdin where 'lane' like 'l%'
DuckDB  [{"id":"a"},{"id":"b"},{"id":"c"}]
quern   error sql-syntax
```

## D-047 A date is not looked for among values that mix types

- Kind: stop
- Date: 2026-12-24
- Reason: DuckDB compares the JSON texts of the two sides here. It finds a date only where the input writes it as DuckDB
  prints it, and never a time that the input writes with a `T`. `= any` and `list_contains` do not agree either: for a
  value that mixes types and a list of dates, the first finds nothing and the second finds the row.
- It covers `= any(…)` and `list_contains` where one side is a `DATE`, a `TIME`, a `TIMESTAMP` or a `TIMESTAMPTZ` and the
  other mixes types: a date that is looked for in a list that mixes types, and a value of a column that mixes types that
  is looked for in a list of dates. quern stops with `type-mismatch` before it reads a row.
- For a date in such a list, the hint compares texts: `due::varchar = any(marks)`. For a time there is no hint, because
  `seen::varchar` is `2026-12-16 10:00:00`, with a space where the input has a `T`. The message says to look for the
  text that the input has: `'2026-12-16T10:00:00' = any(marks)`. For a value that mixes types, the hint is
  `try_cast(v as date) = any(dues)`.
- A text, a number and a boolean are looked for as
  [D-013](#d-013-a-column-that-mixes-types-compares-by-the-other-side) and
  [D-035](#d-035-where-types-are-mixed-a-number-in-a-list-is-found-by-its-value) say.

```text
input   [{"id":"a","due":"2026-12-16","seen":"2026-12-16T10:00:00","marks":["2026-12-16","2026-12-16T10:00:00",1]},{"id":"b","due":"2026-12-17","seen":"2026-12-17T10:00:00","marks":["x",true]}]
query   select id from stdin where due = any(marks)
DuckDB  [{"id":"a"}]
quern   error type-mismatch, hint select id from stdin where due::varchar = any(marks)
query   select id from stdin where seen = any(marks)
DuckDB  []
quern   error type-mismatch

input   [{"id":"a","v":"2026-12-16","dues":["2026-12-16"]},{"id":"b","v":1,"dues":["2026-12-17"]}]
query   select id from stdin where v = any(dues)
DuckDB  []
quern   error type-mismatch, hint select id from stdin where try_cast(v as date) = any(dues)
query   select id from stdin where list_contains(dues, v)
DuckDB  [{"id":"a"}]
quern   error type-mismatch, hint select id from stdin where list_contains(dues, try_cast(v as date))
```

## D-048 A `_` between digits never counts as a digit

- Kind: change, add
- Date: 2026-12-24
- Reason: a `_` separates the digits of a number, as in `'1_000'::double`, which is 1000 in DuckDB and in quern. In a
  long number DuckDB 2.0.1 goes wrong: a `_` after the twentieth digit counts as one more digit, so the result is ten
  times too large, and a `_` after the eighth digit of the fraction is a conversion error.
- quern gives the number that the text writes, wherever the `_` stands. It covers every conversion of a text to a
  `DOUBLE`: a cast, and a text in quotes beside a column of that type.

```text
input   [{"id":"a","s":"123456789012345678901_2"},{"id":"b","s":"93.85371564_5"}]
query   select id, s::double as d from stdin where id = 'a'
DuckDB  [{"id":"a","d":1.2345678901234568e22}]
quern   [{"id":"a","d":1.2345678901234568e+21}]
query   select id, s::double as d from stdin where id = 'b'
DuckDB  Conversion Error: Could not convert string '93.85371564_5' to DOUBLE when casting from source column s
quern   [{"id":"b","d":93.853715645}]
```

## D-049 A conversion that DuckDB computes ahead stops only DuckDB

- Kind: add, stop
- Date: 2026-12-26, and 2026-12-27 for a list after `in` inside an aggregate, for a `where` beside an unnest and for a
  `having` beside a `group by` of an unnest, and 2026-12-28 for a query in `from` or `with`, for a query inside an
  expression beside a side that reads no column and for a query inside the select list of a query in `from` or `with`
  beside a side of `having` that reads only the keys, and 2026-12-31 for such a query inside before another one, or in
  a query of which the queries around it read no column. The form beside a side of the outer `where` that reads no
  column and decides nothing is of 2027-01-01, and a default of `coalesce` written twice of 2027-01-02, as the forms
  below an aggregate with `distinct` in which only quern stops
- Reason: in a few forms, DuckDB computes a part of the query for more rows or more elements than the result needs, and
  stops if a conversion fails there. In these forms quern computes a part only where the result needs it, and gives the
  result that DuckDB gives with `try_cast`. Where both give a result, it has the same rows. With an `offset` it is the
  other way round: DuckDB computes the rows that `offset` skips too, and quern stops at them as DuckDB does. To do so it
  computes every row, and does not count where the blocks of DuckDB end, so a row after the last block that DuckDB
  computes stops only quern. Below an aggregate with `distinct`, quern computes what DuckDB computes, and in a few
  forms more, where it does not follow how DuckDB plans the aggregates: only quern stops there.
- An expression that the select list has twice, or the select list and `order by`, as `x::date` in
  `nc = x::date as r, nc < x::date as q`, where `nc` is null in every row, also where an item reads the other by its
  alias, as `nc = x::date as r, not r as q`. DuckDB computes it once for every row, before the rest. If the two items
  are the same, as `r as q`, it does not.
- A default of `coalesce` that does not convert to the type of the value, as `'-'` for a number, a date or a boolean,
  written twice for one type in the select list, in `order by`, or in the keys and arguments of aggregates: in one
  `coalesce`, as `coalesce(n, '-', '-')`, in one inside another, as `coalesce(coalesce(n, '-'), '-')` or
  `coalesce(coalesce(coalesce(n, '-'), 'x'), 'x')`, or in two items, as `coalesce(n, '-') as a, coalesce(m, '-') as b`
  or `min(coalesce(n, '-')) as lo, max(coalesce(m, '-')) as hi`, where `n` and `m` are whole numbers. DuckDB gives the
  default the type of the value with a conversion, which cannot become a constant, because it fails. So the query has
  that conversion twice, and DuckDB computes it for every row before the rest, as above, also on a day when no row is
  NULL and `coalesce` needs no default. With `set disabled_optimizers = 'common_subexpressions'` it gives the result of
  quern. A default written once, as in `coalesce(coalesce(n, '-'), 'x')`, `coalesce(n, '-', 'x')`, or
  `coalesce(n, '-')` beside `coalesce(f, '-')` of a `DOUBLE`, DuckDB converts only for a row that is NULL, as quern
  does for every default. So for a number or a boolean both stop on a day with a NULL, and on a day without, quern
  gives the values of the column. For a date or a time quern answers on both days, because the `coalesce` is a text
  there ([D-022](#d-022-coalesce-of-a-date-and-a-text-is-a-text)). Neither stops on a day without a NULL where the same
  `coalesce` is written twice, as `coalesce(n, '-') as a, coalesce(n, '-') as b`, or where the two defaults are in
  `where` or in a lambda, or where one is in `count(distinct …)` and the other in another aggregate.
- A run of `or` with two sides that read no column and are TRUE or FALSE, as in
  `1 = 2 or 1 = 2 or id in ('r1', x::date::varchar)`, and such a run of `and` below `not`. DuckDB takes only one of them
  out, so the list after `in` is no first side, and DuckDB computes every element of it. quern takes both out, and
  computes the `in` as if neither were there.
- A list after `in` of five elements or more, one of which fails, where the only element that reads a column is a call
  with a column that is null in every row, as `lower(nc)`. DuckDB counts the call as the constant NULL and looks the
  value up among all the elements, which it computes first. quern computes the elements in their order.
- `= any` with a conversion in its list, in `WHERE`. DuckDB computes it for every row first, so it stops also where an
  `or`, or a list after `in` that holds the `= any`, has its answer before it.
- A query inside an expression with a conversion in it, beside a side of `or` or `and` that reads no column and decides
  it, as `1 = 1 or exists (select 1 from unnest(due) as f where x::date > '2026-01-01')`, in `where`, in the select
  list and in `order by`, and `1 = 2 and exists (…)` in the select list. DuckDB computes the query for every row first,
  also where the side has the answer. quern takes the `or` or the `and` out before it computes anything in it, as
  [D-038](#d-038-a-condition-is-not-simplified-before-it-runs) says. Beside a side that reads a column, as
  `id = 'r1' or exists (…)`, both compute the query.
- A comparison of a field that is null in every row with a conversion, beside a list after `in` of five constants or
  more in the same select list, as `o.p = x::date::varchar as r, id in ('r1', 'b', 'c', 'd', 'e') as s`. With four
  constants, or with the column `nc` or the element `l[1]` instead of `o.p`, DuckDB gives the result too. Why DuckDB
  computes the conversion there is not known.
- A list after `in` or `not in` whose value is null in every row, as `nc`, `o.p` or `l[1]`, inside an aggregate, in its
  `filter` or in a key of `group by`, as `count_if(nc in (x::date::varchar, 'a'))`. DuckDB computes the elements there,
  also with only one of them. quern computes none, because the result is NULL whatever they are. In the select list
  and in `where`, DuckDB does not compute them either.
- A side of an `and` at the top of `where` that reads no column of the last unnest of `from`. DuckDB computes it right
  after the last unnest whose column it reads, or before every unnest if it reads none, so also for a row that a later
  unnest leaves out, as a row whose list is empty. That unnest can be one before the last, as `unnest(more)` in
  `from stdin, unnest(more) as w(q) left join unnest(tags) as u(p) on true`, where the `left join` leaves out no row.
  quern computes the side for the rows that every unnest gives.
- A side of `having` that reads only what the query groups by, beside an unnest of the select list that `group by`
  names, as `x > '2000-01-01'` in `select s::date as x from stdin group by unnest(c), s::date having x > '2000-01-01'`.
  DuckDB computes the side and the keys that it reads before that unnest, also for a row that the unnest leaves out, as
  a row whose list is null. quern computes them for the groups, which hold no such row. A side is one of an `and` at the
  top of `having`, or `not b` of `not (a or b)` if `a or b` converts nothing outside the keys, as
  `not (count(*) > 5 or x < '2000-01-01')`: DuckDB writes it as `not a and not b` there.
- The select list of a query in `from` or of `with`, for rows or columns that the outer query does not need. Beside
  `= any` or a query inside an expression in the outer `where` and beside an unnest of the outer `from`, DuckDB can
  compute it for every row of that query, also a column that the outer query does not read, as `d` in
  `select 1 as one from (select tags, cast('zz' as date) as d from stdin) as t where 'm' = any(tags)`.
  Where it cannot take the outer `where` into that query, as for `date_trunc('quarter', x)`, it computes a column that
  the outer query reads also for a row that the outer `where` drops. Whether it does depends on its plan. Beside `= any`
  or a query inside an expression in the outer `where`, and beside an unnest of the outer `from` whose column the outer
  `where` reads, it does where the outer select list reads no column of that query, as `count(*)`, `1` or `upper('a')`,
  and not where it reads one, as `id` or `count(id)`. It does the same beside a query inside an expression in the
  select list of that query: where the queries around it read no column of that query, or only a constant one, as
  `count(*)` in `select count(*) as c from (select id, (select max(e::int) from unnest(marks) as s(e)) as n from stdin) as t`,
  it computes the select list of the query inside for every row, and every column of a query in `from` below it, and
  with `count(id)` it computes neither. quern computes a column only where the outer query reads it, for the rows that
  the outer `where` keeps, and so computes neither in both.
- The first item of the select list of a query in `from` or of `with`, which the outer query does not read, below
  aggregates that read no column (2027-01-02). DuckDB computes that item for every row where the outer query has an
  aggregate with `distinct` beside another aggregate, and no key of `group by` and no aggregate reads a column, as in
  `select count(distinct o.p), count(*) from (select x::int as k, o from stdin) as t`, where `o` is null in every row.
  quern does the same there, and both stop at an `x` that is no number. In four more forms only quern computes the
  item, and only quern stops. One is two aggregates with `distinct` and no other aggregate, which DuckDB computes as
  one where it has the same arguments and `filter` for both, as for `count(distinct 1), sum(distinct 1)`. One is a
  `list` with `distinct` that DuckDB does not sort after the aggregate: sorted by a number, as
  `list(distinct o.p order by 1)`, or by a key of `group by`. One is `list_contains(o, x)` of such a column `o`:
  DuckDB reads no column for `x in o`, and the column for the call, and the two are the same to quern. The last is an
  `and` or an `or` with two sides that read no column, where the second of them decides it, as
  `id > 0 or 1 = 2 or 1 = 1`: DuckDB still reads `id` there. quern does not follow how DuckDB converts each argument
  to tell these forms apart, and a query whose aggregates read no column has the same rows without the item. Where
  there are only aggregates with `distinct`, or a `list` with `distinct` and `order by` alone, quern computes the item
  but does not count it as a column that DuckDB reads: where the query in `from` has an aggregate with `distinct`
  itself, quern computes the other aggregates of that query too (the next item). DuckDB does not where it computes
  the item, so only quern stops for `count(distinct 1), count(distinct 2)` and for `list(distinct x order by x)`,
  which DuckDB computes in two kinds, and both stop for `count(distinct 1), sum(distinct 1)`, which it computes in
  one.
- The aggregates that nothing reads, of a query in `from` or of `with` that has an aggregate with `distinct`
  (2027-01-02). DuckDB computes such an aggregate with `distinct` whatever reads it, and quern does the same. It
  computes the other aggregates of that query only where the query around reads none of its columns, as in
  `select 1 as one from (select id as g, count(distinct 1) as a, count(x::int) as c from stdin group by id) as o`, and
  not for `select g from` it. A column that the query around reads only in a part of which DuckDB makes a constant
  before it reads a row is no column that it reads: `g = 1 or 1 = 1`, `left(g, null)`, or `len(g)` of a key `g` that
  is null in every row, also through another query around it. Nor is one that only an aggregate of the query around
  reads, where nothing reads that aggregate but in such a part, as `max(g)` in
  `select m = 1 or 1 = 1 as v from (select max(g) as m from o) as p`: DuckDB takes that aggregate out, but one with
  `distinct`. quern follows that, and both stop, or neither does.
  But DuckDB reads a key in places where quern has no column: a key that is a field of a column that is null in every
  row, as `o.p` in `select o.p as g, … group by o.p`. Where the query around reads only such a key, quern computes the
  other aggregates, and DuckDB does not. So it is where the query around reads the columns only in
  `list_contains(g, x)` of a key of nulls, or in an `and` or an `or` whose second side that reads no column decides
  it, as `g = 1 or 1 = 2 or 1 = 1`: two of the forms of the item above. And where the query around reads nothing of
  such a query, quern computes the first item of the select list of the query below it as soon as no key and no
  aggregate with `distinct` reads a column, also where another aggregate reads one, which stops DuckDB from computing
  it.
- A column of a query in `from` or of `with` that a conversion computes, where only the outer `where` reads it, in a
  part that can fail too, beside a side of `and` or `or` that reads no column and does not decide the result: TRUE
  beside `and`, or FALSE beside `or`, as `1 = 1` in `where id > 0 or (1 = 1 and n::varchar::int > 0)`. DuckDB takes
  that side out, and leaves the condition above the select list of that query because it can fail, so it computes the
  column for each row. quern does not know the value of such a side before it runs the query, and computes the column
  only where a row needs it. Without the side, as in `where id > 0 or n::varchar::int > 0`, both stop.
- A query inside the select list of a query in `from` or of `with`, beside a side of `having` that reads only what the
  outer query groups by, with or without an outer `where`, as `late` beside `lane = 'done'` in
  `… (select count(*) from unnest(due) as f where f::date > '2026-01-01') as late … group by lane having lane = 'done'`.
  DuckDB tests such a side with the outer `where` before it groups, but computes the `from` and the `where` of the query
  inside for each row that the outer `where` keeps, also for a row that the side drops, and its select list there too if
  the outer query reads its value, as `max(late)`. It looks for a second row of the query inside only in the rows that
  the side keeps too. quern computes the query inside only for those rows.
- A query inside the select list of a query in `from` or of `with`, where a later item of that select list has a query
  inside too, as `n` before `m` in the example with `marks` below. DuckDB computes the `from` and the `where` of every
  such query but the last for every row of that query, before the outer `where`, so a row that the outer `where` drops
  stops it, and so does a second row of the query inside there. quern computes each of them for the rows that the outer
  `where` keeps, as DuckDB computes the last one (measured with two and three of them).
- A `limit` of 8192 or more without `offset`. DuckDB computes the select list for blocks of 2,048 rows until it has the
  last row that it needs, so a row after that one in the same block stops it. quern gives the rows that the `limit`
  keeps. With an `offset` it is the other way round (stop): DuckDB computes the rows that `offset` skips and the block
  of the last row that it needs, and quern computes the select list for every row, so a row after that block stops only
  quern. Below a `limit` of 8192, a row after the last one that it keeps stops neither.

```text
input   [{"id":"r1","x":"no","nc":null,"o":{"p":null}},{"id":"r2","x":"2026-01-08","nc":null,"o":{"p":null}}]
query   select id, nc = x::date as r, nc < x::date as q from stdin
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column x
quern   [{"id":"r1","r":null,"q":null},{"id":"r2","r":null,"q":null}]
query   select id, nc = x::date as r, not r as q from stdin
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column x
quern   [{"id":"r1","r":null,"q":null},{"id":"r2","r":null,"q":null}]
query   select id from stdin where 1 = 2 or 1 = 2 or id in ('r1', x::date::varchar)
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column x
quern   [{"id":"r1"}]
query   select id from stdin where id in ('r1', 'r2', 'c', lower(nc), cast('zz' as date)::varchar)
DuckDB  Conversion Error: invalid date field format: "zz", expected format is (YYYY-MM-DD)
quern   [{"id":"r1"},{"id":"r2"}]
query   select id from stdin where id in ('r1', ('a' = any(string_split(x::date::varchar, '-')))::varchar)
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column x
quern   [{"id":"r1"}]
query   select id, o.p = x::date::varchar as r, id in ('r1', 'b', 'c', 'd', 'e') as s from stdin
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column x
quern   [{"id":"r1","r":null,"s":true},{"id":"r2","r":null,"s":false}]
query   select count_if(nc in (x::date::varchar, 'a')) as c from stdin
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column x
quern   [{"c":null}]
query   select count(*) as c from stdin group by nc in (x::date::varchar, 'a')
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column x
quern   [{"c":2}]

input   [{"id":"a","n":9,"m":1,"due":"2026-12-16"},{"id":"b","n":10,"m":2,"due":"2026-12-18"}]
query   select id, coalesce(coalesce(n, '-'), '-') as c from stdin
DuckDB  Conversion Error: Could not convert string '-' to INT64
quern   [{"id":"a","c":9},{"id":"b","c":10}]
query   select id, coalesce(n, '-') as a, coalesce(m, '-') as b from stdin
DuckDB  Conversion Error: Could not convert string '-' to INT64
quern   [{"id":"a","a":9,"b":1},{"id":"b","a":10,"b":2}]
query   select min(coalesce(n, '-')) as lo, max(coalesce(m, '-')) as hi from stdin
DuckDB  Conversion Error: Could not convert string '-' to INT64
quern   [{"lo":9,"hi":2}]
query   select id, coalesce(coalesce(due, '-'), '-') as c from stdin
DuckDB  Conversion Error: invalid date field format: "-", expected format is (YYYY-MM-DD)
quern   [{"id":"a","c":"2026-12-16"},{"id":"b","c":"2026-12-18"}]
query   select id, coalesce(coalesce(n, '-'), 'x') as c from stdin
DuckDB  [{"id":"a","c":9},{"id":"b","c":10}]
quern   [{"id":"a","c":9},{"id":"b","c":10}]

input   [{"id":"r1","x":"no","due":[1]},{"id":"r2","x":"2026-01-08","due":[]}]
query   select id from stdin where 1 = 1 or exists (select 1 from unnest(due) as f where x::date > '2026-01-01')
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column x
quern   [{"id":"r1"},{"id":"r2"}]
query   select id, 1 = 2 and exists (select 1 from unnest(due) as f where x::date > '2026-01-01') as r from stdin
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column x
quern   [{"id":"r1","r":false},{"id":"r2","r":false}]

input   [{"id":"r1","x":"no","tags":["a"],"more":[]},{"id":"r2","x":"2026-01-08","tags":["b"],"more":["c"]}]
query   select id, q from stdin, unnest(more) as w(q) where x::date > '2026-01-01'
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column x
quern   [{"id":"r2","q":"c"}]
query   select id, p, q from stdin, unnest(tags) as u(p), unnest(more) as w(q) where p = 'z' or x::date > '2026-01-01'
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column x
quern   [{"id":"r2","p":"b","q":"c"}]
query   select id, q, p from stdin, unnest(more) as w(q) left join unnest(tags) as u(p) on true where x::date > '2026-01-01'
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column x
quern   [{"id":"r2","q":"c","p":"b"}]

input   [{"id":1,"c":["x"],"s":"2026-01-01"},{"id":2,"c":null,"s":"no"}]
query   select s::date as x from stdin group by unnest(c), s::date having x > '2000-01-01'
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column s
quern   [{"x":"2026-01-01"}]
query   select count(*) as n from stdin group by unnest(c), s::date having not (count(*) > 5 or s::date < '2000-01-01')
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column s
quern   [{"n":1}]

input   [{"id":"t1","tags":["web"],"meta":null}]
query   select 1 as one from (select tags, cast('zz' as date) as d from stdin) as t where 'm' = any(tags)
DuckDB  Conversion Error: invalid date field format: "zz", expected format is (YYYY-MM-DD)
quern   []
query   select count(distinct v.owner) as a, count(distinct v.due) as b from (select 'web'::int as n, meta as v from stdin) as t
DuckDB  [{"a":0,"b":0}]
quern   error conversion
query   select count(*) as c from (select id, 'web'::int as n, tags from stdin) as t, unnest(tags) as u(x) where x = 'm'
DuckDB  Conversion Error: Could not convert string 'web' to INT32
quern   [{"c":0}]
query   with base as (select *, '2026-02-30'::date as d from stdin) select count(*) as n from base where exists (select 1 from unnest(tags) as e where e = 'm')
DuckDB  Conversion Error: date field value out of range: "2026-02-30"
quern   [{"n":0}]
query   select 1 as one from (select tags, 'web'::int as n from stdin) as t where (select count(*) from unnest(tags) as e) > 1
DuckDB  Conversion Error: Could not convert string 'web' to INT32
quern   []
query   select * from (select *, 'web'::int as n from stdin) as t where date_trunc('quarter', try_cast(id as date)) is not null
DuckDB  Conversion Error: Could not convert string 'web' to INT32
quern   []

input   [{"id":1,"w":"12","marks":["7"]},{"id":2,"w":"web","marks":["x"]},{"id":3,"w":"7","marks":[]}]
query   select count(*) as c from (select id, (select max(e::int) from unnest(marks) as s(e)) as n from stdin) as t
DuckDB  Conversion Error: Could not convert string 'x' to INT32 when casting from source column e
quern   [{"c":3}]
query   select count(*) as c from (select *, (select count(*) from unnest(marks) as s(e)) as k from (select id, marks, w::int as n from stdin) as a) as t
DuckDB  Conversion Error: Could not convert string 'web' to INT32 when casting from source column w
quern   [{"c":3}]
query   select one from (select 1 as one, (select e::int from unnest(marks) as s(e) limit 1) as n from stdin) as t
DuckDB  Conversion Error: Could not convert string 'x' to INT32 when casting from source column e
quern   [{"one":1},{"one":1},{"one":1}]

input   [{"id":1,"marks":["7"]},{"id":2,"marks":["x"]}]
query   select id from (select id, marks[1]::int as n from stdin) as a where id > 0 or (1 = 1 and n::varchar::int > 0)
DuckDB  Conversion Error: Could not convert string 'x' to INT32
quern   [{"id":1},{"id":2}]

input   [{"id":"r1","lane":"todo","due":["no"]},{"id":"r2","lane":"done","due":["2026-01-08"]}]
query   select lane, count(*) as n from (select id, lane, (select count(*) from unnest(due) as f where f::date > '2026-01-01') as late from stdin) as t where id <> 'r3' group by lane having lane = 'done'
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column f
quern   [{"lane":"done","n":1}]

input   [{"id":1,"v":1,"marks":["5"]},{"id":2,"v":2,"marks":["x"]}]
query   select v from (select v, (select e from unnest(marks) as s(e) where e::int > 0) as n, (select e from unnest(marks) as s(e)) as m from stdin) as a where v = 1
DuckDB  Conversion Error: Could not convert string 'x' to INT32 when casting from source column e
quern   [{"v":1}]

input   $ jq -cn '[range(1; 8195) | {id: ., x: (if . == 8194 then "no" else "2026-01-01" end)}]'
query   select id, x::date as d from stdin limit 8193
DuckDB  Conversion Error: invalid date field format: "no", expected format is (YYYY-MM-DD) when casting from source column x
quern   [{"id":1,"d":"2026-01-01"},…,{"id":8193,"d":"2026-01-01"}]

input   $ jq -cn '[range(1; 10242) | {id: ., x: (if . == 10241 then "no" else "2026-01-01" end)}]'
query   select id, x::date as d from stdin limit 8192 offset 1
DuckDB  [{"id":2,"d":"2026-01-01"},…,{"id":8193,"d":"2026-01-01"}]
quern   error conversion
```

## D-050 `sum` and `avg` of a constant `DOUBLE` can differ in the last digits

- Kind: change
- Date: 2026-12-28, and 2027-01-02 for `group by` whose keys are all constants
- Reason: DuckDB adds a `DOUBLE` that reads no column, such as `0.3::double`, once for each block of up to 2,048 rows
  that it passes on together: it adds the value times the number of rows in the block. Without `group by`, its `avg` is
  that sum divided by the count. Where the blocks follow from the rows of `from`, quern counts the same blocks and gives
  the result of DuckDB. In the forms below they depend on DuckDB's plan, on its hash tables or on the number of its
  threads, and in some of them DuckDB itself answers otherwise with another number of threads. quern does not follow
  them there. Only the last digits differ: DuckDB `19.2`, quern `19.200000000000024`, for 64 rows of `0.3` in a group.
- quern gives the result of DuckDB in a query without `group by`, for `sum`, and for `avg` without `filter`, if the call
  has no `distinct` and no `order by`. Its argument reads no column, or only a constant column of a query in `from` or
  of `with` that has no `distinct` and no `order by`. quern counts the blocks of the input, and those of an unnest of
  `from`, which DuckDB makes for each block of the input. `where`, `filter`, `limit` and `offset` keep rows of these
  blocks.
- quern does the same where every key of `group by` is a constant, such as `null`, `1 = 1` or a constant column of a
  query in `from`: DuckDB takes each block as one group then. It adds the rows one at a time there for a call with
  `filter`, and where it keeps the keys in a perfect hash table: at most six keys, none `NULL`, each a whole number, a
  decimal number of at most 18 digits, a date, a time, a timestamp or a text of one byte, as in `group by 'b'`. quern
  does as DuckDB in these too.
- quern differs in these forms (measured):
  - `group by`, where a block has 128 rows or more. Over a key that is not a constant, DuckDB may add the rows of one
    group in the block at once, as its hash table decides, and quern adds them one at a time. Over keys that are all
    constants, where the query has two aggregates or more that DuckDB updates in runs, such as `count(*)` beside the
    `sum`, DuckDB adds the two halves of the block on their own, also in a perfect hash table. quern adds the whole
    block at once, or one row at a time in a perfect hash table.
  - A constant column of a query in `from`, added after an unnest of the outer `from` that is no `left join` and that
    no `where` on the element follows. DuckDB adds it at once, and quern one row at a time.
  - A query in `from` with more than 2,048 groups. DuckDB passes the groups on in other blocks than quern counts.
  - `left join` of an unnest of `from`. DuckDB passes the rows of an empty list on in a block of their own, and its
    other blocks depend on its hash table.
  - A `where` over an unnest of `from` that makes more than 2,048 rows. DuckDB leaves the rows out before it makes the
    blocks, and quern after.
  - A `where` that keeps 64 rows or fewer of a block of 2,048. DuckDB holds them back and adds them with the rows of the
    next blocks, unless the `where` passes on a column of lists.
  - With two threads of DuckDB or more: a `limit` after a `where` in a query in `from`, a `limit` over a query in
    `from` with a `limit` of its own, and `distinct` in a query in `from`. quern gives the result of DuckDB with one
    thread.
  - With two threads of DuckDB or more: a `limit` of a query in `from` that keeps rows of an unnest of `from`. DuckDB
    then adds the constant column one row at a time, and quern as DuckDB with one thread.
- `group by` needs a block of 128 rows, and the forms of more than 2,048 rows or groups need that many. The others can
  show with fewer rows, as in the example below. The comments of `aggCall.repeats`, `compiler.constantKeys` and
  `vectorSize` in [`aggregate.go`](../internal/exec/aggregate.go), of `keepsBlocks` in
  [`derived.go`](../internal/exec/derived.go) and of `unnestBlocks` in [`unnest.go`](../internal/exec/unnest.go) say
  how DuckDB makes each block.

```text
input   [{"id":1,"tags":["a","b","c","d","e","f"]},{"id":2,"tags":[]}]
query   select avg(0.3::double) as a from stdin left join unnest(tags) as u(t) on true
DuckDB  [{"a":0.29999999999999993}]
quern   [{"a":0.3}]
query   select sum(x) as s from (select 0.3::double as x, tags from stdin) as q, unnest(tags) as u(t)
DuckDB  [{"s":1.7999999999999998}]
quern   [{"s":1.8}]
```

## D-051 `= any` runs in a lambda

- Kind: add
- Date: 2026-12-31
- Reason: `x in tags` and `list_contains(tags, x)` run in a lambda in DuckDB, and `x = any(tags)` asks the same. DuckDB
  makes a query of `= any`, and refuses a query in a lambda. A condition should not stop for the way in which it is
  written.
- `= any` in a lambda and in a list comprehension gives what it gives outside them, as in DuckDB: true if the list holds
  the value, false if the list is empty or NULL, NULL if the value is NULL or the list holds a NULL, and false
  otherwise. `x in tags` and `list_contains(tags, x)` differ in two places: they give false where the value is not NULL
  and the list holds a NULL and not the value, and NULL where the list is NULL. A query, an `unnest` and an aggregate
  still stop a lambda, as [limits.md](limits.md#a-lambda) says.

```text
input   [{"id":"a","tags":["web","api"]},{"id":"b","tags":[]},{"id":"c","tags":null}]
query   select id, list_filter(tags, lambda x: x = any(tags)) as k from stdin order by id
DuckDB  Binder Error: subqueries in lambda expressions are not supported
quern   [{"id":"a","k":["web","api"]},{"id":"b","k":[]},{"id":"c","k":null}]

input   [{"id":"a","steps":[{"n":"s1","tags":["web"]},{"n":"s2","tags":["api",null]}]},{"id":"b","steps":[]}]
query   select id, [s.n for s in steps if 'web' = any(s.tags)] as k from stdin order by id
DuckDB  Binder Error: subqueries in lambda expressions are not supported
quern   [{"id":"a","k":["s1"]},{"id":"b","k":[]}]
query   select id, list_transform(steps, lambda s: 'zz' = any(s.tags)) as k from stdin order by id
DuckDB  Binder Error: subqueries in lambda expressions are not supported
quern   [{"id":"a","k":[false,null]},{"id":"b","k":[]}]
```

## D-052 A field of the element of a lambda can be read in `HAVING`

- Kind: add
- Date: 2026-12-31
- Reason: DuckDB reads `x.n` after `lambda x:` as a field of the element in the select list, in `ORDER BY`, in a key of
  `GROUP BY`, inside an aggregate and in `FILTER`. In `HAVING` it seems to read a column `n`, which the query does not
  group by, and stops. The same lambda should mean the same in every clause.
- quern reads the field of the element in `HAVING` too, in a lambda and in a list comprehension, also where `HAVING`
  reads an item with such a lambda by its alias. DuckDB runs the query if it is written `(x).n`. Where the query has a
  column or a table `x`, `x.n` is an error in quern, as [D-055](#d-055-a-parameter-of-a-lambda-with-the-name-of-a-column-is-an-error-before-a-dot)
  says.

```text
input   [{"id":"a","labels":[{"name":"bug","n":2},{"name":"ui","n":1}]},{"id":"b","labels":[{"name":"doc","n":1}]},{"id":"c","labels":[]}]
query   select count(*) as c from stdin group by labels having len(list_filter(labels, lambda x: x.n > 1)) > 0
DuckDB  Binder Error: column "n" must appear in the GROUP BY clause or be used in an aggregate function
quern   [{"c":1}]
query   select len(list_filter(labels, lambda x: x.n > 1)) as k from stdin group by labels having k > 0
DuckDB  Binder Error: column "n" must appear in the GROUP BY clause or be used in an aggregate function
quern   [{"k":1}]
```

## D-053 `strftime` with the format first is an error for a `TIMESTAMPTZ`

- Kind: stop
- Date: 2026-12-31
- Reason: DuckDB takes the time and the format in either order. With the time first, it writes a `TIMESTAMPTZ` in the
  time zone of the query, and with the format first, in UTC: the order of the two changes the time in the text, and
  nothing says so. No one swaps them to get UTC, and the one way to correct it is to write the time first.
- `strftime(format, time)` is an error for a `TIMESTAMPTZ`, also with a format of a column, which DuckDB refuses there.
  The hint writes the time first. For a `DATE` and a `TIMESTAMP`, the two orders give the same text, as in DuckDB. A call
  whose time or format the query makes NULL before any row is read is NULL, as in DuckDB. A time in UTC comes from
  `TZ=UTC`.

```text
input   [{"t":"2026-12-16T00:30:00Z"}]
query   select strftime('%Y-%m-%d %H:%M', t) as day from stdin
DuckDB  [{"day":"2026-12-16 00:30"}]
quern   error sql-syntax
query   select strftime(t, '%Y-%m-%d %H:%M') as day from stdin
DuckDB  [{"day":"2026-12-16 09:30"}]
quern   [{"day":"2026-12-16 09:30"}]
```

## D-054 `date_trunc` gives the first instant of the unit, and `date_diff` counts those

- Kind: change
- Date: 2026-12-31, and 2027-01-01 for a date and a time without an offset beside a `TIMESTAMPTZ`
- Reason: the start of a unit cannot come after a time in it, and two times of one unit cannot have two starts: a
  query that groups by the start then has two rows for one unit. A wrong answer that nothing reports comes before the
  answer of DuckDB. DuckDB cuts a `TIMESTAMPTZ` field by field, by what the clocks show, and the clocks do not show
  every time once: where they change, its start can be after the time, as that of a day in the table below, or
  another one than a second time of the same unit gets, as that of the century. It depends on the values, so no error
  can stop it before a row is read. One rule for every unit and every time zone is shorter than a list of the places
  where DuckDB is right. A date names a unit too, a day, and as a time it is the start of that day: else
  `date_trunc('day', t) = '2026-10-25'` is false for every time of that day. A time without an offset is read by the
  same rule, of which a date is the case of a midnight: else a date and its midnight as a time,
  `timestamp '2026-10-25 00:00:00'`, are two instants, and where the clocks skip a time, it is read after times that
  they show later: `'2026-03-08 02:30'` after 03:15 in `America/New_York`.
- `date_trunc` and `datetrunc` give the first instant of the unit that the time is in. It is never after the time, and
  every time of the unit has the same one.
  - A day and a longer unit are a part of the calendar. One starts at the first instant at which the clocks of the
    time zone show a day of it: at its midnight, at the first of the two where the clocks go back to midnight, or at
    the change of the clocks that skips its midnight.
  - A minute and an hour are what the clocks show with one offset. Where the clocks go back and show an hour again,
    that is a second hour, which starts at the change. So does the rest of an hour after a change by a part of it, as
    by half an hour in `Australia/Lord_Howe`. A second and the shorter units are the same in every time zone.
  - A decade, a century and a millennium start with a year that 10, 100 or 1000 divides. That is also so before the
    year 1, where 1 BC counts as the year 0, and for a `DATE` and a `TIMESTAMP`: 44 BC is in the decade from 51 BC.
    DuckDB cuts the year towards the year 1 there, which is after the time: to 41 BC for a `DATE` and to 40 BC for a
    `TIMESTAMPTZ`.
  - The era of a `TIMESTAMPTZ` starts with the year 1. The era before it has no first instant, and its start is
    `-infinity`. DuckDB gives the first day of 1 BC for a time after the year 1, and the first day of the year 1 for a
    time before it.
- `date_diff` and `datediff` count those starts: how many units start after the unit of the first time, up to the unit
  of the second. The count is 0 for two times with the same start, and for no others. DuckDB measures from its own
  start of the one to that of the other, by what the clocks show, so it is one off where a unit starts at a change.
  `'week'` stays what it is in DuckDB, 7 days and no week of the calendar, and so does `'yearweek'` of a `DATE` and a
  `TIMESTAMP`: only `'yearweek'` of a `TIMESTAMPTZ` counts the Mondays. The quarters, the decades, the centuries and
  the millennia of a `DATE` and a `TIMESTAMP` before the year 1 are counted in this way too.
- The results are those of DuckDB where the clocks do not change, if the year is 1 or later and the unit is not the
  era, and mostly where they do: a day of 23 hours is one day in both. They differ in these places. The times are in
  UTC.

  | The clocks | For example | Call | DuckDB | quern |
  |---|---|---|---|---|
  | go back by an hour, in most time zones with summer time | `America/New_York`, 2026-11-01 | `date_trunc('hour', '05:30')` | 06:00, after the time | 05:00 |
  | | | `date_diff('hour', '05:30', '06:30')` | 0 | 1 |
  | go back to midnight, each year in `Atlantic/Azores` and `America/Havana` | `Atlantic/Azores`, 2026-10-25 | `date_trunc('day', '00:30')` | 01:00, after the time | 00:00 |
  | | `America/Havana`, 2015-11-01 | `date_trunc('month', '2015-11-15 12:00')` | 2015-11-01 05:00 | 2015-11-01 04:00 |
  | go forward from midnight, each year in `Africa/Cairo` | `Africa/Cairo`, 2026-04-24 | `date_diff('day', '2026-04-24 12:00', '2026-04-25 12:00')` | 0 | 1 |
  | | `America/Lima`, 1990-01-01 | `date_trunc('century', '1990-06-15 12:00')` | 1900-01-01 06:08:36, an hour after the start that a time in 1995 gets | 1900-01-01 05:08:36 |
  | go forward over midnight | `America/Montreal`, 1919-03-31 | `date_trunc('day', '04:45')` | 05:00, after the time | 04:30 |
  | change by half an hour | `Australia/Lord_Howe`, 2026-04-04 | `date_trunc('hour', '15:15')` | 14:00, in the hour before | 15:00 |
  | | | `date_diff('hour', '2026-01-01 00:00', '2027-01-01 00:00')` | 8760 | 8761 |
  | go back by 18 minutes and 59 seconds, from the time of the sun to that of the zone | `Asia/Tokyo`, 1888-01-01 | `date_diff('minute', '1887-12-31 14:59:30', '1887-12-31 15:00:30')` | 0 | 1 |
  | | | `date_diff('hour', '1887-12-31 14:30', '1887-12-31 15:30')` | 1 | 2 |
  | | | `date_diff('minute', date_trunc('millennium', date '1999-12-31'), to_timestamp(-1))` | 510170957 | 510170958 |

  The clocks also changed by minutes and seconds when a place went from the time of the sun to that of a zone, mostly
  before 1925, as in the last rows, and the first hour and the first minute after such a change start at it. The counts
  of the hours and of the minutes from a time before it to one after it are then one more than in DuckDB, or one less:
  DuckDB divides the time between its two starts by an hour or a minute, and drops the part of one that the change
  leaves over. Both count the seconds and the days alike there.
- A date or a time without an offset that becomes a `TIMESTAMPTZ` is the first instant at which the clocks of the time
  zone show it or a later time. Where they show it twice, that is the earlier of the two instants, and where they skip
  it, the change of the clocks that skips it. A date is its midnight, so it is the first instant of its day, the start
  that `date_trunc('day', …)` gives it, and a day that the clocks never show is the first instant of the next day that
  they do, as in DuckDB. That is so for a `DATE`, a `TIMESTAMP` and a text, beside a `TIMESTAMPTZ` and in a cast:
  `t >= '2026-10-25'`, `date_trunc('day', t) = '2026-10-25'`, `date_trunc('month', t) = d`, `t >= '2026-11-01 01:30'`,
  `'2026-10-25'::timestamptz`, `timestamp '2026-11-01 01:30'::timestamptz`. So is a time in a named time zone that
  `strptime` reads with `%Z`. Then `date_trunc('day', t)` equals its day as a date, as a text, as a `TIMESTAMP` and as
  `date_trunc('day', d)` of a `DATE`, on every day. DuckDB takes the later of two instants, and moves a time that the
  clocks skip ahead by the gap. The results differ in these places. The times are in UTC.

  | The clocks | For example | Call | DuckDB | quern |
  |---|---|---|---|---|
  | go back to midnight | `Atlantic/Azores`, 2026-10-25 | `'2026-10-25'::timestamptz` | 01:00, the second midnight | 00:00 |
  | | | `timestamp '2026-10-25 00:00:00'::timestamptz` | 01:00 | 00:00 |
  | | | `date_trunc('day', t) = '2026-10-25'`, for a `t` at 00:30 | false | true |
  | | | `date_trunc('day', t) = timestamp '2026-10-25 00:00:00'`, for a `t` at 00:30 | false | true |
  | | | `t >= '2026-10-25'`, for a `t` at 00:30 | false | true |
  | | `America/Havana`, 2015-11-01 | `date_trunc('month', t) = '2015-11-01'`, for a `t` at 04:30 | false | true |
  | go back a minute after midnight | `America/Goose_Bay`, 2006-10-29 | `'2006-10-29'::date::timestamptz` | 04:00, the second midnight | 03:00 |
  | go forward over midnight | `America/Montreal`, 1919-03-31 | `'1919-03-31'::timestamptz` | 05:00, at which the clocks show 01:00 | 04:30 |
  | go back by an hour | `America/New_York`, 2026-11-01 | `'2026-11-01 01:30'::timestamptz` | 06:30, the second 01:30 | 05:30 |
  | | | `t >= '2026-11-01 01:30'`, for a `t` at 06:00 | false | true |
  | | | `strptime('2026-11-01 01:30 America/New_York', '%Y-%m-%d %H:%M %Z')` | 06:30 | 05:30 |
  | go forward by an hour | `America/New_York`, 2026-03-08 | `'2026-03-08 02:30'::timestamptz` | 07:30, at which the clocks show 03:30 | 07:00, at which they show 03:00 |
  | | | `t >= '2026-03-08 02:30'`, for a `t` at 07:15 | false | true |

In the time zone `America/New_York`, whose clocks go back from 02:00 to 01:00 on 2026-11-01:

```text
input   [{"t":"2026-11-01T05:30:00Z"},{"t":"2026-11-01T06:30:00Z"}]
query   select t, date_trunc('hour', t) as h from stdin
DuckDB  [{"t":"2026-11-01 01:30:00-04","h":"2026-11-01 01:00:00-05"},{"t":"2026-11-01 01:30:00-05","h":"2026-11-01 01:00:00-05"}]
quern   [{"t":"2026-11-01T05:30:00Z","h":"2026-11-01T01:00:00-04:00"},{"t":"2026-11-01T06:30:00Z","h":"2026-11-01T01:00:00-05:00"}]
```

In the time zone `Atlantic/Azores`, whose clocks go back from 01:00 to midnight on 2026-10-25:

```text
input   [{"t":"2026-10-25T00:30:00Z"},{"t":"2026-10-25T12:00:00Z"}]
query   select t, date_trunc('day', t) as d from stdin
DuckDB  [{"t":"2026-10-25 00:30:00+00","d":"2026-10-25 00:00:00-01"},{"t":"2026-10-25 11:00:00-01","d":"2026-10-25 00:00:00-01"}]
quern   [{"t":"2026-10-25T00:30:00Z","d":"2026-10-25T00:00:00Z"},{"t":"2026-10-25T12:00:00Z","d":"2026-10-25T00:00:00Z"}]
```

In the same time zone, the date is the start of that day too, and so is its midnight as a time:

```text
input   [{"t":"2026-10-25T00:30:00Z","d":"2026-10-25"},{"t":"2026-10-25T12:00:00Z","d":"2026-10-25"}]
query   select t, date_trunc('day', t) = '2026-10-25' as text, t >= d as since from stdin
DuckDB  [{"t":"2026-10-25 00:30:00+00","text":false,"since":false},{"t":"2026-10-25 11:00:00-01","text":true,"since":true}]
quern   [{"t":"2026-10-25T00:30:00Z","text":true,"since":true},{"t":"2026-10-25T12:00:00Z","text":true,"since":true}]
query   select t, date_trunc('day', t) = timestamp '2026-10-25 00:00:00' as stamp, date_trunc('day', t) = date_trunc('day', d) as trunc from stdin
DuckDB  [{"t":"2026-10-25 00:30:00+00","stamp":false,"trunc":true},{"t":"2026-10-25 11:00:00-01","stamp":true,"trunc":true}]
quern   [{"t":"2026-10-25T00:30:00Z","stamp":true,"trunc":true},{"t":"2026-10-25T12:00:00Z","stamp":true,"trunc":true}]
```

In the time zone `America/New_York`, the clocks show 01:30 twice on 2026-11-01, and skip 02:30 on 2026-03-08:

```text
input   [{"t":"2026-11-01T05:30:00Z"},{"t":"2026-11-01T06:00:00Z"},{"t":"2026-11-01T06:30:00Z"}]
query   select t, t >= '2026-11-01 01:30' as since, '2026-11-01 01:30'::timestamptz as s from stdin
DuckDB  [{"t":"2026-11-01 01:30:00-04","since":false,"s":"2026-11-01 01:30:00-05"},{"t":"2026-11-01 01:00:00-05","since":false,"s":"2026-11-01 01:30:00-05"},{"t":"2026-11-01 01:30:00-05","since":true,"s":"2026-11-01 01:30:00-05"}]
quern   [{"t":"2026-11-01T05:30:00Z","since":true,"s":"2026-11-01T01:30:00-04:00"},{"t":"2026-11-01T06:00:00Z","since":true,"s":"2026-11-01T01:30:00-04:00"},{"t":"2026-11-01T06:30:00Z","since":true,"s":"2026-11-01T01:30:00-04:00"}]

input   [{"t":"2026-03-08T06:30:00Z"},{"t":"2026-03-08T07:15:00Z"}]
query   select t, t >= '2026-03-08 02:30' as since, '2026-03-08 02:30'::timestamptz as s from stdin
DuckDB  [{"t":"2026-03-08 01:30:00-05","since":false,"s":"2026-03-08 03:30:00-04"},{"t":"2026-03-08 03:15:00-04","since":false,"s":"2026-03-08 03:30:00-04"}]
quern   [{"t":"2026-03-08T06:30:00Z","since":false,"s":"2026-03-08T03:00:00-04:00"},{"t":"2026-03-08T07:15:00Z","since":true,"s":"2026-03-08T03:00:00-04:00"}]
```

## D-055 A parameter of a lambda with the name of a column is an error before a dot

- Kind: stop
- Date: 2026-12-31
- Reason: after `lambda x:`, DuckDB reads `x.k` as the field `k` of a column `x` in the select list, `GROUP BY`,
  `HAVING`, `ORDER BY` and an aggregate, and as the field of the element in `WHERE` and in an unnest of `FROM`. The
  same lambda gives other values in another clause, and nothing says so: the rows of an unnest that a warning tells
  to move to `FROM` change their values there. No one gives a parameter the name of a column to read the column, and
  the one way to correct it is another name for the parameter.
- `x.k` is an error in every clause where `x` is a parameter of a lambda, or the name after `for` in a list
  comprehension, and also a column or a table of the query: a column of the input, of a query in `from` or of an
  unnest of `from`, or a table, also with an alias, as `from stdin as x`. The hint gives the parameter a new name in
  every lambda of the query that gives it, so that the lambda reads the element. Inside an aggregate in the lambda,
  which cannot read the element, `x.k` keeps its name in the hint, and reads the column, as in DuckDB.
- `(x).k`, `x` alone, and `x.k` where `x` is no column or table of the query read the element, as in DuckDB. So
  does `x.k` where `x` is a column of a query around the query with the lambda: DuckDB reads the element there in
  every clause. Over an input without rows, whose columns are unknown, only a table and an unnest count.

```text
input   [{"id":1,"x":{"k":"col"},"s":[{"k":"a"},{"k":"b"}]},{"id":2,"x":{"k":"col2"},"s":[{"k":"c"}]}]
query   select id, list_transform(s, lambda x: x.k) as r from stdin order by id
DuckDB  [{"id":1,"r":["col","col"]},{"id":2,"r":["col2"]}]
quern   error sql-syntax
query   select id, u from stdin, unnest(list_transform(s, lambda x: x.k)) as t(u) order by id, u
DuckDB  [{"id":1,"u":"a"},{"id":1,"u":"b"},{"id":2,"u":"c"}]
quern   error sql-syntax
query   select id, list_transform(s, lambda x1: x1.k) as r from stdin order by id
DuckDB  [{"id":1,"r":["a","b"]},{"id":2,"r":["c"]}]
quern   [{"id":1,"r":["a","b"]},{"id":2,"r":["c"]}]

input   [{"x":{"a":1},"tags":["web","api"]},{"x":{"a":2},"tags":["db"]}]
query   select list_transform(any_value(tags), lambda x: max(x.a)) as k from stdin
DuckDB  [{"k":[2,2]}]
quern   error sql-syntax
query   select list_transform(any_value(tags), lambda x1: max(x.a)) as k from stdin
DuckDB  [{"k":[2,2]}]
quern   [{"k":[2,2]}]
```

## D-056 An aggregate with a lambda in it runs inside another lambda

- Kind: add
- Date: 2026-12-31
- Reason: DuckDB runs an aggregate in the body of a lambda, as `lambda x: count(*)`: it computes the aggregate over the
  rows of the group, and the lambda reads its value for each element. Where that aggregate has a lambda or a list
  comprehension in it, DuckDB stops with an internal error. That is a defect and no rule of SQL: a stop there would
  follow no rule that quern could explain, and the query has one natural answer.
- quern computes the aggregate over the rows of the group first, as outside a lambda, and the body reads its value. So
  the query gives what DuckDB gives if the aggregate is computed in a query in `from`, as in the last example.
- It applies to a lambda and a list comprehension around the aggregate, and to either of them in its argument, in its
  `FILTER` or in its `ORDER BY`, whatever names the two give their elements. It applies in the select list, in
  `HAVING` and in `ORDER BY`, with and without `GROUP BY`, and where the body reads the aggregate by the alias of an
  item. DuckDB stops in all of these (measured).
- Where the aggregate has no lambda in it, as `lambda x: max(len(tags))`, and where it stands in the list that the
  lambda reads, as `list_filter(list(len([y for y in tags])), lambda x: x > 1)`, DuckDB runs the query, and quern gives
  its result. An aggregate that reads the element, as `lambda x: sum(len(x))`, is an error in both.

```text
input   [{"g":"a","tags":["web","api"]},{"g":"a","tags":["db"]},{"g":"b","tags":[]}]
query   select list_filter(max(tags), lambda x: 10 != sum(len(list_filter(tags, lambda y: y = 'web')))) as k from stdin
DuckDB  INTERNAL Error: BoundReferenceExpression should not be used here yet!
quern   [{"k":["web","api"]}]
query   select g, [sum(len([y for y in tags])) for x in max(tags)] as k from stdin group by g order by g
DuckDB  INTERNAL Error: BoundReferenceExpression should not be used here yet!
quern   [{"g":"a","k":[3,3]},{"g":"b","k":[]}]
query   select g from stdin group by g having len([x for x in max(tags) if sum(len([y for y in tags])) > 1]) > 0
DuckDB  INTERNAL Error: BoundReferenceExpression should not be used here yet!
quern   [{"g":"a"}]
query   select sum(len([y for y in tags])) as n, [n for x in max(tags)] as k from stdin
DuckDB  INTERNAL Error: BoundReferenceExpression should not be used here yet!
quern   [{"n":3,"k":[3,3]}]
query   select g, [sum(len(tags)) for x in max(tags)] as k from stdin group by g order by g
DuckDB  [{"g":"a","k":[3,3]},{"g":"b","k":[]}]
quern   [{"g":"a","k":[3,3]},{"g":"b","k":[]}]
query   select g, [n for x in m] as k from (select g, max(tags) as m, sum(len([y for y in tags])) as n from stdin group by g) as t order by g
DuckDB  [{"g":"a","k":[3,3]},{"g":"b","k":[]}]
quern   [{"g":"a","k":[3,3]},{"g":"b","k":[]}]
```

## D-057 An arrow runs as the list of a lambda

- Kind: add
- Date: 2027-01-01
- Reason: DuckDB 2.0.1 reads `a -> b` as the older form of a lambda before it reads it as `json_extract(a, b)`. Where
  the list of `list_transform`, of `list_filter` or of a list comprehension is written with `->`, it takes the arrow
  for a lambda in the wrong place and stops with a Binder Error. That follows from how it reads the query, and no rule
  of SQL: the same list written with `json_extract` runs.
- quern gives what DuckDB gives for the list written with `json_extract`, as in the last example. So `->` means the
  same wherever it is written.
- It applies where the whole list is an `->`, also a chain of them and one in parentheses. DuckDB runs the query where
  the list ends with `->>`, which is no lambda, and where the `->` is inside another call, as
  `coalesce(meta->'$.tags[*]', …)`. An arrow in the body of the lambda runs in both.

```text
input   [{"id":1,"meta":{"tags":["a","b"]}},{"id":2,"meta":{"tags":[]}}]
query   select id, list_transform(meta->'$.tags[*]', lambda x: x->>'$') as k from stdin
DuckDB  Binder Error: failed to bind function, either: No function matches the given name and argument types: 'list_transform((meta -> '$.tags[*]'), (lambda x: (x ->> '$')))'. You might need to add explicit type casts.
quern   [{"id":1,"k":["a","b"]},{"id":2,"k":[]}]
query   select id, [x->>'$' for x in meta->'$.tags[*]'] as k from stdin
DuckDB  Binder Error: failed to bind function, either: No function matches the given name and argument types: 'list_apply((meta -> '$.tags[*]'), (lambda x: (x ->> '$')))'. You might need to add explicit type casts.
quern   [{"id":1,"k":["a","b"]},{"id":2,"k":[]}]
query   select id, list_transform(json_extract(meta, '$.tags[*]'), lambda x: x->>'$') as k from stdin
DuckDB  [{"id":1,"k":["a","b"]},{"id":2,"k":[]}]
quern   [{"id":1,"k":["a","b"]},{"id":2,"k":[]}]
```

## D-058 A pattern in quotes that is not valid stops the query wherever the call is

- Kind: stop
- Date: 2027-01-02
- Reason: a pattern that the query writes in quotes is a part of the query. DuckDB 2.0.1 compiles it as each operator
  of the plan starts, before it reads a row (`RegexInitLocalState`), so a pattern that is not valid stops the query
  also where no row computes the call, as in `where id < 0 and regexp_matches(t, '(')`. It does not start what its
  optimizer has taken out, and answers there. quern checks the pattern once, before any row, as it checks the other
  mistakes of the query. So the rule does not depend on where the call is, nor on what the optimizer of DuckDB
  removes, and a typing mistake in a pattern never gives an answer.
- It applies to `regexp_matches`, `regexp_extract` and `regexp_replace`, with a pattern in quotes and without the
  option `l`. DuckDB answers in places such as these, and quern stops with `sql-syntax`: below `LIMIT 0`; in a side of
  `and` or `or` that a side without a column decides, as `false and …`, `null and …` and `true or …`; beside
  conditions on one column that cannot all hold, as `id = 1 and id = 2`; in the lambda of a call that no row
  computes; in an item of a query in `FROM` that the outer query does not read; and in a query whose `WHERE` is
  `false`. Where both answer, the rows are the same.
- The first mistake that DuckDB finds is the one that stops: a letter of the options that the function does not have,
  then a group above 9, then the pattern. The stops of [D-030](#d-030-a-group-that-the-pattern-lacks-and-the-options-m-and-n-are-errors)
  come after them.
- A pattern that quern cannot run, with `\C` or with a group whose name is not in ASCII letters, stops with
  `unsupported-syntax` before any row in the same way ([limits.md](limits.md#what-quern-does-not-have)). DuckDB runs
  both.
- A pattern from the input is checked in each row that has it, as in DuckDB.

```text
input   [{"id":1,"t":"a(b"},{"id":2,"t":"xyz"}]
query   select id from stdin where regexp_matches(t, '(') limit 0
DuckDB  []
quern   error sql-syntax
query   select id from (select id, regexp_matches(t, '(') as m from stdin) as a
DuckDB  [{"id":1},{"id":2}]
quern   error sql-syntax
```
