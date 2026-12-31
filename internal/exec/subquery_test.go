package exec_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
)

// subqueryRows has a list of one text, of two, an empty list and NULL. The
// texts are numbers but for x.
const subqueryRows = `[
{"id":1,"vs":["7"],"steps":[{"text":"sand","done":true},{"text":"prime","done":false}]},
{"id":2,"vs":["8","x"],"steps":[]},
{"id":3,"vs":[],"steps":null},
{"id":4,"vs":null,"steps":[{"text":"ask","done":false}]}
]`

// runText runs sql over subqueryRows and returns the TSV, with | for each end of
// a line.
func runText(t *testing.T, sql string) (string, error) {
	t.Helper()
	res, err := quern.Run(strings.NewReader(subqueryRows), sql, quern.Options{})
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	out, err := res.Render(quern.Format{})
	if err == nil {
		err = out.Write(&b)
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(strings.TrimSpace(b.String()), "\n", "|"), nil
}

// A query inside an expression reads the lists of the row around it, and gives
// its value for each row: exists true or false, and a value NULL without a row.
func TestSubquery_Values(t *testing.T) {
	for sql, want := range map[string]string{
		"select id, exists (select 1 from unnest(vs) as v) as e from stdin":                                           "id\te|1\ttrue|2\ttrue|3\tfalse|4\tfalse",
		"select id from stdin where not exists (select 1 from unnest(steps) as s where not s.done)":                   "id|2|3",
		"select id, (select count(*) from unnest(vs) as v) as n from stdin":                                           "id\tn|1\t1|2\t2|3\t0|4\t0",
		"select id, (select s.text from unnest(steps) as s where s.done) as t from stdin":                             "id\tt|1\tsand|2\t\\N|3\t\\N|4\t\\N",
		"select id, (select v from unnest(vs) as v order by v desc limit 1) as top from stdin where id < 3":           "id\ttop|1\t7|2\tx",
		"select id from stdin where exists (select 1 from unnest(vs) as v where v = '8' and id > 1)":                  "id|2",
		"select id from stdin where exists (select 1 from unnest(vs) as id where id = 'x')":                           "id|2",
		"select id from (select id, (select v from unnest(vs) as v) as x from stdin) where id <> 2":                   "id|1|3|4",
		"select count(x) as n from (select id, (select v from unnest(vs) as v limit 1) as x from stdin)":              "n|2",
		"select id, (select v from unnest(vs) as v) as x from stdin where (select count(*) from unnest(vs) as v) < 2": "id\tx|1\t7|3\t\\N|4\t\\N",
	} {
		got, err := runText(t, sql)
		if err != nil {
			t.Errorf("%s: %v", sql, err)
			continue
		}
		if got != want {
			t.Errorf("%s\n got %s\nwant %s", sql, got, want)
		}
	}
}

// DuckDB 2.0.1 computes a query inside an expression for every row that reaches
// the clause where it stands, so its error stops the query also where the
// expression around it has a value without it, where the LIMIT drops the row,
// and where the outer query reads none of its values: its rows then, and not its
// select list (unread_test.go). A side of an AND counts
// only where the other sides are true, as DuckDB tests those first. The error
// names the row of the outer query.
func TestSubquery_ComputedForEveryRow(t *testing.T) {
	for _, c := range []struct {
		sql     string
		kind    diag.Kind
		message string
	}{
		{"select id, (select v from unnest(vs) as v) as x from stdin", diag.TooManyRows, "row 2 of the input: the query in the place of a value gives 2 rows for this row"},
		{"select id, (select v from unnest(vs) as v) as x from stdin limit 1", diag.TooManyRows, "row 2 of the input"},
		{"select id, coalesce(id::varchar, (select v from unnest(vs) as v)) as x from stdin", diag.TooManyRows, "row 2 of the input"},
		{"select id from stdin where id >= 2 or (select v from unnest(vs) as v) = '8'", diag.TooManyRows, "row 2 of the input"},
		{"select id from (select id, (select v from unnest(vs) as v) as x from stdin)", diag.TooManyRows, "row 2 of the input"},
		{"select id from (select id, vs, (select v from unnest(vs) as v) as x from stdin) as t, unnest(t.vs) as w where id = 1", diag.TooManyRows, "row 2 of the input"},
		{"select x from (select id, vs, vs[2]::int as x from stdin) as t where id = 1 and exists (select 1 from unnest(t.vs) as w)", diag.Conversion, "row 2 of the input"},
		{"select id, exists (select 1 from unnest(vs) as v where v::int > 7) as e from stdin", diag.Conversion, "row 2 of the input: in v, the string 'x'"},
		{"select id, (select v::int from unnest(vs) as v limit 1) as n from stdin", diag.Conversion, "row 2 of the input"},
	} {
		_, err := runText(t, c.sql)
		var de *diag.Error
		if !errors.As(err, &de) || de.Kind != c.kind || !strings.HasPrefix(de.Message, c.message) {
			t.Errorf("%s: got %v, want %s: %s…", c.sql, err, c.kind, c.message)
		}
	}
	for sql, want := range map[string]string{
		"select id from stdin where (select v from unnest(vs) as v) = '7' and id = 1":                "id|1",
		"select id, (select v from unnest(vs) as v) as x from stdin where id <> 2":                   "id\tx|1\t7|3\t\\N|4\t\\N",
		"select id from stdin where exists (select v::int from unnest(vs) as v)":                     "id|1|2",
		"select id from (select id, exists (select 1 from unnest(vs) as v) as e from stdin) where e": "id|1|2",
	} {
		got, err := runText(t, sql)
		if err != nil {
			t.Errorf("%s: %v", sql, err)
			continue
		}
		if got != want {
			t.Errorf("%s\n got %s\nwant %s", sql, got, want)
		}
	}
}
