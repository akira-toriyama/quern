package gen

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/test/compare"
	"github.com/akira-toriyama/quern/test/oracle"
)

// prepared is a query of a list with an input, read as ReadQueries reads one.
func prepared(t *testing.T, sql string) *Query {
	t.Helper()
	q := &Query{Input: jsontext.Value(`[]`), SQL: sql}
	if err := q.prepare(t.TempDir(), map[string]string{}); err != nil {
		t.Fatal(err)
	}
	return q
}

// table is a result of DuckDB with the columns given as "name TYPE", and each row
// as a JSON array.
func table(t *testing.T, columns []string, rows ...string) *oracle.Result {
	t.Helper()
	res := &oracle.Result{}
	for _, col := range columns {
		name, typ, _ := strings.Cut(col, " ")
		res.Columns = append(res.Columns, oracle.Column{Name: name, Type: typ})
	}
	for _, row := range rows {
		var cells []jsontext.Value
		if err := json.Unmarshal([]byte(row), &cells); err != nil {
			t.Fatal(err)
		}
		res.Rows = append(res.Rows, cells)
	}
	return res
}

// printed is what quern prints: the header, then each row.
func printed(lines ...string) *compare.Output {
	return compare.Read(strings.Join(lines, "\n")+"\n", "", 0)
}

// DuckDB leaves open the order of rows whose keys of ORDER BY are the same. In a
// query of a list, such rows may be in any order. Rows with other keys may not,
// and a key that is no column says that the difference may be only among such
// rows, which still fails.
func TestQuery_RowsWithTheSameKeys(t *testing.T) {
	runs := table(t, []string{"made VARCHAR", "id BIGINT"}, `["b", 1]`, `["b", 2]`, `["b", 3]`, `["a", 4]`)
	days := table(t, []string{"day VARCHAR", "id BIGINT"}, `["b", 1]`, `["b", 2]`, `["b", 3]`, `["a", 4]`)
	ids := table(t, []string{"id BIGINT"}, `[1]`, `[2]`, `[3]`, `[4]`)
	for _, c := range []struct {
		name, sql string
		right     *oracle.Result
		got       *compare.Output
		want      Class
		// problem is in the problem of a verdict to fix.
		problem string
	}{
		{"the same keys in another order", "select made, id from stdin order by made desc",
			runs, printed("made\tid", "b\t3", "b\t1", "b\t2", "a\t4"), Same, ""},
		{"the order of DuckDB", "select made, id from stdin order by made desc",
			runs, printed("made\tid", "b\t1", "b\t2", "b\t3", "a\t4"), Same, ""},
		{"other keys in another order", "select made, id from stdin order by made desc",
			runs, printed("made\tid", "b\t1", "a\t4", "b\t2", "b\t3"), ToFix, "the order of the rows differs, from row 2 on\n"},
		{"a last key that differs in every row", "select made, id from stdin order by made desc, id",
			runs, printed("made\tid", "b\t2", "b\t1", "b\t3", "a\t4"), ToFix, "the order of the rows differs, from row 1 on\n"},
		{"a key by its place", "select made, id from stdin order by 1 desc",
			runs, printed("made\tid", "b\t3", "b\t2", "b\t1", "a\t4"), Same, ""},
		{"a key by its alias", "select made as day, id from stdin order by DAY desc",
			days, printed("day\tid", "b\t3", "b\t2", "b\t1", "a\t4"), Same, ""},
		{"a key by its alias, and another order of the keys", "select made as day, id from stdin order by DAY desc",
			days, printed("day\tid", "a\t4", "b\t3", "b\t2", "b\t1"), ToFix, "the order of the rows differs, from row 1 on\n"},
		{"a key that is no column", "select id from stdin order by made desc",
			ids, printed("id", "2", "1", "3", "4"), ToFix,
			"the order of the rows differs, from row 1 on, and maybe only among rows with the same keys: the key made of ORDER BY is no column"},
		{"a second key that is no column", "select made, id from stdin order by made desc, abs(id)",
			runs, printed("made\tid", "b\t2", "b\t1", "b\t3", "a\t4"), ToFix, "the key abs(id) of ORDER BY is no column"},
		{"a second key that is no column, and other first keys", "select made, id from stdin order by made desc, abs(id)",
			runs, printed("made\tid", "a\t4", "b\t1", "b\t2", "b\t3"), ToFix, "the order of the rows differs, from row 1 on\n"},
		{"a field of a struct that has the name of the key", "select a.* from stdin order by made desc",
			runs, printed("made\tid", "b\t3", "b\t1", "b\t2", "a\t4"), ToFix, "the key made of ORDER BY is no column"},
		{"no ORDER BY", "select made, id from stdin",
			runs, printed("made\tid", "a\t4", "b\t2", "b\t1", "b\t3"), Same, ""},
	} {
		v := judge(prepared(t, c.sql).expect(), c.right, c.got)
		if v.Class != c.want || !strings.Contains(v.Problem, c.problem) {
			t.Errorf("%s: %s (%s), want %s with %q", c.name, v.Class, v.Problem, c.want, c.problem)
		}
	}
}

