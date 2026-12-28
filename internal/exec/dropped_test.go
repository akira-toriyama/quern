package exec_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
)

// droppedRows is an input in which an empty value is missing or null, as many
// programs write it. Every row has a title, and the last three have no facet.
const droppedRows = `[
{"id":1,"title":"a","epic":"e-1","value":3,"effort":1,"due":"2026-12-20","facet":{"workspace":"Beta","workspaceIndex":1,"floating":true,"mark":"a","tags":["web"]}},
{"id":2,"title":"b","epic":"e-2","value":5,"effort":3,"due":"2027-01-20","facet":{"workspace":"Main","workspaceIndex":2,"floating":false,"mark":"b","tags":["web",null]}},
{"id":3,"title":"","epic":"e-1","value":0,"effort":5,"facet":{"workspace":"Main","workspaceIndex":3,"floating":false,"mark":"","tags":[]}},
{"id":4,"title":"c","value":null,"facet":null},
{"id":5,"title":"d","epic":null,"effort":2,"due":null},
{"id":6,"title":"e","epic":"e-3","value":7,"effort":null,"due":"2026-12-24"}
]`

// lost runs a WHERE over input and returns the rows and the warnings about NULL.
// It also holds each warning to its promise: the query that it suggests has that
// many more rows.
func lost(t *testing.T, input, from string) (rows int, warnings []quern.Warning) {
	t.Helper()
	run := func(sql string) *quern.Result {
		t.Helper()
		res, err := quern.Run(strings.NewReader(input), sql, quern.Options{})
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return res
	}
	sql := "select id " + from
	if strings.HasPrefix(from, "select") || strings.HasPrefix(from, "with") {
		sql = from
	}
	res := run(sql)
	for _, w := range res.Warnings {
		if w.Kind != diag.RowsDroppedByNull {
			continue
		}
		fixed := sql[:w.Span.Offset] + w.Hint + sql[w.Span.End():]
		if more := run(fixed).Rows - res.Rows; more != w.Rows || more == 0 {
			t.Errorf("%s\n    the warning counts %d rows, and %q has %d more", sql, w.Rows, fixed, more)
		}
		warnings = append(warnings, w)
	}
	return res.Rows, warnings
}

// Conditions as one writes them first. The ones without a hint have rows for which
// they are NULL too, but those rows would not stay with an empty value either.
func TestDropped_PlainConditions(t *testing.T) {
	for _, tt := range []struct {
		where string
		rows  int
		hint  string
	}{
		{"epic != 'e-1'", 2, "epic is distinct from 'e-1'"},
		{"facet.workspace != 'Beta'", 3, "facet.workspace is distinct from 'Beta'"},
		{"facet.mark <> 'a'", 3, "facet.mark is distinct from 'a'"},
		{"due != '2026-12-24'", 3, "due is distinct from '2026-12-24'"},
		{"epic not in ('e-1', 'e-2')", 2, "coalesce(epic, '') not in ('e-1', 'e-2')"},
		{"not facet.floating", 3, "facet.floating is not true"},
		{"not list_contains(facet.tags, 'web')", 3, "list_contains(facet.tags, 'web') is not true"},
		{"len(facet.tags) = 0", 3, "coalesce(len(facet.tags), 0) = 0"},
		{"facet.floating = false", 3, "facet.floating is not true"},
		{"value = 0", 2, "coalesce(value, 0) = 0"},
		{"effort <= 2", 2, "coalesce(effort, 0) <= 2"},
		{"facet.workspaceIndex < 2", 3, "coalesce(facet.workspaceIndex, 0) < 2"},

		{"facet.workspace = 'Beta'", 0, ""},
		{"facet.floating", 0, ""},
		{"facet.mark = 'a'", 0, ""},
		{"epic in ('e-1', 'e-2')", 0, ""},
		{"effort >= 3", 0, ""},
		{"due < '2027-01-01'", 0, ""},
		{"title like '%a%'", 0, ""},
		{"'web' = any(facet.tags)", 0, ""},
	} {
		_, got := lost(t, droppedRows, "from stdin where "+tt.where)
		switch {
		case tt.hint == "" && len(got) > 0:
			t.Errorf("%s: %+v, want no warning", tt.where, got)
		case tt.hint != "" && (len(got) != 1 || got[0].Rows != tt.rows || got[0].Hint != tt.hint):
			t.Errorf("%s: %+v, want %d rows and %q", tt.where, got, tt.rows, tt.hint)
		}
	}
}

