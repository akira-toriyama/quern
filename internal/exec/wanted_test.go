package exec_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
)

// wantedRows is an input with a text that is no number in two rows, which a WHERE
// on lane or on id can drop: one with a NULL in lane, and one with an empty list.
const wantedRows = `[
{"id":1,"lane":"ready","size":"10","v":"8080","n":3,"tags":["a"]},
{"id":2,"lane":null,"size":"9","v":"web","n":10,"tags":["x"]},
{"id":3,"lane":"done","size":"100","v":"443","n":null,"tags":null},
{"id":4,"lane":"ready","size":"9","v":"22","n":7,"tags":["b","c"]},
{"id":5,"lane":"todo","size":"10","v":"n/a","n":1,"tags":[]}
]`

// A value that does not convert does not stop the query in a row that the WHERE
// of a query around it drops, where DuckDB 2.0.1 tests that WHERE first (plan.Node,
// Wanted): below ORDER BY, DISTINCT, GROUP BY and an UNNEST of the select list, in
// the inner WHERE, and through several queries. The answers are those of DuckDB.
func TestWanted_LeavesOutTheRowsThatTheOuterWhereDrops(t *testing.T) {
	for sql, want := range map[string]string{
		"select n from (select v::int as n, lane from stdin order by id) where lane = 'ready'":                                                "n|8080|22",
		"select id from (select id, lane from stdin order by v::int) where lane = 'ready'":                                                    "id|4|1",
		"select n from (select distinct v::int as n, lane from stdin) where lane = 'ready' order by n":                                        "n|22|8080",
		"select lane, m from (select lane, max(v::int) as m from stdin group by lane) where lane in ('ready', 'done') order by lane":          "lane\tm|done\t443|ready\t8080",
		"select n, c from (select lane, v::int as n, count(*) as c from stdin group by lane, v::int) where lane = 'ready' order by n":         "n\tc|22\t1|8080\t1",
		"select id, c from (select id, count(*) as c from stdin group by id having max(v::int) > 0) where id in (1, 3)":                       "id\tc|1\t1|3\t1",
		"select n, tag from (select v::int as n, lane, unnest(tags) as tag from stdin) where lane = 'ready'":                                  "n\ttag|8080\ta|22\tb|22\tc",
		"select n, tag from (select v::int as n, lane, unnest(tags) as tag from stdin) where tag = 'a'":                                       "n\ttag|8080\ta",
		"select id, tag from (select id, lane, unnest(list_filter(tags, lambda x: v::int > 0)) as tag from stdin) where lane = 'ready'":       "id\ttag|1\ta|4\tb|4\tc",
		"select id from (select id, lane from stdin where v::int > 100 order by id) where lane = 'ready'":                                     "id|1",
		"with t as (select v::int as n, lane from stdin order by id) select n from t where lane = 'ready'":                                    "n|8080|22",
		"select n from (select n, lane from (select v::int as n, lane, id from stdin order by id) as a order by n) as b where lane = 'ready'": "n|22|8080",
		"select n from (select v::int as n, lane, id from stdin order by id) where lane <> 'done' and id < 5":                                 "n|8080|22",
		"select lane, max(n) as m from (select v::int as n, lane from stdin order by id) group by lane having lane = 'ready'":                 "lane\tm|ready\t8080",
		"select lane, max(n) as m from (select v::int as n, lane from stdin order by id) group by lane having 1 = 2":                          "lane\tm",
		"select n from (select v::int as n from stdin order by id limit 9) where 1 = 2":                                                       "n",
	} {
		res, err := quern.Run(strings.NewReader(wantedRows), sql, quern.Options{})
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
		if res.Read != 5 {
			t.Errorf("%s: read %d rows, want the 5 rows of the input", sql, res.Read)
		}
	}
}

// The value still stops the query in a row that the outer WHERE keeps, and where
// DuckDB tests that WHERE after the value: above a LIMIT, where the side reads an
// aggregate or the value itself, and where it can fail. So it does where the query
// that drops the row is the one that computes the value, and not one around it.
// The error names the row of the input, and the first one that the outer WHERE
// does not drop.
func TestWanted_StopsForARowThatTheOuterWhereKeeps(t *testing.T) {
	const web, na = "row 2 of the input: in v, the string 'web' cannot be converted to INTEGER", "row 5 of the input: in v, the string 'n/a' cannot be converted to INTEGER"
	for sql, want := range map[string]string{
		"select n from (select v::int as n, lane from stdin order by id) where lane is null":                                        web,
		"select n from (select v::int as n, lane from stdin order by id) where lane = 'todo'":                                       na,
		"select n from (select v::int as n, lane from stdin order by id) where lane <> 'ready'":                                     na,
		"select n from (select v::int as n, lane from stdin order by id) where n > 100":                                             web,
		"select n from (select v::int as n, lane from stdin order by id) where n > 100 and lane = 'todo'":                           na,
		"select n from (select v::int as n, lane from stdin order by id) where left(lane, 1) = 'r'":                                 web,
		"select n from (select v::int as n, lane from stdin order by id limit 9) where lane = 'ready'":                              web,
		"select id from (select id, lane from stdin order by v::int) where lane = 'todo'":                                           na,
		"select n from (select distinct v::int as n, lane from stdin) where lane = 'todo'":                                          na,
		"select lane, m from (select lane, max(v::int) as m from stdin group by lane) where m > 100":                                web,
		"select lane, m from (select lane, max(v::int) as m from stdin group by lane) where lane = 'todo'":                          na,
		"select m from (select max(v::int) as m from stdin) where 1 = 1":                                                            web,
		"select lane, max(v::int) as m from stdin group by lane having 1 = 2":                                                       web,
		"select tag from stdin, unnest(list_filter(tags, lambda x: v::int > 0)) as u(tag) where 1 = 2":                              web,
		"select n, tag from (select v::int as n, lane, unnest(tags) as tag from stdin) where tag = 'x'":                             web,
		"select id from (select id, lane from stdin where v::int > 100 order by id) where lane = 'todo'":                            na,
		"select n from (select v::int as n, lane, tags from stdin order by id) as s, unnest(s.tags) as u(tag) where lane = 'ready'": web,
	} {
		_, err := quern.Run(strings.NewReader(wantedRows), sql, quern.Options{})
		failed, ok := errors.AsType[*quern.Error](err)
		if !ok || failed.Kind != diag.Conversion || failed.Message != want {
			t.Errorf("%s\n got %v\nwant %s", sql, err, want)
		}
	}
}

