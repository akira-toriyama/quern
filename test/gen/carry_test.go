package gen

import (
	"slices"
	"strings"
	"testing"
)

// A change of the SQL of a case goes to its SQL for DuckDB, where it keeps clear
// of the parts that DuckDB has in another form or deletes them whole. A change of
// such a part is an error that names it.
func TestCarry(t *testing.T) {
	const (
		base = "select a, x from stdin where x = 1 order by a"
		duck = "select a, (x->>'$') as \"x\" from stdin where (x->>'$') = 1 order by a"
	)
	for _, c := range []struct{ name, changed, want, clash string }{
		{"no change", base, duck, ""},
		{"another constant", "select a, x from stdin where x = 2 order by a", "select a, (x->>'$') as \"x\" from stdin where (x->>'$') = 2 order by a", ""},
		{"no ORDER BY", "select a, x from stdin where x = 1", "select a, (x->>'$') as \"x\" from stdin where (x->>'$') = 1", ""},
		{"no WHERE", "select a, x from stdin order by a", "select a, (x->>'$') as \"x\" from stdin order by a", ""},
		{"an item less", "select a from stdin where x = 1 order by a", "select a from stdin where (x->>'$') = 1 order by a", ""},
		{"text before a part in another form", "select a, x from stdin where not x = 1 order by a", "select a, (x->>'$') as \"x\" from stdin where not (x->>'$') = 1 order by a", ""},
		{"text after it", "select a, x from stdin where x + 1 = 2 order by a", "select a, (x->>'$') as \"x\" from stdin where (x->>'$') + 1 = 2 order by a", ""},
		{"a part in another form", "select a, x from stdin where y = 1 order by a", "", `"x" as "(x->>'$')"`},
		{"text in it", "select a, x::int from stdin where x = 1 order by a", "", `"x" as`},
		{"a query that has none of it", "select 1", "", `"x" as`},
	} {
		got, err := carry(base, duck, c.changed)
		switch {
		case c.clash != "" && (err == nil || !strings.Contains(err.Error(), c.clash)):
			t.Errorf("%s: %q, %v; want an error with %s", c.name, got, err, c.clash)
		case c.clash == "" && (err != nil || got != c.want):
			t.Errorf("%s: %q, %v\nwant %q", c.name, got, err, c.want)
		}
	}
	if got, err := carry("select 1", "select 1", "select 2"); err != nil || got != "select 2" {
		t.Errorf("a case without another form: %q, %v; want the changed SQL", got, err)
	}
}

// The texts may pair a part in more than one way, as each key that DuckDB is
// given four times for one of quern. Such a part goes whole, so that a change of
// it does not go to one of the copies alone. Two insertions at the same place
// have no order.
func TestCarry_WhereThePairingIsNotKnown(t *testing.T) {
	const (
		base = "select v from stdin order by v desc"
		duck = "select v from stdin order by k1(v) desc, k2(v) desc, k3(v) desc, k4(v) desc"
	)
	if got, err := carry(base, duck, "select v from stdin order by v asc"); err == nil {
		t.Errorf("a change of a key that DuckDB has four times: %q, want an error", got)
	}
	if got, err := carry(base, duck, "select v, 1 as w from stdin order by v desc"); err != nil || got != "select v, 1 as w from stdin order by k1(v) desc, k2(v) desc, k3(v) desc, k4(v) desc" {
		t.Errorf("a change of the select list: %q, %v", got, err)
	}
	if got, err := carry("select 1", "select 1 limit 5", "select 1 offset 2"); err == nil {
		t.Errorf("two insertions at the end: %q, want an error", got)
	}
}

// A part that the texts pair with a part in another place cuts what DuckDB has
// for one part into pieces. A change that deletes some of them is an error, and
// does not leave the rest of them.
func TestCarry_PiecesOfOneChange(t *testing.T) {
	for _, c := range []struct{ name, base, duck, changed string }{
		// `as flag from` pairs with `as r from`, and the FROM loses its start.
		{
			"a FROM in pieces",
			"select k, f(a, b) as flag from stdin.tasks as t",
			"select k, null as flag from (select unnest(r) from (select unnest(tasks) as r from stdin)) as t",
			"select k from stdin.tasks as t",
		},
		// The closing parentheses pair with those of the ORDER BY, and the call
		// that DuckDB puts around f loses its end.
		{
			"a call in pieces",
			"select v from stdin where v = any(f(w, x)) order by g(y, z)",
			"select v from stdin where v = any(h(f(w, x), lambda e: e)) order by g(y, z)",
			"select v from stdin where v = any(f(w, x))",
		},
		// "c" pairs with the alias of `t."c" as "c"`, and t."c" as goes with the *.
		{
			"an item in pieces",
			`select * exclude (a, b), "c", d from stdin as t`,
			`select "c" as "c", t."c" as "c", t.d from stdin as t`,
			`select "c", d from stdin as t`,
		},
	} {
		if got, err := carry(c.base, c.duck, c.changed); err == nil {
			t.Errorf("%s: %q, want an error", c.name, got)
		}
	}
}