// Every warning of a WHERE, as "rows: text => hint".
func TestDropped(t *testing.T) {
	const typed = `[
{"id":1,"s":"a","s2":"b","n":1,"m":2,"b":true,"c":true,"d":"2026-12-16","d2":"2026-12-17","l":["a"],"x":1,"o":{"k":"v"}},
{"id":2,"s":null,"s2":"","n":null,"m":0,"b":null,"c":true,"d":null,"d2":"2026-12-17","l":["b",null],"x":null,"o":null},
{"id":3,"s":null,"s2":"c","n":null,"m":null,"b":null,"c":null,"d":null,"d2":null,"l":null,"x":"8","o":{}}
]`
	for _, tt := range []struct {
		name, where string
		want        []string
	}{
		{"one side of AND", "s != 'q' and id < 9", []string{"2: s != 'q' => s is distinct from 'q'"}},
		{"two sides that one row needs", "s != 'q' and m < 5", []string{"2: s != 'q' and m < 5 => s is distinct from 'q' and coalesce(m, 0) < 5"}},
		{"the smallest part that has both", "id > 0 and (not b and not c)", []string{"1: not b and not c => b is not true and c is not true"}},
		{"each side of OR", "s != 'q' or not b", []string{"2: s != 'q' => s is distinct from 'q'", "2: not b => b is not true"}},
		{"AND with a side that is false", "s != 'q' and id = 1", nil},
		{"NOT around AND", "not (b and c)", []string{"2: b => coalesce(b, false)", "1: c => coalesce(c, false)"}},
		{"NOT twice", "not not (n = 0)", []string{"2: n = 0 => coalesce(n, 0) = 0"}},
		{"parentheses stay", "((s)) != ('q') and (id) > 0", []string{"2: ((s)) != ('q') => ((s)) is distinct from ('q')"}},
		{"no space around the operator", "s!='q'", []string{"2: s!='q' => s is distinct from 'q'"}},

		{"text beside text", "s != s2", []string{"1: s != s2 => coalesce(s, '') != s2"}},
		{"dates have no empty value", "d != d2", []string{"2: d != d2 => (d != d2) is not false"}},
		{"NOT IN of a date", "d not in ('2026-12-16')", []string{"2: d not in ('2026-12-16') => (d in ('2026-12-16')) is not true"}},
		{"a NULL inside a list", "not ('a' = any(l))", []string{"1: not ('a' = any(l)) => list_contains(l, 'a') is not true"}},
		{"a column that mixes types", "x != 7", []string{"1: x != 7 => x is distinct from 7"}},
		{"NOT IN beside a text that has the words", "x not in ('not in', 1)", []string{"1: x not in ('not in', 1) => (x in ('not in', 1)) is not true"}},
		{"LIKE", "s like '%'", []string{"2: s like '%' => coalesce(s, '') like '%'"}},
		{"a text in a text", "contains('abc', s)", []string{"2: contains('abc', s) => contains('abc', coalesce(s, ''))"}},
		{"the empty value inside a call", "cast(n as varchar) = '0'", []string{"2: cast(n as varchar) = '0' => cast(coalesce(n, 0) as varchar) = '0'"}},
		{"a number as a condition", "not n", []string{"2: not n => n is not true"}},
		{"the text of a date", "cast(d as varchar) != '2026-12-16'", []string{"2: cast(d as varchar) != '2026-12-16' => cast(d as varchar) is distinct from '2026-12-16'"}},
		{"a date that is NULL is not before another", "cast(d as varchar) < '2027' and id > 1", nil},
		{"a column that mixes types is not empty", "x = '' or x < 'z' and id = 2", nil},
		{"a field of an object that is NULL", "o.k != 'v'", []string{"2: o.k != 'v' => o.k is distinct from 'v'"}},

		{"tests that answer for NULL", "s is not null and coalesce(b, false) and b is true and n is distinct from null", nil},
		{"a NULL that the query wrote", "s < null or not (s in ('q', null)) or not (n >= null)", nil},
		{"an empty text is no date", "cast(s as date) != '2026-12-16' and id > 1", nil},
	} {
		sql := "select id from stdin where " + tt.where
		_, warnings := lost(t, typed, "from stdin where "+tt.where)
		var got []string
		for _, w := range warnings {
			got = append(got, fmt.Sprintf("%d: %s => %s", w.Rows, sql[w.Span.Offset:w.Span.End()], w.Hint))
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: %s\n    got  %q\n    want %q", tt.name, tt.where, got, tt.want)
		}
	}
}

