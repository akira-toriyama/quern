package bind

import (
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/parse"
	"github.com/akira-toriyama/quern/internal/value"
)

// A list comprehension is bound to the calls that DuckDB 2.0.1 computes it
// with: list_transform, list_transform over list_filter, or, where DuckDB
// computes the value for the elements that the condition drops too, the two
// lambdas of fn.Comprehension. {…} is a lambda, elem is its element, place the
// place of that element, and ^ a lambda further out.
func TestBind_ListComprehension(t *testing.T) {
	cases := []struct{ sql, want string }{
		{"select [x for x in ns] as r from stdin",
			"r=list_transform(ns#9, {elem}):BIGINT[]"},
		{"select [i for x, i in ns] as r from stdin",
			"r=list_transform(ns#9, {place}):BIGINT[]"},
		{"select [x = n for x in ns if x > 1] as r from stdin",
			"r=list_transform(list_filter(ns#9, {(elem > 1:BIGINT)}), {(elem = n#2)}):BOOLEAN[]"},
		// A condition that is no BOOLEAN is converted to one, as in list_filter.
		{"select [x for x in ns if x] as r from stdin",
			"r=list_transform(list_filter(ns#9, {elem~>BOOLEAN}), {elem}):BIGINT[]"},
		// The place is read by the condition alone.
		{"select [x for x, i in ns if i > 1] as r from stdin",
			"r=list_transform(list_filter(ns#9, {(place > 1:BIGINT)}), {elem}):BIGINT[]"},
		// The value reads the place.
		{"select [i for x, i in ns if x > 1] as r from stdin",
			"r=list comprehension(ns#9, {(elem > 1:BIGINT)}, {place}):BIGINT[]"},
		{"select [x = i for x, i in ns if true] as r from stdin",
			"r=list comprehension(ns#9, {true:BOOLEAN}, {(elem = place)}):BOOLEAN[]"},
		// The value holds a call with a lambda, and the comprehension names the
		// place.
		{"select [len(list_filter(ns, lambda y: y > x)) for x, i in ns if x > 1] as r from stdin",
			"r=list comprehension(ns#9, {(elem > 1:BIGINT)}, {len(list_filter(ns#9, {(elem > elem^)}))}):BIGINT[]"},
		{"select [[y for y in ns] for x, i in ns if x > 1] as r from stdin",
			"r=list comprehension(ns#9, {(elem > 1:BIGINT)}, {list_transform(ns#9, {elem})}):BIGINT[][]"},
		// It does not name the place, or the call is in the condition.
		{"select [len(list_filter(ns, lambda y: y > x)) for x in ns if x > 1] as r from stdin",
			"r=list_transform(list_filter(ns#9, {(elem > 1:BIGINT)}), {len(list_filter(ns#9, {(elem > elem^)}))}):BIGINT[]"},
		{"select [x for x, i in ns if len(list_filter(ns, lambda y: y > x)) > 1] as r from stdin",
			"r=list_transform(list_filter(ns#9, {(len(list_filter(ns#9, {(elem > elem^)})) > 1:BIGINT)}), {elem}):BIGINT[]"},
		// A comprehension in a lambda, or in the value or the condition of another
		// one.
		{"select [[y for y in ns if y > x] for x in ns] as r from stdin",
			"r=list_transform(ns#9, {list comprehension(ns#9, {(elem > elem^)}, {elem})}):BIGINT[][]"},
		{"select [x for x in ns if len([y for y in ns if y > x]) > 1] as r from stdin",
			"r=list_transform(list_filter(ns#9, {(len(list comprehension(ns#9, {(elem > elem^)}, {elem})) > 1:BIGINT)}), {elem}):BIGINT[]"},
		{"select list_transform(ns, lambda x: [y for y in ns if y > x]) as r from stdin",
			"r=list_transform(ns#9, {list comprehension(ns#9, {(elem > elem^)}, {elem})}):BIGINT[][]"},
		// The list of another comprehension is in no lambda.
		{"select [x for x in [y for y in ns if y > 1] if x > 2] as r from stdin",
			"r=list_transform(list_filter(list_transform(list_filter(ns#9, {(elem > 1:BIGINT)}), {elem}), {(elem > 2:BIGINT)}), {elem}):BIGINT[]"},
		// A list that is null in every row has no element.
		{"select [x.a for x in closed if x > 1] as r from stdin",
			`r=list_transform(list_filter(closed#12, {(elem~>INTEGER > 1:INTEGER)}), {null:"NULL"}):"NULL"`},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			q, _, err := bindSQL(t, c.sql, typed)
			if err != nil {
				t.Fatalf("Bind: %v", err)
			}
			if got := dump(q); got != c.want {
				t.Errorf("Bind(%q)\n got %s\nwant %s", c.sql, got, c.want)
			}
		})
	}
}

