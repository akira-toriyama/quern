package exec_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
)

// castRows has a t and a v that are no number in row 2, and an o.v that is none
// in row 3.
const castRows = `[
{"lane":"a","t":"1","v":"3","o":{"v":"7"}},
{"lane":"b","t":"x","v":"y","o":{"v":"8"}},
{"lane":"a","t":"2","v":"5","o":{"v":"z"}}
]`

// The hint of an error that a value does not convert corrects each cast of the
// same value, and also what the query wrote again as a group or as an aggregate
// that the hint changes: where only the cast changed, the query of the hint would
// no longer group by what it reads above the groups, and would stop. The query of
// the hint runs.
func TestCastHint_correctsWhatTheQueryWroteAgain(t *testing.T) {
	for _, c := range []struct{ sql, hint string }{
		// What the query groups by, in the select list, ORDER BY and HAVING.
		{"select t::int as k, count(*) as c from stdin group by t::int",
			"select try_cast(t as integer) as k, count(*) as c from stdin group by try_cast(t as integer)"},
		{"select count(*) as c from stdin group by t::int order by t::int",
			"select count(*) as c from stdin group by try_cast(t as integer) order by try_cast(t as integer)"},
		{"select count(*) as c from stdin group by t::int having t::int > 0",
			"select count(*) as c from stdin group by try_cast(t as integer) having try_cast(t as integer) > 0"},
		{"select count(*) as c from stdin group by t::int having count(*) > 0 and t::int is not null",
			"select count(*) as c from stdin group by try_cast(t as integer) having count(*) > 0 and try_cast(t as integer) is not null"},
		{"select stdin.t::int as k from stdin group by t::int",
			"select try_cast(t as integer) as k from stdin group by try_cast(t as integer)"},
		{"select cast(t as int) as k from stdin group by t::int",
			"select try_cast(t as integer) as k from stdin group by try_cast(t as integer)"},
		{"select lane, t = 1 as one from stdin group by lane, t = 1",
			"select lane, try_cast(t as integer) = 1 as one from stdin group by lane, try_cast(t as integer) = 1"},
		// A group that the select list has the place of: the number, the alias and
		// ALL. An alias reads the select list.
		{"select t::int as k from stdin group by 1",
			"select try_cast(t as integer) as k from stdin group by 1"},
		{"select t::int as k from stdin group by k order by t::int",
			"select try_cast(t as integer) as k from stdin group by k order by try_cast(t as integer)"},
		{"select t::int, count(*) as c from stdin group by all order by t::int",
			"select try_cast(t as integer), count(*) as c from stdin group by all order by try_cast(t as integer)"},
		{"select t::int as k from stdin group by t::int order by k",
			"select try_cast(t as integer) as k from stdin group by try_cast(t as integer) order by k"},
		{"select t::int as k from stdin group by t::int having k > 0",
			"select try_cast(t as integer) as k from stdin group by try_cast(t as integer) having k > 0"},
		// An aggregate, in ORDER BY and HAVING.
		{"select lane, max(v::int) as m from stdin group by lane order by max(v::int)",
			"select lane, max(try_cast(v as integer)) as m from stdin group by lane order by max(try_cast(v as integer))"},
		{"select lane from stdin group by lane having max(v::int) > 0 order by max(v::int) desc",
			"select lane from stdin group by lane having max(try_cast(v as integer)) > 0 order by max(try_cast(v as integer)) desc"},
		{"select lane, max(v::int) filter (where lane = 'a') as m from stdin group by lane order by max(v::int) filter (where lane = 'a')",
			"select lane, max(try_cast(v as integer)) filter (where lane = 'a') as m from stdin group by lane order by max(try_cast(v as integer)) filter (where lane = 'a')"},
		{"select distinct t::int as k from stdin order by t::int",
			"select distinct try_cast(t as integer) as k from stdin order by try_cast(t as integer)"},
		// One column, named in two ways, below the groups and above them.
		{"select v::int as a, stdin.v::int as b from stdin",
			"select try_cast(v as integer) as a, try_cast(stdin.v as integer) as b from stdin"},
		{"select stdin.t::int as k from stdin where t::int > 0 group by t",
			"select try_cast(stdin.t as integer) as k from stdin where try_cast(t as integer) > 0 group by t"},
		{"select t from stdin where t::int > 0 group by t order by stdin.t::int",
			"select t from stdin where try_cast(t as integer) > 0 group by t order by try_cast(stdin.t as integer)"},
		{"select o.v::int as k from stdin where stdin.o.v::int > 0 group by o.v",
			"select try_cast(o.v as integer) as k from stdin where try_cast(stdin.o.v as integer) > 0 group by o.v"},
		// One expression, written in two ways: the case of a function, the name of a
		// column, and also below the groups and above them.
		{"select upper(t)::int as a, upper(stdin.t)::int as b from stdin",
			"select try_cast(upper(t) as integer) as a, try_cast(upper(stdin.t) as integer) as b from stdin"},
		{"select cast(upper(t) as int) as a, cast(UPPER(t) as int) as b from stdin",
			"select try_cast(upper(t) as integer) as a, try_cast(UPPER(t) as integer) as b from stdin"},
		{"select count(*) as c from stdin group by upper(t)::int having UPPER(stdin.t)::int > 0",
			"select count(*) as c from stdin group by try_cast(upper(t) as integer) having try_cast(UPPER(stdin.t) as integer) > 0"},
		{"select lane, upper(t)::int as k from stdin group by lane, t order by UPPER(t)::int",
			"select lane, try_cast(upper(t) as integer) as k from stdin group by lane, t order by try_cast(UPPER(t) as integer)"},
		// Another column, which converts, stays.
		{"select o.v::int as k, v::int as w from stdin where lane = 'a' group by o.v, v",
			"select try_cast(o.v as integer) as k, v::int as w from stdin where lane = 'a' group by o.v, v"},
		// A column of a query in FROM is its name in the outer query.
		{"select s.k from (select t::int as k from stdin) as s group by s.k",
			"select s.k from (select try_cast(t as integer) as k from stdin) as s group by s.k"},
		{"select s.k::int as n from (select upper(t) as k from stdin) as s group by s.k::int order by s.k::int",
			"select try_cast(s.k as integer) as n from (select upper(t) as k from stdin) as s group by try_cast(s.k as integer) order by try_cast(s.k as integer)"},
		{"select k, c from (select t::int as k, count(*) as c from stdin group by t::int) as s",
			"select k, c from (select try_cast(t as integer) as k, count(*) as c from stdin group by try_cast(t as integer)) as s"},
		// A column that a query in FROM computes, named in two ways, below the groups
		// and above them.
		{"select s.k::int as a, k::int as b from (select upper(t) as k from stdin) as s",
			"select try_cast(s.k as integer) as a, try_cast(k as integer) as b from (select upper(t) as k from stdin) as s"},
		{"select s.k::int as a from (select upper(t) as k from stdin) as s where k::int > 0",
			"select try_cast(s.k as integer) as a from (select upper(t) as k from stdin) as s where try_cast(k as integer) > 0"},
		{"select s.k::int as a, count(*) as c from (select upper(t) as k from stdin) as s group by s.k having k::int > 0",
			"select try_cast(s.k as integer) as a, count(*) as c from (select upper(t) as k from stdin) as s group by s.k having try_cast(k as integer) > 0"},
		{"select s.f.v::int as a, f.v::int as b from (select o as f from stdin) as s",
			"select try_cast(s.f.v as integer) as a, try_cast(f.v as integer) as b from (select o as f from stdin) as s"},
		// Two items of a query in FROM with the same expression are the same value,
		// whatever the text.
		{"select s.k::int as a, s.k2::int as b from (select upper(t) as k, upper(t) as k2 from stdin) s",
			"select try_cast(s.k as integer) as a, try_cast(s.k2 as integer) as b from (select upper(t) as k, upper(t) as k2 from stdin) s"},
		{"select s.k::int as a, s.k2::int as b from (select upper(t) as k, upper(stdin.t) as k2 from stdin) s",
			"select try_cast(s.k as integer) as a, try_cast(s.k2 as integer) as b from (select upper(t) as k, upper(stdin.t) as k2 from stdin) s"},
		// Two items of a query in FROM that are one column of its FROM are the same
		// value, also in a field.
		{"select s.k::int as a, s.k2::int as b from (select t as k, t as k2 from stdin) s",
			"select try_cast(s.k as integer) as a, try_cast(s.k2 as integer) as b from (select t as k, t as k2 from stdin) s"},
		{"select s.k::int as a, s.k2::int as b from (select t as k, stdin.t as k2 from stdin) s",
			"select try_cast(s.k as integer) as a, try_cast(s.k2 as integer) as b from (select t as k, stdin.t as k2 from stdin) s"},
		{"select s.f.v::int as a, s.g.v::int as b from (select o as f, o as g from stdin) s",
			"select try_cast(s.f.v as integer) as a, try_cast(s.g.v as integer) as b from (select o as f, o as g from stdin) s"},
		// A constant converts in the same way wherever the query writes it: in GROUP
		// BY, and in HAVING, whose side reads the group.
		{"select count(*) as c from stdin group by lane = 'a' or cast('zz' as bigint) > 1 having (lane = 'a' or cast('zz' as bigint) > 1) is not false",
			"select count(*) as c from stdin group by lane = 'a' or try_cast('zz' as bigint) > 1 having (lane = 'a' or try_cast('zz' as bigint) > 1) is not false"},
	} {
		_, err := quern.Run(strings.NewReader(castRows), c.sql, quern.Options{})
		failed, ok := errors.AsType[*quern.Error](err)
		if !ok || failed.Kind != diag.Conversion {
			t.Errorf("%s: %v, want an error that a value does not convert", c.sql, err)
			continue
		}
		if failed.Hint != c.hint {
			t.Errorf("%s\n got hint %s\nwant hint %s", c.sql, failed.Hint, c.hint)
		}
		if _, err := quern.Run(strings.NewReader(castRows), failed.Hint, quern.Options{}); err != nil {
			t.Errorf("%s\n    the hint stops: %s: %v", c.sql, failed.Hint, err)
		}
	}
}

