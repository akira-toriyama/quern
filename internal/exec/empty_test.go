package exec_test

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
)

// emptyRows is an input for conditions that match nothing. Its texts have what is
// hard to see: a space at an end, U+00A0, U+200B, and an é of two characters.
const emptyRows = `[
{"id":"a-1","lane":"ready","priority":10,"tags":["web","cli"],"due":"2026-12-16","done":false,"at":"2026-12-16T10:00:00Z","mix":8080,"o":{"k":1},"note":"cafe\u0301","title":"Fix the Parser"},
{"id":"a-2","lane":"ready","priority":40,"tags":["docs"],"due":"2026-12-20","done":false,"at":"2026-12-17T10:00:00Z","mix":"http","o":{"k":2},"note":"In\u00a0progress","title":"Add a test"},
{"id":"a-3","lane":"done","priority":55,"tags":[],"due":null,"done":false,"at":"2026-12-18T10:00:00Z","mix":443,"o":{"k":2},"note":"rea\u200bdy","title":"It's 5 o'clock"},
{"id":"a-4","lane":null,"priority":null,"tags":null,"due":null,"done":false,"at":"2026-12-19T10:00:00Z","mix":"90","o":null,"note":"open ","title":"Zebra"}
]`

// warned runs a query and returns its warnings of a kind. It also runs the query
// that each warning suggests, which must not fail.
func warned(t *testing.T, input, sql string, kind diag.WarningKind) []quern.Warning {
	t.Helper()
	run := func(sql string) *quern.Result {
		t.Helper()
		res, err := quern.Run(strings.NewReader(input), sql, quern.Options{})
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return res
	}
	var out []quern.Warning
	for _, w := range run(sql).Warnings {
		if w.Kind != kind {
			continue
		}
		out = append(out, w)
		if w.Hint == "" {
			continue
		}
		if w.Span == nil {
			run("select " + w.Hint + " from stdin")
			continue
		}
		run(sql[:w.Span.Offset] + w.Hint + sql[w.Span.End():])
	}
	return out
}

// warning is what a test expects of a warning. at is the part of the query that it
// is about.
type warning struct {
	at, message string
	candidates  []string
	hint        string
}

func expect(t *testing.T, sql string, got []quern.Warning, want ...warning) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s:\n    got  %+v\n    want %d warnings", sql, got, len(want))
		return
	}
	for i, w := range got {
		at := ""
		if w.Span != nil {
			at = sql[w.Span.Offset:w.Span.End()]
		}
		if g := (warning{at, w.Message, w.Candidates, w.Hint}); fmt.Sprintf("%q", g) != fmt.Sprintf("%q", want[i]) {
			t.Errorf("%s:\n    got  %q\n    want %q", sql, g, want[i])
		}
	}
}

const lanes = "lane has 2 values: 'ready' (2 rows), 'done' (1), and is NULL in 1 row."

