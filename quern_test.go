package quern

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

const board = `[{"id":"t-1","labels":["cli"],"n":1},{"id":"t-2","labels":[],"n":2}]`

func text(t *testing.T, r *Result, f Format) string {
	t.Helper()
	out, err := r.Render(f)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	var b bytes.Buffer
	if err := out.Write(&b); err != nil {
		t.Fatalf("Write: %v", err)
	}
	return b.String()
}

func TestRun(t *testing.T) {
	result, err := Run(strings.NewReader(board), "select n, labels, id from stdin", Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Rows != 2 {
		t.Errorf("Rows = %d, want 2", result.Rows)
	}
	if len(result.Warnings) != 0 {
		t.Errorf("Warnings = %+v, want none", result.Warnings)
	}
	if got, want := text(t, result, Format{}), "n\tlabels\tid\n1\t[\"cli\"]\tt-1\n2\t[]\tt-2\n"; got != want {
		t.Errorf("TSV = %q, want %q", got, want)
	}
}

// A nested value reaches TSV as JSON that another program can read, on one line
// and in one cell however the input was laid out.
func TestRun_NestedValueInTSVIsJSON(t *testing.T) {
	input := "[{\"id\":\"t-1\",\"meta\":{\r\n\t\"note\" :\t\"Ann \\\"Crumb\\\"\\tLee\",\n\t\"n\": [ 1,\n2 ]\n}}]"
	result, err := Run(strings.NewReader(input), "select id, meta from stdin", Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got, want := text(t, result, Format{}), "id\tmeta\nt-1\t"+`{"note":"Ann \"Crumb\"\tLee","n":[1,2]}`+"\n"; got != want {
		t.Errorf("TSV = %q, want %q", got, want)
	}
}

// A caller of the library branches on the kind of the *Error, as the command
// does.
func TestRun_ErrorsAreTyped(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		sql      string
		wantKind string
	}{
		{name: "syntax this build does not run", input: board, sql: "select distinct id from stdin", wantKind: "unsupported-syntax"},
		{name: "unknown column", input: board, sql: "select title from stdin", wantKind: "column-not-found"},
		{name: "unknown place", input: `{"tasks":[]}`, sql: "select id from stdin.taks", wantKind: "column-not-found"},
		{name: "unknown table", input: board, sql: "select id from board", wantKind: "table-not-found"},
		{name: "broken input", input: `[{"id":`, sql: "select id from stdin", wantKind: "input-parse"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			result, err := Run(strings.NewReader(c.input), c.sql, Options{})
			if err == nil {
				t.Fatalf("Run returned %d rows, want an error", result.Rows)
			}
			qe, ok := errors.AsType[*Error](err)
			if !ok {
				t.Fatalf("error %v is %T, want *quern.Error", err, err)
			}
			if string(qe.Kind) != c.wantKind {
				t.Errorf("Kind = %q, want %q", qe.Kind, c.wantKind)
			}
		})
	}
}

func TestRun_EmptyInputReturnsNoRowsAndWarnings(t *testing.T) {
	result, err := Run(strings.NewReader(""), "select id from stdin", Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Rows != 0 {
		t.Errorf("Rows = %d, want 0", result.Rows)
	}
	if len(result.Warnings) != 2 || result.Warnings[0].Kind != "input-empty" || result.Warnings[1].Kind != "columns-unchecked" {
		t.Errorf("Warnings = %+v, want input-empty and columns-unchecked", result.Warnings)
	}
}

// The loader keeps only the columns that the query names, so each way to name
// one has to reach it, and a misspelled name still finds the others.
func TestRun_ColumnsOfTheQuery(t *testing.T) {
	cases := []struct{ name, input, sql, want string }{
		{"a place in the input", `{"total":2,"tasks":[{"id":"a","n":1},{"id":"b","n":2}]}`, "select id from stdin.tasks", "id\na\nb\n"},
		{"the table in front of a column", board, "select t.id, N as m from stdin as t", "id\tm\nt-1\t1\nt-2\t2\n"},
		{"all but one", board, "select * exclude (labels) from stdin", "id\tn\nt-1\t1\nt-2\t2\n"},
		{"keys that differ in case", `[{"id":1,"ID":2,"x":3}]`, "select * exclude (id, ID) from stdin", "x\n3\n"},
		{"one of two keys that differ in case", `[{"id":1,"ID":2,"x":3}]`, "select * exclude (id) from stdin", "ID\tx\n2\t3\n"},
		{"a column that the condition reads", board, "select * exclude (N, stdin.labels) from stdin where n = 2", "id\nt-2\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			result, err := Run(strings.NewReader(c.input), c.sql, Options{})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got := text(t, result, Format{}); got != c.want {
				t.Errorf("TSV = %q, want %q", got, c.want)
			}
		})
	}

	_, err := Run(strings.NewReader(board), "select lables from stdin", Options{})
	e, ok := errors.AsType[*Error](err)
	if !ok || len(e.Candidates) == 0 || e.Candidates[0] != "labels" {
		t.Errorf("error = %+v, want the candidate labels", err)
	}
}

