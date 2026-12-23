//go:build parity

package oracle

import (
	"os/exec"
	"strings"
	"testing"
)

const board = `[{"id":"it's","updated":"2026-12-16T17:10:00+09:00","n":1},{"id":"b","updated":"2026-12-14T00:00:00+09:00","n":2}]`

func run(t *testing.T, db *DuckDB, q Query) *Result {
	t.Helper()
	res, err := db.Run(t.Context(), q)
	if err != nil {
		t.Fatalf("Run(%q): %v", q.SQL, err)
	}
	return res
}

func show(res *Result) string {
	var b strings.Builder
	for _, col := range res.Columns {
		b.WriteString(col.Name + " " + col.Type + ";")
	}
	for _, row := range res.Rows {
		b.WriteString("\n")
		for _, v := range row {
			b.WriteString(string(v) + ";")
		}
	}
	return b.String()
}

// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestRun(t *testing.T) {
	db := Open(t)
	cases := []struct {
		name string
		sql  string
		want string
	}{
		{
			name: "types and values",
			sql:  "select n, sum(n) over () as total, updated from stdin where n = 1",
			want: "n BIGINT;total HUGEINT;updated TIMESTAMP WITH TIME ZONE;\n1;\"1\";\"2026-12-16 17:10:00+09\";",
		},
		{name: "a literal is read in Zone", sql: "select n from stdin where updated >= '2026-12-14'", want: "n BIGINT;\n1;\n2;"},
		{name: "no rows", sql: "select id from stdin where n = 9", want: "id VARCHAR;"},
		{name: "two columns of one name", sql: "select n, id as n from stdin limit 1", want: "n BIGINT;n VARCHAR;\n1;\"it's\";"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := run(t, db, Query{JSON: board, SQL: c.sql})
			if res.Err != "" {
				t.Fatalf("DuckDB refused the query: %s", res.Err)
			}
			if got := show(res); got != c.want {
				t.Errorf("result = %s\nwant     %s", got, c.want)
			}
		})
	}
}

// Without the options, one row in a hundred that has a key turns its object into
// a MAP, and an object of 16 MiB is refused.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestRun_ReadsObjectsAsQuernDoes(t *testing.T) {
	db := Open(t)
	rare := "[" + strings.Repeat(`{"meta":{}},`, 99) + `{"meta":{"env":"prod"}}]`
	large := `{"n":1,"text":"` + strings.Repeat("x", 17<<20) + `"}`
	cases := []struct {
		name string
		q    Query
		want string
		// byDefault is a part of the result or of the refusal with DefaultReader.
		byDefault string
	}{
		{name: "a rare key", q: Query{JSON: rare, SQL: "select meta from stdin limit 1"}, want: "meta STRUCT(env VARCHAR);\n{\"env\":null};", byDefault: "meta MAP(VARCHAR, VARCHAR);"},
		{name: "a large object", q: Query{JSON: large, SQL: "select n from stdin"}, want: "n BIGINT;\n1;", byDefault: "maximum_object_size"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("TMPDIR", t.TempDir()) // the input is removed after the test, so no other run may share it
			if res := run(t, db, c.q); res.Err != "" || show(res) != c.want {
				t.Errorf("result = %s%s\nwant     %s", show(res), res.Err, c.want)
			}
			c.q.DefaultReader = true
			if res := run(t, db, c.q); !strings.Contains(show(res)+res.Err, c.byDefault) {
				t.Errorf("with DefaultReader = %s%s\nwant a part  %s", show(res), res.Err, c.byDefault)
			}
		})
	}
}

// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestRun_ARefusalIsAResult(t *testing.T) {
	db := Open(t)
	cases := []struct {
		name string
		q    Query
		want string
	}{
		{name: "the query", q: Query{JSON: board, SQL: "select nope from stdin"}, want: "Binder Error"},
		{name: "the input", q: Query{JSON: `[{"id": oops}]`, SQL: "select id from stdin"}, want: "Malformed JSON"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if res := run(t, db, c.q); !strings.Contains(res.Err, c.want) {
				t.Errorf("Err = %q, want it to contain %q", res.Err, c.want)
			}
		})
	}
}

// What cannot be compared with is an error, not a refusal: a test that expects
// DuckDB to refuse would pass on it.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestRun_NoAnswerIsAnError(t *testing.T) {
	db := Open(t)
	cases := []struct {
		name string
		q    Query
	}{
		{name: "a file that is not there", q: Query{Input: "testdata/nope.json", SQL: "select id from stdin"}},
		{name: "two statements", q: Query{JSON: board, SQL: "select id from stdin; select n from stdin"}},
		{name: "a value that is not JSON", q: Query{JSON: board, SQL: "select 'nan'::double as x from stdin"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if res, err := db.Run(t.Context(), c.q); err == nil {
				t.Errorf("Run = %+v, want an error", res)
			}
		})
	}
}

// The command in a failure report is only useful if it gives the same answer.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestCommand_GivesTheSameAnswer(t *testing.T) {
	db := Open(t)
	for _, q := range []Query{
		{JSON: board, SQL: "select id, updated from stdin where id = 'it''s'"},
		{Input: "testdata/jq/furrow/inputs/ls.json", SQL: "select id, created from stdin limit 1"},
	} {
		res := run(t, db, q)
		if len(res.Rows) != 1 {
			t.Fatalf("%q returned %d rows, want 1", q.SQL, len(res.Rows))
		}
		cmd := exec.CommandContext(t.Context(), "sh", "-c", db.Command(q))
		cmd.Dir = db.Root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", db.Command(q), err, out)
		}
		for _, v := range res.Rows[0] {
			if !strings.Contains(string(out), string(v)) {
				t.Errorf("the command printed %s, want it to contain %s", out, v)
			}
		}
	}
}