func TestEmpty(t *testing.T) {
	for _, tt := range []struct {
		name, where string
		want        []warning
	}{
		{"a wrong value", "lane = 'redy'", []warning{
			{"lane = 'redy'", "No row matches lane = 'redy'. " + lanes, []string{"ready"}, "lane = 'ready'"},
		}},
		{"the constant first", "'redy' = lane", []warning{
			{"'redy' = lane", "No row matches 'redy' = lane. " + lanes, []string{"ready"}, "'ready' = lane"},
		}},
		{"another case", "lane = 'DONE' and priority > 1", []warning{
			{"lane = 'DONE'", "No row matches lane = 'DONE'. " + lanes + " 'done' differs from 'DONE' only in upper and lower case.", []string{"done"}, "lane = 'done'"},
		}},
		{"nothing close", "lane = 'todo'", []warning{
			{"lane = 'todo'", "No row matches lane = 'todo'. " + lanes, nil, ""},
		}},
		{"two conditions", "lane = 'redy' and priority > 60 and not done", []warning{
			{"lane = 'redy'", "No row matches lane = 'redy'. " + lanes, []string{"ready"}, "lane = 'ready'"},
			{"priority > 60", "No row matches priority > 60. priority has 3 values: 10, 40, 55, and is NULL in 1 row.", nil, ""},
		}},
		{"a list of values", "lane in ('redy', 'don', 'x')", []warning{
			{"lane in ('redy', 'don', 'x')", "No row matches lane in ('redy', 'don', 'x'). " + lanes, []string{"ready", "done"}, "lane in ('ready', 'don', 'x')"},
		}},
		{"both sides of an OR", "lane = 'redy' or priority = 41", []warning{
			{"lane = 'redy' or priority = 41", "No row matches lane = 'redy' or priority = 41. " + lanes + " priority has 3 values: 10, 40, 55, and is NULL in 1 row.", []string{"ready", "40", "55"}, "lane = 'ready' or priority = 41"},
		}},
		{"an id is a candidate and no hint", "id = 'a-5'", []warning{
			{"id = 'a-5'", "No row matches id = 'a-5'. id has 4 values: 'a-1', 'a-2', 'a-3', 'a-4'.", []string{"a-1", "a-2", "a-3", "a-4"}, ""},
		}},

		// The same to the eye.
		{"a space at the end", "note = 'open'", []warning{
			{"note = 'open'", "No row matches note = 'open'. note has 4 values: 'cafe\u0301', 'In\u00a0progress', 'rea\u200bdy', 'open '. 'open ' differs from 'open' only in a space at the end.", []string{"open "}, "note = 'open '"},
		}},
		{"U+00A0", "note = 'In progress'", []warning{
			{"note = 'In progress'", "No row matches note = 'In progress'. note has 4 values: 'cafe\u0301', 'In\u00a0progress', 'rea\u200bdy', 'open '. 'In\u00a0progress' differs from 'In progress' only in U+00A0 in place of a space.", []string{"In\u00a0progress"}, "note like 'In_progress'"},
		}},
		{"U+200B", "note = 'ready'", []warning{
			{"note = 'ready'", "No row matches note = 'ready'. note has 4 values: 'cafe\u0301', 'In\u00a0progress', 'rea\u200bdy', 'open '. 'rea\u200bdy' differs from 'ready' only in U+200B, which does not show.", []string{"rea\u200bdy"}, "note like 'rea_dy'"},
		}},
		{"NFC and NFD", "note = 'caf\u00e9'", []warning{
			{"note = 'caf\u00e9'", "No row matches note = 'caf\u00e9'. note has 4 values: 'cafe\u0301', 'In\u00a0progress', 'rea\u200bdy', 'open '. 'cafe\u0301' differs from 'caf\u00e9' only in its Unicode form (NFC or NFD).", []string{"cafe\u0301"}, "note like 'cafe_'"},
		}},
		{"a pattern is no entry of a list", "note in ('ready')", []warning{
			{"note in ('ready')", "No row matches note in ('ready'). note has 4 values: 'cafe\u0301', 'In\u00a0progress', 'rea\u200bdy', 'open '. 'rea\u200bdy' differs from 'ready' only in U+200B, which does not show.", []string{"rea\u200bdy"}, ""},
		}},

		// NULL in the output of quern.
		{"\\N", `lane = '\N'`, []warning{
			{`lane = '\N'`, `No row matches lane = '\N'. ` + lanes + ` quern prints NULL as \N.`, nil, "lane is null"},
		}},
		{"\\N in a column that is never NULL", `id = '\N'`, []warning{
			{`id = '\N'`, `No row matches id = '\N'. id has 4 values: 'a-1', 'a-2', 'a-3', 'a-4'. quern prints NULL as \N, and id is never NULL.`, nil, ""},
		}},

		// Other types and tests.
		{"a number between two", "priority = 41", []warning{
			{"priority = 41", "No row matches priority = 41. priority has 3 values: 10, 40, 55, and is NULL in 1 row.", []string{"40", "55"}, ""},
		}},
		{"a date above all", "due = '2026-12-24'", []warning{
			{"due = '2026-12-24'", "No row matches due = '2026-12-24'. due has 2 values: '2026-12-16', '2026-12-20', and is NULL in 2 rows.", []string{"2026-12-20"}, ""},
		}},
		{"a boolean", "done", []warning{
			{"done", "No row matches done. done has 1 value: false (4 rows).", nil, ""},
		}},
		{"a test for NULL", "id is null", []warning{
			{"id is null", "No row matches id is null. id has 4 values: 'a-1', 'a-2', 'a-3', 'a-4'.", nil, ""},
		}},
		{"a column that mixes types", "mix = 'htp'", []warning{
			{"mix = 'htp'", "No row matches mix = 'htp'. mix has 4 values: 8080, 'http', 443, '90'.", []string{"http"}, ""},
		}},
		{"a field", "o.k = 3", []warning{
			{"o.k = 3", "No row matches o.k = 3. o.k has 2 values: 2 (2 rows), 1 (1), and is NULL in 1 row.", []string{"2"}, ""},
		}},
		{"an element of a list", "'Web' = any(tags)", []warning{
			{"'Web' = any(tags)", "No row matches 'Web' = any(tags). tags has 3 elements: 'web', 'cli', 'docs', and has no element in 2 rows. 'web' differs from 'Web' only in upper and lower case.", []string{"web"}, "'web' = any(tags)"},
		}},
		{"list_contains", "list_contains(tags, 'dcos')", []warning{
			{"list_contains(tags, 'dcos')", "No row matches list_contains(tags, 'dcos'). tags has 3 elements: 'web', 'cli', 'docs', and has no element in 2 rows.", []string{"docs"}, ""},
		}},
		{"a pattern in another case", "title like '%parser%'", []warning{
			{"title like '%parser%'", "No row matches title like '%parser%'. title has 4 values: 'Fix the Parser', 'Add a test', 'It''s 5 o''clock', 'Zebra'. Without regard to upper and lower case, it matches 1 row.", nil, "title ilike '%parser%'"},
		}},
		{"an expression", "lower(lane) = 'Ready'", []warning{
			{"lower(lane) = 'Ready'", "No row matches lower(lane) = 'Ready'. lower(lane) has 2 values: 'ready' (2 rows), 'done' (1), and is NULL in 1 row. 'ready' differs from 'Ready' only in upper and lower case.", []string{"ready"}, "lower(lane) = 'ready'"},
		}},
		{"a value that is there, under a NOT", "not (lane = 'done' or lane = 'ready')", []warning{
			{"not (lane = 'done' or lane = 'ready')", "No row matches not (lane = 'done' or lane = 'ready'). " + lanes, nil, ""},
		}},
		{"no column", "1 = 2", []warning{
			{"1 = 2", "No row matches 1 = 2, which is false whatever the row is.", nil, ""},
		}},
		{"a column in the ESCAPE alone", "'a' like 'b' escape lane[1]", []warning{
			{"'a' like 'b' escape lane[1]", "No row matches 'a' like 'b' escape lane[1]. lane[1] has 2 values: 'r' (2 rows), 'd' (1), and is NULL in 1 row.", nil, ""},
		}},
		// 'http' is no number. The other condition drops its row, so the query runs, and
		// the notice must not fail on it.
		{"a condition that fails for a row that another one dropped", "mix::integer > 9000 and id != 'a-2'", []warning{
			{"mix::integer > 9000", "No row matches mix::integer > 9000. mix::integer has 3 values: 8080, 443, 90, and cannot be computed for 1 row.", nil, ""},
		}},

		// Each condition matches, and no row matches all.
		{"a combination", "lane = 'done' and priority < 20", []warning{
			{"lane = 'done' and priority < 20", "Every condition matches some row, but no row matches all of them: lane = 'done' (1 row), priority < 20 (1 row).", nil, ""},
		}},
		{"a combination of three", "lane = 'ready' and priority > 1 and tags is null", []warning{
			{"lane = 'ready' and priority > 1 and tags is null", "Every condition matches some row, but no row matches all of them: lane = 'ready' (2 rows), priority > 1 (3 rows), tags is null (1 row).", nil, ""},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sql := "select id from stdin where " + tt.where
			expect(t, sql, warned(t, emptyRows, sql, diag.NoRowsMatched), tt.want...)
		})
	}
}