// The same text in the select lists of two queries in FROM, one inside the other,
// can be two values: the inner t of `substr(t, 2)` is no t of the input. So can
// the same text in a query and in the one in FROM: the outer t of `(select v as
// t, …)` is v. The hint corrects the one that stops, and leaves the other, which
// converts: where it changed the other too, that one would give NULL for a value
// that the hint was not about.
func TestCastHint_keepsTheSameTextOfAnotherQueryInFrom(t *testing.T) {
	for _, c := range []struct{ rows, sql, hint string }{
		{`[{"t":"a5"},{"t":"b7"}]`,
			"select s.k::int as a, s.n as b from (select substr(t, 2) as k, t::int as n from (select substr(t, 2) as t from stdin) as i) as s",
			"select try_cast(s.k as integer) as a, s.n as b from (select substr(t, 2) as k, t::int as n from (select substr(t, 2) as t from stdin) as i) as s"},
		{`[{"t":"1","v":"2"},{"t":"3","v":"x"}]`,
			"select t::int as a, s.n as b from (select v as t, t::int as n from stdin) as s",
			"select try_cast(t as integer) as a, s.n as b from (select v as t, t::int as n from stdin) as s"},
		{`[{"t":"2026","v":"2027"},{"t":"2028","v":"x"}]`,
			"select strptime(t, '%Y') as a, s.n as b from (select v as t, strptime(t, '%Y') as n from stdin) as s",
			"select try_strptime(t, '%Y') as a, s.n as b from (select v as t, strptime(t, '%Y') as n from stdin) as s"},
	} {
		_, err := quern.Run(strings.NewReader(c.rows), c.sql, quern.Options{})
		failed, ok := errors.AsType[*quern.Error](err)
		if !ok || failed.Kind != diag.Conversion || failed.Hint != c.hint {
			t.Errorf("%s: %v, want an error that a value does not convert, with the hint %s", c.sql, err, c.hint)
			continue
		}
		if _, err := quern.Run(strings.NewReader(c.rows), failed.Hint, quern.Options{}); err != nil {
			t.Errorf("the hint stops: %s: %v", failed.Hint, err)
		}
	}
}

