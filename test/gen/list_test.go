package gen

import (
	"encoding/json/jsontext"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/test/compare"
	"github.com/akira-toriyama/quern/test/oracle"
)

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A list is an array or one object after another. An input is a file beside the
// list, a file anywhere, or the JSON itself, and quern and DuckDB get the same.
func TestReadQueries(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir) // the list is named from here, and DuckDB starts elsewhere
	rows := `[{"id":1}]`
	writeFile(t, filepath.Join(dir, "rows.json"), rows)
	other := filepath.Join(t.TempDir(), "other.json")
	writeFile(t, other, `{"id":2}`)
	absolute := strings.ReplaceAll(other, `\`, `\\`)

	for _, c := range []struct{ name, list string }{
		{"an array", `[{"input":"rows.json","sql":"select id from stdin"},
			{"input":"` + absolute + `","sql":"select 1 as x from stdin","expect":"same"},
			{"name":"inline","input":[{"id":3}],"sql":"select id from stdin","duckdb":"select 3 as id","error":"","expect":"differs: D-013"}]`},
		{"one object after another", `{"input":"rows.json","sql":"select id from stdin"}
{"input":"` + absolute + `","sql":"select 1 as x from stdin","expect":"same"}
{"name":"inline","input":[{"id":3}],"sql":"select id from stdin","duckdb":"select 3 as id","expect":"differs: D-013"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(dir, "list.json")
			writeFile(t, path, c.list)
			queries, err := ReadQueries("list.json")
			if err != nil {
				t.Fatal(err)
			}
			if len(queries) != 3 {
				t.Fatalf("%d queries, want 3", len(queries))
			}
			for i, want := range []struct {
				json string
				duck oracle.Query
			}{
				{rows, oracle.Query{Input: filepath.Join(dir, "rows.json"), SQL: "select id from stdin"}},
				{`{"id":2}`, oracle.Query{Input: other, SQL: "select 1 as x from stdin"}},
				{`[{"id":3}]`, oracle.Query{JSON: `[{"id":3}]`, SQL: "select 3 as id"}},
			} {
				if q := queries[i]; q.json != want.json || q.oracle() != want.duck {
					t.Errorf("query %d: quern reads %s, and DuckDB is asked %+v; want %s and %+v", i, q.json, q.oracle(), want.json, want.duck)
				}
			}
			if e := queries[2].expect(); !e.differs || queries[2].Name != "inline" {
				t.Errorf("the third query: %+v, %+v", queries[2], e)
			}
		})
	}
}

// A query with a case takes the input of the case. DuckDB is given the SQL of the
// case for DuckDB, with the change that the query makes to the SQL of the case, or
// the SQL of duckdb if the query has it. A change of a part that DuckDB has in
// another form is an error that names the case.
func TestReadQueries_Case(t *testing.T) {
	// A case with a part in another form in its WHERE and one elsewhere.
	var c, other *Case
	for i := 0; c == nil; i++ {
		if d := New(1, i); d.Error == "" && d.query.where != nil && d.query.where.differs() {
			if o := d.with(func(q *query) { q.where = nil }); o.DuckDB() != o.SQL() {
				c, other = d, o
			}
		}
	}
	name := fmt.Sprintf("1/%d", c.Index)
	lines := []string{
		`{"case": "` + name + `", "sql": ` + quote(c.SQL()) + `}`,
		`{"case": "` + name + `", "sql": ` + quote(other.SQL()) + `}`,
		`{"case": "` + name + `", "sql": "select 1", "duckdb": "select 2"}`,
	}
	path := filepath.Join(t.TempDir(), "list.json")
	writeFile(t, path, strings.Join(lines, "\n"))
	queries, err := ReadQueries(path)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{c.DuckDB(), other.DuckDB(), "select 2"} {
		if q := queries[i]; q.json != c.Input() || q.oracle() != (oracle.Query{JSON: c.Input(), SQL: want}) {
			t.Errorf("query %d of case %s: quern reads %s, and DuckDB is asked %+v; want %s and %s", i, name, q.json, q.oracle(), c.Input(), want)
		}
	}
	// The report prints what DuckDB was given where it is not the SQL of the query.
	l := listed{q: queries[1], verdict: Verdict{Class: ToFix, Problem: "no"}}
	if text := l.describe(); !strings.Contains(text, `{"case":"`+name+`","sql":`) || !strings.Contains(text, "\n  DuckDB was given: "+other.DuckDB()+"\n") {
		t.Errorf("the report of a query of case %s:\n%s", name, text)
	}

	another := c.with(func(q *query) { q.where = leaf(scalar(kBool), "true") })
	writeFile(t, path, `{"case": "`+name+`", "sql": `+quote(another.SQL())+`}`)
	if _, err := ReadQueries(path); err == nil || !strings.Contains(err.Error(), "case "+name+": the case gives DuckDB ") || !strings.HasSuffix(err.Error(), ": give duckdb, the SQL that has its result in DuckDB") {
		t.Errorf("another WHERE of case %s: %v, want an error that names the part", name, err)
	}
}