func TestEmpty_Columns(t *testing.T) {
	for where, want := range map[string][]string{
		"lane = 'x'":                              {"lane"},
		"lane = 'done' and lane = 'ready'":        {"lane"},
		"lower(o.k::varchar) = lane":              {"o.k", "lane"},
		"coalesce(tags[1], lane) = 'x' and 1 = 1": {"tags[1]", "lane"},
	} {
		got := warned(t, emptyRows, "select id from stdin where "+where, diag.NoRowsMatched)
		if len(got) != 1 || !slices.Equal(got[0].Columns, want) {
			t.Errorf("%s: %+v, want the columns %q", where, got, want)
		}
	}
}

// Only a WHERE that no row passed has a notice, and nothing that comes after it
// hides that.
func TestEmpty_When(t *testing.T) {
	for _, tt := range []struct {
		name, input, sql string
		warnings         int
	}{
		{"rows", emptyRows, "select id from stdin where lane = 'done'", 0},
		{"no condition", emptyRows, "select id from stdin limit 0", 0},
		{"a limit cut the rows", emptyRows, "select id from stdin where lane = 'done' limit 0", 0},
		{"an offset cut the rows", emptyRows, "select id from stdin where lane = 'done' offset 5", 0},
		{"a limit after no rows", emptyRows, "select id from stdin where lane = 'redy' order by id limit 5", 1},
		{"an empty array", "[]", "select id from stdin where lane = 'redy'", 0},
		{"an input that is null", "null", "select id from stdin where lane = 'redy'", 0},
		{"no bytes", "", "select id from stdin where lane = 'redy'", 0},
		{"one row", `{"lane":"ready"}`, "select lane from stdin where lane = 'redy'", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := warned(t, tt.input, tt.sql, diag.NoRowsMatched); len(got) != tt.warnings {
				t.Errorf("%s: %+v, want %d warnings", tt.sql, got, tt.warnings)
			}
		})
	}
}

