// Package gen makes random inputs and SELECTs, runs them on quern and on DuckDB
// 2.0.1, and counts what became of them:
//
//	go run ./test/gen/run                              # 5,000 cases
//	go run ./test/gen/run -n 100000 -seed 7            # a long run: some minutes
//	go run ./test/gen/run -seed 7 -from 4711 -n 1      # one case again
//	go run ./test/gen/run -seed 7 -from 4711 -n 1 -print   # its input and SQL
//	go run ./test/gen/run -stops 5                     # and 5 that stop quern alone
//	go run ./test/gen/run -zone America/New_York       # in another time zone
//	go run ./test/gen/run -queries list.json           # the queries of a list
//
// The seed and the number of a case make it, as long as this package does not
// change. DuckDB and quern run in the time zone of -zone, which is oracle.Zone,
// Asia/Tokyo, if it is left out. TZ does not change it. A change to dates and
// times needs runs in UTC and America/New_York too: their days start at other
// instants, and the clocks of New York change in summer. The exit code is 1 if a case failed, and 2 if there was no answer. go run
// makes 1 of both; the program of go build does not. The tests of this package check
// the generator and not quern. Those with the build tag parity need DuckDB.
// scripts/parity.sh runs 5,000 cases of the seed 1, and so does CI.
//
// # What it counts
//
// Every case is in one of the classes that the constants of Class describe. "to
// fix" is what this package is for. A "mistake of the generator" is SQL that
// DuckDB refuses, and has to stay at 0: such a case tests nothing. So does
// "unsupported-syntax": the SQL is that of the stages that quern has.
//
// The program makes the first failures smaller and prints them in the form of
// testdata/parity, so that one can be pasted there. Give it a name. With -stops it
// also prints the SQL and the input of the first cases that stop in quern alone,
// one of each form first, as they were made.
//
// Two more checks need quern alone. Partition compares the three parts of a WHERE
// with the whole, which is known as ternary logic partitioning. Dropped compares
// the number in the warning rows-dropped-by-null with the query that the warning
// suggests.
//
// # Listed differences
//
// Where docs/duckdb-differences.md lets quern leave DuckDB, a node of the
// expression has a second form for DuckDB, which has the result of quern there.
// The id of the difference stands beside it:
//
//   - D-005, D-020, D-033, D-044, D-045, D-046, D-047: quern has to stop, and DuckDB
//     may run the query.
//   - D-009, D-010: a value below an empty list or object, and
//     `contains('text', z)` of a column of nulls, are the word null. So is a
//     function of a time, such as `date_trunc('day', z)`, of such a value, for
//     which DuckDB cannot choose a form of the function.
//   - D-013: a column that mixes types is read as text or as numbers with ->>, and
//     ORDER BY gets four keys. A null inside such a value becomes NULL, and a time
//     without an offset is in the zone of the query.
//   - D-015: the second of two keys that differ only in case has the name of DuckDB.
//   - D-021: `= any(user)` names the table of the column.
//   - D-022: coalesce of a date and a text converts the date.
//   - D-023: `from stdin.tasks` is a subquery with unnest.
//   - D-035: a number or a boolean is looked for among the elements of its own type,
//     and equals no element of another type.
//
// D-006, D-008 and D-027 are about how a value is printed, and package compare
// knows them.
//
// # A conversion that fails
//
// Some conditions hold a conversion that has no value: of a constant, as in
// `cast('zz' as date) is null`, or of a column of texts. Which rows DuckDB converts
// is up to its plan, so the generator does not say whether such a query stops. If
// both stop to convert, or neither does, the case is as any other. If only one
// stops, it is:
//
//   - a listed difference for D-029 (only DuckDB stops, and the query has an AND
//     in its WHERE) and for D-038 (only quern stops, and the value of an IN is an
//     element of its list after the conversion);
//   - "to fix" if only DuckDB stops in any other form. Nothing says that the
//     answer of quern is right there, and a quern that left a conversion out
//     would give one;
//   - "stops in quern alone" if only quern stops in any other form. That is no
//     failure: quern gave no wrong answer. The report counts these cases by the
//     form of the conversion.
//
// Partition and Dropped leave such a query out.
//
// # A list of queries
//
// With -queries, the program checks queries that someone wrote, by hand or with a
// script, instead of making cases, and counts them in the same classes. Use it
// rather than a test that calls oracle.Run for each query: it asks DuckDB up to a
// thousand queries in one process, as it does for the cases. 2,536 queries take
// some ten seconds, and three and a half minutes with oracle.Run for each.
//
// A list is a JSON array of objects, or one object after another, as `jq -c`
// writes them. An object has the keys of a case of testdata/parity, but for name,
// which may be left out:
//
//	{"input": "tasks.json", "sql": "select id from stdin where n = 1 order by id"}
//	{"input": [{"n": 1}], "sql": "select nope from stdin", "error": "column-not-found"}
//	{"input": [{"tags": ["a"]}], "sql": "select tags[0] from stdin", "error": "zero-index", "expect": "differs: D-005"}
//	{"input": {"tasks": [{"id": 1}]}, "sql": "select id from stdin.tasks", "expect": "differs: D-023",
//	 "duckdb": "select id from (select unnest(r) from (select unnest(tasks) as r from stdin)) as stdin"}
//
// input is the path of a file, from the directory of the list, or the JSON itself.
// expect is "same" if it is left out, or a listed difference. Then duckdb is the SQL
// that has quern's result in DuckDB, or error is the kind of quern's error. A list
// knows less of a query than this package knows of a case:
//
//   - It does not say whether a conversion fails. So either of the two may stop to
//     convert, as in a case that has one: a query at which quern alone stops is
//     "stops in quern alone", and one at which DuckDB alone stops is "to fix",
//     unless expect names D-038 or D-029.
//   - A query that DuckDB refuses needs error. Without it, the query is a mistake
//     of the list.
//   - The order of the rows counts if the query ends in an ORDER BY, but not among
//     rows with the same keys, which DuckDB puts in any order. A key that is no
//     column of the result (by its place, its alias, the same expression or a
//     name that * has) hides which rows those are, and the query is "to fix" with
//     a problem that says so.
//   - Partition and Dropped need the parts of a query, and do not run.
//
// The program prints the first queries that fail, and with -stops the first that
// stop in quern alone, as they are in the list and with their number in it, from
// 0 as in jq's .[n]. It does not make them smaller.
//
// # What it does not make
//
// A form is left out if DuckDB gives no answer to compare with:
//
//   - Input that DuckDB reads otherwise or not at all: only null or [] (D-001),
//     several arrays (D-016), an array that is cut off (D-017), a byte order mark
//     (D-018), a key twice (D-019), and two keys of a nested object that differ
//     only in case (D-015).
//   - Whole numbers of 2^64 or more (D-011).
//   - Text that DuckDB takes for a date and quern does not (D-014), such as
//     22-12-2026. Dates have the ISO form, or slashes, which are text for both.
//   - More than 2,048 rows, because DuckDB infers the types from one part at a time.
//   - An unquoted `user` without such a key (D-021).
//   - A column that mixes types: beside true and false, dates and times, a UUID, and
//     another such column; ordered by if it holds a list or an object; and numbers
//     that DuckDB prints in another way than the input, such as 1.50. No other SQL
//     has the result of quern there.
//   - A cast that fails, but for the conditions above. A cast without TRY is
//     there only if every value of the column has the type.
//   - A list or an object as a text (`tags::varchar`). No stage of docs/design.md
//     has the text that DuckDB makes of one.
//   - The order of rows that compare as equal. ORDER BY ends with the key id, which
//     is different in every row. LIMIT without ORDER BY is there only if DuckDB
//     keeps the order of the input.
//   - An alias of `= any(…)` that another item uses. DuckDB does not support it (D-041).
//   - What quern refuses on purpose although DuckDB runs it: `a = any(b) = any(c)`,
//     `limit 50%` and `epoch_ms` of a number.
//   - date_trunc of a DATE by a unit of the clock, such as 'hour' or 'epoch'.
//     DuckDB answers wrongly where it compares the result:
//     `date_trunc('hour', d) = timestamp '2026-12-16 00:00:00'` is false for the
//     date 2026-12-16.
//
// # A new stage
//
// The SQL is that of stage 1 of docs/design.md. For the next one, add rules with
// stage 2 to the lists operands, conditions, itemRules and the like, clauses to
// query, and raise the constant stage. A rule of a later stage is there already
// where the form was written before its stage: a minus in front of a column is a
// calculation of stage 4. TestNew_MakesEveryForm lists the forms that have to
// appear.
package gen
