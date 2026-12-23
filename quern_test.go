package quern

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

const board = `[{"id":"t-1","labels":["cli"],"n":1},{"id":"t-2","labels":[],"n":2}]`

func TestRun(t *testing.T) {
	result, err := Run(strings.NewReader(board), "select n, labels, id from stdin", Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := result.Rows(); got != 2 {
		t.Errorf("Rows() = %d, want 2", got)
	}
	if len(result.Warnings) != 0 {
		t.Errorf("Warnings = %+v, want none", result.Warnings)
	}
	var out bytes.Buffer
	if err := result.WriteTSV(&out); err != nil {
		t.Fatalf("WriteTSV: %v", err)
	}
	if got, want := out.String(), "n\tlabels\tid\n1\t[\"cli\"]\tt-1\n2\t[]\tt-2\n"; got != want {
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
	var out bytes.Buffer
	if err := result.WriteTSV(&out); err != nil {
		t.Fatalf("WriteTSV: %v", err)
	}
	if got, want := out.String(), "id\tmeta\nt-1\t"+`{"note":"Ann \"Crumb\"\tLee","n":[1,2]}`+"\n"; got != want {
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
		{name: "syntax this build does not run", input: board, sql: "select id from stdin order by n", wantKind: "unsupported-syntax"},
		{name: "unknown column", input: board, sql: "select title from stdin", wantKind: "column-not-found"},
		{name: "unknown place", input: `{"tasks":[]}`, sql: "select id from stdin.taks", wantKind: "column-not-found"},
		{name: "unknown table", input: board, sql: "select id from board", wantKind: "table-not-found"},
		{name: "broken input", input: `[{"id":`, sql: "select id from stdin", wantKind: "input-parse"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			result, err := Run(strings.NewReader(c.input), c.sql, Options{})
			if err == nil {
				t.Fatalf("Run returned %d rows, want an error", result.Rows())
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

func TestRun_EmptyInputReturnsNoRowsAndAWarning(t *testing.T) {
	result, err := Run(strings.NewReader(""), "select id from stdin", Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Rows() != 0 {
		t.Errorf("Rows() = %d, want 0", result.Rows())
	}
	if len(result.Warnings) != 1 || result.Warnings[0].Kind != "columns-unchecked" {
		t.Errorf("Warnings = %+v, want one columns-unchecked", result.Warnings)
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
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			result, err := Run(strings.NewReader(c.input), c.sql, Options{})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			var out bytes.Buffer
			if err := result.WriteTSV(&out); err != nil {
				t.Fatalf("WriteTSV: %v", err)
			}
			if got := out.String(); got != c.want {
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
