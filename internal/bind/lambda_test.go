package bind

import (
	"testing"

	"github.com/akira-toriyama/quern/internal/parse"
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
