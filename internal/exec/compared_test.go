package exec_test

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
)

// textRows has numbers and dates that are texts. mix also has numbers, and ship and
// seen would be a DATE and a TIMESTAMPTZ without the values that are none.
const textRows = `[
{"id":1,"n":"9","mix":9,"due":"22/12/2026","ship":"2026-12-16","seen":"2026-12-16T10:00:00Z","path":"2026-12-16-a.md","draft":"2026-12-16-a","o":{"n":"9"}},
{"id":2,"n":"100","mix":"100","due":"05/01/2027","ship":"TBD","seen":"2026-12-17T10:00:00Z","path":"2026-12-17-b.md","draft":"TBD","o":{"n":"100"}},
{"id":3,"n":"50","mix":"n/a","due":"31/12/1999","ship":"2026-12-01","seen":"-","path":"2026-12-18-c.md","o":{"n":"50"}},
{"id":4,"n":null,"mix":null,"due":null,"ship":"","seen":"","path":null,"o":null}
]`

const (
	asNumbers     = " compared texts, character by character, and not numbers."
	asDates       = " compared texts, character by character, and not dates."
	sortedNumbers = " compared texts, character by character, and not numbers:"
	sortedDates   = " compared texts, character by character, and not dates:"
	format        = ", with a format such as '%d/%m/%Y'."
)