func quote(s string) string {
	text, _ := jsontext.AppendQuote(nil, s)
	return string(text)
}

// What a list cannot run is an error that says which query it is.
func TestReadQueries_Refuses(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct{ name, list, want string }{
		{"no query", "[]", "no query"},
		{"nothing", "", "no query"},
		{"a null", `[null]`, "query 0 of"},
		{"no sql", `[{"input":[]}]`, "no sql"},
		{"no input", `[{"input":"rows.json","sql":"select 1"},{"sql":"select 1"}]`, "query 1 of"},
		{"an input that is not there", `[{"input":"nope.json","sql":"select 1"}]`, "nope.json"},
		{"a key of testdata/parity alone", `[{"input":[],"sql":"select 1","returns":{"columns":[],"rows":[]}}]`, "returns"},
		{"another expect", `[{"input":[],"sql":"select 1","expect":"unsupported"}]`, `"unsupported"`},
		{"a number", `[{"input":[],"sql":"select 1"}] 7`, "an array of objects"},
		{"a case and an input", `[{"case":"1/7","input":[],"sql":"select 1"}]`, "gives the input"},
		{"a case without its seed", `[{"case":"7","sql":"select 1"}]`, `as "2/76897"`},
		{"a case beyond int", `[{"case":"1/99999999999999999999","sql":"select 1"}]`, "out of range"},
	} {
		t.Run(c.name, func(t *testing.T) {
			writeFile(t, filepath.Join(dir, "rows.json"), "[]")
			path := filepath.Join(dir, "list.json")
			writeFile(t, path, c.list)
			queries, err := ReadQueries(path)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("ReadQueries = %d queries, %v; want an error with %q", len(queries), err, c.want)
			}
		})
	}
}