// An error in a side of the condition does not stop the query if another side
// decides the row, or is NULL in it. The query of a hint has to run too.
func TestDropped_FailingSide(t *testing.T) {
	const mixed = `[
{"id":1,"s":"a","s2":"a","x":1,"n":1},
{"id":2,"s":null,"s2":"b","x":"abc","n":null},
{"id":3,"s":null,"s2":null,"x":8,"n":2},
{"id":4,"s":"b","s2":null,"x":"abc","n":5}
]`
	for _, tt := range []struct {
		where string
		rows  int // of the warning, or 0 without one
	}{
		// With the hint for s, the text in row 2 would be compared with a number.
		{"s != 'q' and x > 1 and id < 4", 0},
		{"(x > 100 or id = 2) and s != 'q' and id = 2", 0},
		// Row 2 is there because of its id, and x would be read first.
		{"s != 'a' and s != 'b' and x > 1 or id = 2", 0},
		// With an empty n the first side is true, and nothing reads x in row 2.
		{"(n < 1 or x > 1) and s != 'q' and s2 != 'q' and id < 4", 2},
		// Row 2 is false whatever x is.
		{"s != 'q' and x > 1 and id = 3", 1},
	} {
		_, got := lost(t, mixed, "from stdin where "+tt.where)
		rows := 0
		for _, w := range got {
			rows += w.Rows
		}
		if rows != tt.rows {
			t.Errorf("%s: %+v, want %d rows", tt.where, got, tt.rows)
		}
	}
}

// Two warnings can be about the same text. Their order is that of the query, in
// every run.
func TestDropped_SameText(t *testing.T) {
	const input = `[{"id":1,"a":"x","b":"x","c":"x","d":"x"},{"id":2,"a":null,"b":"x","c":null,"d":"x"},{"id":3,"a":"x","b":null,"c":"x","d":null}]`
	for range 20 {
		_, got := lost(t, input, "from stdin where a != 'q' and b != 'q' and c != 'q' and d != 'q'")
		if len(got) != 2 || !slices.Equal(got[0].Columns, []string{"a", "c"}) || !slices.Equal(got[1].Columns, []string{"b", "d"}) {
			t.Fatalf("%+v, want a warning about a and c and then one about b and d", got)
		}
	}
}

// An alias has the span of what it stands for, which is in the select list.
func TestDropped_Alias(t *testing.T) {
	for _, tt := range []struct{ sql, text, hint string }{
		{"select id, len(facet.tags) as n from stdin where n = 0", "n = 0", "coalesce(n, 0) = 0"},
		{"select id, len(facet.tags) as n from stdin where 0 = (n)", "0 = (n)", "0 = (coalesce(n, 0))"},
		{"select id, facet.floating as f from stdin where not f", "not f", "f is not true"},
		{"select id, facet.floating as f from stdin where f = false", "f = false", "f is not true"},
		{"select id, facet.floating = false as f from stdin where id > 0 and (f -- not facet\n)", "f", "f is not false"},
		{`select id, epic != 'e-1' as "is other" from stdin where id > 0 and "is other"`, `"is other"`, `"is other" is not false`},
	} {
		_, got := lost(t, droppedRows, tt.sql)
		if len(got) != 1 || tt.sql[got[0].Span.Offset:got[0].Span.End()] != tt.text || got[0].Hint != tt.hint {
			t.Errorf("%s: %+v, want %q in the place of %q", tt.sql, got, tt.hint, tt.text)
		}
	}
}