func TestCompared(t *testing.T) {
	for _, tt := range []struct {
		name, sql string
		rows      int
		want      warning
	}{
		{"a number", "select id from stdin where n > '50'", 2, warning{"n > '50'",
			"n is a text, so n > '50'" + asNumbers + " As a number, the answer is another one in 2 rows. The first is row 1 of the input, with '9'.",
			nil, "try_cast(n as double) > 50"}},
		{"the constant first", "select id from stdin where '20' <= n", 2, warning{"'20' <= n",
			"n is a text, so '20' <= n" + asNumbers + " As a number, the answer is another one in 2 rows. The first is row 1 of the input, with '9'.",
			nil, "20 <= try_cast(n as double)"}},
		{"a number that needs its quotes", "select id from stdin where n < ' 2e1 '", 1, warning{"n < ' 2e1 '",
			"n is a text, so n < ' 2e1 '" + asNumbers + " As a number, the answer is another one in 1 row. It is row 1 of the input, with '9'.",
			nil, "try_cast(n as double) < ' 2e1 '"}},
		{"a field", "select id from stdin where o.n >= '50' and id = 2", 1, warning{"o.n >= '50'",
			"o.n is a text, so o.n >= '50'" + asNumbers + " As a number, the answer is another one in 1 row. It is row 2 of the input, with '100'.",
			nil, "try_cast(o.n as double) >= 50"}},
		{"a column that mixes types", "select id from stdin where mix > '50'", 3, warning{"mix > '50'",
			"mix mixes types, so mix > '50'" + asNumbers + " As a number, the answer is another one in 3 rows. The first is row 1 of the input, with '9'.",
			nil, "try_cast(mix as double) > 50"}},
		{"an alias", "select id, n as k from stdin where k > '50'", 2, warning{"k > '50'",
			"n is a text, so k > '50'" + asNumbers + " As a number, the answer is another one in 2 rows. The first is row 1 of the input, with '9'.",
			nil, "try_cast(n as double) > 50"}},
		{"in the select list, for the rows of the result", "select id, n > '50' as big from stdin where id < 3", 2, warning{"n > '50'",
			"n is a text, so n > '50'" + asNumbers + " As a number, the answer is another one in 2 rows. The first is row 1 of the input, with '9'.",
			nil, "try_cast(n as double) > 50"}},
		{"in the select list, for rows after others", "select id, n > '50' as big from stdin where id > 1", 1, warning{"n > '50'",
			"n is a text, so n > '50'" + asNumbers + " As a number, the answer is another one in 1 row. It is row 2 of the input, with '100'.",
			nil, "try_cast(n as double) > 50"}},

		{"in the select list, in another order", "select id, n > '50' as big from stdin order by id desc", 2, warning{"n > '50'",
			"n is a text, so n > '50'" + asNumbers + " As a number, the answer is another one in 2 rows. The first is row 1 of the input, with '9'.",
			nil, "try_cast(n as double) > 50"}},
		{"in the select list, under a limit", "select id, n > '50' as big from stdin order by id limit 1", 1, warning{"n > '50'",
			"n is a text, so n > '50'" + asNumbers + " As a number, the answer is another one in 1 row. It is row 1 of the input, with '9'.",
			nil, "try_cast(n as double) > 50"}},

		{"dates in another form", "select id from stdin where due > '2026-12-01'", 3, warning{"due > '2026-12-01'",
			"due is a text, so due > '2026-12-01'" + asDates + " The answer can be wrong in 3 rows. The first is row 1 of the input, with '22/12/2026'." +
				" To compare dates, name their format: strptime(due, '…') > '2026-12-01'" + format,
			nil, ""}},
		{"a constant in another form", "select id from stdin where due > '01/12/2026'", 3, warning{"due > '01/12/2026'",
			"due is a text, so due > '01/12/2026'" + asDates + " The answer can be wrong in 3 rows. The first is row 1 of the input, with '22/12/2026'." +
				" To compare dates, name their format: strptime(due, '…') > 'YYYY-MM-DD'" + format,
			nil, ""}},
		{"a constant in another form, with a time", "select id from stdin where '1.12.2026 09:00' < due", 3, warning{"'1.12.2026 09:00' < due",
			"due is a text, so '1.12.2026 09:00' < due" + asDates + " The answer can be wrong in 3 rows. The first is row 1 of the input, with '22/12/2026'." +
				" To compare dates, name their format: 'YYYY-MM-DD' < strptime(due, '…')" + format,
			nil, ""}},
		{"dates with a word among them", "select id from stdin where ship > '2026-12-10'", 1, warning{"ship > '2026-12-10'",
			"ship is a text, so ship > '2026-12-10'" + asDates + " As a date, the answer is another one in 1 row. It is row 2 of the input, with 'TBD'.",
			nil, "try_cast(ship as date) > '2026-12-10'"}},
		{"dates with an empty text among them", "select id from stdin where ship < '2026-12-10'", 1, warning{"ship < '2026-12-10'",
			"ship is a text, so ship < '2026-12-10'" + asDates + " As a date, the answer is another one in 1 row. It is row 4 of the input, with ''.",
			nil, "try_cast(ship as date) < '2026-12-10'"}},
		{"times with a mark among them", "select id from stdin where seen < '2026-12-10'", 2, warning{"seen < '2026-12-10'",
			"seen is a text, so seen < '2026-12-10'" + asDates + " As a date, the answer is another one in 2 rows. The first is row 3 of the input, with '-'.",
			nil, "try_cast(seen as timestamptz) < '2026-12-10'"}},

		{"dates with a text behind them, and a word", "select id from stdin where id < 9 and draft > '2026-12-10'", 1, warning{"draft > '2026-12-10'",
			"draft is a text, so draft > '2026-12-10'" + asDates + " The answer can be wrong in 1 row. It is row 2 of the input, with 'TBD'." +
				" To compare dates, name their format: strptime(draft, '…') > '2026-12-10'" + format,
			nil, ""}},

		{"the order of numbers", "select id from stdin order by n", 3, warning{"n",
			"n is a text, so ORDER BY n" + sortedNumbers + " '100' is before '50'.", nil, "try_cast(n as double)"}},
		{"the order of numbers, down", "select id from stdin order by id, n desc", 3, warning{"n",
			"n is a text, so ORDER BY n" + sortedNumbers + " '50' is before '100'.", nil, "try_cast(n as double)"}},
		// The text of the key is in the select list, where a cast would change the result.
		{"the order of an item", "select id, n from stdin order by n", 3, warning{"",
			"n is a text, so ORDER BY n" + sortedNumbers + " '100' is before '50'.", nil, "try_cast(n as double)"}},
		{"the order of an item of a star", "select * from stdin order by n", 3, warning{"",
			"n is a text, so ORDER BY n" + sortedNumbers + " '100' is before '50'.", nil, "try_cast(n as double)"}},
		{"the order of an item by its number", "select id, n from stdin order by 2", 3, warning{"",
			"n is a text, so ORDER BY n" + sortedNumbers + " '100' is before '50'.", nil, "try_cast(n as double)"}},
		{"the order of an item, under a limit", "select id, n from stdin order by n limit 2", 3, warning{"",
			"n is a text, so ORDER BY n" + sortedNumbers + " '100' is before '50'.", nil, "try_cast(n as double)"}},
		{"the order of an item of a star, under a limit", "select * from stdin order by n limit 2", 3, warning{"",
			"n is a text, so ORDER BY n" + sortedNumbers + " '100' is before '50'.", nil, "try_cast(n as double)"}},
		{"the order of dates in another form", "select id from stdin order by due", 3, warning{"due",
			"due is a text, so ORDER BY due" + sortedDates + " '05/01/2027' is before '31/12/1999'. To sort by date, name the format: strptime(due, '…')" + format,
			nil, ""}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := warned(t, textRows, tt.sql, diag.ComparedAsText)
			if len(got) == 1 && got[0].Rows != tt.rows {
				t.Errorf("%s: a warning about %d rows, want %d", tt.sql, got[0].Rows, tt.rows)
			}
			expect(t, tt.sql, got, tt.want)
		})
	}
}