// DuckDB 2.0.1 gave the columns these names, measured on 2026-12-31. It writes
// a list comprehension as the calls that its parser makes of it.
func TestLabel_ListComprehension(t *testing.T) {
	const filter, result = "(lambda elem: struct_extract(elem, 'filter'))", "(lambda elem: struct_extract(elem, 'result'))"
	cases := []struct{ sql, want string }{
		{"[e for e in ns]", "list_apply(ns, (lambda e: e))"},
		{"[L.k for L , I in Tags]", "list_apply(Tags, (lambda L, I: L.k))"},
		{`["an e" for "an e" in ns]`, `list_apply(ns, (lambda "an e": "an e"))`},
		{"[e for 'e' in ns]", "list_apply(ns, (lambda e: e))"},
		{"[e for e in ns if e > 1]",
			`list_apply(list_filter(list_apply(ns, (lambda e: struct_pack("filter" := (e > 1), result := e))), ` + filter + "), " + result + ")"},
		{`[i for E, "i" in Ns if not E = 2 and i in (1, 2)]`,
			`list_apply(list_filter(list_apply(Ns, (lambda E, i: struct_pack("filter" := ((NOT (E = 2)) AND (i IN (1, 2))), result := i))), ` + filter + "), " + result + ")"},
		{"[t for t in tags if t like 'w%' or true]",
			`list_apply(list_filter(list_apply(tags, (lambda t: struct_pack("filter" := ((t ~~ 'w%') OR true), result := t))), ` + filter + "), " + result + ")"},
		{"len([e for e in ns])", "len(list_apply(ns, (lambda e: e)))"},
		{"[e for e in ns if true][1]",
			`list_apply(list_filter(list_apply(ns, (lambda e: struct_pack("filter" := true, result := e))), ` + filter + "), " + result + ")[1]"},
		{"[[f for f in ns if f >= e] for e in ns]",
			`list_apply(ns, (lambda e: list_apply(list_filter(list_apply(ns, (lambda f: struct_pack("filter" := (f >= e), result := f))), ` + filter + "), " + result + ")))"},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			q, err := parse.Parse("select " + c.sql + " from stdin")
			if err != nil {
				t.Fatal(err)
			}
			if got := label(q.Text, q.Select[0].Expr); got != c.want {
				t.Errorf("label = %s, want %s", got, c.want)
			}
		})
	}
}