// A condition behind an alias is in the select list, and so is its correction.
func TestEmpty_Alias(t *testing.T) {
	sql := "select id, lane = 'redy' as open from stdin where open and priority > 1"
	expect(t, sql, warned(t, emptyRows, sql, diag.NoRowsMatched),
		warning{"lane = 'redy'", "No row matches lane = 'redy'. " + lanes, []string{"ready"}, "lane = 'ready'"})
	sql = "select id, lane as l from stdin where l = 'redy'"
	expect(t, sql, warned(t, emptyRows, sql, diag.NoRowsMatched),
		warning{"l = 'redy'", "No row matches l = 'redy'. " + lanes, []string{"ready"}, "l = 'ready'"})
	sql = `select id, lane as l from stdin where l = '\N'`
	expect(t, sql, warned(t, emptyRows, sql, diag.NoRowsMatched),
		warning{`l = '\N'`, `No row matches l = '\N'. ` + lanes + ` quern prints NULL as \N.`, nil, "lane is null"})
}

// A HUGEINT that DuckDB has as a DOUBLE compares with a text of the input in an
// IN pair by pair (D-011). The other entries still find the values close to them.
func TestEmpty_HugeintBesideText(t *testing.T) {
	const input = `[{"n":18446744073709551616,"t":"7"},{"n":9007199254740992,"t":"8"}]`
	const values = "n has 2 values: 18446744073709551616, 9007199254740992. t has 2 values: '7', '8'."
	for _, where := range []string{"n in (t, 5)", "n in (t, '5')"} {
		sql := "select n from stdin where " + where
		expect(t, sql, warned(t, input, sql, diag.NoRowsMatched),
			warning{where, "No row matches " + where + ". " + values, []string{"9007199254740992"}, ""})
	}
}