// formRows has dates in other forms than that of 22/12/2026.
const formRows = `[
{"id":1,"short":"26-12-16","clock":"16/12/2026 10:30","us":"01/02/2026","word":"16 Dec 2026"},
{"id":2,"short":"26-11-30","clock":"30/11/2026 09:00","us":"12/13/2026","word":"30 Nov 2026"},
{"id":3,"short":"27-01-05","clock":"05/01/2027 23:59","us":"11/30/2026","word":"5 Jan 2027"}
]`

// The example of a format has the form of the texts, and else is '%d/%m/%Y'.
func TestCompared_FormatOfTheTexts(t *testing.T) {
	for _, tt := range []struct {
		name, sql string
		want      warning
	}{
		{"a year of two digits", "select id from stdin where short > '2026-12-01'", warning{"short > '2026-12-01'",
			"short is a text, so short > '2026-12-01'" + asDates + " The answer can be wrong in 3 rows. The first is row 1 of the input, with '26-12-16'." +
				" To compare dates, name their format: strptime(short, '…') > '2026-12-01', with a format such as '%y-%m-%d'.",
			nil, ""}},
		{"a time behind the date", "select id from stdin where clock > '2026-12-01'", warning{"clock > '2026-12-01'",
			"clock is a text, so clock > '2026-12-01'" + asDates + " The answer can be wrong in 3 rows. The first is row 1 of the input, with '16/12/2026 10:30'." +
				" To compare dates, name their format: strptime(clock, '…') > '2026-12-01', with a format such as '%d/%m/%Y %H:%M'.",
			nil, ""}},
		{"the order of dates with a time", "select id from stdin order by clock", warning{"clock",
			"clock is a text, so ORDER BY clock" + sortedDates + " '05/01/2027 23:59' is before '30/11/2026 09:00'." +
				" To sort by date, name the format: strptime(clock, '…'), with a format such as '%d/%m/%Y %H:%M'.",
			nil, ""}},
		{"the order of dates with the month first", "select id from stdin order by us", warning{"us",
			"us is a text, so ORDER BY us" + sortedDates + " '01/02/2026' is before '12/13/2026'." +
				" To sort by date, name the format: strptime(us, '…'), with a format such as '%m/%d/%Y'.",
			nil, ""}},
		{"a month in words", "select id from stdin where word > '2026-12-01'", warning{"word > '2026-12-01'",
			"word is a text, so word > '2026-12-01'" + asDates + " The answer can be wrong in 3 rows. The first is row 1 of the input, with '16 Dec 2026'." +
				" To compare dates, name their format: strptime(word, '…') > '2026-12-01'" + format,
			nil, ""}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, tt.sql, warned(t, formRows, tt.sql, diag.ComparedAsText), tt.want)
		})
	}
}

// Queries over the same rows that compare no numbers or dates as text, or for which
// that makes no difference.
func TestCompared_NoDifference(t *testing.T) {
	for _, sql := range []string{
		"select id from stdin where n > '1'",
		"select id from stdin where n > '50' and id = 3",
		"select id from stdin where n = '100' or n in ('50', '9')",
		"select id from stdin where n != '100'",
		"select id from stdin where try_cast(n as double) > 50",
		"select id from stdin where n::varchar > '50'", // the query asks for a text
		"select id from stdin where lower(n) > '50'",
		"select id from stdin where n > 'a'",
		"select id from stdin where n > ''",
		"select id from stdin where id > '2'", // a number, and '2' becomes one
		"select id from stdin where ship > '2026-12-01' and ship != 'TBD'",
		"select id from stdin where ship > '2026-12'",
		"select id from stdin where due > 'TBD'",
		"select id from stdin where path > '2026-12-16' and path < '2026-12-18'",
		"select id from stdin where due = '22/12/2026'",
		"select id from stdin where n is not null order by id",
		// The rows that would differ are not in the result.
		"select id, n > '50' as big from stdin order by id desc limit 2",
		"select id, n > '50' as big from stdin limit 1 offset 2",
		"select id from stdin where n in ('100', '9') and id = 1 order by n desc",
		"select id from stdin where id > 3 order by n, due",
		"select id from stdin order by try_cast(n as double), mix, ship, seen, path",
	} {
		if got := warned(t, textRows, sql, diag.ComparedAsText); len(got) != 0 {
			t.Errorf("%s: %+v, want no warning", sql, got)
		}
	}
}

