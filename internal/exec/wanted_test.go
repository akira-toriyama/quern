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
		got, read, err := wantedText(t, sql)
		if err != nil {
			t.Errorf("%s: %v", sql, err)
			continue
		}
		if got != want {
			t.Errorf("%s\n got %s\nwant %s", sql, got, want)
		}
		if read != 5 {
			t.Errorf("%s: read %d rows, want the 5 rows of the input", sql, read)
		}
	}
}

// wantedText runs sql over wantedRows and returns the TSV, with | for each end
// of a line, and how many rows quern read.
func wantedText(t *testing.T, sql string) (text string, read int, err error) {
	t.Helper()
	res, err := quern.Run(strings.NewReader(wantedRows), sql, quern.Options{})
	if err != nil {
		return "", 0, err
	}
	var b bytes.Buffer
	out, err := res.Render(quern.Format{})
	if err == nil {
		err = out.Write(&b)
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(strings.TrimSpace(b.String()), "\n", "|"), res.Read, nil
}

// Nothing stops a query below a side of its own WHERE or HAVING that reads no
// column and is false or NULL: DuckDB 2.0.1 computes nothing there, not the
// aggregates and the keys, not the WHERE, not an UNNEST, and not a query inside
// an expression. The side counts from the filter that has it on down, so a
// HAVING does for the whole query, and for the query that is its table. A query
// inside an expression is such a query too.
func TestWanted_ComputesNothingBelowASideThatNoRowPasses(t *testing.T) {
	for sql, want := range map[string]string{
		"select lane, max(v::int) as m from stdin group by lane having 1 = 2":                                                 "lane\tm",
		"select lane, max(v::int) as m from stdin group by lane having 1 = 2 and max(n) > 0":                                  "lane\tm",
		"select lane, max(v::int) as m from stdin group by lane having false order by m limit 3":                              "lane\tm",
		"select max(v::int) as m from stdin having false":                                                                     "m",
		"select v::int as n, count(*) as c from stdin group by v::int having not true":                                        "n\tc",
		"select lane, count(*) as c from stdin where v::int > 0 group by lane having null":                                    "lane\tc",
		"select distinct v::int as n from stdin group by v having false":                                                      "n",
		"select tag from stdin, unnest(list_filter(tags, lambda x: v::int > 0)) as u(tag) where 1 = 2":                        "tag",
		"select unnest(list_filter(tags, lambda x: v::int > 0)) as tag, count(*) as c from stdin group by tag having false":   "tag\tc",
		"select id from stdin where (select max(t::int) from unnest(tags) as t) > 0 group by id having false":                 "id",
		"select id from (select id from stdin where (select max(t::int) from unnest(tags) as t) > 0) where 1 = 2":             "id",
		"select m from (select lane, max(v::int) as m from stdin group by lane having false) where lane = 'ready'":            "m",
		"select id from stdin where (select max(t::int) from unnest(tags) as t having false) is null and id < 3":              "id|1|2",
		"select id from stdin where (select count(*) from unnest(tags) as t group by t::int having 1 = 2) is null and id < 3": "id|1|2",
	} {
		got, read, err := wantedText(t, sql)
		if err != nil {
			t.Errorf("%s: %v", sql, err)
			continue
		}
		if got != want {
			t.Errorf("%s\n got %s\nwant %s", sql, got, want)
		}
		if read != 5 {
			t.Errorf("%s: read %d rows, want the 5 rows of the input", sql, read)
		}
	}
}

// The value still stops the query in a row that the outer WHERE keeps, and where
// DuckDB tests that WHERE after the value: above a LIMIT, where the side reads an
// aggregate or the value itself, and where it can fail. So it does below a side
// that reads no column and is true, or that fails itself. The error names the row
// of the input, and the first one that the outer WHERE does not drop.
func TestWanted_StopsForARowThatTheOuterWhereKeeps(t *testing.T) {
	const web, na = "row 2 of the input: in v, the string 'web' cannot be converted to INTEGER", "row 5 of the input: in v, the string 'n/a' cannot be converted to INTEGER"
	for sql, want := range map[string]string{
		"select n from (select v::int as n, lane from stdin order by id) where lane is null":                                        web,
		"select n from (select v::int as n, lane from stdin order by id) where lane = 'todo'":                                       na,
		"select n from (select v::int as n, lane from stdin order by id) where lane <> 'ready'":                                     na,
		"select n from (select v::int as n, lane from stdin order by id) where n > 100":                                             web,
		"select n from (select v::int as n, lane from stdin order by id) where n > 100 and lane = 'todo'":                           na,
		"select n from (select v::int as n, lane from stdin order by id) where right(lane, 1) = 'y'":                                web,
		"select n from (select v::int as n, lane from stdin order by id limit 9) where lane = 'ready'":                              web,
		"select id from (select id, lane from stdin order by v::int) where lane = 'todo'":                                           na,
		"select n from (select distinct v::int as n, lane from stdin) where lane = 'todo'":                                          na,
		"select lane, m from (select lane, max(v::int) as m from stdin group by lane) where m > 100":                                web,
		"select lane, m from (select lane, max(v::int) as m from stdin group by lane) where lane = 'todo'":                          na,
		"select m from (select max(v::int) as m from stdin) where 1 = 1":                                                            web,
		"select lane, max(v::int) as m from stdin group by lane having 1 = 1":                                                       web,
		"select lane, max(v::int) as m from stdin group by lane having 'zz'::int = 1":                                               web,
		"select id from stdin where (select count(*) from unnest(tags) as t group by v::int having 1 = 1) is null":                  web,
		"select tag from stdin, unnest(list_filter(tags, lambda x: v::int > 0)) as u(tag) where 1 = 1":                              web,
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

// An item of an inner select list that only sides of the outer WHERE read which
// DuckDB 2.0.1 tests below that list is not computed in the list: a side
// computes it, in the rows in which it needs its value (plan.Project, Lazy). So
// a value of it that does not convert stops nothing in a row in which an `or`,
// a coalesce or the OR that DuckDB makes of the NOT of an AND has its value
// without the item, also where the inner query keeps its list: with an ORDER
// BY, with groups, with an UNNEST in the list, and through a query between. The
// row is left out where a side drops it. The answers are those of DuckDB.
func TestWanted_AnItemThatOnlySidesBelowTheListRead(t *testing.T) {
	const ordered = "(select id, v::int as w from stdin order by id)"
	for sql, want := range map[string]string{
		"select id from " + ordered + " where id > 0 or w > 100":                                                                                        "id|1|2|3|4|5",
		"select id from " + ordered + " where not (id < 0 and w > 100)":                                                                                 "id|1|2|3|4|5",
		"select id from " + ordered + " where coalesce(id, w) > 3":                                                                                      "id|4|5",
		"select id from " + ordered + " where (id > 0 or w > 100) and id not in (2, 5)":                                                                 "id|1|3|4",
		"select id from " + ordered + " where (id < 0 and w > 100) or id = 9":                                                                           "id",
		"select count(*) as c from " + ordered + " where id > 0 or w > 100":                                                                             "c|5",
		"select lane from (select lane, max(v)::int as m, count(*) as c from stdin group by lane) where c > 0 or m > 100 order by lane":                 `lane|done|ready|todo|\N`,
		"select id, tag from (select id, v::int as w, unnest(tags) as tag from stdin) where tag <> 'zz' or w > 100":                                     "id\ttag|1\ta|2\tx|4\tb|4\tc",
		"select id from (select id, w from " + ordered + " as a) as b where id > 0 or w > 100":                                                          "id|1|2|3|4|5",
		"select id from (select id, w from (select id, v::int as w from stdin) as a order by id) as b where id > 0 or w > 100":                          "id|1|2|3|4|5",
		"select id from (select id, v::int as w, lane::int as l from stdin order by id) where (id > 0 or w > 100) and (id > 0 or l > 0)":                "id|1|2|3|4|5",
		"select id, s from (select id, v::int as w, size::int as s from stdin order by id) where id > 0 or w > 100":                                     "id\ts|1\t10|2\t9|3\t100|4\t9|5\t10",
		"select id from (select id, cast((select t from unnest(tags) as u(t) limit 1) as int) as x from stdin order by id) where id > 0 or x > 0":       "id|1|2|3|4|5",
		"select id from (select id, cast((select t from unnest(tags) as u(t)) as int) as x from stdin order by id) where id <> 4 and (id > 0 or x > 0)": "id|1|2|3|5",
	} {
		got, read, err := wantedText(t, sql)
		if err != nil {
			t.Errorf("%s: %v", sql, err)
			continue
		}
		if got != want {
			t.Errorf("%s\n got %s\nwant %s", sql, got, want)
		}
		if read != 5 {
			t.Errorf("%s: read %d rows, want the 5 rows of the input", sql, read)
		}
	}
}

// Such an item still stops the query in a row in which a side needs its value:
// where the side reads it first, where the other side of the `or` is not true,
// and where the value of the `or` is wanted, which computes both sides. So does
// an item that another place reads too, as the outer select list, and one above
// a LIMIT, which DuckDB computes in the list. A query inside such an item still
// runs for each row that the sides keep: what fails inside it stops the query,
// and so does a second row of it, also where a side that reads no column takes
// the side with the item away.
func TestWanted_AnItemThatASideBelowTheListNeeds(t *testing.T) {
	const (
		ordered = "(select id, v::int as w from stdin order by id)"
		web     = "row 2 of the input: in v, the string 'web' cannot be converted to INTEGER"
		na      = "row 5 of the input: in v, the string 'n/a' cannot be converted to INTEGER"
		two     = "row 4 of the input: the query in the place of a value gives 2 rows for this row, and it has to give one: keep one row with a condition or limit 1, or make one value of them with an aggregate, as in list(t)"
	)
	for _, c := range []struct {
		sql  string
		want string
		kind diag.Kind
	}{
		{"select id from " + ordered + " where w > 100 or id > 0", web, diag.Conversion},
		{"select id from " + ordered + " where id <> 2 or w > 100", web, diag.Conversion},
		{"select id from " + ordered + " where (id > 0 or w > 100) is true", web, diag.Conversion},
		{"select id from " + ordered + " where id <> 2 and (id < 0 or w > 100)", na, diag.Conversion},
		{"select id, w from " + ordered + " where id > 0 or w > 100", web, diag.Conversion},
		{"select id from (select id, v::int as w from stdin order by id limit 9) where id > 0 or w > 100", web, diag.Conversion},
		{"select id from (select id, cast((select t from unnest(tags) as u(t)) as int) as x from stdin order by id) where id > 0 or x > 0", two, diag.TooManyRows},
		{"select id from (select id, cast((select t from unnest(tags) as u(t)) as int) as x from stdin order by id) where 1 = 1 or x > 0", two, diag.TooManyRows},
		{"select id from (select id, cast((select t from unnest(tags) as u(t) where t::int > 0 limit 1) as int) as x from stdin order by id) where id > 0 or x > 0",
			"row 1 of the input: in t, the string 'a' cannot be converted to INTEGER", diag.Conversion},
	} {
		_, err := quern.Run(strings.NewReader(wantedRows), c.sql, quern.Options{})
		failed, ok := errors.AsType[*quern.Error](err)
		if !ok || failed.Kind != c.kind || failed.Message != c.want {
			t.Errorf("%s\n got %v\nwant %s", c.sql, err, c.want)
		}
	}
}

// An inner WHERE with a query inside an expression leaves out a row that the
// outer WHERE drops only where DuckDB 2.0.1 tests the outer WHERE first: before
// it looks for a second row of the last query of the inner WHERE, and before the
// rest of a side that holds that query, as a cast around it. What DuckDB computes
// for every row still stops the query: a side without the last query, a query
// before the last one, and what fails inside a query. So does the second row
// where the outer side can fail as it is tested there, and above a LIMIT.
func TestWanted_AWhereWithAQueryInside(t *testing.T) {
	const (
		one    = "(select m from unnest(marks) as u(m))"
		two    = "row 2 of the input: the query in the place of a value gives 2 rows for this row, and it has to give one: keep one row with a condition or limit 1, or make one value of them with an aggregate, as in list(m)"
		web    = "row 2 of the input: in v, the string 'web' cannot be converted to INTEGER"
		inside = "row 2 of the input: in m, the string 'x' cannot be converted to INTEGER"
	)
	for _, c := range []struct {
		sql  string
		want string
		kind diag.Kind
	}{
		{"select id from (select id from stdin where " + one + " is not null order by id) where id <> 2", "id|1|5", ""},
		{"select id from (select id from stdin where " + one + " is not null order by id) where id <> 5", two, diag.TooManyRows},
		{"select id from (select id from stdin where " + one + " is not null order by id) where id::int <> 2", two, diag.TooManyRows},
		{"select id from (select id from stdin where " + one + " is not null order by id limit 9) where id <> 2", two, diag.TooManyRows},
		{"select id from (select id from stdin where " + one + "::int > 0 order by id) where id not in (2, 5)", "id|1", ""},
		{"select id from (select id from stdin where " + one + "::int > 0 order by id) where id <> 5", two, diag.TooManyRows},
		{"select id from (select id from stdin where " + one + "::int > 0 order by id) where id <> 2", "row 5 of the input: in " + one + ", the string 'x' cannot be converted to INTEGER", diag.Conversion},
		{"select id from (select id from stdin where " + one + " = '7' or marks[1]::int > 7 order by id) where id not in (2, 5)", "id|1", ""},
		{"select id from (select id from stdin where " + one + " = '7' or marks[1]::int > 7 order by id) where id <> 2", "row 5 of the input: in marks[1], the string 'x' cannot be converted to INTEGER", diag.Conversion},
		{"select id from (select id from stdin where v::int > 0 and " + one + " is not null order by id) where id <> 2", web, diag.Conversion},
		{"select id from (select id from stdin where exists (select 1 from unnest(marks) as u(m) where m::int > 0) order by id) where id <> 2", inside, diag.Conversion},
		{"select id from (select id from stdin where exists (select 1 from unnest(marks) as u(m)) and " + one + " is not null order by id) where id <> 2", "id|1|5", ""},
		{"select id from (select id from stdin where " + one + " is not null and exists (select 1 from unnest(marks) as u(m)) order by id) where id <> 2", two, diag.TooManyRows},
		{"select id, c from (select id, count(*) as c from stdin where " + one + " is not null group by id) where id <> 2 order by id", "id\tc|1\t1|5\t1", ""},
		{"select id from (select id from (select id, marks from stdin order by id) as a where (select m from unnest(a.marks) as u(m)) is not null) as b where id <> 2", "id|1|5", ""},
		{"with a as (select id from stdin where " + one + " is not null) select id from a where id <> 2 order by id", "id|1|5", ""},
		{"select id from (select id, lane from stdin where " + one + " is not null order by id) where lane = 'ready'", "id|1", ""},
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

// A side of an inner WHERE over an UNNEST of FROM that does not read the column
// of the last UNNEST stops the query also in a row that the outer WHERE drops:
// DuckDB 2.0.1 tests such a side below that UNNEST, and a comparison of the
// outer WHERE with a value after it (belowUnnest), also a side with a lambda. A
// side that reads the column is tested with them, and so are a side with = ANY
// and the sides of HAVING that DuckDB tests before it groups. The answers are
// those of DuckDB.
func TestWanted_ASideBelowAnUnnestOfFrom(t *testing.T) {
	const web = "row 2 of the input: in v, the string 'web' cannot be converted to INTEGER"
	for _, c := range []struct {
		sql  string
		want string
		kind diag.Kind
	}{
		{"select id from (select id from stdin, unnest(tags) as u(tag) where v::int > 0 order by id) where id <> 2", web, diag.Conversion},
		{"select id from (select id from stdin, unnest(tags) as u(tag) where v::int > 0) where id <> 2", web, diag.Conversion},
		{"select id from (select id from stdin, unnest(tags) as u(tag) where v::int > 0 and tag <> 'zz' order by id) where id <> 2", web, diag.Conversion},
		{"select id from (select id from stdin, unnest(tags) as u(tag) where tag <> 'zz' and v::int > 0 order by id) where id <> 2", web, diag.Conversion},
		{"select id from (select id, tag from stdin, unnest(tags) as u(tag) where v::int > 0 order by id) where tag <> 'x'", web, diag.Conversion},
		{"select id from (select id from stdin left join unnest(tags) as u(tag) on true where v::int > 0 order by id) where id not in (2, 5)", web, diag.Conversion},
		{"select id from (select id from stdin, unnest(tags) as u(tag), unnest(tags) as w(other) where tag::int > 0 order by id) where id = 0", "row 1 of the input: in tag, the string 'a' cannot be converted to INTEGER", diag.Conversion},
		{"select id, c from (select id, count(*) as c from stdin, unnest(tags) as u(tag) where v::int > 0 group by id) where id <> 2", web, diag.Conversion},
		{"with a as (select id from stdin, unnest(tags) as u(tag) where v::int > 0) select id from a where id <> 2", web, diag.Conversion},
		{"select id from (select id from stdin, unnest(tags) as u(tag) where len(list_filter(tags, lambda x: v::int > 0)) > 0 order by id) where id <> 2", web, diag.Conversion},
		{"select id from (select id from stdin, unnest(tags) as u(tag) where len([x for x in tags if v::int > 0]) > 0 order by id) where id <> 2", web, diag.Conversion},
		{"select id from (select id from stdin, unnest(tags) as u(tag) where len(list_filter(tags, lambda x: tag <> '' and v::int > 0)) >= 0 order by id) where id <> 2", "id|1|4|4", ""},
		{"select id from (select id from stdin, unnest(tags) as u(tag) where v::int::varchar = any(tags) or id > 0 order by id) where id <> 2", "id|1|4|4", ""},
		{"select id from (select id from stdin, unnest(tags) as u(tag) where v::int > 0 or tag = 'x' order by id) where id <> 2", "id|1|4|4", ""},
		{"select id from (select id from stdin, unnest(tags) as u(tag), unnest(tags) as w(other) where other::int > 0 order by id) where id = 0", "id", ""},
		{"select id from (select id from stdin, unnest(tags) as u(tag) where v::int > 0 order by id) where 1 = 2", "id", ""},
		{"select id from (select id from stdin, unnest(tags) as u(tag) where id not in (2, 5) and v::int > 0 order by id) where id > 0", "id|1|4|4", ""},
		{"select id from (select id, count(*) as c from stdin, unnest(tags) as u(tag) group by id, v having v::int > 0) where id <> 2 order by id", "id|1|4", ""},
		{"select id from (select id, unnest(tags) as tag from stdin where v::int > 0) where id not in (2, 5)", "id|1|4|4", ""},
	} {
		got, _, err := wantedText(t, c.sql)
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

// A side of the WHERE of a query around an UNNEST of FROM that DuckDB 2.0.1
// moves below that UNNEST and tests before the WHERE over it drops a row before
// that WHERE fails in it (plan.Filter, First): an IN list, an OR, a LIKE, IS
// DISTINCT FROM, IS NULL, through select lists and a WHERE between that move as
// well. Any other side counts only in the rows for which the WHERE does not
// fail: a comparison with a value, a side that can fail as DuckDB binds it, as a
// quoted string that is compared with a number, and every side above a select
// list or a WHERE that does not let it through. The answers are those of
// DuckDB.
func TestWanted_ASideThatIsTestedFirstBelowAnUnnestOfFrom(t *testing.T) {
	const (
		web  = "row 2 of the input: in v, the string 'web' cannot be converted to INTEGER"
		rows = "select id, lane, tag from stdin, unnest(tags) as u(tag) where v::int > 0"
	)
	for _, c := range []struct {
		sql  string
		want string
		kind diag.Kind
	}{
		{"select id from (" + rows + ") where id not in (2, 5)", "id|1|4|4", ""},
		{"select id from (" + rows + ") where id = 1 or id = 4", "id|1|4|4", ""},
		{"select id from (" + rows + ") where lane like 'r%'", "id|1|4|4", ""},
		{"select id from (" + rows + ") where lane is not distinct from 'ready'", "id|1|4|4", ""},
		{"select id from (" + rows + ") where id not in (2, 5) and tag <> 'zz'", "id|1|4|4", ""},
		{"select id from (select id from (" + rows + ") as a where lane is not null) as b where id not in (5)", "id|1|4|4", ""},
		{"select id from (select id, upper(lane) as l from (" + rows + ") as a) as b where id not in (2, 5)", "id|1|4|4", ""},
		{"select id from (select id from stdin left join unnest(tags) as u(tag) on true where v::int > 0) where id not in (2, 5)", "id|1|3|4|4", ""},
		{"select id from (select id from stdin, unnest(tags) as u(tag) where size::int < 100 and v::int > 0) where id not in (2, 5)", "id|1|4|4", ""},

		{"select id from (" + rows + ") where id <> 2 and id <> 5", web, diag.Conversion},
		{"select id from (" + rows + ") where id not in ('2', '5')", web, diag.Conversion},
		{"select id from (" + rows + ") where not (id in (2, 5) or tag = 'zz')", web, diag.Conversion},
		{"select id from (select id, '5'::int as z from (" + rows + ") as a) as b where id not in (2, 5)", web, diag.Conversion},
		{"select id from (select id, l from (select id, upper(lane) as l from (" + rows + ") as a) as b where l <> 'X') as c where id not in (2, 5)", web, diag.Conversion},
		{"select id from (select id from (" + rows + ") as a where id > '0') as b where id not in (2, 5)", web, diag.Conversion},
		{"select id from (select id from stdin, unnest(tags) as u(tag) where v::int in (22, 8080)) where id not in (2, 5)", web, diag.Conversion},
		{"select id from (select id from stdin, unnest(tags) as u(tag) where v::int > 0 and tag <> 'zz') where id not in (2, 5)", web, diag.Conversion},
		{"select id from (select id from stdin, unnest(tags) as u(tag) where v::int > 0 limit 9) where id not in (2, 5)", web, diag.Conversion},
	} {
		got, _, err := wantedText(t, c.sql)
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

// A row that is left out is one that the query did not compute, so no warning
// counts it: not that of the UNNEST of its select list, and not those of the outer
// WHERE, which are about the rows that reached it (docs/limits.md, "A query in a
// query"). The other rows have their warnings as before, also those of the WHERE
// and the HAVING that left a row out, and of a HAVING that no group passes.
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
		{"select lane, max(v::int) as m from stdin group by lane having 1 = 2", []warning{
			{diag.NoRowsMatched, "1 = 2", "No group matches 1 = 2, which is false whatever the group is."},
		}},
		{"select id from (select id, lane from stdin where (select t from unnest(tags) as t) is not null order by id) where lane <> 'done' and id <> 4", []warning{
			{diag.RowsDroppedByNull, "lane <> 'done'", "WHERE dropped 1 row because of a NULL in lane, which makes the condition NULL and not true. It is row 2 of the input."},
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