// A column with many values has their number and some of them.
func TestEmpty_ManyValues(t *testing.T) {
	var rows []string
	for i := range 300 {
		rows = append(rows, fmt.Sprintf(`{"id":"t-%03d","n":%d,"title":"a title that is longer than the forty characters of a message %d","tags":["x%d"]}`, i, 2*i, i, i))
	}
	input := "[" + strings.Join(rows, ",") + "]"
	for _, tt := range []struct {
		where string
		want  warning
	}{
		{"id = 't-1234'", warning{"", "id has 300 different values, such as 't-000', 't-001', 't-002'.", []string{"t-123", "t-124", "t-134", "t-234", "t-132"}, ""}},
		{"n = 55", warning{"", "n has 300 different values, from 0 to 598.", []string{"54", "56"}, ""}},
		{"n > 1000", warning{"", "n has 300 different values, from 0 to 598.", nil, ""}},
		{"id > 'u'", warning{"", "id has 300 different values, from 't-000' to 't-299'.", nil, ""}},
		{"title = 'x'", warning{"", "title has 300 different values, such as 'a title that is longer than the forty ch…', 'a title that is longer than the forty ch…', 'a title that is longer than the forty ch…'.", nil, ""}},
		{"'y' = any(tags)", warning{"", "tags has 300 different elements, such as 'x0', 'x1', 'x2'.", nil, ""}},
	} {
		sql := "select id from stdin where " + tt.where
		tt.want.at = tt.where
		tt.want.message = "No row matches " + tt.where + ". " + tt.want.message
		expect(t, sql, warned(t, input, sql, diag.NoRowsMatched), tt.want)
	}
}

// A comparison takes longer for longer texts, so the limit also counts the
// characters: each one of a value with each one of the constant.
func TestEmpty_LongTexts(t *testing.T) {
	var rows []string
	chars := 0
	for i := range 400 {
		body := strings.Repeat("a long text ", 100) + strconv.Itoa(i)
		rows = append(rows, fmt.Sprintf(`{"id":%d,"body":%q}`, i, body))
		chars += len(body)
	}
	input := "[" + strings.Join(rows, ",") + "]"
	fits := 400_000_000 / chars
	text := func(n int) string { return "'" + strings.Repeat("b", n) + "'" }
	for _, tt := range []struct{ where, want string }{
		{"body = " + text(fits), ""},
		{"body = " + text(fits+1), "quern did not look for values close to the one in the query: the texts are too long for that."},
		{"body in (" + text(fits/2+1) + ", " + text(fits/2+1) + ")", "quern looked only for values close to the first 1 of the 2 in the query."},
		{"body in (" + text(fits+1) + ", " + text(fits) + ")", "quern looked for values close to none of the 2 in the query: the texts are too long for that."},
	} {
		got := warned(t, input, "select id from stdin where "+tt.where, diag.NoRowsMatched)
		if len(got) != 1 {
			t.Fatalf("%.40s…: %d warnings, want 1", tt.where, len(got))
		}
		_, about, _ := strings.Cut(got[0].Message, "'. ")
		const cut = "quern "
		if at := strings.Index(about, cut); at < 0 {
			about = ""
		} else {
			about = about[at:]
		}
		if about != tt.want {
			t.Errorf("%.40s…: the message ends with %q, want %q", tt.where, about, tt.want)
		}
	}
}

// Each value is compared with each constant, so there is a limit on the time that
// this takes. The message says so where it cuts the search.
func TestEmpty_ManyPairs(t *testing.T) {
	var rows, ids []string
	for i := range 1000 {
		rows = append(rows, fmt.Sprintf(`{"id":"t-%04d"}`, i))
		ids = append(ids, fmt.Sprintf("'t_%04d'", i))
	}
	input := "[" + strings.Join(rows, ",") + "]"
	const limited = "quern looked only for values close to the first 200 of the 201 in the query."
	for n, want := range map[int]bool{200: false, 201: true} {
		got := warned(t, input, "select id from stdin where id in ("+strings.Join(ids[:n], ", ")+")", diag.NoRowsMatched)
		if len(got) != 1 || len(got[0].Candidates) != 200 || strings.HasSuffix(got[0].Message, " "+limited) != want {
			t.Errorf("a list of %d values: %+v, want 200 candidates, and the limit in the message: %t", n, got, want)
		}
	}
}