// The hint of an error that a text does not fit the format of strptime corrects
// each call with the same text, and also what the query wrote again as a group or
// as an aggregate. The query of the hint runs.
func TestStrptimeHint_correctsWhatTheQueryWroteAgain(t *testing.T) {
	for _, c := range []struct{ sql, hint string }{
		{"select strptime(t, '%Y') as d from stdin group by strptime(t, '%Y')",
			"select try_strptime(t, '%Y') as d from stdin group by try_strptime(t, '%Y')"},
		{"select count(*) as c from stdin group by strptime(t, '%Y') order by strptime(t, '%Y')",
			"select count(*) as c from stdin group by try_strptime(t, '%Y') order by try_strptime(t, '%Y')"},
		{"select lane, max(strptime(t, '%Y')) as m from stdin group by lane order by max(strptime(t, '%Y'))",
			"select lane, max(try_strptime(t, '%Y')) as m from stdin group by lane order by max(try_strptime(t, '%Y'))"},
		{"select strptime(t, '%Y') as a, strptime(t, '%Y') as b from stdin",
			"select try_strptime(t, '%Y') as a, try_strptime(t, '%Y') as b from stdin"},
		// One column, named in two ways, also below the groups and above them, and
		// one expression, written in two ways.
		{"select strptime(t, '%Y') as a, strptime(stdin.t, '%Y') as b from stdin",
			"select try_strptime(t, '%Y') as a, try_strptime(stdin.t, '%Y') as b from stdin"},
		{"select strptime(upper(t), '%Y') as a, strptime(UPPER(stdin.t), '%Y') as b from stdin",
			"select try_strptime(upper(t), '%Y') as a, try_strptime(UPPER(stdin.t), '%Y') as b from stdin"},
		{"select strptime(stdin.t, '%Y') as d from stdin where strptime(t, '%Y') is not null group by t",
			"select try_strptime(stdin.t, '%Y') as d from stdin where try_strptime(t, '%Y') is not null group by t"},
		{"select s.k from (select t as k, strptime(t, '%Y') as d from stdin) as s where strptime(s.k, '%Y') = s.d",
			"select s.k from (select t as k, try_strptime(t, '%Y') as d from stdin) as s where try_strptime(s.k, '%Y') = s.d"},
	} {
		_, err := quern.Run(strings.NewReader(castRows), c.sql, quern.Options{})
		failed, ok := errors.AsType[*quern.Error](err)
		if !ok || failed.Kind != diag.Conversion {
			t.Errorf("%s: %v, want an error that a text does not fit the format", c.sql, err)
			continue
		}
		if failed.Hint != c.hint {
			t.Errorf("%s\n got hint %s\nwant hint %s", c.sql, failed.Hint, c.hint)
		}
		if _, err := quern.Run(strings.NewReader(castRows), failed.Hint, quern.Options{}); err != nil {
			t.Errorf("%s\n    the hint stops: %s: %v", c.sql, failed.Hint, err)
		}
	}
}