// Texts that are no numbers and no dates, although they have digits, and one kind
// that a reader cannot tell from dates.
func TestCompared_OtherTexts(t *testing.T) {
	for _, tt := range []struct {
		kind           string
		values         []string
		ordering, sort int // how many warnings there are
	}{
		{"versions", []string{"1.10.2", "2.0.1", "1.9.12"}, 0, 0},
		{"versions with two and three parts", []string{"1.10", "2.0.1", "1.9"}, 0, 0},
		{"versions by year and month", []string{"2026.12.1", "2026.9.3"}, 0, 0},
		{"versions by year and number", []string{"2026.13.1", "2026.9.3"}, 0, 0},
		{"addresses", []string{"10.0.0.1", "192.168.1.1"}, 0, 0},
		{"ratios", []string{"1/2", "3/4", "10/12"}, 0, 0},
		{"phone numbers", []string{"03-1234-5678", "090-1234-5678"}, 0, 0},
		{"ids of 8 digits", []string{"20261222", "99999999"}, 0, 0},
		{"ids of 8 digits like a date", []string{"20260101", "20251231"}, 0, 0},
		{"tickets", []string{"2026/123", "2026/9"}, 0, 0},
		{"times of a day", []string{"08:30", "10:00", "-"}, 0, 0},
		{"titles", []string{"Fix the parser", "10 small things", "2026 in review", "100%"}, 0, 0},
		{"ids", []string{"t-10", "t-9"}, 0, 0},
		{"months", []string{"2026-12", "2026-9"}, 0, 0},
		{"one date", []string{"22/12/2026", "22/12/2026"}, 2, 0},

		{"part numbers in the form of a date", []string{"12-10-2024", "11-09-2025"}, 2, 1},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			var rows []map[string]string
			for _, v := range tt.values {
				rows = append(rows, map[string]string{"v": v})
			}
			input, err := json.Marshal(rows)
			if err != nil {
				t.Fatal(err)
			}
			count := func(sql string) int { return len(warned(t, string(input), sql, diag.ComparedAsText)) }
			got := 0
			for _, v := range tt.values {
				got += count(fmt.Sprintf("select v from stdin where v >= '%s'", v))
				if n := count(fmt.Sprintf("select v from stdin where v = '%s' or v in ('%s', 'x')", v, v)); n != 0 {
					t.Errorf("= '%s' has %d warnings, want none", v, n)
				}
			}
			if got != tt.ordering {
				t.Errorf("the comparisons have %d warnings, want %d", got, tt.ordering)
			}
			if got := count("select v from stdin order by v"); got != tt.sort {
				t.Errorf("ORDER BY has %d warnings, want %d", got, tt.sort)
			}
		})
	}
}

// A column is named as a query has to write it, also where the query has a * for it.
func TestCompared_Name(t *testing.T) {
	const input = `[{"a b":"9"},{"a b":"10"}]`
	got := warned(t, input, "select * from stdin order by 1", diag.ComparedAsText)
	if len(got) != 1 || got[0].Hint != `try_cast("a b" as double)` || !slices.Equal(got[0].Columns, []string{`"a b"`}) {
		t.Errorf("%+v, want a cast of \"a b\"", got)
	}
}

// wholeRows has numbers and one word in p. n is NULL in two rows, and b is no date in
// the same two.
const wholeRows = `[
{"id":"r1","p":"9","d":"2026-01-02","b":"no","n":null},
{"id":"r2","p":"100","d":"2026-01-01","b":"2026-01-08","n":3},
{"id":"r3","p":"50","d":"2026-01-05","b":"2026-01-09","n":7},
{"id":"r4","p":"n/a","d":"2026-01-08","b":"no","n":null},
{"id":"r5","p":"7","d":"2026-01-02","b":"2026-01-02","n":1}
]`

// byID runs a query whose first column is the id, and returns the rest of each row.
func byID(t *testing.T, input, sql string) map[string]string {
	t.Helper()
	res, err := quern.Run(strings.NewReader(input), sql, quern.Options{})
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	out, err := res.Render(quern.Format{})
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	var text strings.Builder
	if err := out.Write(&text); err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{}
	for line := range strings.Lines(text.String()) {
		id, rest, _ := strings.Cut(line, "\t")
		rows[strings.TrimSpace(id)] = rest
	}
	return rows
}

// changes returns how many rows have another answer in the query with the hint of a
// warning: they are in one result only, or the rest of the row is another one.
func changes(t *testing.T, input, sql string, w quern.Warning) int {
	t.Helper()
	before, after := byID(t, input, sql), byID(t, input, sql[:w.Span.Offset]+w.Hint+sql[w.Span.End():])
	n := 0
	for id, was := range before {
		if is, ok := after[id]; !ok || was != is {
			n++
		}
	}
	for id := range after {
		if _, ok := before[id]; !ok {
			n++
		}
	}
	return n
}

