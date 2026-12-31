package quern

import (
	"bytes"
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/parse"
	"github.com/akira-toriyama/quern/internal/value"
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

// A WHERE or a HAVING of many sides runs in time that grows with their number,
// at every stage: the binder hands each side on once (internal/bind/wanted.go),
// and the executor looks through a run of ANDs once, not once more for each AND
// in it (internal/exec/eval.go, reduce). The answer is the one of a single side.
func TestRun_LongChainOfConditions(t *testing.T) {
	const sides = 100_000
	input := `[{"id":"ab-1","n":1},{"id":"ab-2","n":2},{"id":"cd-3","n":1}]`
	for _, c := range []struct{ name, sql, want string }{
		{"and", "select id from stdin where n = 1" + strings.Repeat(" and n = 1", sides), "id\nab-1\ncd-3\n"},
		{"or", "select id from stdin where n = 2" + strings.Repeat(" or n = 2", sides), "id\nab-2\n"},
		{"over a query in from", "select id from (select id, n from stdin order by id) where n = 1" + strings.Repeat(" and n = 1", sides), "id\nab-1\ncd-3\n"},
		{"having over a key that is a call of left",
			"select left(id, 2) as g, count(*) as c from stdin where n = 1 group by left(id, 2) having left(id, 2) = 'ab'" + strings.Repeat(" and left(id, 2) = 'ab'", sides),
			"g\tc\nab\t1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			result, err := Run(strings.NewReader(input), c.sql, Options{})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(result.Warnings) != 0 {
				t.Errorf("Warnings = %+v, want none", result.Warnings)
			}
			if got := text(t, result, Format{}); got != c.want {
				t.Errorf("TSV = %q, want %q", got, c.want)
			}
		})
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
		{name: "syntax this build does not run", input: board, sql: "select count(*) over () from stdin", wantKind: "unsupported-syntax"},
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

// An input without rows has one warning: input-empty and input-null say that
// there are no rows, so columns-unchecked comes only after an empty array.
func TestRun_EmptyInputReturnsNoRowsAndWarnings(t *testing.T) {
	for _, c := range []struct{ name, input, sql, want string }{
		{"no bytes", "", "select id from stdin", "input-empty"},
		{"null", "null", "select id from stdin", "input-null"},
		{"null at a place", `{"tasks":null}`, "select id from stdin.tasks", "input-null"},
		{"an empty array", "[]", "select id from stdin", "columns-unchecked"},
		{"an empty array at a place", `{"tasks":[]}`, "select id from stdin.tasks", "columns-unchecked"},
	} {
		t.Run(c.name, func(t *testing.T) {
			result, err := Run(strings.NewReader(c.input), c.sql, Options{})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if result.Rows != 0 {
				t.Errorf("Rows = %d, want 0", result.Rows)
			}
			if len(result.Warnings) != 1 || string(result.Warnings[0].Kind) != c.want {
				t.Errorf("Warnings = %+v, want one %s", result.Warnings, c.want)
			}
		})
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

// count(*) over an input that is one object counts one row, and the warning
// single-object names the list in it whose objects are probably the rows. The
// hint, where there is one, is the table of FROM, and the query with it counts
// those objects.
func TestRun_SingleObject(t *testing.T) {
	const envelope = `{"total":2,"tasks":[{"id":1},{"id":2},{"id":3}],"meta":{"runs":[{"n":1}]}}`
	for _, c := range []struct {
		name, input, sql string
		// list is the place of the list in the message, and "" for no warning.
		// count is what the query of the hint returns.
		list, hint, count string
	}{
		{"count(*)", envelope, "select count(*) from stdin", "stdin.tasks", "stdin.tasks", "3"},
		{"count(), with an alias for the table", envelope, "select COUNT() as n from stdin as t", "stdin.tasks", "stdin.tasks", "3"},
		{"HAVING", envelope, "select count(*) from stdin having count(*) > 1", "stdin.tasks", "stdin.tasks", "3"},
		{"FILTER", envelope, "select count(*) filter (where total > 1) from stdin", "stdin.tasks", "", ""},
		{"a column of the object beside it", envelope, "select count(*), max(total) from stdin", "stdin.tasks", "", ""},
		{"a WHERE that keeps no row", envelope, "select count(*) from stdin where total > 5", "stdin.tasks", "", ""},
		{"a list in an object", `{"meta":{"runs":[{"n":1},{"n":2}]}}`, "select count(*) from stdin", "stdin.meta.runs", "stdin.meta.runs", "2"},
		{"a name in quotes", `{"my runs":[{"n":1}]}`, "select count(*) from stdin", `stdin."my runs"`, `stdin."my runs"`, "1"},
		{"a line of its own", "{\"tasks\":[{\"id\":1},{\"id\":2}]}\n", "select count(*) from stdin", "stdin.tasks", "stdin.tasks", "2"},

		{"GROUP BY", envelope, "select total, count(*) from stdin group by total", "", "", ""},
		{"no count(*)", envelope, "select count(total) from stdin", "", "", ""},
		{"no aggregate", envelope, "select total from stdin", "", "", ""},
		{"no list of objects", `{"total":2,"labels":["a","b"]}`, "select count(*) from stdin", "", "", ""},
		{"an array of one object", `[{"tasks":[{"id":1},{"id":2}]}]`, "select count(*) from stdin", "", "", ""},
		{"two objects", "{\"tasks\":[{\"id\":1}]}\n{\"tasks\":[{\"id\":2}]}", "select count(*) from stdin", "", "", ""},
		{"the place of the list", envelope, "select count(*) from stdin.tasks", "", "", ""},
		{"an UNNEST of the list", envelope, "select count(*) from stdin, unnest(tasks) as u(task)", "", "", ""},
		{"an UNNEST of another list", envelope, "select count(*) from stdin left join unnest(meta.runs) as u(run) on true", "", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, err := Run(strings.NewReader(c.input), c.sql, Options{})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			found := singleObject(res)
			if c.list == "" {
				if len(found) > 0 {
					t.Fatalf("warning %+v, want none", found)
				}
				return
			}
			if len(found) != 1 {
				t.Fatalf("Warnings = %+v, want one single-object", res.Warnings)
			}
			w := found[0]
			if !strings.Contains(w.Message, " from "+c.list+" reads them as rows.") || w.Hint != c.hint {
				t.Errorf("warning %q, hint %q; want the list %s and the hint %q", w.Message, w.Hint, c.list, c.hint)
			}
			if w.Span == nil || c.sql[w.Span.Offset:w.Span.End()] != "stdin" {
				t.Fatalf("position %+v, want that of stdin", w.Span)
			}
			if w.Hint == "" {
				return
			}
			sql := c.sql[:w.Span.Offset] + w.Hint + c.sql[w.Span.End():]
			again, err := Run(strings.NewReader(c.input), sql, Options{})
			if err != nil {
				t.Fatalf("the query of the hint %s: %v", sql, err)
			}
			if got := text(t, again, Format{}); !strings.HasSuffix(got, "\n"+c.count+"\n") || len(singleObject(again)) > 0 {
				t.Errorf("%s returned %q, with %+v", sql, got, again.Warnings)
			}
		})
	}
}

func singleObject(res *Result) []Warning {
	var found []Warning
	for _, w := range res.Warnings {
		if w.Kind == diag.SingleObject {
			found = append(found, w)
		}
	}
	return found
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

// The hint for two columns of one name gives one of them another, and that can
// change what a name in ORDER BY means. Such a hint is not shown: the rows of the
// hint are those of the query, in the same order, or there is no hint.
func TestRender_HintForTwoColumnsKeepsTheOrder(t *testing.T) {
	const (
		rows   = `[{"id":"c","n":1,"b":{"id":"x","n":9}},{"id":"a","n":3,"b":{"id":"z","n":7}},{"id":"b","n":2,"b":{"id":"y","n":8}}]`
		inside = `{"t":[{"id":"c","n":1},{"id":"a","n":3},{"id":"b","n":0}]}`
		words  = ". Give all but one of them another name with AS"
	)
	cases := []struct {
		input, sql, hint string
	}{
		{rows, "select id, b.* from stdin order by id", "select id as id_2, b.* from stdin order by id"},
		{rows, "select id, b.id from stdin order by alias.id", "select id, b.id as b_id from stdin order by alias.id"},
		{rows, "select n as id, b.id from stdin order by id desc", "select n as id, b.id as b_id from stdin order by id desc"},
		{rows, "select *, b.n as n from stdin order by n, 1", "select id, n as n_2, b, b.n as n from stdin order by n, 1"},
		// With id as id_2, alias.id is no column of the result.
		{rows, "select id, b.* from stdin order by alias.id", ""},
		// With an alias for both, id is the alias "ID".
		{inside, `select stdin.id, stdin.t.id, n > 1 as "ID" from stdin.t order by id`, ""},
		// With one id left, alias.id is that column and no longer the alias "ID".
		{rows, `select id, id, n as "ID" from stdin order by alias.id`, ""},
	}
	run := func(input, sql string) *Result {
		t.Helper()
		res, err := Run(strings.NewReader(input), sql, Options{})
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return res
	}
	for _, c := range cases {
		res := run(c.input, c.sql)
		_, err := res.Render(Format{JSON: true})
		e, ok := errors.AsType[*Error](err)
		if !ok || e.Kind != "duplicate-column" {
			t.Errorf("%s: error = %v, want duplicate-column", c.sql, err)
			continue
		}
		if e.Hint != c.hint || strings.HasSuffix(e.Message, words) != (c.hint == "") {
			t.Errorf("%s:\n hint = %q, want %q\n message = %s", c.sql, e.Hint, c.hint, e.Message)
		}
		if c.hint == "" {
			continue
		}
		// The values of the rows, without the names, which the hint changes. The
		// hint may move a column of a `*` to the end, so each row is sorted.
		values := func(res *Result) []string {
			var lines []string
			for _, line := range strings.Split(strings.TrimSpace(text(t, res, Format{})), "\n")[1:] {
				cells := strings.Split(line, "\t")
				slices.Sort(cells)
				lines = append(lines, strings.Join(cells, "\t"))
			}
			return lines
		}
		if got, want := values(run(c.input, c.hint)), values(res); !slices.Equal(got, want) {
			t.Errorf("%s: the hint %s has the rows\n%s\nwant\n%s", c.sql, c.hint, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}

// describeText returns the list of Describe as TSV.
func describeText(t *testing.T, input, at string) (*Result, string) {
	t.Helper()
	result, err := Describe(strings.NewReader(input), at, Options{})
	if err != nil {
		t.Fatalf("Describe(%q): %v", at, err)
	}
	return result, text(t, result, Format{})
}

const envelope = `{"total":2,"tasks":[{"id":"t-1","labels":["cli"],"meta":{"by":"ann"}},{"id":"t-2","labels":[],"meta":null}]}`

func TestDescribe(t *testing.T) {
	const tasks = "name\ttype\tcount\tmissing\tnulls\tempty\tvalues\tnote\n" +
		"id\tVARCHAR\t2\t0\t0\t0\t't-1' (1), 't-2' (1)\t\n" +
		"labels\tVARCHAR[]\t2\t0\t0\t1\t\t\n" +
		"labels[]\tVARCHAR\t1\t0\t0\t0\t'cli' (1)\t\n" +
		"meta\tSTRUCT\t2\t0\t1\t0\t\t\n" +
		"meta.by\tVARCHAR\t1\t0\t0\t0\t'ann' (1)\t\n"
	for _, c := range []struct {
		name, input, at string
		places, read    int
		want            string
	}{
		{"the rows", `[{"id":"t-1","labels":["cli"],"meta":{"by":"ann"}},{"id":"t-2","labels":[],"meta":null}]`, "", 5, 2, tasks},
		{"a place", envelope, "stdin.tasks", 5, 2, tasks},
		{"a place in quotes, and another case", envelope, `STDIN."Tasks"`, 5, 2, tasks},
		{"white space around it", envelope, " stdin.tasks\n", 5, 2, tasks},
		{"the outer object", envelope, "stdin", 8, 1, "name\ttype\tcount\tmissing\tnulls\tempty\tvalues\tnote\n" +
			"total\tBIGINT\t1\t0\t0\t0\t2 (1)\t\n" +
			"tasks\tSTRUCT[]\t1\t0\t0\t0\t\t\n" +
			"tasks[]\tSTRUCT\t2\t0\t0\t0\t\t\n" +
			"tasks[].id\tVARCHAR\t2\t0\t0\t0\t't-1' (1), 't-2' (1)\t\n" +
			"tasks[].labels\tVARCHAR[]\t2\t0\t0\t1\t\t\n" +
			"tasks[].labels[]\tVARCHAR\t1\t0\t0\t0\t'cli' (1)\t\n" +
			"tasks[].meta\tSTRUCT\t2\t0\t1\t0\t\t\n" +
			"tasks[].meta.by\tVARCHAR\t1\t0\t0\t0\t'ann' (1)\t\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			result, got := describeText(t, c.input, c.at)
			if got != c.want {
				t.Errorf("TSV =\n%s\nwant\n%s", got, c.want)
			}
			if result.Rows != c.places || result.Read != c.read || len(result.Warnings) != 0 {
				t.Errorf("Rows = %d, Read = %d, Warnings = %+v, want %d places of %d rows and no warning", result.Rows, result.Read, result.Warnings, c.places, c.read)
			}
		})
	}
	// The list has a column of numbers, and two of one name are never in it.
	result, _ := describeText(t, envelope, "stdin.tasks")
	if got := text(t, result, Format{JSON: true}); !strings.HasPrefix(got, `[{"name":"id","type":"VARCHAR","count":2,"missing":0,"nulls":0,"empty":0,"values":"'t-1' (1), 't-2' (1)","note":""},`) {
		t.Errorf("JSON = %s", got)
	}
}

// An input without rows lists nothing. The warning says why, where there is one.
func TestDescribe_NoRows(t *testing.T) {
	const header = "name\ttype\tcount\tmissing\tnulls\tempty\tvalues\tnote\n"
	for _, c := range []struct{ name, input, at, want string }{
		{"no bytes", "", "", "input-empty"},
		{"white space", " \n", "", "input-empty"},
		{"null", "null", "", "input-null"},
		{"null at a place", `{"tasks":null}`, "stdin.tasks", "input-null"},
		{"an empty array", "[]", "", ""},
		{"an empty array at a place", `{"tasks":[]}`, "stdin.tasks", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			result, got := describeText(t, c.input, c.at)
			if got != header || result.Rows != 0 || result.Read != 0 {
				t.Errorf("TSV = %q, %d places of %d rows, want the header alone", got, result.Rows, result.Read)
			}
			var kinds []string
			for _, w := range result.Warnings {
				kinds = append(kinds, string(w.Kind))
			}
			if want := strings.Fields(c.want); !slices.Equal(kinds, want) {
				t.Errorf("warnings = %v, want %v", kinds, want)
			}
		})
	}
}

// shortType is the type of a column as the list writes it.
func shortType(typ value.Type) string {
	switch typ.Kind {
	case value.KindList:
		return shortType(*typ.Elem) + "[]"
	case value.KindStruct:
		return "STRUCT"
	}
	return typ.String()
}

// A name of the list, with [1] for [], is a column that a query over the same
// place reads, and it has the type of the list. A type that a cast can name is
// one that :: takes, and the cast gives it. The mark {} is no SQL, and quern
// cannot name the empty key.
func TestDescribe_NamesAreSQL(t *testing.T) {
	type input struct{ name, text, at string }
	inputs := []input{
		{"envelope", envelope, "stdin.tasks"},
		{"envelope", envelope, ""},
		{"ids", `[{"id":"6f1c2d3e-0000-4000-8000-000000000001","n":170141183460469231731687303715884105727}]`, ""},
	}
	files, err := filepath.Glob("internal/describe/testdata/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no inputs: %v", err)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, input{filepath.Base(file), string(data), ""})
	}
	cast := map[string]bool{}
	names := 0
	for _, in := range inputs {
		list, err := Describe(strings.NewReader(in.text), in.at, Options{})
		if err != nil {
			t.Fatalf("%s: %v", in.name, err)
		}
		from := cmp.Or(in.at, Input)
		for _, row := range list.table.Rows {
			name, typ := row[0].Text(), row[1].Text()
			if strings.Contains(name, "{}") || name == `""` || strings.HasSuffix(name, `.""`) {
				continue
			}
			names++
			column := strings.ReplaceAll(name, "[]", "[1]")
			sql := "select " + column + " from " + from
			result, err := Run(strings.NewReader(in.text), sql, Options{})
			if err != nil {
				t.Errorf("%s: %s: %v", in.name, sql, err)
				continue
			}
			if got := shortType(result.table.Columns[0].Type); got != typ {
				t.Errorf("%s: %s has the type %s, and the list says %s", in.name, sql, got, typ)
			}
			sql = "select " + column + "::" + typ + " from " + from
			if _, err := parse.Parse(sql); err != nil {
				continue // a type that :: does not take, such as STRUCT or VARCHAR[]
			}
			result, err = Run(strings.NewReader(in.text), sql, Options{})
			if err != nil {
				t.Errorf("%s: %s: %v", in.name, sql, err)
				continue
			}
			if got := shortType(result.table.Columns[0].Type); got != typ {
				t.Errorf("%s: %s has the type %s", in.name, sql, got)
			}
			cast[typ] = true
		}
	}
	if names < 100 {
		t.Errorf("only %d names were run", names)
	}
	for _, typ := range []string{"VARCHAR", "BIGINT", "DOUBLE", "BOOLEAN", "DATE", "TIME", "TIMESTAMP", "TIMESTAMP WITH TIME ZONE", "UUID", "HUGEINT"} {
		if !cast[typ] {
			t.Errorf("no name of the type %s was cast", typ)
		}
	}
}

// A place that the input does not have is the error of a query that reads it:
// its kind, message and candidates, with the position in the place.
func TestDescribe_PlaceNotFound(t *testing.T) {
	for _, at := range []string{"stdin.taks", "stdin.total.n", "stdin.tasks.id", "stdin.Total"} {
		input := envelope
		if at == "stdin.Total" {
			input = `{"total":1,"TOTAL":2}`
		}
		_, err := Describe(strings.NewReader(input), at, Options{})
		got, ok := errors.AsType[*Error](err)
		if !ok {
			t.Fatalf("%s: error = %v, want a *quern.Error", at, err)
		}
		_, err = Run(strings.NewReader(input), "select * from "+at, Options{})
		want, _ := errors.AsType[*Error](err)
		wantMessage := strings.Replace(want.Message, `| quern "select * from `, `| quern --describe `, 1)
		if strings.Contains(wantMessage, "--describe") {
			wantMessage = strings.TrimSuffix(wantMessage, `"`)
		}
		if got.Kind != want.Kind || got.Message != wantMessage || !slices.Equal(got.Candidates, want.Candidates) || got.Hint != "" {
			t.Errorf("%s: error = %+v, want %+v", at, got, want)
		}
		if got.Span == nil || want.Span == nil || got.Span.Offset != want.Span.Offset-len("select * from ") || got.Span.Length != want.Span.Length {
			t.Errorf("%s: position %+v, want that of %+v in the place", at, got.Span, want.Span)
		}
	}
}

// What is no place stops before the input is read, with the command to type.
func TestDescribe_NotAPlace(t *testing.T) {
	for _, c := range []struct {
		at, kind, message string
		position          *diag.Span
		hint              string
	}{
		{"tasks", "table-not-found", `table "tasks" not found: the input is the table stdin`, &diag.Span{Offset: 0, Length: 5}, "quern --describe stdin"},
		{"main.stdin", "unsupported-syntax", "quern cannot read a schema in front of the table in this version: it has one table, stdin", &diag.Span{Offset: 0, Length: 10}, "quern --describe stdin"},
		{"select id from stdin.tasks where id = 1", "usage", "quern --describe takes the place of the rows, as FROM writes it, and not a query", nil, "quern --describe stdin.tasks"},
		{"select * from tasks", "usage", "quern --describe takes the place of the rows, as FROM writes it, and not a query", nil, "quern --describe stdin"},
		{"stdin.tasks as t", "usage", `quern --describe takes the place of the rows, as FROM writes it, such as stdin.tasks, and "stdin.tasks as t" is not one`, &diag.Span{Offset: 11, Length: 5}, "quern --describe stdin.tasks"},
		{"stdin where 1", "usage", `quern --describe takes the place of the rows, as FROM writes it, such as stdin.tasks, and "stdin where 1" is not one`, &diag.Span{Offset: 5, Length: 8}, "quern --describe stdin"},
		{"tasks t", "usage", `quern --describe takes the place of the rows, as FROM writes it, such as stdin.tasks, and "tasks t" is not one`, &diag.Span{Offset: 5, Length: 2}, "quern --describe stdin"},
		{"stdin.", "usage", "quern --describe takes the place of the rows, as FROM writes it, such as stdin.tasks, and stdin. is not one: the query ends: expected a name after the dot", &diag.Span{Offset: 6, Length: 0}, "quern --describe stdin"},
		{`stdin."a key"`, "column-not-found", `stdin has no key "a key". Its keys are: total, tasks`, &diag.Span{Offset: 6, Length: 7}, ""},
		// A position counts in the argument as it is given.
		{"  stdin.missing ", "column-not-found", `stdin has no key "missing". Its keys are: total, tasks`, &diag.Span{Offset: 8, Length: 7}, ""},
		{"  stdin.tasks as t", "usage", `quern --describe takes the place of the rows, as FROM writes it, such as stdin.tasks, and "stdin.tasks as t" is not one`, &diag.Span{Offset: 13, Length: 5}, "quern --describe stdin.tasks"},
		// The reason of the parser is about the argument, and not about what quern
		// put in front of it or what may follow a table in a query.
		{"select id from stdin.tasks where", "usage", `quern --describe takes the place of the rows, as FROM writes it, such as stdin.tasks, and "select id from stdin.tasks where" is not one: it reads as a query`, &diag.Span{Offset: 0, Length: 6}, "quern --describe stdin"},
		{"(select id from stdin)", "usage", `quern --describe takes the place of the rows, as FROM writes it, such as stdin.tasks, and "(select id from stdin)" is not one: it reads as a query`, &diag.Span{Offset: 0, Length: 1}, "quern --describe stdin"},
		{"stdin.tasks[1]", "usage", "quern --describe takes the place of the rows, as FROM writes it, such as stdin.tasks, and \"stdin.tasks[1]\" is not one: expected the end of the place after `.tasks`, found `[`", &diag.Span{Offset: 11, Length: 1}, "quern --describe stdin"},
	} {
		t.Run(c.at, func(t *testing.T) {
			input := strings.NewReader(envelope)
			if c.kind != "column-not-found" {
				input = strings.NewReader("") // read only for a place
			}
			_, err := Describe(input, c.at, Options{})
			e, ok := errors.AsType[*Error](err)
			if !ok {
				t.Fatalf("error = %v, want a *quern.Error", err)
			}
			if string(e.Kind) != c.kind || e.Message != c.message || e.Hint != c.hint || !reflect.DeepEqual(e.Span, c.position) {
				t.Errorf("error = %s %q %+v %q, want %s %q %+v %q", e.Kind, e.Message, e.Span, e.Hint, c.kind, c.message, c.position, c.hint)
			}
		})
	}
}

// The list of an input of one row names the command for the objects of its
// longest list, which are probably the rows.
func TestDescribe_RowsInside(t *testing.T) {
	for _, c := range []struct{ name, input, at, inside string }{
		{"an envelope", envelope, "", "quern --describe stdin.tasks"},
		{"a list in an object", `{"meta":{"runs":[{"id":1},{"id":2},{"id":3}]},"tasks":[{"id":1}]}`, "", "quern --describe stdin.meta.runs"},
		{"a name with quotes", `{"my runs":[{"id":1}]}`, "", `quern --describe 'stdin."my runs"'`},
		{"a list of texts", `{"labels":["a","b"]}`, "", ""},
		{"nulls in the list, which are no objects", `{"runs":[{"id":1},null,null,{"id":2}],"tasks":[{"id":1},{"id":2},{"id":3}]}`, "", "quern --describe stdin.tasks"},
		{"only nulls", `{"tasks":[null,null]}`, "", ""},
		{"rows", `[{"tasks":[{"id":1}]},{"tasks":[]}]`, "", ""},
		{"a place", envelope, "stdin.tasks", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, err := Describe(strings.NewReader(c.input), c.at, Options{})
			if err != nil {
				t.Fatalf("Describe: %v", err)
			}
			if res.Inside != c.inside || (res.InsideRows > 0) != (c.inside != "") {
				t.Errorf("inside = %q (%d), want %q", res.Inside, res.InsideRows, c.inside)
			}
		})
	}
}

// --describe keeps every column, so the next step for an input that is too large
// is another than for a query: a place, fewer rows, or a query.
func TestDescribe_TooLarge(t *testing.T) {
	body := `"body":"` + strings.Repeat("x", 100_000) + `"`
	for _, c := range []struct{ name, input, at, message, hint string }{
		{"the rows", `[{"id":1,` + body + `},{"id":2,"body":null}]`, "",
			"quern cannot keep values that take more than 50000 bytes of memory, and all the columns, which --describe keeps, take more: it stopped at row 1, and 97% of that is body",
			`name the place of the rows, as quern --describe stdin.items does, keep fewer rows before the pipe, or select fewer columns: quern "select * exclude (body) from stdin"`},
		{"a place", `{"tasks":[{"id":1,` + body + `}]}`, "stdin.tasks",
			"quern cannot keep values that take more than 50000 bytes of memory, and all the columns, which --describe keeps, take more: it stopped at row 1, and 97% of that is body",
			`keep fewer rows before the pipe, or select fewer columns: quern "select * exclude (body) from stdin.tasks"`},
		{"a name in quotes", `[{"id":1,"a, b":"` + strings.Repeat("x", 100_000) + `"}]`, "",
			`quern cannot keep values that take more than 50000 bytes of memory, and all the columns, which --describe keeps, take more: it stopped at row 1, and 97% of that is "a, b"`,
			`name the place of the rows, as quern --describe stdin.items does, keep fewer rows before the pipe, or select fewer columns: quern 'select * exclude ("a, b") from stdin'`},
		{"rows of different keys", strings.Repeat(`{"a":1}{"b":1}{"c":1}{"d":1}{"e":1}{"f":1}{"g":1}{"h":1}{"i":1}{"j":1}`, 10), "",
			"quern cannot keep values that take more than 50000 bytes of memory, and all the columns, which --describe keeps, take more: each of the 100 rows has a place for all 10 columns",
			`name the place of the rows, as quern --describe stdin.items does, keep fewer rows before the pipe, or select fewer columns: quern "select <columns> from stdin"`},
		{"too deep", strings.Repeat("[", 200), "", "", "flatten the input first, for example with jq"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := Describe(strings.NewReader(c.input), c.at, Options{limit: 50_000})
			e, ok := errors.AsType[*Error](err)
			if !ok || e.Kind != "input-too-large" {
				t.Fatalf("error = %v, want input-too-large", err)
			}
			if c.message != "" && e.Message != c.message || e.Hint != c.hint {
				t.Errorf("error = %q\nhint %q\nwant %q\nhint %q", e.Message, e.Hint, c.message, c.hint)
			}
		})
	}
	// The query of the hint runs.
	result, err := Run(strings.NewReader(`[{"id":1,`+body+`},{"id":2,"body":null}]`), "select * exclude (body) from stdin", Options{limit: 50_000})
	if err != nil || result.Rows != 2 {
		t.Errorf("the query of the hint: %v", err)
	}
}