// The outer query sees a column of a query in FROM or in WITH by its name, and
// not the expression of the inner select list behind it. The message speaks of
// that name, and the hint puts it in coalesce: the inner column is not there to
// write, and the table alone is a whole row.
func TestDropped_QueryInFrom(t *testing.T) {
	const input = `[
{"id":1,"a b":null,"g":null},
{"id":2,"a b":100,"g":"y"},
{"id":3,"a b":-3,"g":"x"},
{"id":4,"a b":7,"g":"x"}
]`
	const amt = `(select "a b"::text as amt from stdin)`
	for _, tt := range []struct {
		sql, text, hint, name string
	}{
		{"select sub.amt as amt from " + amt + " as sub where sub.amt not ilike '%_n_%'", "sub.amt not ilike '%_n_%'", "coalesce(sub.amt, '') not ilike '%_n_%'", "sub.amt"},
		{"select amt from " + amt + " where amt not ilike '%_n_%'", "amt not ilike '%_n_%'", "coalesce(amt, '') not ilike '%_n_%'", "amt"},
		{"select unnamed_subquery.amt from " + amt + " where unnamed_subquery.amt not like 'x%'", "unnamed_subquery.amt not like 'x%'", "coalesce(unnamed_subquery.amt, '') not like 'x%'", "unnamed_subquery.amt"},
		{`with a as (select "a b"::text as x from stdin) select a.x from a where a.x not ilike '%_n_%'`, "a.x not ilike '%_n_%'", "coalesce(a.x, '') not ilike '%_n_%'", "a.x"},
		{"select amt from " + amt + " where 'x' not like amt", "'x' not like amt", "'x' not like coalesce(amt, '')", "amt"},
		{"select amt from " + amt + " where amt not in ('100')", "amt not in ('100')", "coalesce(amt, '') not in ('100')", "amt"},
		{`select n from (select "a b"::double as n from stdin) as t where t.n < 50 and t.n >= -10`, "t.n < 50 and t.n >= -10", "coalesce(t.n, 0) < 50 and coalesce(t.n, 0) >= -10", "t.n"},
		{`select id from (select id, "a b" > 5 as big from stdin) where not big`, "not big", "big is not true", "big"},
		{`select id from (select id, "a b" > 5 as big from stdin) where big = false`, "big = false", "big is not true", "big"},
		{"select k from (select amt as k from " + amt + ") where k <> 'X'", "k <> 'X'", "k is distinct from 'X'", "k"},
		{"select k from (select amt as k from " + amt + " as i where i.amt <> '100') as o", "i.amt <> '100'", "i.amt is distinct from '100'", "i.amt"},
	} {
		_, got := lost(t, input, tt.sql)
		message := "WHERE dropped 1 row because of a NULL in " + tt.name + ", which makes the condition NULL and not true. It is row 1 of the input."
		if len(got) != 1 || tt.sql[got[0].Span.Offset:got[0].Span.End()] != tt.text || got[0].Hint != tt.hint ||
			got[0].Message != message || !slices.Equal(got[0].Columns, []string{tt.name}) {
			t.Errorf("%s:\n    got  %+v\n    want %q in the place of %q, about %s", tt.sql, got, tt.hint, tt.text, tt.name)
		}
	}
	// A group is named by what the outer query groups by.
	sql := "select u, count(*) as c from (select upper(g) as u from stdin) as s group by s.u having s.u <> 'X'"
	_, got := lost(t, input, sql)
	want := "HAVING dropped 1 group because of a NULL in s.u, which makes the condition NULL and not true. It is the group where s.u is NULL."
	if len(got) != 1 || got[0].Hint != "s.u is distinct from 'X'" || got[0].Message != want {
		t.Errorf("%s:\n    got  %+v\n    want %s", sql, got, want)
	}
}

func TestDropped_Message(t *testing.T) {
	for _, tt := range []struct {
		where, message string
		columns        []string
	}{
		{
			"title != 'c' and not facet.floating",
			"WHERE dropped 2 rows because of a NULL in facet.floating, which makes the condition NULL and not true. The first is row 5 of the input.",
			[]string{"facet.floating"},
		},
		{
			"id = 6 and not facet.floating and len(facet.tags) = 0",
			"WHERE dropped 1 row because of a NULL in facet.floating or facet.tags, which makes the condition NULL and not true. It is row 6 of the input.",
			[]string{"facet.floating", "facet.tags"},
		},
		{
			"id = 2 and not ('x' = any(facet.tags))",
			"WHERE dropped 1 row because of a NULL in facet.tags, which makes the condition NULL and not true. It is row 2 of the input.",
			[]string{"facet.tags"},
		},
		{
			"id = 5 and epic in (null, '')", // the query wrote the other NULL
			"WHERE dropped 1 row because of a NULL in epic, which makes the condition NULL and not true. It is row 5 of the input.",
			[]string{"epic"},
		},
		{
			// The title is no date, and no NULL.
			"id = 1 and try_cast(title as date) != '2026-12-16'",
			"WHERE dropped 1 row because of a NULL in try_cast(title as date), which makes the condition NULL and not true. It is row 1 of the input.",
			[]string{"title"},
		},
	} {
		_, got := lost(t, droppedRows, "from stdin where "+tt.where)
		if len(got) != 1 || got[0].Message != tt.message || !slices.Equal(got[0].Columns, tt.columns) {
			t.Errorf("%s:\n    got  %+v\n    want %s %q", tt.where, got, tt.message, tt.columns)
		}
	}
}