// The number of rows is how many have another answer with the query of the hint: for
// a WHERE whether they are in the result, and else the value.
func TestCompared_WholeAnswer(t *testing.T) {
	for _, tt := range []struct {
		name, sql string
		rows      int // of the warning, or 0 without one
	}{
		{"OR", "select id from stdin where p > '50' or n < 5", 2},
		{"NOT", "select id from stdin where not (p > '50')", 3},
		{"AND", "select id from stdin where p > '50' and n < 5", 2},
		{"OR below AND", "select id from stdin where (p > '50' or n < 5) and id < 'r3'", 1},
		{"a test for NULL", "select id from stdin where (p > '50') is not null", 1},
		{"in a call", "select id from stdin where coalesce(p > '50', n is null)", 3},
		{"an alias on two sides", "select id, p > '50' as big from stdin where id = 'r1' and big or n < 5 and big", 3},

		{"in the select list", "select id, (p > '50' and null) as z from stdin", 3},
		{"in two items", "select id, p > '50' as big, big and n < 5 as y from stdin where id != 'r1'", 3},

		{"OR with a side that is true", "select id from stdin where p > '50' or id is not null", 0},
		{"AND with a side that is false", "select id from stdin where p > '50' and n > 5", 0},
		{"NULL in the place of false", "select id from stdin where p < '50' and id = 'r4'", 0},
	} {
		got := warned(t, wholeRows, tt.sql, diag.ComparedAsText)
		if tt.rows == 0 {
			if len(got) != 0 {
				t.Errorf("%s: %s\n    %+v, want no warning", tt.name, tt.sql, got)
			}
			continue
		}
		if len(got) != 1 || got[0].Rows != tt.rows || got[0].Hint == "" {
			t.Errorf("%s: %s\n    %+v, want a hint and %d rows", tt.name, tt.sql, got, tt.rows)
			continue
		}
		if n := changes(t, wholeRows, tt.sql, got[0]); n != got[0].Rows {
			t.Errorf("%s: %s\n    the warning counts %d rows, and the query of the hint changes %d", tt.name, tt.sql, got[0].Rows, n)
		}
	}
	// The result does not show a sort key.
	got := warned(t, wholeRows, "select id from stdin order by p > '50' and n < 5, id", diag.ComparedAsText)
	if len(got) != 1 || got[0].Rows != 3 {
		t.Errorf("in ORDER BY: %+v, want 3 rows", got)
	}
}

// bothRows has numbers in three columns, which are texts. As texts, p, q and u are
// larger than '50' in every row, and as numbers only in the last one. u is NULL in
// the first row, s has dates in another form, and b is no date in one row.
const bothRows = `[
{"id":"r1","p":"9","q":"7","u":null,"s":"10/12/2026","b":"no"},
{"id":"r2","p":"8","q":"6","u":"5","s":"11/12/2026","b":"2026-01-08"},
{"id":"r3","p":"60","q":"70","u":"80","s":"12/12/2026","b":"2026-01-09"}
]`

