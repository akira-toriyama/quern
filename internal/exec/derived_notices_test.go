package exec_test

import (
	"bytes"
	"errors"
	"fmt"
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

// The outer query sees a column of a query in FROM or in WITH by its name. Where
// it computes the select list of that query itself (plan.Scan.Whole), a notice
// still speaks of that name, and not of the expression behind it, which the outer
// query cannot write: the message, the columns and the hint have the name, and the
// query of the hint runs. A column computed in that query is a column of the
// outer query, so each notice is the one that the query has where the outer one
// reads the rows of the inner one, as it does below a LIMIT there.
func TestDerived_NoticesNameTheColumn(t *testing.T) {
	type warning struct {
		kind                diag.WarningKind
		at, message         string
		columns, candidates []string
		hint                string
	}
	const (
		lanes  = " has 2 values: 'READY' (2 rows), 'DONE' (1), and is NULL in 1 row."
		asText = " compared texts, character by character, and not numbers"
	)
	run := func(sql string) []warning {
		t.Helper()
		res, err := quern.Run(strings.NewReader(derivedRows), sql, quern.Options{})
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		var out []warning
		for _, w := range res.Warnings {
			at := ""
			if w.Span != nil {
				at = sql[w.Span.Offset:w.Span.End()]
				// The hint of an UNNEST is a join for FROM, and not a text for the span.
				if w.Hint != "" && w.Kind != diag.RowsDroppedByUnnest {
					fixed := sql[:w.Span.Offset] + w.Hint + sql[w.Span.End():]
					if _, err := quern.Run(strings.NewReader(derivedRows), fixed, quern.Options{}); err != nil {
						t.Errorf("%s\n    the hint stops: %s: %v", sql, fixed, err)
					}
				}
			}
			out = append(out, warning{w.Kind, at, w.Message, w.Columns, w.Candidates, w.Hint})
		}
		return out
	}
	for _, c := range []struct {
		sql  string
		want []warning
	}{
		{"select l from (select upper(lane) as l from stdin) as sub where sub.l = 'ready'", []warning{{
			diag.NoRowsMatched, "sub.l = 'ready'", "No row matches sub.l = 'ready'. sub.l" + lanes + " 'READY' differs from 'ready' only in upper and lower case.",
			[]string{"sub.l"}, []string{"READY"}, "sub.l = 'READY'",
		}}},
		{`select l from (select upper(lane) as l from stdin) as sub where sub.l = '\N'`, []warning{{
			diag.NoRowsMatched, `sub.l = '\N'`, `No row matches sub.l = '\N'. sub.l` + lanes + ` quern prints NULL as \N.`,
			[]string{"sub.l"}, nil, "sub.l is null",
		}}},
		{"select l from (select upper(lane) as l from stdin) as sub where sub.l like 'r%'", []warning{{
			diag.NoRowsMatched, "sub.l like 'r%'", "No row matches sub.l like 'r%'. sub.l" + lanes + " Without regard to upper and lower case, it matches 2 rows.",
			[]string{"sub.l"}, nil, "sub.l ilike 'r%'",
		}}},
		{"with w as (select id, upper(lane) as l from stdin) select id from w where w.l = 'ready'", []warning{{
			diag.NoRowsMatched, "w.l = 'ready'", "No row matches w.l = 'ready'. w.l" + lanes + " 'READY' differs from 'ready' only in upper and lower case.",
			[]string{"w.l"}, []string{"READY"}, "w.l = 'READY'",
		}}},
		{"select l, count(*) as c from (select upper(lane) as l from stdin) as s group by s.l having s.l = 'x'", []warning{{
			diag.NoRowsMatched, "s.l = 'x'", "No row matches s.l = 'x'. s.l" + lanes, []string{"s.l"}, nil, "",
		}}},
		// A condition of the inner select list is a column too, and so is a side of an
		// AND that is one.
		{"select id from (select id, n > 50 as big from stdin) where big", []warning{{
			diag.NoRowsMatched, "big", "No row matches big. big has 1 value: false (3 rows), and is NULL in 1 row.", []string{"big"}, nil, "",
		}}},
		{"select id from (select id, n > 5 and n < 9 as mid from stdin) where mid and id = 1", []warning{{
			diag.NoRowsMatched, "mid and id = 1", "Every condition matches some row, but no row matches all of them: mid (1 row), id = 1 (1 row).",
			[]string{"mid", "id"}, nil, "",
		}}},
		{"select id from (select id, tags[1:5] as t from stdin) as s where list_contains(s.t, 'A')", []warning{{
			diag.NoRowsMatched, "list_contains(s.t, 'A')", "No row matches list_contains(s.t, 'A'). s.t has 3 elements: 'a', 'b', 'c', and has no element in 2 rows. 'a' differs from 'A' only in upper and lower case.",
			[]string{"s.t"}, []string{"a"}, "list_contains(s.t, 'a')",
		}}},
		{"select id from (select id, upper(lane) as l from stdin) as t where t.l <> 'DONE'", []warning{{
			diag.RowsDroppedByNull, "t.l <> 'DONE'", "WHERE dropped 1 row because of a NULL in t.l, which makes the condition NULL and not true. It is row 2 of the input.",
			[]string{"t.l"}, nil, "t.l is distinct from 'DONE'",
		}}},
		{"select id from (select id, upper(size) as s from stdin) as t where t.s > '50'", []warning{{
			diag.ComparedAsText, "t.s > '50'", "t.s is a text, so t.s > '50'" + asText + ". As a number, the answer is another one in 2 rows. The first is row 2 of the input, with '9'.",
			[]string{"t.s"}, nil, "try_cast(t.s as double) > 50",
		}}},
		{"select id, t.s > '50' as big from (select id, upper(size) as s from stdin) as t", []warning{{
			diag.ComparedAsText, "t.s > '50'", "t.s is a text, so t.s > '50'" + asText + ". As a number, the answer is another one in 2 rows. The first is row 2 of the input, with '9'.",
			[]string{"t.s"}, nil, "try_cast(t.s as double) > 50",
		}}},
		{"select id from (select id, upper(size) as s from stdin) as t order by t.s", []warning{{
			diag.ComparedAsText, "t.s", "t.s is a text, so ORDER BY t.s" + asText + ": '100' is before '25'.", []string{"t.s"}, nil, "try_cast(t.s as double)",
		}}},
		{"select t.b, max(t.s) as m from (select id > 1 as b, upper(size) as s from stdin) as t group by t.b", []warning{{
			diag.ComparedAsText, "t.s", "t.s is a text, so max(t.s)" + asText + ": in 1 group, the group where t.b = true, it is '9', and as a number '100' is larger.",
			[]string{"t.s"}, nil, "try_cast(t.s as double)",
		}}},
		{"select arg_max(t.l, t.n) as a from (select upper(lane) as l, n::double as n from stdin) as t", []warning{{
			diag.ArgSkippedNull, "arg_max", "arg_max: the row with the largest t.n has a NULL t.l and was skipped; arg_max_null(t.l, t.n) keeps it.", nil, nil, "arg_max_null",
		}}},
		{"select id, unnest(t.l) as x from (select id, tags[1:5] as l from stdin) as t", []warning{{
			diag.RowsDroppedByUnnest, "unnest(t.l)", "unnest(t.l): 2 rows are not in the result: t.l is [] in 1 row and NULL in 1 row. The first is row 2 of the input. To keep them, open the list in FROM with left join unnest(t.l) as u(x) on true, and select x in the place of unnest(t.l).",
			[]string{"t.l"}, nil, "left join unnest(t.l) as u(x) on true",
		}}},
	} {
		got := run(c.sql)
		if fmt.Sprintf("%q", got) != fmt.Sprintf("%q", c.want) {
			t.Errorf("%s\n got %q\nwant %q", c.sql, got, c.want)
		}
		read := strings.Replace(c.sql, "from stdin)", "from stdin limit 100)", 1)
		if read == c.sql {
			t.Fatalf("%s: no query in FROM to put a LIMIT in", c.sql)
		}
		if rows := run(read); fmt.Sprintf("%q", rows) != fmt.Sprintf("%q", got) {
			t.Errorf("%s\n got %q\nwith the rows of the query in FROM\n    %q", c.sql, got, rows)
		}
	}
}

// Where the outer query computes a column of a query in FROM, an error that a
// value does not convert speaks of the column as that query wrote it: the message
// and the hint have the name, and the query of the hint runs. A cast that the
// inner query wrote stays its own. Each error is the one that the query has where
// the outer one reads the rows of the inner one, as it does below a LIMIT there.
// A constant of the inner query is in no row of the input, and the error names
// none.
func TestDerived_ErrorNamesTheColumn(t *testing.T) {
	type failure struct{ at, message, hint string }
	const mixed = `[{"id":1,"o":{"k":7}},{"id":2,"o":{"k":"web"}},{"id":3,"o":{"k":9}}]`
	const web = "the string 'WEB' cannot be converted to INTEGER"
	run := func(in, sql string) failure {
		t.Helper()
		_, err := quern.Run(strings.NewReader(in), sql, quern.Options{})
		failed, ok := errors.AsType[*quern.Error](err)
		if !ok || failed.Kind != diag.Conversion || failed.Span == nil {
			t.Fatalf("%s: %v, want an error that a value does not convert", sql, err)
		}
		if failed.Hint != "" {
			if _, err := quern.Run(strings.NewReader(in), failed.Hint, quern.Options{}); err != nil {
				t.Errorf("%s\n    the hint stops: %s: %v", sql, failed.Hint, err)
			}
		}
		return failure{sql[failed.Span.Offset:failed.Span.End()], failed.Message, failed.Hint}
	}
	for _, c := range []struct {
		in, sql string
		want    failure
	}{
		{"", "select s.u::int as n from (select upper(v) as u from stdin) as s", failure{
			"s.u::int", "row 2 of the input: in s.u, " + web,
			"select try_cast(s.u as integer) as n from (select upper(v) as u from stdin) as s",
		}},
		{"", "select id from (select id, upper(v) as u from stdin) as s where s.u::int > 100", failure{
			"s.u::int", "row 2 of the input: in s.u, " + web,
			"select id from (select id, upper(v) as u from stdin) as s where try_cast(s.u as integer) > 100",
		}},
		{"", "select id from (select id, upper(v) as u from stdin) as s order by s.u::int", failure{
			"s.u::int", "row 2 of the input: in s.u, " + web,
			"select id from (select id, upper(v) as u from stdin) as s order by try_cast(s.u as integer)",
		}},
		{"", "select sum(s.u::int) as m from (select upper(v) as u from stdin) as s", failure{
			"s.u::int", "row 2 of the input: in s.u, " + web,
			"select sum(try_cast(s.u as integer)) as m from (select upper(v) as u from stdin) as s",
		}},
		{"", "select count(*) as c from (select upper(v) as u from stdin) as s group by s.u::int", failure{
			"s.u::int", "row 2 of the input: in s.u, " + web,
			"select count(*) as c from (select upper(v) as u from stdin) as s group by try_cast(s.u as integer)",
		}},
		// The same cast elsewhere stops at the same value, and the hint corrects both.
		{"", "select max(s.u::int) filter (where s.u::int > 0) as m from (select upper(v) as u from stdin) as s", failure{
			"s.u::int", "row 2 of the input: in s.u, " + web,
			"select max(try_cast(s.u as integer)) filter (where try_cast(s.u as integer) > 0) as m from (select upper(v) as u from stdin) as s",
		}},
		{"", "with w as (select upper(v) as u from stdin) select u::int as n from w", failure{
			"u::int", "row 2 of the input: in u, " + web,
			"with w as (select upper(v) as u from stdin) select try_cast(u as integer) as n from w",
		}},
		{"", "with w as (select upper(v) as u from stdin) select w.u::int as n from w", failure{
			"w.u::int", "row 2 of the input: in w.u, " + web,
			"with w as (select upper(v) as u from stdin) select try_cast(w.u as integer) as n from w",
		}},
		{"", "select u::int as n from (select upper(v) as u from stdin)", failure{
			"u::int", "row 2 of the input: in u, " + web,
			"select try_cast(u as integer) as n from (select upper(v) as u from stdin)",
		}},
		{"", `select "upper(v)"::int as n from (select upper(v) from stdin)`, failure{
			`"upper(v)"::int`, `row 2 of the input: in "upper(v)", ` + web,
			`select try_cast("upper(v)" as integer) as n from (select upper(v) from stdin)`,
		}},
		{"", "select x.u::int as n from (select s.u from (select upper(v) as u from stdin) as s) as x", failure{
			"x.u::int", "row 2 of the input: in x.u, " + web,
			"select try_cast(x.u as integer) as n from (select s.u from (select upper(v) as u from stdin) as s) as x",
		}},
		{"", "select s.u::int as n from (select upper(v) as u from (select v from stdin) as i) as s", failure{
			"s.u::int", "row 2 of the input: in s.u, " + web,
			"select try_cast(s.u as integer) as n from (select upper(v) as u from (select v from stdin) as i) as s",
		}},
		// A cast that a query in FROM wrote over a column of its own query in FROM.
		{"", "select x.n from (select s.u::int as n from (select upper(v) as u from stdin) as s) as x", failure{
			"s.u::int", "row 2 of the input: in s.u, " + web,
			"select x.n from (select try_cast(s.u as integer) as n from (select upper(v) as u from stdin) as s) as x",
		}},
		{"", "with a as (select upper(v) as u from stdin), b as (select u::int as n from a) select n from b", failure{
			"u::int", "row 2 of the input: in u, " + web,
			"with a as (select upper(v) as u from stdin), b as (select try_cast(u as integer) as n from a) select n from b",
		}},
		// A conversion that the query did not write.
		{"", "select id from (select id, upper(v) as u from stdin) as s where s.u = 8080", failure{
			"s.u", "row 2 of the input: in s.u, " + web + ", the type that the query needs there",
			"select id from (select id, upper(v) as u from stdin) as s where try_cast(s.u as integer) = 8080",
		}},
		{mixed, "select id from (select id, o.k as w from stdin) as s where s.w > 1", failure{
			"s.w", "row 2 of the input: in s.w, the string 'web' cannot be converted to a number: try_cast(s.w as double) is NULL where the value is no number", "",
		}},
		{mixed, "with a as (select id, o.k as w from stdin), b as (select id, w > 1 as g from a) select id, g from b", failure{
			"w", "row 2 of the input: in w, the string 'web' cannot be converted to a number: try_cast(w as double) is NULL where the value is no number", "",
		}},
		// The other form that the message names is written with the name too.
		{"", "select s.u::date as d from (select upper(v) as u from stdin) as s", failure{
			"s.u::date", "row 1 of the input: in s.u, the string '8080' cannot be converted to DATE. A cast reads YYYY-MM-DD, and strptime reads any other form, as in strptime(s.u, '%d/%m/%Y')",
			"select try_cast(s.u as date) as d from (select upper(v) as u from stdin) as s",
		}},
		{"", "select strptime(s.u, '%Y') as d from (select upper(v) as u from stdin) as s", failure{
			"strptime(s.u, '%Y')", "row 2 of the input: in s.u, the string 'WEB' does not fit the format '%Y': at 'WEB', there is no number for %Y",
			"select try_strptime(s.u, '%Y') as d from (select upper(v) as u from stdin) as s",
		}},
		{"", "select s.c::int as n from (select 'web' as c from stdin) as s", failure{
			"s.c::int", "in s.c, the string 'web' cannot be converted to INTEGER",
			"select try_cast(s.c as integer) as n from (select 'web' as c from stdin) as s",
		}},
		{"", "select s.n from (select v::int as n from stdin) as s", failure{
			"v::int", "row 2 of the input: in v, the string 'web' cannot be converted to INTEGER",
			"select s.n from (select try_cast(v as integer) as n from stdin) as s",
		}},
	} {
		in := c.in
		if in == "" {
			in = derivedRows
		}
		got := run(in, c.sql)
		if got != c.want {
			t.Errorf("%s\n got %q\nwant %q", c.sql, got, c.want)
		}
		read := strings.Replace(c.sql, "from stdin)", "from stdin limit 100)", 1)
		if read == c.sql {
			t.Fatalf("%s: no query in FROM to put a LIMIT in", c.sql)
		}
		if !strings.HasPrefix(got.message, "row ") {
			continue
		}
		want := failure{got.at, got.message, strings.Replace(got.hint, "from stdin)", "from stdin limit 100)", 1)}
		if rows := run(in, read); rows != want {
			t.Errorf("%s\n got %q\nwith the rows of the query in FROM\n    %q", c.sql, want, rows)
		}
	}
}