// A date of the input beside a text is the string of the input (D-022) wherever
// the query carries it unchanged, whatever the form of the list that it is in,
// the query it comes through or the function that returns it (fn.Keep). A date
// that the query makes stays a date, and the text is converted to one, as in
// DuckDB.
func TestBind_DateOfTheInputWhereverTheQueryCarriesIt(t *testing.T) {
	cases := []struct {
		sql      string
		asString bool
	}{
		{"select [coalesce(d, '-') for d in dues] as r from stdin", true},
		{"select [coalesce(d, '-') for d in [x for x in dues if x > due]] as r from stdin", true},
		{"select [coalesce(d, '-') for d in [x for x in dues]] as r from stdin", true},
		{"select list_transform(list_filter(dues, lambda x: x > due), lambda d: coalesce(d, '-')) as r from stdin", true},
		{"select [coalesce(d, '-') for d in dues[2:]] as r from stdin", true},
		{"select [coalesce(d, '-') for d in [x for x in dues[2:] if x > due][1:]] as r from stdin", true},
		{"select [coalesce(d, '-') for d in k] as r from (select [x for x in dues if x > due] as k from stdin)", true},
		{"select [coalesce(d, '-') for d in k] as r from (select k from (select dues[2:] as k from stdin))", true},
		{"with w as (select list_filter(dues, lambda x: x > due) as k from stdin) select [coalesce(d, '-') for d in k] as r from w", true},
		{"select coalesce(d, '-') as r from (select dues[1] as d from stdin)", true},
		{"select coalesce(d, '-') as r from stdin, unnest(list_filter(dues, lambda x: x > due)) as t(d)", true},
		{"select coalesce((select d from unnest(dues) as t(d) where d > due), '-') as r from stdin", true},
		{"select coalesce(max(due), '-') as r from stdin group by lane", true},
		{"select coalesce(due, '-') as r from stdin group by due", true},

		// A function without a lambda that returns values of its arguments
		// unchanged, as max does.
		{"select coalesce(list_max(dues), '-') as r from stdin", true},
		{"select coalesce(list_min(dues), '-') as r from stdin", true},
		{"select coalesce(list_sort(dues)[1], '-') as r from stdin", true},
		{"select coalesce(list_sort(dues, 'desc', 'nulls first')[1], '-') as r from stdin", true},
		{"select coalesce(list_distinct(dues)[1], '-') as r from stdin", true},
		{"select coalesce(concat(dues, dues)[1], '-') as r from stdin", true},
		{"select coalesce(concat(dues, null)[1], '-') as r from stdin", true},
		{"select coalesce(coalesce(due, due), '-') as r from stdin", true},
		{"select coalesce(coalesce(due, null), '-') as r from stdin", true},
		{"select coalesce(coalesce(null, due, closed), '-') as r from stdin", true},
		{"select coalesce(coalesce(due_o, due_o).k, '-') as r from stdin", true},
		{"select [coalesce(d, '-') for d in list_sort(dues)] as r from stdin", true},
		{"select [coalesce(d, '-') for d in list_transform(dues, lambda x: coalesce(x, due))] as r from stdin", true},
		{"select [coalesce(d, '-') for d in k] as r from (select list_sort(dues) as k from stdin)", true},
		{"select coalesce(d, '-') as r from (select coalesce(due, due) as d from stdin)", true},
		{"select coalesce(d, '-') as r from stdin, unnest(list_sort(dues)) as t(d)", true},
		{"select coalesce(max(coalesce(due, due)), '-') as r from stdin group by lane", true},
		{"select coalesce(coalesce(due, due), '-') as r from stdin group by coalesce(due, due)", true},
		{"select coalesce(arg_max(due, n), '-') as r from stdin group by lane", true},
		{"select coalesce(arg_min_null(due, n), '-') as r from stdin group by lane", true},
		{"select coalesce(any_value(due), '-') as r from stdin group by lane", true},
		{"select coalesce(list(due)[1], '-') as r from stdin group by lane", true},
		{"select coalesce(list_max(list(due)), '-') as r from stdin group by lane", true},

		// A value that the query makes, also of values of the input.
		{"select [coalesce(d, '-') for d in [x::date for x in dues]] as r from stdin", false},
		{"select coalesce(list_transform(dues, lambda x: x::date)[1], '-') as r from stdin", false},
		{"select coalesce(list_max(list_transform(dues, lambda x: x::date)), '-') as r from stdin", false},
		{"select coalesce(coalesce(due, due::date), '-') as r from stdin", false},
		{"select coalesce(coalesce(due, updated), '-') as r from stdin", false},
		{"select coalesce(date_trunc('day', due), '-') as r from stdin", false},
		{"select coalesce(last_day(due), '-') as r from stdin", false},
		{"select coalesce(median(due), '-') as r from stdin group by lane", false},
		{"select coalesce(avg(updated), '-') as r from stdin group by lane", false},
		{"select coalesce(median(updated), '-') as r from stdin group by lane", false},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			q, _, err := bindSQL(t, c.sql, typed)
			if err != nil {
				t.Fatalf("Bind: %v", err)
			}
			got := dump(q)
			// Or the text is converted to the type of the value.
			asString, asValue := strings.Contains(got, "~>VARCHAR as written, '-'"), strings.Contains(got, "'-'~>")
			if asString != c.asString || asValue == c.asString {
				t.Errorf("Bind(%q) = %s, want the date as the string of the input: %t", c.sql, got, c.asString)
			}
		})
	}
}