// A list comprehension is a call with a lambda to the hint. Its condition and
// its value are two lambdas, and the element of one is the element of the other
// only where the value is computed for every element: there the value that stops
// the condition stops the value too, and the hint corrects both. Where the value
// is computed for the elements that the condition keeps, the hint leaves it. The
// query of the hint runs.
func TestHint_inAListComprehension(t *testing.T) {
	for _, c := range []struct{ rows, sql, hint string }{
		{`[{"l":["1"]},{"l":["x"]}]`,
			"select [x::int for x in l] as a from stdin",
			"select [try_cast(x as integer) for x in l] as a from stdin"},
		{`[{"l":["1"]},{"l":["x"]}]`,
			"select [x::int for x in l if x <> ''] as a from stdin",
			"select [try_cast(x as integer) for x in l if x <> ''] as a from stdin"},
		// The value is not computed for an element that the condition drops.
		{`[{"l":["1"]},{"l":["x"]}]`,
			"select [x::int for x in l if x::int > 0] as a from stdin",
			"select [x::int for x in l if try_cast(x as integer) > 0] as a from stdin"},
		{`[{"l":["1"]},{"l":["x"]}]`,
			"select [x::int for x, i in l if x::int > 0 and i > 0] as a from stdin",
			"select [x::int for x, i in l if try_cast(x as integer) > 0 and i > 0] as a from stdin"},
		// It is computed for every element.
		{`[{"l":["1"]},{"l":["x"]}]`,
			"select [x::int = i for x, i in l if x::int > 0] as a from stdin",
			"select [try_cast(x as integer) = i for x, i in l if try_cast(x as integer) > 0] as a from stdin"},
		{`[{"l":["1"]},{"l":["x"]}]`,
			"select [[x::int for x in l if x::int > 0] for y in l] as a from stdin",
			"select [[try_cast(x as integer) for x in l if try_cast(x as integer) > 0] for y in l] as a from stdin"},
		{`[{"l":["1"]},{"l":["x"]}]`,
			"select list_transform(l, lambda y: [x::int for x in l if x::int > 0 and y <> '']) as a from stdin",
			"select list_transform(l, lambda y: [try_cast(x as integer) for x in l if try_cast(x as integer) > 0 and y <> '']) as a from stdin"},
		// A value of the row, in the comprehension and outside.
		{`[{"t":"1","l":[1]},{"t":"x","l":[2]}]`,
			"select [x for x in l if x = t::int] as a, [t::int for x in l] as b, t::int as c from stdin",
			"select [x for x in l if x = try_cast(t as integer)] as a, [try_cast(t as integer) for x in l] as b, try_cast(t as integer) as c from stdin"},
		// The name after FOR is no column.
		{`[{"t":"1","l":["1"]},{"t":"x","l":["2"]}]`,
			"select t::int as b, [t::int for t in l if t::int = 1] as a from stdin",
			"select try_cast(t as integer) as b, [t::int for t in l if t::int = 1] as a from stdin"},
		// Nor the element of another list.
		{`[{"l":["1"],"m":["1"]},{"l":["x"],"m":["2"]}]`,
			"select [x::int = i for x, i in l if x::int > 0] as a, [x::int = i for x, i in m if x::int > 0] as b from stdin",
			"select [try_cast(x as integer) = i for x, i in l if try_cast(x as integer) > 0] as a, [x::int = i for x, i in m if x::int > 0] as b from stdin"},
	} {
		_, err := quern.Run(strings.NewReader(c.rows), c.sql, quern.Options{})
		failed, ok := errors.AsType[*quern.Error](err)
		if !ok || failed.Kind != diag.Conversion {
			t.Errorf("%s: %v, want an error that a value does not convert", c.sql, err)
			continue
		}
		if failed.Hint != c.hint {
			t.Errorf("%s\n got hint %s\nwant hint %s", c.sql, failed.Hint, c.hint)
		}
		if _, err := quern.Run(strings.NewReader(c.rows), failed.Hint, quern.Options{}); err != nil {
			t.Errorf("%s\n    the hint stops: %s: %v", c.sql, failed.Hint, err)
		}
	}
}