// The error for an input that is too large names a column to leave out, and doing
// that has to help. A column that the query uses elsewhere is needed all the same.
func TestRun_ExcludeMakesRoom(t *testing.T) {
	input := `[{"id":1,"body":"` + strings.Repeat("x", 100_000) + `"},{"id":2,"body":null}]`
	opts := Options{limit: 50_000}
	tooLarge := func(sql string) *Error {
		t.Helper()
		_, err := Run(strings.NewReader(input), sql, opts)
		e, ok := errors.AsType[*Error](err)
		if !ok || e.Kind != "input-too-large" {
			t.Fatalf("%s: error = %v, want input-too-large", sql, err)
		}
		return e
	}
	if e := tooLarge("select * from stdin"); !strings.HasPrefix(e.Hint, "leave out body,") {
		t.Errorf("Hint = %q, want it to name the column body", e.Hint)
	}
	tooLarge("select * exclude (body) from stdin where body is null")
	result, err := Run(strings.NewReader(input), "select * exclude (body) from stdin", opts)
	if err != nil {
		t.Fatalf("Run without body: %v", err)
	}
	if got, want := text(t, result, Format{}), "id\n1\n2\n"; got != want {
		t.Errorf("TSV = %q, want %q", got, want)
	}
}

func TestRun_Counts(t *testing.T) {
	const input = `{"tasks":[{"n":1},{"n":2},{"n":3},{"n":4}],"total":9}`
	cases := []struct {
		sql  string
		want Result
	}{
		{"select total from stdin", Result{Rows: 1, Matched: 1, Read: 1}},
		{"select n from stdin.tasks where n > 1", Result{Rows: 3, Matched: 3, Read: 4}},
		{"select n from stdin.tasks where n > 1 order by n desc limit 1 offset 1", Result{Rows: 1, Matched: 3, Read: 4, Limit: 1, Offset: 1, HasLimit: true}},
		{"select n from stdin.tasks offset 3", Result{Rows: 1, Matched: 4, Read: 4, Offset: 3}},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			got, err := Run(strings.NewReader(input), c.sql, Options{})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got.Rows != c.want.Rows || got.Matched != c.want.Matched || got.Read != c.want.Read ||
				got.Limit != c.want.Limit || got.HasLimit != c.want.HasLimit || got.Offset != c.want.Offset {
				t.Errorf("Result = %d of %d rows, read %d, limit %d (%v), offset %d, want %+v",
					got.Rows, got.Matched, got.Read, got.Limit, got.HasLimit, got.Offset, c.want)
			}
		})
	}
}

// A result depends on the time zone if a time was read in it or is printed in it,
// and a time that is printed as the input wrote it does neither.
func TestRender_ZoneUsed(t *testing.T) {
	const input = `[{"seen":"2026-12-16T17:10:00+09:00"},{"seen":"2026-12-17T00:00:00Z"}]`
	cases := []struct {
		sql  string
		want bool
	}{
		{"select seen from stdin", false},
		{"select seen from stdin where seen > '2026-12-16T00:00:00Z'", false},
		{"select seen from stdin where seen > '2026-12-16'", true},
		{"select coalesce(try_cast(null as timestamptz), seen) as t from stdin", false},
		{"select '2026-12-16T00:00:00Z'::timestamptz as t from stdin", true},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			result, err := Run(strings.NewReader(input), c.sql, Options{})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			out, err := result.Render(Format{})
			if err != nil {
				t.Fatalf("Render: %v", err)
			}
			if out.ZoneUsed != c.want {
				t.Errorf("ZoneUsed = %v, want %v for\n%s", out.ZoneUsed, c.want, text(t, result, Format{}))
			}
		})
	}
}