// Two list comprehensions are one group if they are written with the same
// names, in any case, and a comprehension is no call of list_transform, as in
// DuckDB 2.0.1.
func TestBind_ListComprehensionAsAGroup(t *testing.T) {
	for _, c := range []struct {
		sql  string
		same bool
	}{
		{"select [x for x in ns if x > 1], count(*) from stdin group by [x for x in ns if x > 1]", true},
		{"select [X for x in NS if x > 1], count(*) from stdin group by [x for X in ns if X > 1]", true},
		{"select [i for x, i in ns], count(*) from stdin group by [i for x, i in ns]", true},
		{"select [x for x in ns if x > 1], count(*) from stdin group by all", true},
		{"select [x for x in ns if x > 1], count(*) from stdin group by [y for y in ns if y > 1]", false},
		{"select [x for x in ns if x > 1], count(*) from stdin group by [x for x in ns if x > 2]", false},
		{"select [x for x in ns if x > 1], count(*) from stdin group by [x for x in ns]", false},
		{"select [x for x in ns], count(*) from stdin group by [x for x, i in ns]", false},
		{"select [x for x in ns], count(*) from stdin group by [x for x in bigs]", false},
		{"select [x for x in ns], count(*) from stdin group by list_transform(ns, lambda x: x)", false},
	} {
		if _, _, err := bindSQL(t, c.sql, typed); (err == nil) != c.same {
			t.Errorf("Bind(%q): %v, and the two are the same group: %t", c.sql, err, c.same)
		}
	}
}

