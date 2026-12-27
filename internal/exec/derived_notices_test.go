package exec_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
)

// derivedRows is an input with a text that is no number in a row that a WHERE
// can drop, a NULL in a column to compare, and texts that are numbers.
const derivedRows = `[
{"id":1,"lane":"ready","size":"10","v":"8080","n":3,"tags":["a"]},
{"id":2,"lane":null,"size":"9","v":"web","n":10,"tags":[]},
{"id":3,"lane":"done","size":"100","v":"443","n":null,"tags":null},
{"id":4,"lane":"ready","size":"25","v":"22","n":7,"tags":["b","c"]}
]`

// A query in FROM or in WITH computes what DuckDB 2.0.1 computes of it: no
// column that the outer query leaves out, and where it only selects and filters,
// no row that the outer WHERE drops. The count of rows that were read stays that
// of the input.
func TestDerived_ComputesWhatTheResultNeeds(t *testing.T) {
	for sql, want := range map[string]string{
		"select n from (select v::int as n, lane from stdin) where lane = 'ready'":                                             "n|8080|22",
		"select n from (select v::int as n, lane from stdin) where lane = 'ready' and n > 100":                                 "n|8080",
		"select n from (select v::int as n, lane from stdin) where n > 100 and lane = 'ready'":                                 "n|8080",
		"select n from (select v::int as n from stdin where lane = 'ready') where n > 100":                                     "n|8080",
		"select id from (select id, v::int as n from stdin)":                                                                   "id|1|2|3|4",
		"select id from (select id, v::int as n from stdin order by id desc limit 3)":                                          "id|4|3|2",
		"select lane from (select lane, max(v::int) as most from stdin group by lane) where lane = 'done'":                     "lane|done",
		"select count(*) as c from (select v::int as n from stdin)":                                                            "c|4",
		"with t as (select v::int as n, lane from stdin) select n from t where lane = 'ready' order by n":                      "n|22|8080",
		"with t as (select id, v::int as n from stdin), u as (select id from t where id > 1) select * from u limit 2":          "id|2|3",
		"select k from (select k, lane from (select id as k, lane, v::int as n from stdin) where k <> 3) where lane = 'ready'": "k|1|4",
	} {
		res, err := quern.Run(strings.NewReader(derivedRows), sql, quern.Options{})
		if err != nil {
			t.Errorf("%s: %v", sql, err)
			continue
		}
		var b bytes.Buffer
		out, err := res.Render(quern.Format{})
		if err == nil {
			err = out.Write(&b)
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.ReplaceAll(strings.TrimSpace(b.String()), "\n", "|"); got != want {
			t.Errorf("%s\n got %s\nwant %s", sql, got, want)
		}
		if res.Read != 4 {
			t.Errorf("%s: read %d rows, want the 4 rows of the input", sql, res.Read)
		}
	}
}

// A value that does not convert stops the query where the result needs it, and
// the error names the row of the input, also through the inner query. Behind a
// group stands no single row of the input, and the error names the row of the
// inner query.
func TestDerived_ErrorNamesTheRow(t *testing.T) {
	for sql, want := range map[string]string{
		"select n from (select v::int as n from stdin)":                                              "row 2 of the input: in v, the string 'web' cannot be converted to INTEGER",
		"select k::int as n from (select v as k from stdin where id > 1)":                            "row 2 of the input: in k, the string 'web' cannot be converted to INTEGER",
		"select k::int as n from (select id, v as k from stdin order by id desc limit 3)":            "row 2 of the input: in k, the string 'web' cannot be converted to INTEGER",
		"select n from (select v::int as n, lane from stdin limit 3) where lane = 'ready'":           "row 2 of the input: in v, the string 'web' cannot be converted to INTEGER",
		"select m::int as n from (select lane, max(v) as m from stdin group by lane)":                "row 2 of the query in FROM: in m, the string 'web' cannot be converted to INTEGER",
		"select m::int as n from (select lane, max(v) as m from stdin group by lane) as g":           "row 2 of g: in m, the string 'web' cannot be converted to INTEGER",
		"with per as (select lane, max(v) as m from stdin group by lane) select m::int from per":     "row 2 of per: in m, the string 'web' cannot be converted to INTEGER",
		"select m::int as n from (select m from (select max(v) as m from stdin group by lane) as g)": "row 2 of the query in FROM: in m, the string 'web' cannot be converted to INTEGER",
	} {
		_, err := quern.Run(strings.NewReader(derivedRows), sql, quern.Options{})
		failed, ok := errors.AsType[*quern.Error](err)
		if !ok || failed.Kind != diag.Conversion || failed.Message != want {
			t.Errorf("%s\n got %v\nwant %s", sql, err, want)
		}
	}
}

// Each query has the warnings about its own WHERE and its own rows, the inner
// one first. A warning is at the text of its own query, and names a row of the
// input wherever one stands behind the row.
func TestDerived_EachQueryHasItsWarnings(t *testing.T) {
	type warning struct {
		kind    diag.WarningKind
		at      string
		message string
	}
	for _, c := range []struct {
		sql  string
		want []warning
	}{
		{"select id from (select id, lane from stdin where lane <> 'done') where id > 5", []warning{
			{diag.RowsDroppedByNull, "lane <> 'done'", "WHERE dropped 1 row because of a NULL in lane, which makes the condition NULL and not true. It is row 2 of the input."},
			{diag.NoRowsMatched, "id > 5", "No row matches id > 5. id has 2 values: 1, 4."},
		}},
		{"select id from (select id, lane as l from stdin) where l <> 'done'", []warning{
			{diag.RowsDroppedByNull, "l <> 'done'", "WHERE dropped 1 row because of a NULL in l, which makes the condition NULL and not true. It is row 2 of the input."},
		}},
		{"select id from (select id, lane from stdin order by id desc limit 3) where lane <> 'done'", []warning{
			{diag.RowsDroppedByNull, "lane <> 'done'", "WHERE dropped 1 row because of a NULL in lane, which makes the condition NULL and not true. It is row 2 of the input."},
		}},
		{"select lane from (select lane, count(*) as c from stdin group by lane) as g where lane <> 'done'", []warning{
			{diag.RowsDroppedByNull, "lane <> 'done'", "WHERE dropped 1 row because of a NULL in lane, which makes the condition NULL and not true. It is row 2 of g."},
		}},
		{"with g as (select lane, count(*) as c from stdin group by lane having lane <> 'done') select lane from g where c > 5", []warning{
			{diag.RowsDroppedByNull, "lane <> 'done'", "HAVING dropped 1 group because of a NULL in lane, which makes the condition NULL and not true. It is the group where lane is NULL."},
			{diag.NoRowsMatched, "c > 5", "No row matches c > 5. c has 1 value: 2."},
		}},
		{"select big from (select size > '5' as big from stdin)", []warning{
			{diag.ComparedAsText, "size > '5'", "size is a text, so size > '5' compared texts, character by character, and not numbers. As a number, the answer is another one in 3 rows. The first is row 1 of the input, with '10'."},
		}},
		{"select id from (select id, size > '5' as big from stdin)", nil},
		{"select id from (select id, size > '5' as big from stdin) where big", []warning{
			{diag.ComparedAsText, "size > '5'", "size is a text, so size > '5' compared texts, character by character, and not numbers. As a number, the answer is another one in 3 rows. The first is row 1 of the input, with '10'."},
		}},
		{"select id from (select id, size as s from stdin) order by s", []warning{
			{diag.ComparedAsText, "s", "s is a text, so ORDER BY s compared texts, character by character, and not numbers: '100' is before '25'."},
		}},
		{"select m from (select max(size) as m from stdin)", []warning{
			{diag.ComparedAsText, "size", "size is a text, so max(size) compared texts, character by character, and not numbers: it is '9', and as a number '100' is larger."},
		}},
		{"select id, tag from (select id, unnest(tags) as tag from stdin)", []warning{
			{diag.RowsDroppedByUnnest, "unnest(tags)", "unnest(tags): 2 rows are not in the result: tags is [] in 1 row and NULL in 1 row. The first is row 2 of the input. To keep them, open the list in FROM with left join unnest(tags) as u(tag) on true, and select tag in the place of unnest(tags)."},
		}},
		{"select tag from (select id, unnest(tags) as tag from stdin)", nil},
		{"select id, tag from (select id, tag from stdin, unnest(tags) as u(tag))", []warning{
			{diag.RowsDroppedByUnnest, "unnest(tags)", "unnest(tags): 2 rows are not in the result: tags is [] in 1 row and NULL in 1 row. The first is row 2 of the input. To keep them: left join unnest(tags) as u(tag) on true"},
		}},
		{"select tag from (select id, tag from stdin, unnest(tags) as u(tag))", nil},
		{"select c from (select count(*) as c from stdin where lane = 'none')", []warning{
			{diag.NoRowsMatched, "lane = 'none'", "No row is left to aggregate, so count(*) is 0 in the one row of the result. No row matches lane = 'none'. lane has 2 values: 'ready' (2 rows), 'done' (1), and is NULL in 1 row."},
		}},
		{"select count(*) as c from (select id, lane from stdin) where lane = 'none'", []warning{
			{diag.NoRowsMatched, "lane = 'none'", "No row is left to aggregate, so count(*) is 0 in the one row of the result. No row matches lane = 'none'. lane has 2 values: 'ready' (2 rows), 'done' (1), and is NULL in 1 row."},
		}},
	} {
		res, err := quern.Run(strings.NewReader(derivedRows), c.sql, quern.Options{})
		if err != nil {
			t.Errorf("%s: %v", c.sql, err)
			continue
		}
		var got []warning
		for _, w := range res.Warnings {
			at := ""
			if w.Span != nil {
				at = c.sql[w.Span.Offset:w.Span.End()]
			}
			got = append(got, warning{w.Kind, at, w.Message})
		}
		same := len(got) == len(c.want)
		for i := 0; same && i < len(got); i++ {
			same = got[i] == c.want[i]
		}
		if !same {
			t.Errorf("%s\n got %q\nwant %q", c.sql, got, c.want)
		}
	}
}