// A query of a list is judged as a case of New with the same parts: a listed
// difference, an error that quern has to stop with and the one that lets DuckDB
// run it, and the order of the rows. Each of the two may stop to convert, and
// DuckDB may refuse a query whose expect names a difference of refusals.
func TestQuery_Expect(t *testing.T) {
	right := &oracle.Result{Columns: []oracle.Column{{Name: "id", Type: "BIGINT"}}}
	for _, n := range []string{"1", "2"} {
		right.Rows = append(right.Rows, []jsontext.Value{jsontext.Value(n)})
	}
	converts := &oracle.Result{Err: "Conversion Error: invalid date field format"}
	internal := &oracle.Result{Err: "INTERNAL Error: BoundReferenceExpression should not be used here yet!"}
	for _, c := range []struct {
		name  string
		q     Query
		right *oracle.Result
		got   *compare.Output
		want  Class
	}{
		{"the same rows", Query{SQL: "select id from stdin"}, right, result("1", "2"), Same},
		{"another order without ORDER BY", Query{SQL: "select id from stdin"}, right, result("2", "1"), Same},
		{"another order with ORDER BY", Query{SQL: "select id from stdin order by id"}, right, result("2", "1"), ToFix},
		{"a listed difference", Query{SQL: "select id from stdin", differs: "D-013"}, right, result("1", "2"), Listed},
		{"a listed stop", Query{SQL: "select x", Error: "type-mismatch", differs: "D-020"}, right, stop("type-mismatch"), Listed},
		{"an error that DuckDB does not give", Query{SQL: "select x", Error: "type-mismatch"}, right, stop("type-mismatch"), Mistake},
		{"only quern stops to convert", Query{SQL: "select id from stdin"}, right, stop("conversion"), QuernStops},
		{"only quern stops to convert, as D-038 lets it", Query{SQL: "select id from stdin", differs: "D-038"}, right, stop("conversion"), Listed},
		{"only DuckDB stops to convert", Query{SQL: "select id from stdin"}, converts, result("1", "2"), ToFix},
		{"only DuckDB stops to convert, as D-029 lets it", Query{SQL: "select id from stdin", differs: "D-029"}, converts, result("1", "2"), Listed},
		{"only quern stops to convert, and D-029 lets DuckDB stop", Query{SQL: "select id from stdin", differs: "D-029"}, right, stop("conversion"), QuernStops},
		{"both stop to convert", Query{SQL: "select id from stdin"}, converts, stop("conversion"), Same},
		{"DuckDB refuses the query, as D-056 lets it", Query{SQL: "select id from stdin", differs: "D-056"}, internal, result("1", "2"), Listed},
		{"DuckDB refuses the query, as D-056 lets it, and quern stops", Query{SQL: "select id from stdin", differs: "D-056"}, internal, stop("sql-syntax"), ToFix},
		{"DuckDB refuses the query for another reason than D-056 has", Query{SQL: "select id from stdin", differs: "D-056"}, &oracle.Result{Err: "Binder Error: no"}, result("1", "2"), Mistake},
		{"DuckDB refuses the query, and no difference lets it", Query{SQL: "select id from stdin"}, internal, result("1", "2"), Mistake},
		{"DuckDB refuses the query, and D-029 lets it stop to convert", Query{SQL: "select id from stdin", differs: "D-029"}, internal, result("1", "2"), Mistake},
		{"DuckDB runs the SQL that has the result of D-056", Query{SQL: "select id from stdin", differs: "D-056", DuckDB: "select id from (select id from stdin) as t"}, right, result("1", "2"), Listed},
	} {
		if v := judge(c.q.expect(), c.right, c.got); v.Class != c.want {
			t.Errorf("%s: %s (%s), want %s", c.name, v.Class, v.Problem, c.want)
		}
	}
}

// A query of a list whose rows differ is printed with both results, so that the
// rows that differ are not taken for the whole result. Each has its columns and
// up to answerRows rows. A query that one of the two does not answer has none.
func TestListed_DescribesBothAnswers(t *testing.T) {
	ids := func(n int) (*oracle.Result, *compare.Output) {
		right := &oracle.Result{Columns: []oracle.Column{{Name: "id", Type: "BIGINT"}}}
		var rows []string
		for i := range n {
			right.Rows = append(right.Rows, []jsontext.Value{jsontext.Value(strconv.Itoa(i))})
			rows = append(rows, strconv.Itoa(i+1))
		}
		return right, result(rows...)
	}
	q := &Query{Input: jsontext.Value(`[{"id":1}]`), SQL: "select id from stdin"}
	describe := func(right *oracle.Result, got *compare.Output) string {
		return listed{q: q, verdict: judge(q.expect(), right, got), right: right, got: got}.describe()
	}

	right, got := ids(3)
	text := describe(right, got)
	if want := "  DuckDB answers 3 rows:\n    [\"id\"]\n    [\"0\"]\n    [\"1\"]\n    [\"2\"]\n  quern answers 3 rows:\n    [\"id\"]\n    [\"1\"]\n    [\"2\"]\n    [\"3\"]\n"; !strings.HasSuffix(text, want) {
		t.Errorf("rows that differ:\n%s\nwant it to end with\n%s", text, want)
	}

	right, got = ids(answerRows + 7)
	text = describe(right, got)
	if n := strings.Count(text, "\n    [\""); n != 2*(answerRows+1) {
		t.Errorf("%d lines of columns and rows, want %d:\n%s", n, 2*(answerRows+1), text)
	}
	if want := fmt.Sprintf("  DuckDB answers %d rows:\n", answerRows+7); !strings.Contains(text, want) || strings.Count(text, "    and 7 more\n") != 2 {
		t.Errorf("many rows: want %q and two lines of 7 more:\n%s", want, text)
	}

	right, got = ids(1)
	if text := describe(right, stop("conversion")); strings.Contains(text, "answers") {
		t.Errorf("quern stops, and the report prints answers:\n%s", text)
	}
	if text := describe(&oracle.Result{Err: "Binder Error: no"}, got); strings.Contains(text, "answers") {
		t.Errorf("DuckDB refuses, and the report prints answers:\n%s", text)
	}
	if text := describe(right, got); !strings.Contains(text, "  DuckDB answers 1 row:\n") {
		t.Errorf("one row:\n%s", text)
	}
}

