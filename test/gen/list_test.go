package gen

import (
	"encoding/json/jsontext"
	"os"
	"path/filepath"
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
// run it, and the order of the rows. Each of the two may stop to convert.
func TestQuery_Expect(t *testing.T) {
	right := &oracle.Result{Columns: []oracle.Column{{Name: "id", Type: "BIGINT"}}}
	for _, n := range []string{"1", "2"} {
		right.Rows = append(right.Rows, []jsontext.Value{jsontext.Value(n)})
	}
	converts := &oracle.Result{Err: "Conversion Error: invalid date field format"}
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
	} {
		if v := judge(c.q.expect(), c.right, c.got); v.Class != c.want {
			t.Errorf("%s: %s (%s), want %s", c.name, v.Class, v.Problem, c.want)
		}
	}
}