// A row that is left out is one that the query did not compute, so no warning
// counts it: not that of the UNNEST of its select list, and not those of the outer
// WHERE, which are about the rows that reached it (docs/limits.md, "A query in a
// query"). The other rows have their warnings as before, also those of the WHERE
// and the HAVING that left a row out.
func TestWanted_WarningsAreAboutTheRowsThatAreLeft(t *testing.T) {
	type warning struct {
		kind    diag.WarningKind
		at      string
		message string
	}
	for _, c := range []struct {
		sql  string
		want []warning
	}{
		{"select n, tag from (select v::int as n, id, unnest(tags) as tag from stdin) where id not in (2, 5)", []warning{
			{diag.RowsDroppedByUnnest, "unnest(tags)", "unnest(tags): 2 rows are not in the result: tags is [] in 1 row and NULL in 1 row. The first is row 3 of the input. To keep them, open the list in FROM with left join unnest(tags) as u(tag) on true, and select tag in the place of unnest(tags)."},
		}},
		{"select n from (select v::int as n, lane, id from stdin order by id) where lane <> 'done' and id < 5", nil},
		{"select id from (select id, lane, v from stdin order by id) where lane <> 'done' and id < 5", []warning{
			{diag.RowsDroppedByNull, "lane <> 'done'", "WHERE dropped 1 row because of a NULL in lane, which makes the condition NULL and not true. It is row 2 of the input."},
		}},
		{"select n from (select v::int as n, lane, id from stdin order by id) where lane = 'none' and id < 5", []warning{
			{diag.NoRowsMatched, "lane = 'none'", "No row matches lane = 'none'. lane has 2 values: 'ready' (2 rows), 'done' (1)."},
		}},
		{"select id, tag from (select id, lane, unnest(list_filter(tags, lambda x: v::int > 0)) as tag from stdin) where lane = 'ready'", []warning{
			{diag.RowsDroppedByUnnest, "unnest(list_filter(tags, lambda x: v::int > 0))", "unnest(list_filter(tags, lambda x: v::int > 0)): 2 rows are not in the result: list_filter(tags, lambda x: v::int > 0) is [] in 1 row and NULL in 1 row. The first is row 3 of the input. To keep them, open the list in FROM with left join unnest(list_filter(tags, lambda x: v::int > 0)) as u(tag) on true, and select tag in the place of unnest(list_filter(tags, lambda x: v::int > 0))."},
		}},
		{"select id from (select id, lane from stdin where v::int > 0 and n < 9 order by id) where id not in (2, 5)", []warning{
			{diag.RowsDroppedByNull, "n < 9", "WHERE dropped 1 row because of a NULL in n, which makes the condition NULL and not true. It is row 3 of the input."},
		}},
		{"select id from (select id, lane from stdin where v::int > 100000 order by id) where id not in (2, 5)", []warning{
			{diag.NoRowsMatched, "v::int > 100000", "No row matches v::int > 100000. v::int has 3 values: 8080, 443, 22, and cannot be computed for 2 rows."},
		}},
		{"select id, c from (select id, max(v) as m, count(*) as c from stdin group by id having max(v)::int > 0 and max(n) < 9) where id not in (2, 5)", []warning{
			{diag.RowsDroppedByNull, "max(n) < 9", "HAVING dropped 1 group because of a NULL in max(n), which makes the condition NULL and not true. It is the group where id = 3."},
		}},
		{"select lane, m from (select lane, max(v::int) as m from stdin group by lane having lane <> 'done') where lane in ('ready', 'done')", []warning{
			{diag.RowsDroppedByNull, "lane <> 'done'", "HAVING dropped 1 group because of a NULL in lane, which makes the condition NULL and not true. It is the group where lane is NULL."},
		}},
		{"select lane, m from (select lane, max(v::int) as m from stdin group by lane having max(n) < 9) as g where lane in ('ready', 'done')", []warning{
			{diag.RowsDroppedByNull, "max(n) < 9", "HAVING dropped 1 group because of a NULL in max(n), which makes the condition NULL and not true. It is the group where lane = 'done'."},
		}},
		{"select lane, s from (select lane, max(v::int) as m, max(size) as s from stdin group by lane) where lane in ('ready', 'done')", []warning{
			{diag.ComparedAsText, "size", "size is a text, so max(size) compared texts, character by character, and not numbers: in 1 group, the group where lane = 'ready', it is '9', and as a number '10' is larger."},
		}},
		{"select big, n from (select size > '5' as big, v::int as n, id from stdin order by id) where id in (1, 3, 4)", []warning{
			{diag.ComparedAsText, "size > '5'", "size is a text, so size > '5' compared texts, character by character, and not numbers. As a number, the answer is another one in 2 rows. The first is row 1 of the input, with '10'."},
		}},
	} {
		res, err := quern.Run(strings.NewReader(wantedRows), c.sql, quern.Options{})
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