// A call with a lambda holds values of the row in its lists and in the body of
// the lambda, and the hint corrects each place there that holds the value that
// stops, as it does outside. The element of the list is another value, though:
// the t of `lambda t: t::int = 1` is no column t, and the x of one lambda is not
// the x of another, unless the two lambdas are one expression over one list. The
// hint leaves such a cast, which converts. The query of the hint runs.
func TestHint_inACallWithALambda(t *testing.T) {
	for _, c := range []struct{ rows, sql, hint string }{
		// Corrected.
		{`[{"t":"1","l":["1"]},{"t":"x","l":["2"]}]`,
			"select list_filter(l, lambda x: x::int = t::int) as a, t::int as b from stdin",
			"select list_filter(l, lambda x: x::int = try_cast(t as integer)) as a, try_cast(t as integer) as b from stdin"},
		{`[{"t":"1"},{"t":"x"}]`,
			"select list_transform(string_split(t::int::varchar, ','), lambda x: x) as a, t::int as b from stdin",
			"select list_transform(string_split(try_cast(t as integer)::varchar, ','), lambda x: x) as a, try_cast(t as integer) as b from stdin"},
		{`[{"l":["1"]},{"l":["x"]}]`,
			"select list_filter(l, lambda x: x::int > 0 and x::int < 9) as a from stdin",
			"select list_filter(l, lambda x: try_cast(x as integer) > 0 and try_cast(x as integer) < 9) as a from stdin"},
		{`[{"l":["1"]},{"l":["x"]}]`,
			"select list_transform(l, lambda x: upper(x))[1]::int as a, list_transform(l, lambda y: UPPER(y))[1]::int as b from stdin",
			"select try_cast(list_transform(l, lambda x: upper(x))[1] as integer) as a, try_cast(list_transform(l, lambda y: UPPER(y))[1] as integer) as b from stdin"},
		{`[{"t":"2026","l":["a"]},{"t":"x","l":["b"]}]`,
			"select list_transform(l, lambda x: strptime(t, '%Y')) as a, strptime(t, '%Y') as b from stdin",
			"select list_transform(l, lambda x: try_strptime(t, '%Y')) as a, try_strptime(t, '%Y') as b from stdin"},
		// Above the groups, the lambda writes the group again.
		{`[{"t":"1","l":[1]},{"t":"x","l":[2]}]`,
			"select list_filter(l, lambda x: x = t::int) as a from stdin group by l, t::int",
			"select list_filter(l, lambda x: x = try_cast(t as integer)) as a from stdin group by l, try_cast(t as integer)"},
		// Kept.
		{`[{"t":"1","l":["1"]},{"t":"x","l":["2"]}]`,
			"select t::int as b, list_filter(l, lambda t: t::int = 1) as a from stdin",
			"select try_cast(t as integer) as b, list_filter(l, lambda t: t::int = 1) as a from stdin"},
		{`[{"t":"1","l":["1"]},{"t":"2","l":["y"]}]`,
			"select list_filter(l, lambda t: t::int = 1) as a, t::int as b from stdin",
			"select list_filter(l, lambda t: try_cast(t as integer) = 1) as a, t::int as b from stdin"},
		{`[{"l":["1"],"m":["1"]},{"l":["x"],"m":["2"]}]`,
			"select list_filter(l, lambda x: x::int = 1) as a, list_filter(m, lambda x: x::int = 1) as b from stdin",
			"select list_filter(l, lambda x: try_cast(x as integer) = 1) as a, list_filter(m, lambda x: x::int = 1) as b from stdin"},
		{`[{"l":["1"],"m":["1"]},{"l":["x"],"m":["2"]}]`,
			"select list_transform(l, lambda x: upper(x))[1]::int as a, list_transform(m, lambda y: upper(y))[1]::int as b from stdin",
			"select try_cast(list_transform(l, lambda x: upper(x))[1] as integer) as a, list_transform(m, lambda y: upper(y))[1]::int as b from stdin"},
	} {
		_, err := quern.Run(strings.NewReader(c.rows), c.sql, quern.Options{})
		failed, ok := errors.AsType[*quern.Error](err)
		if !ok || failed.Kind != diag.Conversion {
			t.Errorf("%s: %v, want an error that a value does not convert", c.sql, err)
			continue
		}
		if failed.Hint != c.hint {
			t.Errorf("%s\n got hint %s\nwant hint %s", c.sql, failed.Hint, c.hint)
		}
		if _, err := quern.Run(strings.NewReader(c.rows), failed.Hint, quern.Options{}); err != nil {
			t.Errorf("%s\n    the hint stops: %s: %v", c.sql, failed.Hint, err)
		}
	}
}