// A dotted name whose first name is a parameter of a lambda, or the name after
// FOR, and also a column or a table of the query stops in every clause (D-055 in
// docs/duckdb-differences.md). The hint renames the parameter in every lambda of
// the query that gives it, but inside an aggregate, where it can only mean the
// column.
func TestBind_LambdaParameterWithTheNameOfAColumn(t *testing.T) {
	src := stdin(
		field("id", value.BigIntType),
		field("x", value.StructOf(field("k", value.VarcharType), field("a", value.BigIntType))),
		field("s", value.ListOf(value.StructOf(field("k", value.VarcharType)))),
		field("tags", value.ListOf(value.VarcharType)),
	)
	withX1 := stdin(append(slices.Clone(src.Columns), field("x1", value.BigIntType))...)
	const column = "x is the parameter of a lambda and also a column of the query, so x.k could read either, and DuckDB reads one or the other by the clause: give x a name that no column or table has"
	cases := []struct {
		name    string
		src     Source
		sql     string
		message string
		hint    string
	}{
		{"the select list", src, "select list_transform(s, lambda x: «x.k») from stdin", column,
			"select list_transform(s, lambda x1: x1.k) from stdin"},
		{"WHERE", src, "select id from stdin where len(list_filter(s, lambda x: «x.k» = 'a')) > 0", column,
			"select id from stdin where len(list_filter(s, lambda x1: x1.k = 'a')) > 0"},
		{"GROUP BY, and the same lambda in the select list", src, "select list_transform(s, lambda x: x.k) as r from stdin group by list_transform(s, lambda x: «x.k»)", column,
			"select list_transform(s, lambda x1: x1.k) as r from stdin group by list_transform(s, lambda x1: x1.k)"},
		{"HAVING", src, "select count(*) from stdin group by s having len(list_filter(s, lambda x: «x.k» = 'a')) > 0", column,
			"select count(*) from stdin group by s having len(list_filter(s, lambda x1: x1.k = 'a')) > 0"},
		{"ORDER BY", src, "select id from stdin order by len(list_filter(s, lambda x: «x.k» = 'a'))", column,
			"select id from stdin order by len(list_filter(s, lambda x1: x1.k = 'a'))"},
		{"an aggregate", src, "select string_agg(list_transform(s, lambda x: «x.k»)[1], ',') from stdin", column,
			"select string_agg(list_transform(s, lambda x1: x1.k)[1], ',') from stdin"},
		{"an unnest of FROM", src, "select u from stdin, unnest(list_transform(s, lambda x: «x.k»)) as t(u)", column,
			"select u from stdin, unnest(list_transform(s, lambda x1: x1.k)) as t(u)"},
		{"an aggregate in the lambda reads the column", src, "select list_transform(any_value(s), lambda x: max(«x.a»)) from stdin",
			"x is the parameter of a lambda and also a column of the query, so x.a could read either, and DuckDB reads one or the other by the clause: give x a name that no column or table has",
			"select list_transform(any_value(s), lambda x1: max(x.a)) from stdin"},
		{"a list comprehension, whose condition is bound first", src, "select [x.k for x in s if «x.k» <> 'b'] from stdin",
			"x is the name after FOR in a list comprehension and also a column of the query, so x.k could read either, and DuckDB reads one or the other by the clause: give x a name that no column or table has",
			"select [x1.k for x1 in s if x1.k <> 'b'] from stdin"},
		{"a parameter of a lambda around another", src, "select list_transform(s, lambda x: list_transform(tags, lambda y: concat(«x.k», y))) from stdin", column,
			"select list_transform(s, lambda x1: list_transform(tags, lambda y: concat(x1.k, y))) from stdin"},
		{"in capitals", src, "select list_transform(s, lambda X: «X.k») from stdin",
			"X is the parameter of a lambda and also a column of the query, so X.k could read either, and DuckDB reads one or the other by the clause: give X a name that no column or table has",
			"select list_transform(s, lambda X1: X1.k) from stdin"},
		{"a new name that no column has and the query does not write", withX1, "select list_transform(s, lambda x: list_transform(tags, lambda x2: concat(«x.k», x2))) from stdin", column,
			"select list_transform(s, lambda x3: list_transform(tags, lambda x2: concat(x3.k, x2))) from stdin"},
		{"the alias of the table", src, "select list_transform(s, lambda t: «t.k») from stdin as t",
			"t is the parameter of a lambda and also a table of the query, so t.k could read either, and DuckDB reads one or the other by the clause: give t a name that no column or table has",
			"select list_transform(s, lambda t1: t1.k) from stdin as t"},
		{"the input", src, "select list_transform(s, lambda stdin: «stdin.k») from stdin",
			"stdin is the parameter of a lambda and also a table of the query, so stdin.k could read either, and DuckDB reads one or the other by the clause: give stdin a name that no column or table has",
			"select list_transform(s, lambda stdin1: stdin1.k) from stdin"},
		{"an unnest of FROM", src, "select list_transform(s, lambda t: «t.k») from stdin, unnest(tags) as t(v)",
			"t is the parameter of a lambda and also a table of the query, so t.k could read either, and DuckDB reads one or the other by the clause: give t a name that no column or table has",
			"select list_transform(s, lambda t1: t1.k) from stdin, unnest(tags) as t(v)"},
		{"a column of an unnest of FROM", src, "select list_transform(s, lambda v: «v.k») from stdin, unnest(tags) as t(v)",
			"v is the parameter of a lambda and also a column of the query, so v.k could read either, and DuckDB reads one or the other by the clause: give v a name that no column or table has",
			"select list_transform(s, lambda v1: v1.k) from stdin, unnest(tags) as t(v)"},
		{"a column of a query in FROM", src, "select list_transform(s, lambda x: «x.k») from (select s, x from stdin) as q", column,
			"select list_transform(s, lambda x1: x1.k) from (select s, x from stdin) as q"},
		{"an input without rows, and an alias", Source{Name: "stdin", Open: true}, "select list_transform(s, lambda t: «t.k») from stdin as t",
			"t is the parameter of a lambda and also a table of the query, so t.k could read either, and DuckDB reads one or the other by the clause: give t a name that no column or table has",
			"select list_transform(s, lambda t1: t1.k) from stdin as t"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := bindSQL(t, unmarked(c.sql), c.src)
			checkError(t, err, c.sql, diag.SQLSyntax, c.message, c.hint, nil)
		})
	}

	// The element, as in DuckDB.
	for _, sql := range []string{
		"select list_transform(s, lambda x: (x).k) from stdin",
		"select list_transform(s, lambda x: x) from stdin",
		"select list_transform(s, lambda e: e.k) from stdin",
		"select [(x).k for x in s] from stdin",
		"select (select list_transform(s, lambda x: x.k) from unnest(tags) as t(v) limit 1) from stdin",
	} {
		if _, _, err := bindSQL(t, sql, src); err != nil {
			t.Errorf("Bind(%q): %v", sql, err)
		}
	}
	// The columns of an input without rows are unknown.
	open := Source{Name: "stdin", Open: true, Columns: make([]value.Field, 0, 8)}
	if _, _, err := bindSQL(t, "select x, list_transform(s, lambda x: x.k) from stdin", open); err != nil {
		t.Errorf("over an input without rows: %v", err)
	}
}