// If no comparison changes an answer alone, one warning is about all of them at
// once. Its hint is the smallest part of the query that has them all, with each one
// converted, and the number of rows is how many have another answer with that query.
func TestCompared_Together(t *testing.T) {
	const first = " As a number, the answer is another one in 2 rows. The first is row 1 of the input, with '9'."
	for _, tt := range []struct {
		name, sql string
		want      warning
	}{
		{"OR", "select id from stdin where p > '50' or q > '50'", warning{"p > '50' or q > '50'",
			"p is a text, so p > '50'" + asNumbers + first, nil,
			"try_cast(p as double) > 50 or try_cast(q as double) > 50"}},
		{"AND", "select id from stdin where p < '50' and '50' > q", warning{"p < '50' and '50' > q",
			"p is a text, so p < '50'" + asNumbers + first, nil,
			"try_cast(p as double) < 50 and 50 > try_cast(q as double)"}},
		{"one column twice", "select id from stdin where (p > '50' or p > '55') and id != 'r4'", warning{"p > '50' or p > '55'",
			"p is a text, so p > '50'" + asNumbers + first, nil,
			"try_cast(p as double) > 50 or try_cast(p as double) > 55"}},
		{"in parentheses", "select id from stdin where (id = 'r9' or (p > '50')) or not (q <= '50')", warning{"(id = 'r9' or (p > '50')) or not (q <= '50')",
			"p is a text, so p > '50'" + asNumbers + first, nil,
			"(id = 'r9' or (try_cast(p as double) > 50)) or not (try_cast(q as double) <= 50)"}},
		{"with another side between them", "select id from stdin where p > '50' or id = 'r9' or q > '50'", warning{"p > '50' or id = 'r9' or q > '50'",
			"p is a text, so p > '50'" + asNumbers + first, nil,
			"try_cast(p as double) > 50 or id = 'r9' or try_cast(q as double) > 50"}},
		// In the first row, u is NULL and compares nothing.
		{"three, and the first one is NULL in a row", "select id from stdin where u > '50' or p > '50' or q > '50'", warning{"u > '50' or p > '50' or q > '50'",
			"p is a text, so p > '50'" + asNumbers + first, nil,
			"try_cast(u as double) > 50 or try_cast(p as double) > 50 or try_cast(q as double) > 50"}},
		// No row is in the result, so the item of the alias has no other value.
		{"an alias", "select id, p < '50' as small from stdin where small and q < '50'", warning{"p < '50' as small from stdin where small and q < '50'",
			"p is a text, so p < '50'" + asNumbers + first, nil,
			"try_cast(p as double) < 50 as small from stdin where small and try_cast(q as double) < 50"}},
		{"in the select list", "select id, (p > '50' or q > '50') as y from stdin", warning{"p > '50' or q > '50'",
			"p is a text, so p > '50'" + asNumbers + first, nil,
			"try_cast(p as double) > 50 or try_cast(q as double) > 50"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := warned(t, bothRows, tt.sql, diag.ComparedAsText)
			expect(t, tt.sql, got, tt.want)
			if len(got) != 1 {
				return
			}
			if n := changes(t, bothRows, tt.sql, got[0]); n != got[0].Rows {
				t.Errorf("%s: the warning counts %d rows, and the query of the hint changes %d", tt.sql, got[0].Rows, n)
			}
		})
	}
	// The result does not show a sort key.
	sql := "select id from stdin order by (p > '50' or q > '50'), id"
	got := warned(t, bothRows, sql, diag.ComparedAsText)
	expect(t, sql, got, warning{"p > '50' or q > '50'", "p is a text, so p > '50'" + asNumbers + first, nil,
		"try_cast(p as double) > 50 or try_cast(q as double) > 50"})
	if len(got) == 1 && (got[0].Rows != 2 || !slices.Equal(got[0].Columns, []string{"p", "q"})) {
		t.Errorf("%s: %+v, want 2 rows and the columns p and q", sql, got[0])
	}
}

// An item of the select list has its own warning: its hint has no comparison of
// another item, and a comparison that changes another item alone does not hide it.
func TestCompared_TogetherInItems(t *testing.T) {
	const two = " As a number, the answer is another one in 2 rows. The first is row 1 of the input, with "
	sql := "select id, (p > '50' or q > '50') as y, (u > '50' or q > '60') as z from stdin"
	got := warned(t, bothRows, sql, diag.ComparedAsText)
	expect(t, sql, got,
		warning{"q > '60'", "q is a text, so q > '60'" + asNumbers + " As a number, the answer is another one in 1 row. It is row 1 of the input, with '7'.",
			nil, "try_cast(q as double) > 60"},
		warning{"p > '50' or q > '50'", "p is a text, so p > '50'" + asNumbers + two + "'9'.", nil,
			"try_cast(p as double) > 50 or try_cast(q as double) > 50"})
	for _, w := range got {
		if n := changes(t, bothRows, sql, w); n != w.Rows {
			t.Errorf("%s: the warning at %d counts %d rows, and the query of the hint changes %d", sql, w.Span.Offset, w.Rows, n)
		}
	}
	// Two items with comparisons that change only together.
	sql = "select id, (p > '50' or q > '50') as y, (p > '55' or q > '55') as z from stdin"
	expect(t, sql, warned(t, bothRows, sql, diag.ComparedAsText),
		warning{"p > '50' or q > '50'", "p is a text, so p > '50'" + asNumbers + two + "'9'.", nil,
			"try_cast(p as double) > 50 or try_cast(q as double) > 50"},
		warning{"p > '55' or q > '55'", "p is a text, so p > '55'" + asNumbers + two + "'9'.", nil,
			"try_cast(p as double) > 55 or try_cast(q as double) > 55"})
}