// Of the lists that an unnest opens, tiesInPrint finds one that holds 0 and
// -0.0, which tie in an ORDER BY and print otherwise.
func TestTiesInPrint(t *testing.T) {
	numbers := func(texts ...string) value {
		var out []value
		for _, s := range texts {
			out = append(out, number(s))
		}
		return list(out...)
	}
	for _, tc := range []struct {
		name  string
		lists []value
		want  bool
	}{
		{"0 and -0.0", []value{numbers("0", "-0.0")}, true},
		{"-0.0 and 0.0 after another list", []value{numbers("1"), numbers("-0.0", "2", "0.0")}, true},
		{"0 twice", []value{numbers("0", "0")}, false},
		{"0 and -0.0 in two lists", []value{numbers("0"), numbers("-0.0")}, false},
		{"2.5 and 2.50", []value{numbers("2.5", "2.50")}, false},
		{"a text 0 beside -0.0", []value{list(text("0"), number("-0.0"))}, false},
		{"no list", []value{null, number("0")}, false},
	} {
		if got := tiesInPrint(tc.lists); got != tc.want {
			t.Errorf("%s: tiesInPrint = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A candidate of the shrinking with an unnest in FROM keeps the ORDER BY of list
// and string_agg, as New makes them there: without it the rows of FROM may come
// in another order in DuckDB.
func TestFoldsUnordered(t *testing.T) {
	piece := leaf(scalar(kDouble), "piece")
	piece.reads, piece.place = "piece", true
	agg := func(name string, ordered bool, distinct bool) *node {
		a := &aggCall{name: name, args: []*node{piece}, typ: scalar(kText), distinct: distinct, mixed: -1}
		if ordered {
			a.order = []order{{expr: piece, value: piece}}
		}
		return a.build().node
	}
	unnest := &opened{call: call(scalar(kDouble), "unnest({0})", leaf(scalar(kList), "done")), elem: piece, table: "w", column: "piece"}
	for _, tc := range []struct {
		name string
		item *node
		from []*opened
		want bool
	}{
		{"string_agg without ORDER BY after an unnest", agg("string_agg", false, false), []*opened{unnest}, true},
		{"list without ORDER BY after an unnest", agg("list", false, false), []*opened{unnest}, true},
		{"string_agg with ORDER BY after an unnest", agg("string_agg", true, false), []*opened{unnest}, false},
		{"list with DISTINCT after an unnest", agg("list", false, true), []*opened{unnest}, false},
		{"string_agg without ORDER BY and without an unnest", agg("string_agg", false, false), nil, false},
		{"min after an unnest", agg("min", false, false), []*opened{unnest}, false},
	} {
		q := &query{items: []item{{expr: tc.item, alias: "x"}}, from: tc.from, grouped: true}
		if got := q.foldsUnordered(); got != tc.want {
			t.Errorf("%s: foldsUnordered = %v, want %v", tc.name, got, tc.want)
		}
	}
}
