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

// The WHERE of a query that groups by an unnest of the select list tests the
// rows of the input, as in DuckDB, and the warning counts them: one row, and not
// the three rows of its elements.
func TestUnnest_GroupedUnnestCountsTheRowsOfTheInput(t *testing.T) {
	input := `[{"id":1,"lane":null,"tags":["a","b","c"]},{"id":2,"lane":"x","tags":["a"]},{"id":3,"lane":"y","tags":["b"]}]`
	sql := "select unnest(tags) as tag, count(*) as n from stdin where lane <> 'x' group by tag"
	found := warningsOf(t, input, sql, diag.RowsDroppedByNull)
	want := "WHERE dropped 1 row because of a NULL in lane, which makes the condition NULL and not true. It is row 1 of the input."
	if len(found) != 1 || found[0].Rows != 1 || found[0].Message != want {
		t.Errorf("%s: warnings %+v, want one of 1 row: %s", sql, found, want)
	}
}

// The notices about the groups of a query that groups by an unnest of the select
// list read the rows that the unnest made, and name the groups by them: by the
// alias of the item, which is the column of the result, and else as the query
// writes the unnest.
func TestUnnest_GroupedNoticesNameTheGroups(t *testing.T) {
	input := `[{"id":1,"s":"9","ok":null,"day":"2026-01-02","tags":["a","b"],"n":null},{"id":2,"s":"100","ok":true,"day":"2026-01-01","tags":["a"],"n":2}]`
	for _, c := range []struct {
		sql     string
		kind    diag.WarningKind
		message string
	}{
		{"select unnest(tags) as tag, max(s) as m from stdin group by tag", diag.ComparedAsText,
			"s is a text, so max(s) compared texts, character by character, and not numbers: in 1 group, the group where tag = 'a', it is '9', and as a number '100' is larger."},
		{"select unnest(tags) as tag, arg_max(ok, day) as last from stdin group by tag", diag.ArgSkippedNull,
			"arg_max: in 1 group, the group where tag = 'a', the row with the largest day has a NULL ok and was skipped; arg_max_null(ok, day) keeps it."},
		{"select unnest(tags) as tag, count(*) as c from stdin group by tag having sum(n) < 5", diag.RowsDroppedByNull,
			"HAVING dropped 1 group because of a NULL in sum(n), which makes the condition NULL and not true. It is the group where tag = 'b'."},
		{"select unnest(tags), max(s) as m from stdin group by unnest(tags)", diag.ComparedAsText,
			"s is a text, so max(s) compared texts, character by character, and not numbers: in 1 group, the group where unnest(tags) = 'a', it is '9', and as a number '100' is larger."},
		{`select upper(unnest(tags)) as "the tag", max(s) as m from stdin group by 1`, diag.ComparedAsText,
			`s is a text, so max(s) compared texts, character by character, and not numbers: in 1 group, the group where "the tag" = 'A', it is '9', and as a number '100' is larger.`},
	} {
		found := warningsOf(t, input, c.sql, c.kind)
		if len(found) != 1 || found[0].Message != c.message {
			t.Errorf("%s: warnings %+v, want one: %s", c.sql, found, c.message)
		}
	}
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
			diag.NoRowsMatched, 0, "No row matches mark = 9. mark has 4 values: 1, 2, 3, 4, and is NULL in 1 row. These are the rows that unnest(marks) made, which left out 1 row whose list is [] or NULL.",
		},
		{
			// The values are those of the rows that the UNNEST made, and not of the input.
			"no value of the input matches", "select id from stdin, unnest(sizes) as u(size) where id = 3",
			diag.NoRowsMatched, 0, "No row matches id = 3. id has 3 values: 1 (2 rows), 2 (1), 4 (1). These are the rows that unnest(sizes) made, which left out 1 row whose list is [] or NULL.",
		},
		{
			// An unnest of the select list makes its rows after the WHERE, also where
			// the query groups by it.
			"no row of the input matches in a query that groups by an unnest", "select unnest(marks) as mark, count(*) as n from stdin where id = 9 group by mark",
			diag.NoRowsMatched, 0, "No row matches id = 9. id has 4 values: 1, 2, 3, 4.",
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
	// Only rows-dropped-by-unnest, which counts the rows that the unnest left out.
	for _, w := range res.Warnings {
		if w.Kind != diag.RowsDroppedByUnnest {
			t.Errorf("%s: warning %+v, want none about the rows", sql, w)
		}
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

// rows-dropped-by-unnest counts the rows that an unnest left out, and says how
// many had [] and how many NULL.
func TestUnnest_LeftOutRows(t *testing.T) {
	for _, c := range []struct {
		sql     string
		rows    int
		message string
	}{
		{
			"select id, mark from stdin, unnest(marks) as u(mark)", 1,
			"unnest(marks): 1 row is not in the result: marks is NULL in row 4 of the input. To keep it: left join unnest(marks) as u(mark) on true",
		},
		{
			"select * from stdin cross join lateral unnest(sizes) as size", 1,
			"unnest(sizes): 1 row is not in the result: sizes is [] in row 3 of the input. To keep it: left join unnest(sizes) as size on true",
		},
		{
			"select id, unnest(sizes) as size from stdin", 1,
			"unnest(sizes): 1 row is not in the result: sizes is [] in row 3 of the input. To keep it, open the list in FROM with left join unnest(sizes) as u(size) on true, and select size in the place of unnest(sizes).",
		},
		{
			// The alias is a column of the input, so the column of the table is another.
			"select id, unnest(marks) as lane from stdin", 1,
			"unnest(marks): 1 row is not in the result: marks is NULL in row 4 of the input. To keep it, open the list in FROM with left join unnest(marks) as u(x) on true, and select x in the place of unnest(marks).",
		},
		{
			"select lane, count(*) as n from stdin, unnest(marks) as u(mark) group by lane", 1,
			"unnest(marks): 1 row is not aggregated: marks is NULL in row 4 of the input. To keep it: left join unnest(marks) as u(mark) on true",
		},
		{
			// Side by side, no table of FROM keeps the same rows.
			"select id, unnest(sizes), unnest(marks) from stdin where id > 2", 0, "",
		},
		{
			"select id, unnest(sizes) as size, unnest(sizes) as again from stdin", 1,
			"unnest(sizes), unnest(sizes): 1 row is not in the result: none of the lists has an element in row 3 of the input.",
		},
	} {
		found := warningsOf(t, unnestRows, c.sql, diag.RowsDroppedByUnnest)
		if c.rows == 0 {
			if len(found) != 0 {
				t.Errorf("%s: warnings %+v, want none", c.sql, found)
			}
			continue
		}
		if len(found) != 1 {
			t.Errorf("%s: warnings %+v, want one", c.sql, found)
			continue
		}
		if w := found[0]; w.Message != c.message || w.Rows != c.rows {
			t.Errorf("%s\n got %d rows: %s\nwant %d rows: %s", c.sql, w.Rows, w.Message, c.rows, c.message)
		}
	}
}

// There is no warning where no row that the unnest left out is missed: the result
// reads only the elements, the WHERE drops the row with LEFT JOIN too, or the
// query has LEFT JOIN already.
func TestUnnest_LeftOutRowsThatAreNotMissed(t *testing.T) {
	for _, sql := range []string{
		"select distinct unnest(sizes) as size from stdin",
		"select distinct size from stdin, unnest(sizes) as u(size)",
		"select count(*) as n from stdin, unnest(marks) as u(mark)",
		"select id, mark from stdin, unnest(marks) as u(mark) where mark > 1",
		"select id, mark from stdin, unnest(marks) as u(mark) where id < 4",
		"select id, mark from stdin left join unnest(marks) as u(mark) on true",
	} {
		if found := warningsOf(t, unnestRows, sql, diag.RowsDroppedByUnnest); len(found) != 0 {
			t.Errorf("%s: warnings %+v, want none", sql, found)
		}
	}
}

// listsRows is an input whose lists hold lists.
const listsRows = `[
{"id":1,"lists":[["a"],[]]},
{"id":2,"lists":[]},
{"id":3,"lists":[null,["b","c"]]}
]`

// Of two UNNESTs where the second opens an element of the first, each counts the
// rows that it left out. LEFT JOIN of the first alone would not bring back row 2,
// whose second list is then NULL, so the first says nothing.
func TestUnnest_LeftOutRowsOfTwoUnnests(t *testing.T) {
	const sql = "select id, x from stdin, unnest(lists) as u(list), unnest(list) as v(x)"
	found := warningsOf(t, listsRows, sql, diag.RowsDroppedByUnnest)
	const want = "unnest(list): 2 rows are not in the result: list is [] in 1 row and NULL in 1 row. The first is row 1 of the input. To keep them: left join unnest(list) as v(x) on true"
	if len(found) != 1 || found[0].Message != want || found[0].Rows != 2 {
		t.Errorf("%s: warnings %+v, want one: %s", sql, found, want)
	}
	res, _ := quern.Run(strings.NewReader(listsRows), sql, quern.Options{})
	kept, err := quern.Run(strings.NewReader(listsRows), "select id, x from stdin, unnest(lists) as u(list) left join unnest(list) as v(x) on true", quern.Options{})
	if err != nil || res == nil || kept.Rows-res.Rows != 2 {
		t.Errorf("LEFT JOIN of the second: %v, want 2 more rows", err)
	}
}

// A call with a lambda reads the row through its list and through the columns in
// the lambda, though the other warnings take it whole.
func TestUnnest_LeftOutRowsThatALambdaReads(t *testing.T) {
	for _, c := range []struct {
		input, sql string
		rows       int
	}{
		{unnestRows, "select list_transform(marks, lambda m: m) as r, size from stdin, unnest(sizes) as u(size)", 1},
		{listsRows, "select list_transform(list, lambda e: id) as r from stdin, unnest(lists) as u(list)", 1},
		{listsRows, "select list_transform(list, lambda e: e) as r from stdin, unnest(lists) as u(list)", 0},
	} {
		if found := warningsOf(t, c.input, c.sql, diag.RowsDroppedByUnnest); len(found) != c.rows || c.rows > 0 && found[0].Rows != c.rows {
			t.Errorf("%s: warnings %+v, want %d of %d row", c.sql, found, c.rows, c.rows)
		}
	}
}

// The rows that rows-dropped-by-unnest counts are those that its hint keeps: with
// the table of the hint, the result has that many more rows.
func TestUnnest_LeftOutRowsComeBackWithTheHint(t *testing.T) {
	for sql, keep := range map[string]string{
		"select id, mark from stdin, unnest(marks) as u(mark)":                                 "select id, mark from stdin left join unnest(marks) as u(mark) on true",
		"select id, size from stdin cross join unnest(sizes) as u(size) where lane = 'done'":   "select id, size from stdin left join unnest(sizes) as u(size) on true where lane = 'done'",
		"select * from stdin, unnest(sizes) as size order by id desc":                          "select * from stdin left join unnest(sizes) as size on true order by id desc",
		"select id, size, mark from stdin, unnest(sizes) as u(size), unnest(marks) as v(mark)": "select id, size, mark from stdin, unnest(sizes) as u(size) left join unnest(marks) as v(mark) on true",
		"select id, unnest(sizes) as size from stdin":                                          "select id, size from stdin left join unnest(sizes) as u(size) on true",
		"select lane, unnest(marks) from stdin where id > 1":                                   "select lane, x from stdin left join unnest(marks) as u(x) on true where id > 1",
	} {
		res, err := quern.Run(strings.NewReader(unnestRows), sql, quern.Options{})
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		kept, err := quern.Run(strings.NewReader(unnestRows), keep, quern.Options{})
		if err != nil {
			t.Fatalf("%s: %v", keep, err)
		}
		var found []quern.Warning
		for _, w := range res.Warnings {
			if w.Kind == diag.RowsDroppedByUnnest && strings.Contains(keep, w.Hint) {
				found = append(found, w)
			}
		}
		if len(found) != 1 {
			t.Errorf("%s: warnings %+v, want one with a hint in %s", sql, res.Warnings, keep)
			continue
		}
		if more := kept.Rows - res.Rows; found[0].Rows != more {
			t.Errorf("%s: the warning counts %d rows, and %s has %d more", sql, found[0].Rows, keep, more)
		}
	}
}
