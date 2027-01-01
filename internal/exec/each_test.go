package exec_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
)

// eachRows is an input whose objects have keys that are data: some rows lack a
// key, one has it as null, one object is empty and one is null.
const eachRows = `[
{"id":1,"lane":"ready","deps":{"x":10,"y":9},"tags":["a","b"]},
{"id":2,"lane":null,"deps":{"x":2},"tags":[]},
{"id":3,"lane":"done","deps":{},"tags":null},
{"id":4,"lane":"done","deps":null,"tags":["c"]},
{"id":5,"lane":"ready","deps":{"y":null,"z":1.50},"tags":["d"]}
]`

// tsvOf runs sql over input and returns the result as quern prints it.
func tsvOf(t *testing.T, input, sql string) string {
	t.Helper()
	res, err := quern.Run(strings.NewReader(input), sql, quern.Options{})
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	out, err := res.Render(quern.Format{})
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	var b bytes.Buffer
	if err := out.Write(&b); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func TestJSONEach(t *testing.T) {
	for _, c := range []struct {
		name string
		sql  string
		want string
	}{
		{
			"a row for each key that the row has",
			"select id, key, value, type from stdin, json_each(deps) order by id, key",
			"id\tkey\tvalue\ttype\n1\tx\t10\tUBIGINT\n1\ty\t9\tUBIGINT\n2\tx\t2\tUBIGINT\n5\ty\t\\N\tNULL\n5\tz\t1.50\tDOUBLE",
		},
		{
			"LEFT JOIN keeps a row without a key, with NULLs",
			"select id, key, value, type from stdin left join json_each(deps) on true where id > 2 order by id, key",
			"id\tkey\tvalue\ttype\n3\t\\N\t\\N\t\\N\n4\t\\N\t\\N\t\\N\n5\ty\t\\N\tNULL\n5\tz\t1.50\tDOUBLE",
		},
		{
			"value is a number, and sorts and adds as one",
			"select key, sum(value) as total, max(value) as top from stdin, json_each(deps) group by key order by total desc",
			"key\ttotal\ttop\nx\t12.0\t10\ny\t9.0\t9\nz\t1.5\t1.50",
		},
		{
			"WHERE is over the rows of the keys",
			"select id, key from stdin, json_each(deps) where value >= 9 order by id, key",
			"id\tkey\n1\tx\n1\ty",
		},
		{
			"the elements of a list have their places as keys",
			"select id, key, value from stdin, json_each(tags) order by id, key",
			"id\tkey\tvalue\n1\t0\ta\n1\t1\tb\n4\t0\tc\n5\t0\td",
		},
		{
			"a value that is no object and no list is one row without a key",
			"select key, value, type from stdin, json_each(id) where id < 3 order by value",
			"key\tvalue\ttype\n\\N\t1\tUBIGINT\n\\N\t2\tUBIGINT",
		},
		{
			"a text has to hold JSON",
			"select key, value, type from stdin, json_each('{\"k\": [1, 2]}') where id = 1",
			"key\tvalue\ttype\nk\t[1,2]\tARRAY",
		},
		{
			"the whole row: a key that the row has",
			"select key, type from stdin, json_each(stdin) where id = 2 order by key",
			"key\ttype\ndeps\tOBJECT\nid\tUBIGINT\nlane\tNULL\ntags\tARRAY",
		},
		{
			"one json_each over the values of another",
			"select j.key as a, k.key as b, k.value from stdin, json_each(stdin) as j, json_each(j.value) as k where id = 1 order by 1, 2",
			"a\tb\tvalue\ndeps\tx\t10\ndeps\ty\t9\nid\t\\N\t1\nlane\t\\N\t\"ready\"\ntags\t0\t\"a\"\ntags\t1\t\"b\"",
		},
		{
			"beside an UNNEST of FROM",
			"select id, tag, key from stdin, unnest(tags) as t(tag), json_each(deps) where id = 1 order by tag, key",
			"id\ttag\tkey\n1\ta\tx\n1\ta\ty\n1\tb\tx\n1\tb\ty",
		},
		{
			"inside an expression, for each row of the input",
			"select id, (select count(*) from json_each(deps)) as keys, exists (select 1 from json_each(deps) where value > 9) as big from stdin order by id",
			"id\tkeys\tbig\n1\t2\ttrue\n2\t1\tfalse\n3\t0\tfalse\n4\t0\tfalse\n5\t2\tfalse",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := tsvOf(t, eachRows, c.sql); got != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.sql, got, c.want)
			}
		})
	}
}