// parts splits off spaces, commas and the parentheses that close a part, but
// never in a text in quotes, also one with a quote doubled in it, and joined they
// are the SQL.
func TestParts(t *testing.T) {
	sql := `select 'a b', "c ""d"" e"  from (select * from stdin where x = 'it''s,  so)' and f(y,z) > g(z)) where (x)::int = 'open)`
	want := []string{
		"select", " ", "'a b'", ",", " ", `"c ""d"" e"`, "  ", "from", " ", "(select", " ", "*", " ", "from", " ", "stdin", " ", "where", " ",
		"x", " ", "=", " ", "'it''s,  so)'", " ", "and", " ", "f(y", ",", "z", ")", " ", ">", " ", "g(z", ")", ")", " ", "where", " ",
		"(x)::int", " ", "=", " ", "'open)",
	}
	if got := parts(sql); !slices.Equal(got, want) {
		t.Errorf("parts:\n%q\nwant\n%q", got, want)
	}
}

// Of the cases of New, a change that the generator makes itself, as no WHERE,
// gives the SQL for DuckDB that the generator writes for it, or an error. Here, in
// the cases of one seed, which take half a minute with -race, it never gives
// another SQL. Most of these changes keep clear of the parts that DuckDB has in
// another form, or delete them whole. Of the 139,614 changes of the cases of seeds
// 1 to 30, 17 give another SQL (measured on 2027-01-01): each takes away the first
// or the last item, a * that DuckDB has as its columns one by one or the item next
// to one, and the texts pair one of those columns with the item next to the *.
func TestCarry_AsTheGeneratorWrites(t *testing.T) {
	t.Parallel()
	changes := []struct {
		name   string
		change func(*query)
	}{
		{"no WHERE", func(q *query) { q.where = nil }},
		{"no WHERE in FROM", func(q *query) {
			if s := q.source; s != nil && s.query != nil {
				inner, source := *s.query, *s
				inner.where, source.query = nil, &inner
				q.source = &source
			}
		}},
		{"no LIMIT or OFFSET", func(q *query) { *q = *q.unlimited() }},
		{"another LIMIT", func(q *query) {
			if q.limit != "" {
				q.limit = "7"
			}
		}},
		{"no ORDER BY", func(q *query) { q.order, q.settle, q.orderAll, q.orderTail = nil, 0, false, "" }},
		{"no HAVING", func(q *query) { q.having = nil }},
		{"DISTINCT", func(q *query) { q.distinct = !q.distinct }},
		// A key of GROUP BY may name an item by its place.
		{"no first item", func(q *query) {
			if len(q.items) > 1 && len(q.group) == 0 {
				q.items = q.items[1:]
			}
		}},
		{"no last item", func(q *query) {
			if len(q.items) > 1 && len(q.group) == 0 {
				q.items = q.items[:len(q.items)-1]
			}
		}},
	}
	carried, clashed := map[string]int{}, map[string]int{}
	for i := range 3000 {
		c := New(1, i)
		if c.DuckDB() == c.SQL() {
			continue
		}
		for _, ch := range changes {
			other := c.with(ch.change)
			if other.SQL() == c.SQL() {
				continue
			}
			got, err := carry(c.SQL(), c.DuckDB(), other.SQL())
			switch {
			case err != nil:
				clashed[ch.name]++
			case got != other.DuckDB():
				t.Errorf("case %d, %s:\n%s\n%s\ngave\n%s\nwant\n%s", i, ch.name, c.SQL(), c.DuckDB(), got, other.DuckDB())
			default:
				carried[ch.name]++
			}
		}
	}
	all, refused := 0, 0
	for _, ch := range changes {
		t.Logf("%s: %d carried, %d clashed", ch.name, carried[ch.name], clashed[ch.name])
		all, refused = all+carried[ch.name], refused+clashed[ch.name]
	}
	if all < 4*refused {
		t.Errorf("%d changes carried and %d clashed; want four times as many carried", all, refused)
	}
}