// A problem that may be only among rows with the same keys has a summary of its
// own, so that a report counts it apart.
func TestQuery_RowsWithTheSameKeys_Summary(t *testing.T) {
	right := table(t, []string{"id BIGINT"}, `[1]`, `[2]`)
	hidden := judge(prepared(t, "select id from stdin order by made").expect(), right, printed("id", "2", "1"))
	known := judge(prepared(t, "select id from stdin order by id").expect(), right, printed("id", "2", "1"))
	if hidden.Class != ToFix || known.Class != ToFix || hidden.summary() == known.summary() {
		t.Errorf("%s: %q, and %s: %q; want two to fix with two summaries", hidden.Class, hidden.summary(), known.Class, known.summary())
	}
}

// A LIMIT that cuts the rows with the same keys at the end lets DuckDB keep any of
// them, and so does an OFFSET at the start. Rows that differ only there are cut
// among the same keys. Rows that differ anywhere else, other keys, and a LIMIT or
// an OFFSET that cuts nothing are to fix, and a key that is no column says that
// the difference may be only there, which still fails.
func TestQuery_RowsThatLimitCuts(t *testing.T) {
	cols := []string{"made VARCHAR", "id BIGINT"}
	for _, c := range []struct {
		name, sql string
		right     *oracle.Result
		got       *compare.Output
		want      Class
		// problem is in the problem of the verdict, and the summary of one cut
		// among the same keys says where.
		problem string
	}{
		{"other rows where LIMIT cuts", "select made, id from stdin order by made desc limit 3",
			table(t, cols, `["c", 5]`, `["b", 1]`, `["b", 2]`), printed("made\tid", "c\t5", "b\t3", "b\t1"),
			CutTies, "the rows differ only among rows with the same keys of ORDER BY where LIMIT cuts them\n"},
		{"other rows where OFFSET cuts", "select made, id from stdin order by made desc offset 1",
			table(t, cols, `["b", 2]`, `["b", 3]`, `["a", 4]`), printed("made\tid", "b\t1", "b\t3", "a\t4"),
			CutTies, "where OFFSET cuts them\n"},
		{"other rows where both cut", "select made, id from stdin order by made desc limit 1 offset 1",
			table(t, cols, `["b", 2]`), printed("made\tid", "b\t3"),
			CutTies, "where OFFSET and LIMIT cut them\n"},
		{"other rows at both ends", "select made, id from stdin order by made desc limit 3 offset 1",
			table(t, cols, `["c", 6]`, `["b", 1]`, `["b", 2]`), printed("made\tid", "c\t7", "b\t2", "b\t3"),
			CutTies, "where OFFSET and LIMIT cut them\n"},
		{"a LIMIT and an OFFSET of NULL, which cut nothing", "select made, id from stdin order by made desc limit null offset null",
			table(t, cols, `["b", 1]`, `["b", 2]`), printed("made\tid", "b\t2", "b\t3"),
			ToFix, "the rows differ\n"},
		{"a LIMIT of as many rows as the result has", "select made, id from stdin order by made desc limit 3",
			table(t, cols, `["b", 1]`, `["a", 4]`, `["a", 5]`), printed("made\tid", "b\t1", "a\t6", "a\t4"),
			CutTies, "where LIMIT cuts them\n"},
		{"a LIMIT of more rows than the result has", "select made, id from stdin order by made desc limit 4",
			table(t, cols, `["b", 1]`, `["a", 4]`, `["a", 5]`), printed("made\tid", "b\t1", "a\t6", "a\t4"),
			ToFix, "the rows differ\n"},
		{"OFFSET 0", "select made, id from stdin order by made desc offset 0",
			table(t, cols, `["b", 1]`, `["b", 2]`), printed("made\tid", "b\t3", "b\t1"),
			ToFix, "the rows differ\n"},
		{"other rows at the start without OFFSET", "select made, id from stdin order by made desc limit 3",
			table(t, cols, `["c", 5]`, `["b", 1]`, `["b", 2]`), printed("made\tid", "c\t6", "b\t2", "b\t1"),
			ToFix, "the rows differ\n"},
		{"other rows in the middle", "select made, id from stdin order by made desc limit 3 offset 1",
			table(t, cols, `["c", 5]`, `["b", 1]`, `["a", 4]`), printed("made\tid", "c\t5", "b\t2", "a\t4"),
			ToFix, "the rows differ\n"},
		{"other keys", "select made, id from stdin order by made desc limit 2",
			table(t, cols, `["b", 1]`, `["b", 2]`), printed("made\tid", "b\t1", "a\t4"),
			ToFix, "the rows differ\n"},
		{"fewer rows", "select made, id from stdin order by made desc limit 2",
			table(t, cols, `["b", 1]`, `["b", 2]`), printed("made\tid", "b\t1"),
			ToFix, "the rows differ\n"},
		{"no LIMIT", "select made, id from stdin order by made desc",
			table(t, cols, `["b", 1]`, `["b", 2]`), printed("made\tid", "b\t1", "b\t3"),
			ToFix, "the rows differ\n"},
		{"a key that is no column", "select id from stdin order by made desc limit 2",
			table(t, []string{"id BIGINT"}, `[1]`, `[2]`), printed("id", "3", "1"),
			ToFix, "the rows differ, and maybe only among rows with the same keys where LIMIT cuts them: the key made of ORDER BY is no column"},
		{"a second key that is no column, and other first keys", "select made, id from stdin order by made desc, abs(id) limit 2",
			table(t, cols, `["b", 1]`, `["b", 2]`), printed("made\tid", "b\t1", "a\t4"),
			ToFix, "the rows differ\n"},
	} {
		v := judge(prepared(t, c.sql).expect(), c.right, c.got)
		if v.Class != c.want || !strings.Contains(v.Problem, c.problem) {
			t.Errorf("%s: %s (%s), want %s with %q", c.name, v.Class, v.Problem, c.want, c.problem)
		}
	}
}