// The row of the input as one value has the keys that the row has, and a row
// that a query makes has every column.
func TestWholeRow(t *testing.T) {
	const rows = `[{"id":1,"n":1.50,"meta":{"a":1}},{"meta":{"b":null},"id":2},{"id":3,"n":null,"meta":null}]`
	for _, c := range []struct {
		name string
		sql  string
		want string
	}{
		{"the row", "select stdin from stdin", "stdin\n" + `{"id":1,"n":1.50,"meta":{"a":1}}` + "\n" + `{"id":2,"meta":{"b":null}}` + "\n" + `{"id":3,"n":null,"meta":null}`},
		{"under an alias, with a column beside it", "select s.id, s from stdin as s where s.n is null order by 1", "id\ts\n2\t" + `{"id":2,"meta":{"b":null}}` + "\n3\t" + `{"id":3,"n":null,"meta":null}`},
		{"the functions of JSON see the keys of the row", "select json_keys(stdin) as k from stdin", "k\n" + `["id","n","meta"]` + "\n" + `["id","meta"]` + "\n" + `["id","n","meta"]`},
		{"a key of the row", "select (stdin).meta.a as a from stdin", "a\n1\n\\N\n\\N"},
		{"a row of a query has every column", "select t, json_keys(t) as k from (select id, n from stdin) as t where id = 2", "t\tk\n" + `{"id":2,"n":null}` + "\t" + `["id","n"]`},
		{"rows are compared as values", "select count(distinct stdin) as c, count(*) as n from stdin", "c\tn\n3\t3"},
		{"a group", "select stdin, count(*) as n from stdin group by stdin order by stdin limit 1", "stdin\tn\n" + `{"id":1,"n":1.50,"meta":{"a":1}}` + "\t1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := tsvOf(t, rows, c.sql); got != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.sql, got, c.want)
			}
		})
	}
}

// A json_each leaves out a row whose value has no entry, as an unnest does, and
// the warning names the value and the table that keeps the row.
func TestJSONEach_LeftOutRows(t *testing.T) {
	for _, c := range []struct {
		sql     string
		rows    int
		message string
	}{
		{
			"select id, key from stdin, json_each(deps)", 2,
			"json_each(deps): 2 rows are not in the result: deps is {} in 1 row and NULL in 1 row. The first is row 3 of the input. To keep them: left join json_each(deps) on true",
		},
		{
			"select id, k from stdin cross join json_each(deps) as d(k, v) where id > 3", 1,
			"json_each(deps): 1 row is not in the result: deps is NULL in row 4 of the input. To keep it: left join json_each(deps) as d(k, v) on true",
		},
		{
			"select id, value from stdin, json_each(tags)", 2,
			"json_each(tags): 2 rows are not in the result: tags is [] in 1 row and NULL in 1 row. The first is row 2 of the input. To keep them: left join json_each(tags) on true",
		},
		{
			"select lane, count(*) as n from stdin, json_each(deps) group by lane", 2,
			"json_each(deps): 2 rows are not aggregated: deps is {} in 1 row and NULL in 1 row. The first is row 3 of the input. To keep them: left join json_each(deps) on true",
		},
		// The result reads only the entries, the query has LEFT JOIN already, or the
		// WHERE drops the row with LEFT JOIN too.
		{"select distinct key from stdin, json_each(deps)", 0, ""},
		{"select id, key from stdin left join json_each(deps) on true", 0, ""},
		{"select id, key from stdin, json_each(deps) where value > 1", 0, ""},
	} {
		found := warningsOf(t, eachRows, c.sql, diag.RowsDroppedByUnnest)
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

// The table of the hint brings back as many rows as the warning counts.
func TestJSONEach_LeftOutRowsComeBackWithTheHint(t *testing.T) {
	for sql, keep := range map[string]string{
		"select id, key from stdin, json_each(deps)":                                     "select id, key from stdin left join json_each(deps) on true",
		"select id, k from stdin cross join json_each(deps) as d(k) where lane = 'done'": "select id, k from stdin left join json_each(deps) as d(k) on true where lane = 'done'",
		"select id, tag, key from stdin, unnest(tags) as t(tag), json_each(deps)":        "select id, tag, key from stdin, unnest(tags) as t(tag) left join json_each(deps) on true",
	} {
		res, err := quern.Run(strings.NewReader(eachRows), sql, quern.Options{})
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		kept, err := quern.Run(strings.NewReader(eachRows), keep, quern.Options{})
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
