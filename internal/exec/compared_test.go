package exec_test

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"testing"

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