// A comparison that changes an answer alone has the only warning. The query with
// its hint says what is left.
func TestCompared_TogetherAfterOne(t *testing.T) {
	const two = " As a number, the answer is another one in 2 rows. The first is row 1 of the input, with '9'."
	for _, tt := range []struct {
		name, sql string
		want      warning
	}{
		{"another side", "select id from stdin where (p > '50' or q > '50') and p < '100'", warning{"p < '100'",
			"p is a text, so p < '100'" + asNumbers + " As a number, the answer is another one in 3 rows. The first is row 1 of the input, with '9'.",
			nil, "try_cast(p as double) < 100"}},
		{"with its hint", "select id from stdin where (p > '50' or q > '50') and try_cast(p as double) < 100", warning{"p > '50' or q > '50'",
			"p is a text, so p > '50'" + asNumbers + two, nil, "try_cast(p as double) > 50 or try_cast(q as double) > 50"}},
		// The WHERE keeps its rows with one cast, and the item of the alias has another value.
		{"an alias that the result shows", "select id, p > '50' as big from stdin where big or q > '50'", warning{"p > '50'",
			"p is a text, so p > '50'" + asNumbers + two, nil, "try_cast(p as double) > 50"}},
		{"an alias, with its hint", "select id, try_cast(p as double) > 50 as big from stdin where big or q > '50'", warning{"q > '50'",
			"q is a text, so q > '50'" + asNumbers + " As a number, the answer is another one in 2 rows. The first is row 1 of the input, with '7'.",
			nil, "try_cast(q as double) > 50"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, tt.sql, warned(t, bothRows, tt.sql, diag.ComparedAsText), tt.want)
		})
	}
}

// Without a hint, the warning is about the first comparison that has another answer
// in the first row: the query with all the casts stops, or a date is in another form.
func TestCompared_TogetherWithoutHint(t *testing.T) {
	for _, tt := range []struct {
		name, sql string
		rows      int
		want      warning
	}{
		{"the query with the casts stops", "select id from stdin where p > '50' or q > '50' or b::date is null", 2, warning{"p > '50'",
			"p is a text, so p > '50'" + asNumbers + " The answer can be wrong in 2 rows. The first is row 1 of the input, with '9'." +
				" With numbers there, the query stops: row 1 of the input: in b, the string 'no' cannot be converted to DATE." +
				" A cast reads YYYY-MM-DD, and strptime reads any other form, as in strptime(b, '%d/%m/%Y').",
			nil, ""}},
		{"dates in another form", "select id from stdin where s >= '15/12/2026' and s <= '05/01/2027'", 3, warning{"s >= '15/12/2026'",
			"s is a text, so s >= '15/12/2026'" + asDates + " The answer can be wrong in 3 rows. The first is row 1 of the input, with '10/12/2026'." +
				" To compare dates, name their format: strptime(s, '…') >= 'YYYY-MM-DD'" + format,
			nil, ""}},
		{"a number and a date in another form", "select id from stdin where p > '50' or s < '15/12/2026'", 2, warning{"s < '15/12/2026'",
			"s is a text, so s < '15/12/2026'" + asDates + " The answer can be wrong in 2 rows. The first is row 1 of the input, with '10/12/2026'." +
				" To compare dates, name their format: strptime(s, '…') < 'YYYY-MM-DD'" + format,
			nil, ""}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := warned(t, bothRows, tt.sql, diag.ComparedAsText)
			if len(got) == 1 && got[0].Rows != tt.rows {
				t.Errorf("%s: a warning about %d rows, want %d", tt.sql, got[0].Rows, tt.rows)
			}
			expect(t, tt.sql, got, tt.want)
		})
	}
}

// Dates in another form have no hint, and a row counts if some answer of the
// comparison would change its own.
func TestCompared_WholeAnswerOfDates(t *testing.T) {
	for _, tt := range []struct {
		where string
		rows  int
	}{
		{"not (due > '2026-12-01')", 3},
		{"due > '2026-12-01' or id = 1", 2},
		{"id < 3 and due > '01/12/2026'", 2},
		{"due > '2026-12-01' or due is not null", 0},
	} {
		got := warned(t, textRows, "select id from stdin where "+tt.where, diag.ComparedAsText)
		rows := 0
		for _, w := range got {
			rows += w.Rows
		}
		if rows != tt.rows {
			t.Errorf("%s: %+v, want %d rows", tt.where, got, tt.rows)
		}
	}
}

// A value that is no number counts like the others if there is a warning, and is
// no reason for one if it may be a version.
func TestCompared_Versions(t *testing.T) {
	const input = `[{"id":"r1","v":"9"},{"id":"r2","v":"100"},{"id":"r3","v":"1.10.2"}]`
	for sql, rows := range map[string][]int{
		"select id from stdin where v < '50'":               {3},
		"select id from stdin where v < '50' and id = 'r3'": nil,
	} {
		var got []int
		for _, w := range warned(t, input, sql, diag.ComparedAsText) {
			got = append(got, w.Rows)
		}
		if !slices.Equal(got, rows) {
			t.Errorf("%s: warnings about %v rows, want %v", sql, got, rows)
		}
	}
	// The same for two comparisons that change an answer only together: the first row
	// needs the version to have its other answer, and the last one does not.
	const both = `[{"id":"r1","v":"9","w":"9.1.2"},{"id":"r2","v":"60","w":"70"}`
	const sql = "select id from stdin where v > '50' or w > '50'"
	if got := warned(t, both+"]", sql, diag.ComparedAsText); len(got) != 0 {
		t.Errorf("%s: %+v, want no warning", sql, got)
	}
	got := warned(t, both+`,{"id":"r3","v":"8","w":"7"}]`, sql, diag.ComparedAsText)
	if len(got) != 1 || got[0].Rows != 2 || got[0].Hint != "try_cast(v as double) > 50 or try_cast(w as double) > 50" {
		t.Errorf("%s: %+v, want a hint with two casts and 2 rows", sql, got)
	}
}

