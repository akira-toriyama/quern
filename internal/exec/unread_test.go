package exec_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
)

// unreadRows has a text that is no number in v and in marks, a list of two
// marks, an empty one and NULL, and a NULL in lane.
const unreadRows = `[
{"id":1,"lane":"ready","v":"8080","marks":["7"]},
{"id":2,"lane":null,"v":"web","marks":["8","x"]},
{"id":3,"lane":"done","v":"443","marks":[]},
{"id":4,"lane":"ready","v":"22","marks":null},
{"id":5,"lane":"todo","v":"25","marks":["x"]}
]`

// unreadText runs sql over unreadRows and returns the TSV, with | for each end
// of a line, and the kinds of the warnings.
func unreadText(t *testing.T, sql string) (text string, warnings []string, err error) {
	t.Helper()
	res, err := quern.Run(strings.NewReader(unreadRows), sql, quern.Options{})
	if err != nil {
		return "", nil, err
	}
	var b bytes.Buffer
	out, err := res.Render(quern.Format{})
	if err == nil {
		err = out.Write(&b)
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range res.Warnings {
		warnings = append(warnings, string(w.Kind))
	}
	return strings.ReplaceAll(strings.TrimSpace(b.String()), "\n", "|"), warnings, nil
}

// A value that does not convert stops nothing in a column that no query around
// it reads, however many queries are between, and whatever they do with their
// rows: DuckDB 2.0.1 takes such a column out of its plan (the bind package,
// unread.go). So with an aggregate that nothing reads, and with what only such a
// column read. The answers are those of DuckDB.
func TestUnread_ComputesNoColumnThatNothingReads(t *testing.T) {
	const inner = "(select id, v::int as n from stdin order by id) as a"
	for sql, want := range map[string]string{
		"select id from (select * from " + inner + " where id < 3) as t":                                                                                          "id|1|2",
		"select id from (select * from " + inner + " order by id desc) as t":                                                                                      "id|5|4|3|2|1",
		"select id from (select * from " + inner + " limit 2) as t":                                                                                               "id|1|2",
		"select id from (select id, max(n) as m from " + inner + " group by id) as t where id < 3":                                                                "id|1|2",
		"select id from (select * from (select id, max(v::int) as n from stdin group by id) as a order by id) t":                                                  "id|1|2|3|4|5",
		"select id from (select * from (select * from " + inner + " order by id) as b limit 2) as t":                                                              "id|1|2",
		"select count(*) as c from (select * from " + inner + " order by id) as t":                                                                                "c|5",
		"with a as (select id, v::int as n from stdin order by id), b as (select * from a) select id from b":                                                      "id|1|2|3|4|5",
		"select id from (select id, n, unnest(marks) as m from (select id, marks, v::int as n from stdin) a) t":                                                   "id|1|2|2|5",
		"select id from (select *, (select count(*) from unnest(marks) as m) as k from " + strings.Replace(inner, "id,", "id, marks,", 1) + ") as t where id = 1": "id|1",
	} {
		got, _, err := unreadText(t, sql)
		if err != nil {
			t.Errorf("%s: %v", sql, err)
			continue
		}
		if got != want {
			t.Errorf("%s\n got %s\nwant %s", sql, got, want)
		}
	}
}

// The value still stops the query where a query between reads the column: in
// its WHERE, its ORDER BY, what it groups by or its HAVING, with SELECT DISTINCT,
// which reads every column, and where the outermost query reads it after all.
func TestUnread_StopsWhereAQueryBetweenReadsTheColumn(t *testing.T) {
	const inner = "(select id, v::int as n from stdin order by id) as a"
	const web = "row 2 of the input: in v, the string 'web' cannot be converted to INTEGER"
	for _, sql := range []string{
		"select n from (select * from " + inner + " order by id desc) as t",
		"select id from (select id from " + inner + " where n > 0) as t",
		"select id from (select id from " + inner + " order by n) as t",
		"select c from (select n, count(*) as c from " + inner + " group by n) as t",
		"select id from (select id, max(n) as m from " + inner + " group by id having max(n) > 0) as t",
		"select id from (select distinct id, n from " + inner + ") as t",
		"select id from (select id from (select id, max(v::int) as n from stdin group by id) as a where n > 0) as t",
	} {
		_, _, err := unreadText(t, sql)
		failed, ok := errors.AsType[*quern.Error](err)
		if !ok || failed.Kind != diag.Conversion || failed.Message != web {
			t.Errorf("%s\n got %v\nwant %s", sql, err, web)
		}
	}
}

// An item with a query inside that only a side of a WHERE around its query
// reads is computed where that side needs its value, and not in a row in which
// `or` or coalesce has a value without it: DuckDB 2.0.1 takes the side through
// the select list and computes no such item there (the bind package,
// level.lazy). The query inside still runs for every row, and stops where it
// gives a second row. The item is computed for every row where another place
// reads it too, and where the side can fail, which DuckDB leaves above the list.
// The answers are those of DuckDB.
func TestUnread_ComputesAnItemThatOnlyASideReadsWhereTheSideNeedsIt(t *testing.T) {
	const (
		first = "(select m from unnest(marks) as u(m) limit 1)"
		a     = "(select id, cast(" + first + " as int) as x from stdin) as a"
		x     = "row 5 of the input: in " + first + ", the string 'x' cannot be converted to INTEGER"
		two   = "row 2 of the input: the query in the place of a value gives 2 rows for this row, and it has to give one: keep one row with a condition or limit 1, or make one value of them with an aggregate, as in list(m)"
	)
	for _, c := range []struct {
		sql  string
		want string
		kind diag.Kind
	}{
		{"select id from " + a + " where id > 0 or x > 0 order by id", "id|1|2|3|4|5", ""},
		{"select id from " + a + " where coalesce(id, x) > 0 order by id", "id|1|2|3|4|5", ""},
		{"select id from " + a + " where id > 1 and (id > 2 or x > 0) order by id", "id|2|3|4|5", ""},
		{"select count(*) as c from " + a + " where id > 0 or x > 0", "c|5", ""},
		{"select id from (select id, x from " + a + " where id > 0) as t where id > 1 or x > 0 order by id", "id|1|2|3|4|5", ""},
		{"select id from (select id, x from " + a + ") as t where id > 1 or x > 0 order by id", "id|1|2|3|4|5", ""},
		{"select id from (select id, x from " + a + " where id > 0 or x > 0) as t where id > 1 or x > 0 order by id", "id|1|2|3|4|5", ""},
		{"select id from (select id from " + a + " where id > 0 or x > 0) as t order by id", "id|1|2|3|4|5", ""},
		{"with a as (select id, cast(" + first + " as int) as x from stdin) select id from a where id > 0 or x > 0 order by id", "id|1|2|3|4|5", ""},
		{"select id from " + a + " where id <> 5 or x > 0 order by id", x, diag.Conversion},
		{"select id from " + a + " where x > 0 or id > 0 order by id", x, diag.Conversion},
		{"select id, x from " + a + " where id > 0 or x > 0 order by id", x, diag.Conversion},
		{"select id from " + a + " where id > 0 or x > 0 order by x", x, diag.Conversion},
		{"select id from " + a + " where id > 0 or x::varchar::int > 0 order by id", x, diag.Conversion},
		{"select id from " + a + " where (id > 0 or x > 0) and (id > 0 or x::varchar::int > 0) order by id", x, diag.Conversion},
		{"select id from (select id from " + a + " where id > 0 or x::varchar::int > 0) as t where id > 1 order by id", x, diag.Conversion},
		{"select id from (select id, x::varchar::int as y from " + a + " where id > 0) as t where id > 1 or y > 0 order by id", x, diag.Conversion},
		{"select id from (select id, x from " + a + " where id > 0 limit 9) as t where id > 1 or x > 0 order by id", x, diag.Conversion},
		{"select id from (select id, cast((select m from unnest(marks) as u(m)) as int) as x from stdin) as a where id > 0 or x > 0 order by id", two, diag.TooManyRows},
	} {
		got, _, err := unreadText(t, c.sql)
		if c.kind == "" {
			if err != nil || got != c.want {
				t.Errorf("%s\n got %s, %v\nwant %s", c.sql, got, err, c.want)
			}
			continue
		}
		failed, ok := errors.AsType[*quern.Error](err)
		if !ok || failed.Kind != c.kind || failed.Message != c.want {
			t.Errorf("%s\n got %v\nwant %s", c.sql, err, c.want)
		}
	}
}

// Of a query inside a column that nothing reads, DuckDB 2.0.1 still computes the
// rows, for each row of the query around it, and neither its select list nor the
// expression around it (plan.Project.Also): a value that does not convert there
// stops nothing, in a query that sorts or cuts its rows too, and through a query
// between. Nor does an aggregate that EXISTS does not read.
func TestUnread_ComputesNoSelectListOfAQueryInsideThatNothingReads(t *testing.T) {
	for sql, want := range map[string]string{
		"select id from (select id, cast((select m from unnest(marks) as m limit 1) as int) as n from stdin) as t":                     "id|1|2|3|4|5",
		"select id from (select id, cast((select m from unnest(marks) as m limit 1) as int) as n from stdin order by id desc) as t":    "id|5|4|3|2|1",
		"select id from (select id, (select m::int from unnest(marks) as m limit 1) as n from stdin limit 9) as t":                     "id|1|2|3|4|5",
		"select id from (select id, (select m::int from unnest(marks) as m limit 1) as n from stdin) as t where id > 3":                "id|4|5",
		"select id from (select id, (select max(m::int) from unnest(marks) as m) as n from stdin order by id) as t":                    "id|1|2|3|4|5",
		"select id from (select id, n from (select id, (select max(m::int) from unnest(marks) as m) as n from stdin) a order by id) t": "id|1|2|3|4|5",
		"select id from stdin where exists (select max(m::int) from unnest(marks) as m)":                                               "id|1|2|3|4|5",
		"select id from stdin where exists (select count(*) filter (where m::int > 0) from unnest(marks) as m) and id < 3":             "id|1|2",
	} {
		got, _, err := unreadText(t, sql)
		if err != nil {
			t.Errorf("%s: %v", sql, err)
			continue
		}
		if got != want {
			t.Errorf("%s\n got %s\nwant %s", sql, got, want)
		}
	}
}

// The rows of such a query are still computed: a second row stops the query,
// and so does a value that does not convert in its WHERE, in its ORDER BY, in
// what it groups by, in its HAVING and with DISTINCT, as in DuckDB. An ORDER BY of
// the query around it that reads the value computes all of it. A row that the
// outer WHERE drops stops nothing (plan.Node, Wanted).
func TestUnread_RunsTheRowsOfAQueryInsideThatNothingReads(t *testing.T) {
	const two = "row 2 of the input: the query in the place of a value gives 2 rows for this row"
	const x = "row 2 of the input: in m, the string 'x' cannot be converted to INTEGER"
	for _, c := range []struct {
		sql     string
		kind    diag.Kind
		message string
	}{
		{"select id from (select id, (select m from unnest(marks) as m) as n from stdin order by id) as t", diag.TooManyRows, two},
		{"select id from (select id, (select m from unnest(marks) as m) as n from stdin limit 9) as t", diag.TooManyRows, two},
		{"select id from (select id, n from (select id, (select m from unnest(marks) as m) as n from stdin order by id) a order by id) t", diag.TooManyRows, two},
		{"select id from (select id, (select count(*) from unnest(marks) as m where m::int > 0) as n from stdin order by id) as t", diag.Conversion, x},
		{"select id from (select id, (select m from unnest(marks) as m order by m::int limit 1) as n from stdin order by id) as t", diag.Conversion, x},
		{"select id from (select id, (select max(m) from unnest(marks) as m group by m::int limit 1) as n from stdin order by id) as t", diag.Conversion, x},
		{"select id from (select id, (select max(m) from unnest(marks) as m having max(m::int) > 0) as n from stdin order by id) as t", diag.Conversion, x},
		{"select id from (select id, (select distinct m::int from unnest(marks) as m limit 1) as n from stdin order by id) as t", diag.Conversion, x},
		{"select id from (select id, (select m::int from unnest(marks) as m limit 1) as n from stdin order by n) as t", diag.Conversion, x},
		{"select id from stdin where exists (select max(m::int) from unnest(marks) as m having max(m::int) > 0)", diag.Conversion, x},
	} {
		_, _, err := unreadText(t, c.sql)
		failed, ok := errors.AsType[*quern.Error](err)
		if !ok || failed.Kind != c.kind || !strings.HasPrefix(failed.Message, c.message) {
			t.Errorf("%s\n got %v\nwant %s: %s", c.sql, err, c.kind, c.message)
		}
	}
	for sql, want := range map[string]string{
		"select id from (select id, (select m from unnest(marks) as m) as n from stdin order by id) as t where id <> 2": "id|1|3|4|5",
	} {
		got, _, err := unreadText(t, sql)
		if err != nil {
			t.Errorf("%s: %v", sql, err)
			continue
		}
		if got != want {
			t.Errorf("%s\n got %s\nwant %s", sql, got, want)
		}
	}
}

// A column that nothing reads has no warning, however many queries are between:
// the query does not compute it. What a query does to its rows still has one.
func TestUnread_NoWarningAboutAColumnThatNothingReads(t *testing.T) {
	for _, c := range []struct {
		sql  string
		want string
	}{
		{"select id from (select id, v > '5' as big from stdin order by id) as t", ""},
		{"select id from (select * from (select id, v > '5' as big from stdin order by id) as a limit 9) as t", ""},
		{"select id from (select id, count(*) filter (where lane <> 'done') as c from stdin group by id) as t", ""},
		{"select id from (select * from (select id, count(*) filter (where lane <> 'done') as c from stdin group by id) as a order by id) as t", ""},
		{"select id, c from (select * from (select id, count(*) filter (where lane <> 'done') as c from stdin group by id) as a order by id) as t", "rows-dropped-by-null"},
		{"select id from (select * from (select id, lane from stdin where lane <> 'done' order by id) as a limit 9) as t", "rows-dropped-by-null"},
		{"select id from (select * from (select id, unnest(marks) as m from stdin) as a order by id) as t", "rows-dropped-by-unnest"},
	} {
		_, warnings, err := unreadText(t, c.sql)
		if err != nil {
			t.Errorf("%s: %v", c.sql, err)
			continue
		}
		if got := strings.Join(warnings, ","); got != c.want {
			t.Errorf("%s: warnings %q, want %q", c.sql, got, c.want)
		}
	}
}