// Queries cut among the same keys fail no run. A report of a list counts them in
// a class and by the problem, apart from those to fix, and a report of the cases
// that New makes, which have none, does not name the class.
func TestReport_CutTies(t *testing.T) {
	right := table(t, []string{"made VARCHAR", "id BIGINT"}, `["b", 1]`, `["b", 2]`)
	cut := judge(prepared(t, "select made, id from stdin order by made desc limit 2").expect(), right, printed("made\tid", "b\t3", "b\t1"))
	fix := judge(prepared(t, "select made, id from stdin order by made desc").expect(), right, printed("made\tid", "b\t3", "b\t1"))
	if cut.Class != CutTies || fix.Class != ToFix || cut.summary() == fix.summary() {
		t.Fatalf("%s: %q, and %s: %q; want one cut among the same keys and one to fix, with two summaries", cut.Class, cut.summary(), fix.Class, fix.summary())
	}
	list := newReport()
	list.list = true
	list.count(cut)
	var b strings.Builder
	list.Write(&b)
	if list.Failed() || !strings.Contains(b.String(), "cut among the same keys        1\n") {
		t.Errorf("a list with a query cut among the same keys fails: %t\n%s", list.Failed(), b.String())
	}
	list.count(fix)
	if !list.Failed() {
		t.Errorf("a list with a query to fix does not fail")
	}
	cases := newReport()
	b.Reset()
	cases.Write(&b)
	if strings.Contains(b.String(), "cut among") {
		t.Errorf("the report of the cases names the class:\n%s", b.String())
	}
}

// keyColumns finds the column of a key as DuckDB 2.0.1 binds the key, and finds
// none where it is not sure. TestKeyColumns_AsDuckDBSorts checks the same queries
// on DuckDB.
func TestKeyColumns(t *testing.T) {
	for _, c := range keyColumnCases {
		q := sortedBy(c.sql)
		if q == nil {
			t.Fatalf("%s: quern does not read it", c.sql)
		}
		at, hidden := keyColumns(q, c.names)
		if !slices.Equal(at, c.at) || hidden != c.hidden {
			t.Errorf("%s: %v, %q; want %v, %q", c.sql, at, hidden, c.at, c.hidden)
		}
	}
	// DuckDB refuses a place after the last column.
	if at, hidden := keyColumns(sortedBy("select id from stdin order by 2"), []string{"id"}); at != nil || hidden != "2" {
		t.Errorf("a place after the last column: %v, %q", at, hidden)
	}
}

// keyColumnCases are queries on keyColumnInput, with the columns of their results.
var keyColumnCases = []struct {
	sql   string
	names []string
	// at are the columns of the keys, and hidden the first key that is no column.
	at     []int
	hidden string
}{
	{"select id, name from stdin order by name", []string{"id", "name"}, []int{1}, ""},
	{`select id, name from stdin order by "NAME" desc, 1`, []string{"id", "name"}, []int{1, 0}, ""},
	// An alias comes before an item that is the same name, in any case.
	{"select id, name as ID from stdin order by id", []string{"id", "ID"}, []int{1}, ""},
	{"select NAME, id as name from stdin order by name", []string{"name", "name"}, []int{1}, ""},
	{"select id as k, upper(name) from stdin order by upper(name)", []string{"k", "upper(\"name\")"}, []int{1}, ""},
	// A place counts the columns of *.
	{"select *, id as x from stdin order by 2", []string{"id", "name", "a", "x"}, []int{1}, ""},
	{"select *, id as x from stdin order by x desc, name", []string{"id", "name", "a", "x"}, []int{3, 1}, ""},
	{"select name, * exclude (a) from stdin order by 3 desc, id", []string{"name", "id", "name"}, []int{2, 1}, ""},
	// A field has the name of a column, and is another value.
	{"select a.name from stdin order by name", []string{"name"}, nil, "name"},
	{"select a.name, * exclude (name) from stdin order by name", []string{"name", "id", "a"}, nil, "name"},
	{"select a.* from stdin order by name", []string{"name"}, nil, "name"},
	// Several aliases: DuckDB takes the last, and quern stops (D-015).
	{"select id as name, upper(name) as NAME from stdin order by name", []string{"name", "NAME"}, nil, "name"},
	{"select id from stdin order by lower(name), id", []string{"id"}, nil, "lower(name)"},
}