// With numbers in the place of the texts, the rest of the query can meet a value that
// stops it. Then there is no hint, and the message has the reason.
func TestCompared_Stops(t *testing.T) {
	const reason = "in b, the string 'no' cannot be converted to DATE. A cast reads YYYY-MM-DD, and strptime reads any other form, as in strptime(b, '%d/%m/%Y')."
	for _, tt := range []struct {
		name, sql, at, count string
	}{
		{"another side of the condition", "select id from stdin where p > '50' or d in ('2026-01-02', b::date)", "p > '50'",
			"3 rows. The first is row 1 of the input, with '9'. With numbers there, the query stops: row 1 of the input: "},
		{"the select list, for a row that is new in the result", "select id, b::date as b from stdin where p < '50'", "p < '50'",
			"3 rows. The first is row 1 of the input, with '9'. With numbers there, the query stops: row 1 of the input: "},
		{"another argument", "select id, coalesce(p > '50', b::date is null) as y from stdin", "p > '50'",
			"4 rows. The first is row 1 of the input, with '9'. With numbers there, the query stops: row 4 of the input: "},
		// Only row 2 is in the result.
		{"a row that LIMIT leaves out", "select id, coalesce(p > '50', b::date is null) as y from stdin order by y limit 1", "p > '50'",
			"1 row. It is row 2 of the input, with '100'. With numbers there, the query stops: row 4 of the input: "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, tt.sql, warned(t, wholeRows, tt.sql, diag.ComparedAsText), warning{tt.at,
				"p is a text, so " + tt.at + asNumbers + " The answer can be wrong in " + tt.count + reason, nil, ""})
		})
	}
	const dates = `[{"id":"r1","d":"2026-01-02","b":"2026-01-02"},{"id":"r2","d":"TBD","b":"no"}]`
	sql := "select id from stdin where d > '2026-01-05' or b::date is null"
	expect(t, sql, warned(t, dates, sql, diag.ComparedAsText), warning{"d > '2026-01-05'",
		"d is a text, so d > '2026-01-05'" + asDates + " The answer can be wrong in 1 row. It is row 2 of the input, with 'TBD'." +
			" With dates there, the query stops: row 2 of the input: " + reason, nil, ""})
	// A TRY_CAST stops too, at the name of a time zone.
	const zones = `[{"id":"r1","p":"9","t":"2026-01-05 10:00:00 Europe/Berlin"},{"id":"r2","p":"100","t":"2026-01-05 10:00:00"}]`
	for _, sql := range []string{
		"select id from stdin where p > '50' or try_cast(t as timestamptz) is not null",
		"select id, try_cast(t as timestamptz) as z from stdin where p < '50'",
	} {
		at := sql[strings.Index(sql, "p "):][:8]
		count := "1 row. It is row 1 of the input, with '9'."
		if at == "p < '50'" {
			count = "2 rows. The first is row 1 of the input, with '9'."
		}
		expect(t, sql, warned(t, zones, sql, diag.ComparedAsText), warning{at,
			"p is a text, so " + at + asNumbers + " The answer can be wrong in " + count +
				" With numbers there, the query stops: row 1 of the input: quern cannot convert the string '2026-01-05 10:00:00 Europe/Berlin'" +
				" to TIMESTAMP WITH TIME ZONE in this version: use jq or DuckDB.", nil, ""})
	}
	sql = "select id, t > '2026-1-1 00:00:00' as y from stdin order by id desc limit 1" // the cast of the hint stops at row 1
	if got := warned(t, zones, sql, diag.ComparedAsText); len(got) != 1 || got[0].Hint != "" {
		t.Errorf("%s: %+v, want one warning, without a hint", sql, got)
	}
	// A character of a text at a place that DuckDB does not read stops too, in the row
	// that numbers keep: r1, where 9 < 50.
	sql = "select id, b[4294967296] as c from stdin where p < '50' and id = 'r1'"
	const past = " With numbers there, the query stops: row 1 of the input: b[4294967296] is out of range:"
	if got := warned(t, wholeRows, sql, diag.ComparedAsText); len(got) != 1 || got[0].Hint != "" || !strings.Contains(got[0].Message, past) {
		t.Errorf("%s: %+v, want one warning, without a hint, that has %q", sql, got, past)
	}
}