// The notice changes nothing of the query, and a LIMIT does not hide it.
func TestDropped_Limit(t *testing.T) {
	rows, got := lost(t, droppedRows, "from stdin where epic != 'e-9'")
	if rows != 4 || len(got) != 1 || got[0].Rows != 2 {
		t.Errorf("%d rows and %+v, want 4 rows and a warning about 2", rows, got)
	}
	res, err := quern.Run(strings.NewReader(droppedRows), "select id from stdin where epic != 'e-9' limit 1", quern.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Rows != 1 || len(res.Warnings) != 1 || res.Warnings[0].Rows != 2 {
		t.Errorf("with LIMIT 1: %d rows and %+v, want 1 row and the same warning", res.Rows, res.Warnings)
	}
}

// A side of HAVING that reads only what the query groups by writes a group again
// to read it. The hint tests such a group as a whole, or puts it whole in
// coalesce: a rewrite inside it would no longer be the group, and the binder would
// refuse its column there.
func TestDropped_GroupWrittenAgain(t *testing.T) {
	const input = `[{"id":1,"x":1,"t":"a","a":{"b":1}},{"id":2,"x":2,"t":"b","a":{"b":2}},{"id":3,"x":null,"t":"a","a":{"b":null}},{"id":4,"x":3,"t":null,"a":{"b":3}}]`
	for _, tt := range []struct{ sql, text, hint string }{
		{"select count(*) as c from stdin group by x <= 1 having x <= 1", "x <= 1", "(x <= 1) is not false"},
		{"select count(*) as c from stdin group by x > 1 having not x > 1", "not x > 1", "(x > 1) is not true"},
		{"select count(*) as c from stdin where id > 0 group by t, x < 2 having x < 2 and t = 'a'", "x < 2", "(x < 2) is not false"},
		{"select count(*) as c from stdin group by t = 'a' and x not in (2, 3) having t = 'a' and x not in (2, 3) or null",
			"t = 'a' and x not in (2, 3)", "(t = 'a' and x not in (2, 3)) is not false"},
		{"select count(*) as c from stdin group by upper(t) having upper(t) in ('', 'B')", "upper(t) in ('', 'B')", "coalesce(upper(t), '') in ('', 'B')"},
		{"select count(*) as c from stdin group by upper(t) having contains(upper(t), '')", "contains(upper(t), '')", "contains(upper(t), '') is not false"},
		// A group that reads only groups can be changed inside: the rewrite still
		// reads groups. As a whole, the second one would bring back the group where t
		// is NULL too, which the empty text does not keep.
		{"select count(*) as c from stdin group by x, x <= 1 having x <= 1", "x <= 1", "coalesce(x, 0) <= 1"},
		{"select count(*) as c from stdin group by t, x, t = 'b' or x <= 1 having t = 'b' or x <= 1", "x <= 1", "coalesce(x, 0) <= 1"},
		{"select count(*) as c from stdin group by t, a, t = 'b' or a.b <= 1 having t = 'b' or a.b <= 1", "a.b <= 1", "coalesce(a.b, 0) <= 1"},
		{"select count(*) as c from stdin group by upper(t), x, upper(t) = 'B' or x <= 1 having upper(t) = 'B' or x <= 1", "x <= 1", "coalesce(x, 0) <= 1"},
		// A group is found as the binder finds it, by its expression, whatever the
		// space in it and the case of its names: in HAVING, and in another group.
		{"select count(*) as c from stdin group by x <= 1 having x  <=  1", "x  <=  1", "(x  <=  1) is not false"},
		{"select count(*) as c from stdin group by x <= 1 having X <= 1", "X <= 1", "(X <= 1) is not false"},
		{"select count(*) as c from stdin group by UPPER(t), x, upper(t) = 'B' or x <= 1 having upper(t) = 'B' or x <= 1", "x <= 1", "coalesce(x, 0) <= 1"},
		// Two items of a query in FROM with the same text are two groups to the
		// binder: HAVING does not write the group of s.k again, and reads s.k2 and x.
		{"select count(*) as c from (select upper(t) as k, upper(t) as k2, x from stdin) s group by s.k2, x, s.k = 'B' or x <= 1 having s.k2 = 'B' or x <= 1", "x <= 1", "coalesce(x, 0) <= 1"},
	} {
		_, got := lost(t, input, tt.sql)
		if len(got) != 1 || tt.sql[got[0].Span.Offset:got[0].Span.End()] != tt.text || got[0].Hint != tt.hint {
			t.Errorf("%s: %+v, want %q in the place of %q", tt.sql, got, tt.hint, tt.text)
		}
	}
}
