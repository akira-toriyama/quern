package exec_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
)

// unnestRows is an input whose lists have a NULL and texts that are numbers.
const unnestRows = `[
{"id":1,"lane":"ready","sizes":["9","10"],"marks":[1,2]},
{"id":2,"lane":null,"sizes":["100"],"marks":[3]},
{"id":3,"lane":"done","sizes":[],"marks":[null,4]},
{"id":4,"lane":"done","sizes":["x"],"marks":null}
]`

func warningsOf(t *testing.T, input, sql string, kind diag.WarningKind) []quern.Warning {
	t.Helper()
	res, err := quern.Run(strings.NewReader(input), sql, quern.Options{})
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	var out []quern.Warning
	for _, w := range res.Warnings {
		if w.Kind == kind {
			out = append(out, w)
		}
	}
	return out
}

// A warning counts the rows that an UNNEST of FROM made, and names the row of
// the input that the first of them came from.
func TestUnnest_Warnings(t *testing.T) {
	for _, c := range []struct {
		name, sql string
		kind      diag.WarningKind
		rows      int
		message   string
	}{
		{
			"a NULL element drops its row", "select id from stdin, unnest(marks) as u(mark) where mark <> 2",
			diag.RowsDroppedByNull, 1, "WHERE dropped 1 row because of a NULL in mark, which makes the condition NULL and not true. It is row 3 of the input.",
		},
		{
			"a NULL of the input drops every row of its elements", "select id from stdin, unnest(sizes) as u(size) where lane <> 'done'",
			diag.RowsDroppedByNull, 1, "WHERE dropped 1 row because of a NULL in lane, which makes the condition NULL and not true. It is row 2 of the input.",
		},
		{
			"the row that LEFT JOIN keeps", "select id from stdin left join unnest(marks) as u(mark) on true where mark <> 2",
			diag.RowsDroppedByNull, 2, "WHERE dropped 2 rows because of a NULL in mark, which makes the condition NULL and not true. The first is row 3 of the input.",
		},
		{
			"texts that are numbers", "select id from stdin, unnest(sizes) as u(size) where id < 3 and size > '50'",
			diag.ComparedAsText, 2, "size is a text, so size > '50' compared texts, character by character, and not numbers. As a number, the answer is another one in 2 rows. The first is row 1 of the input, with '9'.",
		},
		{
			"no element matches", "select id from stdin, unnest(marks) as u(mark) where mark = 9",
			diag.NoRowsMatched, 0, "No row matches mark = 9. mark has 4 values: 1, 2, 3, 4, and is NULL in 1 row.",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			found := warningsOf(t, unnestRows, c.sql, c.kind)
			if len(found) != 1 {
				t.Fatalf("%s: warnings %+v, want one %s", c.sql, found, c.kind)
			}
			if w := found[0]; w.Message != c.message || w.Rows != c.rows {
				t.Errorf("%s\n got %d rows: %s\nwant %d rows: %s", c.sql, w.Rows, w.Message, c.rows, c.message)
			}
		})
	}
}

// The hint of a warning about a NULL keeps its promise over the rows of an
// UNNEST too (lost).
func TestUnnest_DroppedRowsComeBackWithTheHint(t *testing.T) {
	for _, from := range []string{
		"from stdin, unnest(marks) as u(mark) where mark <> 2",
		"from stdin left join unnest(marks) as u(mark) on true where mark <> 2",
		"from stdin, unnest(sizes) as u(size) where lane <> 'done'",
		"from stdin, unnest(sizes) as u(size), unnest(marks) as v(mark) where mark <> 2 and lane <> 'x'",
	} {
		if _, warnings := lost(t, unnestRows, from); len(warnings) == 0 {
			t.Errorf("%s: no warning about a NULL", from)
		}
	}
}

// Above the calls of unnest in the select list, a row is no row of the input, and
// nothing is said about the rows there: not by ORDER BY, which sorts them.
func TestUnnest_SelectListHasNoWarningAboutItsRows(t *testing.T) {
	const sql = "select id, unnest(sizes) as size from stdin order by size"
	res, err := quern.Run(strings.NewReader(unnestRows), sql, quern.Options{})
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("%s: warnings %+v, want none", sql, res.Warnings)
	}
	// The WHERE below them reads rows of the input, and still tells.
	if found := warningsOf(t, unnestRows, "select id, unnest(sizes) as size from stdin where lane <> 'done'", diag.RowsDroppedByNull); len(found) != 1 {
		t.Errorf("WHERE below an unnest of the select list: warnings %+v, want one", found)
	}
}

// An error of a value names the row of the input that the element is in.
func TestUnnest_ErrorNamesTheRowOfTheInput(t *testing.T) {
	for sql, want := range map[string]string{
		"select id, size::int as n from stdin, unnest(sizes) as u(size)":                "row 4 of the input: in size, the string 'x' cannot be converted to INTEGER",
		"select id from stdin, unnest(sizes) as u(size) where size::int > 1":            "row 4 of the input: in size, the string 'x' cannot be converted to INTEGER",
		"select id, unnest(sizes)::int as n from stdin where id > 1":                    "row 4 of the input: in unnest(sizes), the string 'x' cannot be converted to INTEGER",
		"select id, size::int as n from stdin, unnest(sizes) as u(size) order by n":     "row 4 of the input: in size, the string 'x' cannot be converted to INTEGER",
		"select sum(size::int) as n from stdin, unnest(sizes) as u(size) where id <> 2": "row 4 of the input: in size, the string 'x' cannot be converted to INTEGER",
	} {
		_, err := quern.Run(strings.NewReader(unnestRows), sql, quern.Options{})
		failed, ok := errors.AsType[*quern.Error](err)
		if !ok || failed.Kind != diag.Conversion || failed.Message != want {
			t.Errorf("%s\n got %v\nwant %s", sql, err, want)
		}
	}
}
