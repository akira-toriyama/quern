package main

import (
	"encoding/json/jsontext"
	"slices"
	"strings"
	"testing"
)

func TestRewrite(t *testing.T) {
	rows := &dump{rows: jsontext.Value(`[{"a":1}]`)}
	other := &dump{rows: jsontext.Value(`[{"b":2}]`)}
	// table finds the nth name in the SQL.
	table := func(sql, name string, nth int, aliased bool) tableName {
		at := -1
		for range nth {
			at += 1 + strings.Index(sql[at+1:], name)
		}
		path := strings.Split(strings.ReplaceAll(name, `"`, ""), ".")
		return tableName{path: path, at: at, length: len(name), aliased: aliased}
	}
	cases := []struct {
		name, sql  string
		tables     func(sql string) []tableName
		qualifiers string
		dumps      map[string]*dump
		want       string
		input      string
		why        string
	}{
		{
			name: "one table", sql: "SELECT a FROM t WHERE a = 1;",
			tables: func(sql string) []tableName { return []tableName{table(sql, "t", 1, false)} },
			dumps:  map[string]*dump{"t": rows},
			want:   "SELECT a FROM stdin WHERE a = 1", input: `[{"a":1}]`,
		},
		{
			name: "the name of the table in front of a column", sql: `SELECT "my t".a FROM "my t"`,
			tables:     func(sql string) []tableName { return []tableName{table(sql, `"my t"`, 2, false)} },
			qualifiers: "my\x00t", dumps: map[string]*dump{"my t": rows},
			want: `SELECT "my t".a FROM stdin AS "my t"`, input: `[{"a":1}]`,
		},
		{
			name: "one table twice, with aliases", sql: "SELECT x.a FROM main.u x JOIN main.u y USING (a)",
			tables: func(sql string) []tableName {
				return []tableName{table(sql, "main.u", 1, true), table(sql, "main.u", 2, true)}
			},
			qualifiers: "x", dumps: map[string]*dump{"main.u": rows},
			want: "SELECT x.a FROM stdin x JOIN stdin y USING (a)", input: `[{"a":1}]`,
		},
		{
			name: "two tables", sql: `SELECT * FROM uu, "V"`,
			tables: func(sql string) []tableName {
				return []tableName{table(sql, "uu", 1, false), table(sql, `"V"`, 1, false)}
			},
			dumps: map[string]*dump{"uu": rows, "v": other},
			want:  `SELECT * FROM stdin.uu, stdin."V"`, input: `{"uu":[{"a":1}],"V":[{"b":2}]}`,
		},
		{
			name: "two tables of one name", sql: "SELECT * FROM q.w, r.w",
			tables: func(sql string) []tableName {
				return []tableName{table(sql, "q.w", 1, false), table(sql, "r.w", 1, false)}
			},
			dumps: map[string]*dump{"q.w": rows, "r.w": other},
			why:   "two tables of one name in two schemas",
		},
		{
			name: "a table that JSON changes", sql: "SELECT a FROM t",
			tables: func(sql string) []tableName { return []tableName{table(sql, "t", 1, false)} },
			dumps:  map[string]*dump{"t": {why: "no"}},
			why:    "no",
		},
		{
			name: "no table", sql: "SELECT upper('a');",
			tables: func(string) []tableName { return nil },
			want:   "SELECT upper('a') FROM stdin", input: `[{"one":1}]`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q := &candidate{dumps: c.dumps}
			q.sql = c.sql
			q.tables = c.tables(c.sql)
			q.bare = len(q.tables) == 0
			q.qualifiers = map[string]bool{strings.ReplaceAll(c.qualifiers, "\x00", " "): true}
			sql, input, why := rewrite(q)
			if sql != c.want || string(input) != c.input || why != c.why {
				t.Errorf("rewrite = %q, %s, %q\nwant      %q, %s, %q", sql, input, why, c.want, c.input, c.why)
			}
		})
	}
}

func TestChangedType(t *testing.T) {
	describe := func(name, typ string) string {
		return `[{"column_name":"` + name + `","column_type":"` + typ + `","null":"YES"}]`
	}
	cases := []struct{ name, before, after, want string }{
		{"a width", describe("a", "INTEGER"), describe("a", "BIGINT"), ""},
		{"a decimal", describe("a", "DECIMAL(4,1)"), describe("a", "DOUBLE"), ""},
		{"widths inside", describe("a", "STRUCT(x TINYINT, y FLOAT[3])[]"), describe("a", "STRUCT(x BIGINT, y DOUBLE[])[]"), ""},
		{"a whole number that is read as a decimal one", describe("a", "HUGEINT"), describe("a", "DOUBLE"), "WHOLE to NUMBER"},
		{"another type", describe("a", "BLOB"), describe("a", "VARCHAR"), "BLOB to VARCHAR"},
		{"another name", describe("a", "INTEGER"), describe("b", "BIGINT"), "the columns differ"},
		{"an error", describe("a", "INTEGER"), "Binder Error: no", "the columns differ"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := changedType(c.before, c.after); got != c.want {
				t.Errorf("changedType = %q, want %q", got, c.want)
			}
		})
	}
}

func TestChangesByItself(t *testing.T) {
	cases := []struct {
		sql  string
		want bool
	}{
		{"INSERT INTO t VALUES (1)", false},
		{"INSERT INTO t SELECT random() FROM u", true},
		{"CREATE TABLE t AS SELECT Current_Timestamp AS a", true},
		{"CREATE TABLE t AS SELECT gen_random_uuid() AS a", true},
		// It prepares no table.
		{"SELECT now()", false},
	}
	for _, c := range cases {
		if got := changesByItself([]record{{sql: "CREATE TABLE u (a INTEGER)"}, {sql: c.sql}}); got != c.want {
			t.Errorf("changesByItself(%q) = %t, want %t", c.sql, got, c.want)
		}
	}
}

func TestDropRepeats(t *testing.T) {
	of := func(line int, input, sql string) pick {
		p := pick{input: jsontext.Value(input)}
		p.Line, p.SQL = line, sql
		return p
	}
	loop := &source{}
	for i := range maxPerLine + 2 {
		loop.picks = append(loop.picks, of(1, "[1]", "SELECT "+strings.Repeat("a", i+1)))
	}
	same := &source{picks: []pick{
		of(1, "[1]", "SELECT x"),
		of(2, "[1]", "SELECT x"),
		of(3, "[2]", "SELECT x"),
		of(4, "[1]", "SELECT upper('a')"),
		of(5, "[1]", "SELECT upper('A')"),
	}}
	var many []*source
	for i := range maxPerSQL + 3 {
		many = append(many, &source{picks: []pick{of(1, strings.Repeat("1", i+1), "SELECT y")}})
	}
	dropRepeats(append([]*source{loop, same}, many...), newTally())
	if len(loop.picks) != maxPerLine {
		t.Errorf("one line kept %d queries, want %d", len(loop.picks), maxPerLine)
	}
	var kept []int
	for _, p := range same.picks {
		kept = append(kept, p.Line)
	}
	if want := []int{1, 3, 4, 5}; !slices.Equal(kept, want) {
		t.Errorf("the same query on the same input: kept the lines %v, want %v", kept, want)
	}
	left := 0
	for _, s := range many {
		left += len(s.picks)
	}
	if left != maxPerSQL {
		t.Errorf("one query on many inputs was kept %d times, want %d", left, maxPerSQL)
	}
}
