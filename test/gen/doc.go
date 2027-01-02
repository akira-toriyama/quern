// Package gen makes random inputs and SELECTs, runs them on quern and on DuckDB
// 2.0.1, and counts what became of them:
//
//	go run ./test/gen/run                              # 5,000 cases
//	go run ./test/gen/run -n 100000 -seed 7            # a long run: some minutes
//	go run ./test/gen/run -seed 7 -from 4711 -n 1      # one case again
//	go run ./test/gen/run -seed 7 -from 4711 -n 1 -print   # its input and SQL
//	go run ./test/gen/run -print=sql | grep -c 'group by'  # the SQL alone, a line for each case
//	go run ./test/gen/run -stops 5                     # and 5 that stop quern alone
//	go run ./test/gen/run -rules | grep 'by twice'     # the cases of the rule twice
//	go run ./test/gen/run -zone America/New_York       # in another time zone
//	go run ./test/gen/run -queries list.json           # the queries of a list
//	go run ./test/gen/run -queries changed.json        # cases with another SQL
//	go run ./test/gen/run -queries list.json -zone UTC # in another time zone
//
// The seed and the number of a case make it, as long as this package does not
// change. -print=sql prints the SQL of quern alone, line n for the case n-1 after
// -from. A text of the SQL can hold a line break, and that SQL is a JSON string on
// its line; no other line starts with ". DuckDB and quern run in the time zone of -zone, which is oracle.Zone,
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
// DuckDB refuses where no listed difference lets it, and has to stay at 0: such
// a case tests nothing. So does "unsupported-syntax": the SQL is that of the
// stages that quern has.
//
// The program makes the first failures smaller and prints them in the form of
// testdata/parity, so that one can be pasted there. Give it a name. With -stops it
// also prints the SQL and the input of the first cases that stop in quern alone,
// one of each form first, as they were made.
//
// Three more checks need quern alone. Partition compares the three parts of a
// WHERE with the whole, which is known as ternary logic partitioning. Dropped
// compares the number in the warning rows-dropped-by-null with the query that the
// warning suggests, without LIMIT and OFFSET. Of a warning about the WHERE of a
// query in FROM or of WITH, it compares that query alone, after the queries of
// WITH that it may read: the WHERE around it can drop the rows that the warning
// counts. Unnested compares the number in the warning rows-dropped-by-unnest
// about the last unnest of FROM with the query that has LEFT JOIN … ON TRUE
// there, without LIMIT and OFFSET. They leave out the queries in which a row of
// the input does not count once for each element: of groups, of distinct rows,
// and with an unnest in the select list.
//
// # Listed differences
//
// Where docs/duckdb-differences.md lets quern leave DuckDB, a node of the
// expression has a second form for DuckDB, which has the result of quern there.
// The id of the difference stands beside it:
//
//   - D-005, D-020, D-033, D-034, D-044, D-045, D-046, D-047, D-053: quern has to
//     stop, and DuckDB may run the query. So it is with D-022 where a query reads
//     the coalesce of a date of the input and a text, as in
//     `coalesce(day, '-') > '2026-01-1'`: a mistake that spoil makes.
//   - D-009, D-010: a value below an empty list or object is the word null. A
//     function of a time of such a value or of a column of nulls, for which
//     DuckDB cannot choose a form of the function, is a NULL of the type that
//     every form gives and that quern gives it: `cast(null as bigint)` for
//     `year(z)`. So is `contains('text', z)`, a BOOLEAN. `date_trunc('day', z)`,
//     whose forms give two types, is the word null. Of an aggregate, the form is
//     the max of that, as `max(null)`, so that the query keeps its one row
//     without GROUP BY. The median of a NULL that holds such a word null is its
//     max: quern has it as that NULL, as its min, and DuckDB has the median of
//     the word null as a DOUBLE. epoch_ms is made of a column of nulls alone,
//     where it is a TIMESTAMP in both. An unnest of FROM of such a value is
//     `unnest([])`, and an unnest of a list that is empty in every row makes its
//     elements NULLs with list_transform, which DuckDB reads as JSON.
//   - D-013: a column that mixes types is read as text or as numbers with ->>, and
//     ORDER BY gets four keys. A null inside such a value becomes NULL, and a time
//     without an offset is in the zone of the query. min and max of such a column
//     are arg_min and arg_max by a struct of the four keys, and so is the second
//     argument of arg_max and its kind. An ORDER BY inside an aggregate gets the
//     four keys too.
//   - D-015: the second of two keys that differ only in case has the name of DuckDB.
//   - D-021: `= any(user)`, `x in user` and an unnest of FROM of user name the
//     table of the column.
//   - D-022: coalesce of a date and a text converts the date. It is an item of
//     the select list that goes in last (shown), where the query prints it and
//     reads it nowhere: not in a query with DISTINCT, ORDER BY ALL or groups, and
//     under no alias that another part reads. For a list of dates, the item is
//     `list_transform(days, lambda x: coalesce(x, '-'))`. An operand of the
//     grammar makes a text of the date first, `coalesce(day::varchar, '-')`,
//     which is one in both.
//   - D-023: `from stdin.tasks` is a subquery with unnest.
//   - D-024: a json_each of FROM is a query for DuckDB, `lateral (select key, …
//     as value, type from json_each(x))`, which gives the column value the type
//     that it has in quern. If an object that it opens lacks a key that another
//     has, the query leaves out the keys that are null, as quern has no row for a
//     key that the object lacks and DuckDB has one with a null.
//   - D-035: a number or a boolean is looked for among the elements of its own type,
//     and equals no element of another type.
//   - D-042: avg of a DECIMAL with GROUP BY, DISTINCT, ORDER BY or FILTER, and
//     of a DOUBLE with GROUP BY, DISTINCT or ORDER BY, is
//     `cast(sum(x) as double) / count(x)`, with the same DISTINCT and FILTER, and
//     the ORDER BY in the sum. The last digit of DuckDB's average can differ
//     there. The ORDER BY makes DuckDB add the values in the order that quern
//     adds them in, on which the last digit of a sum of DOUBLEs depends. Of a
//     DOUBLE with FILTER alone, DuckDB's avg is that of quern: a value that reads
//     no column counts once for each row, which the sum with FILTER does not.
//     The avg of whole numbers has the same form where the input holds a whole
//     number of more than 53 bits: DuckDB divides the sum in the long double of
//     the machine, and its last digit on x86-64 is not that on arm64.
//   - D-054: `date_trunc('era', t)` of a TIMESTAMPTZ is DuckDB's start and a year,
//     which is the first instant of the year 1. The other starts of D-054, its
//     counts of date_diff, and its instants of a date or a time without an offset,
//     have no second form: they leave DuckDB around a change of the clocks and
//     before the year 1, where no time of the generator is in Asia/Tokyo, in UTC
//     and in America/New_York. Two starts are before these zones had the clocks
//     of today: that of the era, and that of the millennium of a time before
//     2000, in the year 1000. So no date_diff of TIMESTAMPTZs counts the hours or
//     the minutes from one of them or to it, also by an alias or a column of a
//     query in FROM: the count over the change from the time of the sun is one
//     off DuckDB's (measured on 2027-01-01). In a zone whose clocks change by a
//     part of an hour, such as Australia/Lord_Howe, date_diff by the hour over
//     such a change is one more than in DuckDB, and the report has it as "to fix".
//
// D-006, D-008 and D-027 are about how a value is printed, and package compare
// knows them.
//
// D-056 has no second form. DuckDB 2.0.1 refuses an aggregate with a lambda or a
// list comprehension in it in the body of another one, with an internal error,
// and the SQL that has the result of quern there is another query: one that
// computes the aggregate in a query in FROM. So such a case is a listed
// difference if DuckDB refuses it with that error and quern runs it, or stops
// at a conversion that fails, and "to fix" if quern does anything else. Nothing
// says that the rows of quern are right there. The cases of testdata/parity
// compare them with the query in FROM, and Partition, Dropped and Unnested run
// as on any other case. The report counts the case as "listed as D-056".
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
//     in its WHERE or its HAVING, also one that HAVING reads by the alias of an
//     item, or one below an OR in a side of HAVING that reads keys alone, which
//     quern tests on the rows, or a HAVING that reads keys beside a WHERE,
//     or a side of HAVING beside a WHERE that reads keys and holds the
//     conversion, or the conversion in the WHERE of a query in FROM or of WITH
//     beside a side of a query around it, as "Queries in a query" says),
//     for D-038 (only quern stops, and the value of an IN is an element of its
//     list after the conversion), for D-009 (only quern stops, and the query reads
//     a place that no row has, which DuckDB is given as the word null, as
//     unnest([]) or as NULLs: DuckDB decides a condition on such a value before it
//     reads a row, and computes less than quern, which reads the place in each
//     row, as DuckDB does with the SQL of quern, at which it stops too) and for
//     D-049 (only DuckDB stops, and the value
//     of an IN with the conversion in its list is null in every row, in an
//     aggregate or a key, also beside an AND, or the conversion is in a side of an AND at the top of
//     WHERE that reads no column of the last unnest of FROM, or in a side of
//     HAVING that reads other keys alone in a query that groups by an unnest of
//     the select list, or in the select list of a query in FROM or of WITH that
//     DuckDB may compute for rows or columns that the outer query does not need,
//     as "Queries in a query" says, or in the WHERE of a query inside an item of
//     the select list of a query in FROM or of WITH before a later item that holds
//     a query inside too, or in the WHERE of a query inside an
//     expression beside a side of an OR or an AND that reads no column, which
//     quern takes out before it computes the query, or twice in the select list
//     and ORDER BY, also by the alias of an item). A column of an unnest that
//     DuckDB is given as unnest([]) counts as none there, and so does a field or
//     an element of a column whose elements DuckDB is given as NULLs: DuckDB
//     knows that it is NULL. Beside the first one with no outer join, after the
//     last unnest that DuckDB is given as it is, a side of HAVING that reads keys
//     alone is D-009 or D-010, whichever gives DuckDB unnest([]): DuckDB computes
//     the side before it, and refuses the SQL of quern (min and max of a field or
//     an element of the column of an unnest that DuckDB is given as unnest([])
//     count as no aggregate there: DuckDB computes them as NULL). So is a
//     conversion beside a place in a column of nulls outside WHERE of a query with
//     groups, DISTINCT, ORDER BY or LIMIT, where FROM ends in outer joins of
//     unnests that DuckDB is given as unnest([]), after one that it is given as it
//     is, and no unnest follows a comma: DuckDB computes the conversion there, and
//     beside such a place elsewhere it does not. So is a list after IN
//     with the conversion whose value is null in every row, in a query that holds
//     a query inside an expression that DuckDB is given as unnest([]) and that
//     reads no column of the row, where a field of the column of an unnest of
//     FROM that DuckDB is given as unnest([]), or of a column of nulls, and a
//     place below such a field, are none: DuckDB computes the list
//     there, and not with the SQL of quern, whose query reads the row. So is a side of an AND at the
//     top of WHERE with the conversion that reads no column but such a query:
//     DuckDB computes it once, also where no row reaches the WHERE, as beside an
//     unnest of FROM that makes none. A side of HAVING is one of an AND at its top,
//     or `not b` of `not (a or b)`, which DuckDB writes as `not a and not b`
//     where no conversion that fails is in a or b outside the keys, or a side of
//     b in `a or b` whose a is a constant with no conversion that fails, which
//     DuckDB computes first, and takes the OR for b if a is FALSE or NULL. A query of
//     WITH that no query reads holds no listed stop and no listed difference:
//     neither program computes it;
//   - "to fix" if only DuckDB stops in any other form. Nothing says that the
//     answer of quern is right there, and a quern that left a conversion out
//     would give one;
//   - "stops in quern alone" if only quern stops in any other form. That is no
//     failure: quern gave no wrong answer. The report counts these cases by the
//     form of the conversion.
//
// Partition and Dropped leave such a query out.
//
// The report counts the listed differences of such cases by their ids, as
// "listed as D-029". With -rules, it counts them by the rule that found the id
// too, as "listed as D-029 by innerAnd", and prints every such case at the end,
// in the order of their numbers: the rule, which of the two stopped, the form of
// the conversion as Failing names it, the SQL, the SQL for DuckDB if it is
// another, and the input. The rules are the names in the comment of listedStop.
// A case that DuckDB refuses (D-056) is counted and printed with them, by the
// rule in the comment of listedRefusal: its line ends in "DuckDB refuses the
// query", and in "DuckDB refuses the query, and quern stops: " and the form of
// the conversion if quern stops to convert.
//
//	case 251 of seed 1: listed as D-029 by andText, DuckDB alone stops: of a column
//	  sql    from stdin … where exists (…) and 'say "hi"' = any(value) …
//	  duckdb from stdin … where exists (select * from unnest([]) …) and …
//	  input  [{"id":1,…}]
//
// A case at which only DuckDB stops and that no rule counts is "to fix", and is
// printed with the failures.
//
// # Groups
//
// Three queries in ten have groups: GROUP BY, or aggregates without it. WHERE
// reads the rows. The keys of GROUP BY are values and conditions that read a
// column, written as themselves, by the number of an item, by its alias or with
// ALL. Some keys are an AND or an OR, which HAVING can be, and which the select
// list and HAVING hold as a side of the other one. What follows GROUP BY reads the
// keys, some aggregates and the aliases, and an aggregate reads the rows. A few
// queries without keys group BY ALL items that are constants, which makes no
// group: they have a row for each row of the input. The values of a key or an aggregate are known only
// where they are those of a place, as of min(x); a cast takes TRY elsewhere.
// ORDER BY ends with every key, so that no two rows tie, and LIMIT comes only after
// it, or where there is one row. A query that ORDER BY ALL sorts is either DISTINCT,
// or has every key or the key id among its items. Some other queries have DISTINCT,
// and their ORDER BY ends with id: the single thread of the oracle gives the first
// row of each group of DuckDB, as quern does.
//
// The mistakes of stage 2 are a column that the query does not group by, a field
// or an element of one, also of a column of nulls (nc.owner), an aggregate in
// WHERE, an aggregate inside another, and the sum of texts. The mistakes of stage
// 1 go into WHERE there, where no other error comes before them.
//
// # Lists that are opened
//
// Some queries open a list, as stage 3 does. An unnest of FROM follows the input
// with a comma, CROSS JOIN, JOIN … ON TRUE or LEFT JOIN … ON TRUE, and sometimes
// LATERAL. It names its table and its column as u(elem), as elem, or not at all,
// which is unnest for both. A second one can open a list inside the elements of
// the first. Its column is a column of the rows, which every clause reads. An
// unnest of the select list opens a list after WHERE; two of them stand side by
// side. In a query with groups, the first item is an unnest that GROUP BY names,
// and HAVING and ORDER BY read its alias. The lists are places of the input, or a
// slice of one: a list that is empty or null in every row, one of objects, of
// lists, or of values that mix types. Slices, as `tags[2:3]` and `title[:-2]`,
// and `'web' in tags` are values and conditions anywhere.
//
// The rows of an opened list do not differ in the key id. ORDER BY then ends with
// id, the column of each unnest of FROM and the alias of each unnest of the select
// list. Where one of them sorts otherwise in DuckDB, or has no alias, the query
// has no ORDER BY and no LIMIT. After an unnest of FROM, DuckDB can make the
// rows in another order than quern: a left join puts the rows without an element
// last, and a WHERE that reads the input and the elements reorders them. So
// list, string_agg, first and last are ordered by the same keys there, arg_max,
// arg_min and any_value, and sum and avg of doubles, are left out, and a query
// with DISTINCT has no ORDER BY, which would order a row by the first of the rows
// that make it.
//
// The mistakes are an unnest of a value that is no list, in FROM or in the select
// list, an unnest in WHERE and one inside an aggregate. A mistake that DuckDB
// finds only in a row is not made beside an unnest, which can leave no row.
//
// A to-fix case with an unnest of FROM says so in the count: DuckDB can compute a
// conversion for a row that the unnest leaves out, and quern does not, in more
// forms than those that D-049 lists.
//
// # Objects that are opened
//
// A json_each of FROM is a table as an unnest there, with the same joins. It
// names its table and its three columns, as je(jk, jv, jt), only its table, or
// nothing, which leaves the names key, value and type: those only where no
// column of the input has one of them, and for one json_each of a query. It
// opens an object at a place of the input of the case, also inside the element of
// an unnest before it. Some inputs have a column for it, whose objects have keys
// that are data (keyedOf): each object has some of the keys, and the values
// under all of them are of one recipe. ORDER BY ends with the column key.
//
// The column value has the type that value.SharedType gives the types of the
// keys (sharedType), and the generator leaves out the objects for which DuckDB
// cannot be given a value of that type: keys that share only a mix, unless
// DuckDB writes the values inside a JSON as the input does (a boolean, a whole
// number, a text and a date), times of two kinds, which share the text of the
// input in quern, and a part that is a mix or empty in every row. DuckDB cannot
// tell a key that an object lacks from one that is null, so no object that a
// json_each opens has both (D-024 above). Shrink changes the input, and keeps
// that (eachFits): the query for DuckDB is written for the input that the case
// has then.
//
// The name of the table is also an item of the select list, which is the row as
// one value: `select stdin from stdin`. Package compare knows that quern prints
// it with the keys that the row has (D-006).
//
// # Queries in a query
//
// Some queries read a query instead of the input, as stage 3 lets them: one in
// parentheses in FROM, `from (select …) as t(a, b)`, with AS, without it, or
// without an alias, or a query of WITH, which can read another one. The names of
// such a query are those of the outer one, too, or stdin: `with stdin as (…)`,
// `(…) as stdin`, `stdin as t` inside and outside. Its select list is *, * EXCLUDE,
// or the key id and some columns, places and values under their names, under new
// ones or under the name of another column. A few of them have WHERE, DISTINCT,
// ORDER BY id with LIMIT and OFFSET, or a query in FROM themselves. The outer
// query is made as any other, over the columns of the inner one. Its rows are
// those of the inner query where the values of its columns are known, and else
// the column is no place, and its values are not known.
//
// A query inside an expression reads a list of the row: `exists (select 1 from
// unnest(tags) as e where …)`, and in the place of a value count(*), max, min,
// string_agg or the first element in an order, with LIMIT 1. Its WHERE reads the
// elements, the columns of the row, or both, and holds another such query
// sometimes. It names its table and its column as e, s(e) or not at all, which is
// unnest. quern runs such a query in WHERE, in the select list and in ORDER BY,
// but not in an aggregate, not beside an unnest of the select list, and in a query
// with groups only in WHERE, so the generator makes none there.
//
// A conversion that fails goes where neither DuckDB nor quern computes it, in one
// of four forms. Each is a node with the form in fails:
//
//   - a column that the outer query does not read, as `'web'::int as p`. A star of
//     the outer query leaves it out with EXCLUDE half the time.
//   - a row that the outer WHERE drops: a column `x::bigint` or `cast(x as date)`
//     of a text that is no number or date in some rows. The outer WHERE holds an
//     AND with a guard on the key, `id in (…)`, `id not in (…)` or `id <> …`,
//     that drops those rows, and the outer query reads the column.
//   - a query of WITH that no query reads.
//   - the select list of EXISTS.
//
// DuckDB may compute the select list of the inner query for rows or columns that
// the outer query does not need: beside an unnest of FROM, beside `= any(…)` or a
// query inside an expression in the outer WHERE, below DISTINCT, where a star of
// the outer query reads the column, and where the outer WHERE reads the column
// that the guard is for outside it. A stop of DuckDB alone is D-049 there (D-029
// for the last of these, whose WHERE has an AND). Beside an aggregate with
// DISTINCT and another aggregate, over no column, both compute the first column
// of the inner query, and a case stays one of those below. It does not where the
// two may differ there (distinctApart): with two aggregates with DISTINCT and no
// other, or with another form for DuckDB among the keys and the aggregates.
// planted says whether a case is one in which neither may compute it: the
// conversion is in one of the four forms, the query has no other conversion that
// fails, and the input is not nested. In such a case, a stop of either one is "to fix", whatever
// listedStop says, and the report counts the cases by the form and by which one
// stopped. The other cases are judged as any other with a conversion. A to-fix
// case with a query in FROM or of WITH says so in the count, and says where the
// conversion is if it is in a query in a query.
//
// Over input that is nested, DuckDB is given `from stdin.tasks` as a query with
// unnest (D-023), and computes the select list of a query over it before the
// outer WHERE. A conversion in the select list of an inner query is D-023 there
// when DuckDB alone stops, and such a case is not planted. An AND in an inner
// query with a WHERE, also in one in the FROM of another, counts for D-029 as
// one in the outer query does. So does the WHERE of an inner query with the
// conversion, without an AND, beside a side of the WHERE of a query around it,
// or of its HAVING that reads keys alone: DuckDB takes such a side into the
// inner query, also through the queries between the two, and tests it with the
// inner WHERE in its own order, as in
// `select id from (select id, ok from stdin where v::date > '2025-01-01') as t where ok::double = 1`.
// A side with `= any(…)`, with a query inside an expression or with a lambda
// stays where it is, and so does a side of HAVING in a query that groups by an
// unnest of the select list. No side comes into a query from above its LIMIT or
// OFFSET, or from above a select list or an ORDER BY with a query inside an
// expression. None goes on from a query with an unnest in its FROM or with a
// query inside an expression in its WHERE, and one that stands beside `= any(…)`
// in a WHERE goes on only if it is of that WHERE. An inner WHERE with both
// `= any(…)` and a query inside an expression is asked none. Both stop in those
// forms, so a stop of DuckDB alone is "to fix" there (sideIntoInner). A
// conversion in the WHERE of a query inside an expression whose unnest DuckDB is
// given as unnest([]) is D-009 or D-010, as the unnest is, when DuckDB alone
// stops: DuckDB computes that WHERE, although there is no element. Over a list
// that is empty in some rows alone, it does not compute it for those rows. A
// query of WITH that no query reads counts for none of these: neither computes it.
//
// # Lambdas and list comprehensions
//
// Some values and conditions pick from a list, as stage 3 lets them:
// `list_filter(l, lambda x: …)`, `list_transform(l, lambda x: …)` and
// `[… for x in l]`, with IF or without it, and some name the place of the element
// too, as `lambda x, i:` and `for x, i in`. A list is one that an unnest can open
// (a place of the input or a slice of one: of objects, of lists, of values that mix
// types, with a null element, or null or empty in every row), or what another one
// picks. A pick stands as a list, as its len, as an element of it, and in
// `= any(…)`, `list_contains` and IN. Its body reads the element, the fields and
// elements of it as places, its place, and half the time what the clause around
// it reads.
// One can stand inside another, whose element is y and its place j. A few write
// the element in capitals, a comma after it, or `for 'x' in`. They stand in every
// clause, also in a query in a query and in one with groups.
//
// The body holds no `= any(…)`, which DuckDB reads as a query and refuses in a
// lambda, no aggregate of the element, no query and no conversion that fails:
// which elements DuckDB computes it for is up to its plan. It does hold an
// aggregate with a pick in it, with any names, at which DuckDB 2.0.1 stops with
// an internal error (BoundReferenceExpression should not be used here yet!) and
// which quern runs (D-056): "Listed differences" says how such a case counts. It
// holds no aggregate whose form for DuckDB alone has a lambda (D-009, D-013 and
// D-035): DuckDB would stop at it in the same way, and the SQL of quern has no
// such aggregate. In HAVING, the
// element is written as (x): DuckDB 2.0.1 takes x.n there for a column n that the
// query does not group by, and refuses the query. For the same reason HAVING does
// not read the alias of an item with a pick. A list that is empty in every row is
// `list_transform(l, lambda e: null)` for DuckDB (D-009).
// A date of the element of a place is coalesced with a text as the text that
// `::varchar` makes of it, and one of a list that the query calculates as DuckDB
// does. The coalesce of D-022, without the `::varchar`, is in an item that shown
// adds.
//
// The other names of the functions, as filter, apply and array_transform, are
// left out: quern stops them as unsupported-syntax, and says which name to write.
//
// # A list of queries
//
// With -queries, the program checks queries that someone wrote, by hand or with a
// script, instead of making cases, and counts them in the same classes. Use it
// rather than a test that calls oracle.Run for each query: it asks DuckDB up to a
// thousand queries in one process, as it does for the cases. 2,536 queries take
// some ten seconds, and three and a half minutes with oracle.Run for each. -zone
// runs them in another time zone, as it runs the cases. The program finds DuckDB
// at the root of the repository that it was built from, so the program of go
// build runs in any directory, such as the one of the list.
//
// A list is a JSON array of objects, or one object after another, as `jq -c`
// writes them. An object has the keys of a case of testdata/parity, but for name,
// which may be left out, and for case ("A case with another SQL"):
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
//     "stops in quern alone", unless expect names D-009 or D-038, and one at
//     which DuckDB alone stops is "to fix", unless expect names D-009, D-010,
//     D-023, D-029 or D-049. These are the ids that "A conversion that fails"
//     lists for the cases.
//   - A query that DuckDB refuses needs error. Without it, the query is a mistake
//     of the list, unless expect names D-056 and DuckDB refuses it with the
//     internal error of that entry: then it is a listed difference if quern runs
//     it, with nothing to compare its rows with. With duckdb, the SQL that
//     computes the aggregate in a query in FROM, the rows are compared.
//   - The order of the rows counts if the query ends in an ORDER BY, but not among
//     rows with the same keys, which DuckDB puts in any order. A key that is no
//     column of the result (by its place, its alias, the same expression or a
//     name that * has) hides which rows those are, and the query is "to fix" with
//     a problem that says so.
//   - A LIMIT that cuts the rows with the same keys at the end of the result keeps
//     any of them in DuckDB, and so does an OFFSET at the start. A query whose
//     rows differ only there is "cut among the same keys": the two have as many
//     rows, the same keys in the same order, and the same rows with every other
//     keys. A LIMIT of more rows than the result has, and OFFSET 0, cut nothing.
//     Such a query fails no run, but a row of quern may still be wrong in a column
//     that is no key, so the program prints it with the failures. Rows that
//     differ anywhere else are "to fix", and so are those of a key that is no
//     column, with a problem that says that they may differ only there.
//   - Partition and Dropped need the parts of a query, and do not run.
//
// The program prints the first queries that fail or are cut among the same keys,
// and the first that stop in quern alone, one of each form first: ten of each,
// unless -shrink or -stops says how many. It prints them as they are in the list
// and with their number in it, from 0 as in jq's .[n]. It does not make them
// smaller. The problem of a query whose rows differ has only the rows that differ,
// as "only DuckDB" and "only quern". So where both answered, the program prints
// both whole results after the query, in the form of compare.TableText: a line
// for the columns, and one for each row, up to 50 of them, with how many more
// there are:
//
//	DuckDB answers 3 rows:
//	  ["id"]
//	  ["1"]
//	  ["3"]
//	  ["4"]
//	quern answers 3 rows:
//	  …
//
// # A case with another SQL
//
// A query of a list may name a case of the generator, by its seed and its number,
// to run the case with another SQL: to find the part of it that makes the
// difference. The case gives the input, so the query has no input:
//
//	{"case": "2/76897", "sql": "select val, id from (select due val, id from stdin) as t"}
//
// DuckDB is given the SQL of the case for DuckDB, which -print shows, with the
// changes that sql makes to the SQL of the case. So the form of a nested input
// (D-023) and the forms of the values (D-009, D-013 and the others) carry over. The
// program compares the texts by their parts between spaces and commas. A change may
// delete a part that DuckDB has in another form, with the text around it, and may
// add text next to one, but it may not change one: its form for DuckDB depends on
// what it is. Then the program stops and says which part it is, and the query
// needs duckdb, the SQL that DuckDB is given instead. What a change adds goes to
// DuckDB as it is, so a column that needs another form there makes the two answer
// differently, and an alias after stdin.tasks, which DuckDB has as `(…) as stdin`,
// makes DuckDB refuse the query. After each query of a case that it prints, the
// report prints the SQL that DuckDB was given if it differs. Read it before taking
// a difference for one of quern's: the program may pair the parts wrongly next to
// a * that DuckDB has as its columns one by one. The case says nothing of expect
// and error, which the query gives as any other does.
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
//   - `x = any(l)` outside an aggregate in a query that groups by unnest(l) of the
//     select list. DuckDB answers wrongly: it reads the list as
//     `(select unnest(l))`, takes that unnest for the key, and compares x with the
//     element of the group alone.
//   - `x = any(l)` where l holds an aggregate that reads no column in the form for
//     DuckDB, as count(*) or min(null), the form of min(date_trunc('epoch', nc))
//     for a column of nulls (D-010). DuckDB answers wrongly: the aggregate belongs
//     to the query `(select unnest(l))`, and so `3 = any(min(null))` gives a row
//     for each row of the input without GROUP BY.
//   - epoch_ns of a time that the query calculates, which can be outside its years:
//     date_trunc('millennium', date '1999-12-31') is in 1001.
//   - A field of a column that has the name of the place of the rows, if the rows
//     have a column of the name of the field. quern reads that column (D-023).
//   - list, string_agg, first and last with DISTINCT and without ORDER BY. DuckDB
//     takes the values in another order in each run. They are ordered by their
//     argument.
//   - sum and avg of a DOUBLE that reads no column where every key of GROUP BY
//     is a constant in the form for DuckDB alone, as `group by cast(null as
//     time)` for a key that reads a place of D-009. DuckDB adds such a value
//     once for each block of the rows there, as without GROUP BY, and quern,
//     whose key reads a column, once for each row (D-050).
//   - GROUP BY ALL beside a key that is a constant in the form for DuckDB, which
//     DuckDB does not group by, or beside an ORDER BY of a column that mixes types.
//     A lambda over a list that is a constant there is one too, as
//     `list_filter(null, lambda x: x.owner = 'a')`, unless its body reads the row.
//   - An alias inside `= any(…)` in HAVING, and a key that is an item there, which
//     DuckDB takes for an alias. DuckDB refuses both. Beside GROUP BY ALL, it
//     refuses any column in such a list outside an aggregate, also a key: it reads
//     the list in a subquery, and HAVING cannot reference a column of the rows in
//     a subquery there.
//   - A list as an aggregate that something reads: `= any(list(x))`.
//   - A query in FROM or of WITH with groups, UNION ALL, an unnest in FROM or in
//     the select list, or a query of WITH that reads one after it. A query in
//     FROM or of WITH over input with two keys that differ only in case, whose *
//     DuckDB names otherwise. A query that reads the input beside such a query.
//   - LIMIT without ORDER BY in an inner query with `= any(…)` or a query inside
//     an expression, which DuckDB plans as a join that keeps no order.
//   - A query inside an expression that reads the input, as `exists (select 1
//     from stdin …)`, or a column user of the row: DuckDB reads `user` there as
//     the user of the session (D-021).
//   - A place of nulls inside a column, as a column of an inner query: the query
//     around it would take it for a column of nulls, whose median is another type.
//   - A key that is an AND or an OR as a side of another of the same. DuckDB
//     takes the sides of both for one list, does not find the key there, and
//     refuses the query.
//   - With GROUP BY, an item that is a column written in another case than its
//     key, such as MARKS for marks, beside a list of `= any(…)` in the select list
//     or ORDER BY that reads the column. DuckDB names the item by the key, takes
//     the column in the list, which it reads in a subquery, for that alias, and
//     refuses the query. It runs the query if the item has an alias.
//   - `= any(…)` in a lambda or a list comprehension, and `x.n` of the element in
//     HAVING, also in an item whose alias HAVING reads, or that reads the alias
//     of such an item, as "Lambdas and list comprehensions" says. DuckDB refuses
//     them, and quern runs them.
//   - In the body of a lambda or a list comprehension, an aggregate whose form
//     for DuckDB alone has a lambda (D-009, D-013 and D-035), and the alias of an
//     item. DuckDB refuses the first as it refuses D-056, where the SQL of quern
//     has no such aggregate.
//   - In the list of `= any(…)`, an aggregate with a lambda or a list
//     comprehension in it in the body of another one (D-056). DuckDB reads the
//     list as a query, and there it does not stop with the internal error of
//     D-056: it refuses some such queries with "column … must appear in the GROUP
//     BY clause", and runs others.
//   - The list of `= any(…)` with a lambda whose body reads a key of GROUP BY
//     that holds a lambda that gives its element the same name, as
//     `-1 = any(list_filter(l, lambda x: [x.a for x in m] is not null))` beside
//     `group by l, [x.a for x in m]`. DuckDB does not take it for the key there,
//     and refuses the query. quern runs it.
//   - A list after IN beside a value that is null in every row, with a number in
//     quotes and one without, as `null in ('10', 2.5)`. DuckDB gives the list the
//     type of the numbers, DECIMAL(2,1) there, and stops at a text that does not
//     fit it. The generator writes the number in quotes without them there.
//   - A json_each of a column of a query in FROM or of WITH, of a list, of a value
//     that is no object, in a query inside an expression, or with names for only
//     some of its columns. The cases of testdata/parity have those.
//   - The row of a table as one value anywhere but as an item, and the row of a
//     query in FROM or of WITH: such a row reads every column of that query, and
//     the generator knows what a query reads by the columns that it names.
//
// # A new stage
//
// The SQL is that of stages 1, 2 and 3 of docs/design.md, and the constant stage
// is 3. Of stage 3, it does not make the functions of lists, as list_sum and
// list_sort, nor json_keys, json_type and json_extract_string. Of the arrows and
// to_json, it makes the text that ->> reads under a key or at a place of a list,
// with -> and json_extract before it in a chain, and the text that ::varchar
// makes of a to_json (json.go). It makes no JSON as an item, a key or a side of
// a condition: quern runs few uses of one, and the JSON of an object has the keys
// of its row alone (D-031). To
// add one of those, add a rule with stage 3 to the lists operands,
// conditions, itemRules, aggregates and the like. For stage 4, add its rules
// with stage 4, and its clauses to query where g.stage is 4 or more, and raise
// the constant stage when quern has the stage. A rule of a later stage is there
// already where the form was written before its stage: a minus in front of a
// column is a calculation of stage 4. TestNew_MakesEveryForm lists the forms that
// have to appear.
package gen
