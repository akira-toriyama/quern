package exec

import (
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

var board = value.Table{
	Columns: []value.Field{{Name: "id", Type: value.VarcharType}, {Name: "priority", Type: value.BigIntType}},
	Rows: [][]value.Value{
		{value.Varchar("t-2"), value.BigInt(20)},
		{value.Varchar("t-1"), value.Null},
		{value.Varchar("t-3"), value.BigInt(10)},
	},
}

func column(i int) *plan.Column {
	return &plan.Column{Index: i, Name: board.Columns[i].Name, Typ: board.Columns[i].Type}
}

func project(input plan.Node, cols ...int) *plan.Project {
	p := &plan.Project{Input: input}
	for _, i := range cols {
		p.Items = append(p.Items, plan.Item{Name: board.Columns[i].Name, Expr: column(i)})
	}
	return p
}

func scan() *plan.Scan { return &plan.Scan{Table: "stdin", Cols: board.Columns} }

// text prints a result as a header line and one line per row.
func text(t value.Table) string {
	var lines []string
	var header []string
	for _, c := range t.Columns {
		header = append(header, c.Name+" "+c.Type.String())
	}
	lines = append(lines, strings.Join(header, " | "))
	for _, row := range t.Rows {
		var cells []string
		for _, v := range row {
			cells = append(cells, v.Text())
		}
		lines = append(lines, strings.Join(cells, " | "))
	}
	return strings.Join(lines, "\n")
}

func TestExecute_Project(t *testing.T) {
	cases := []struct {
		name string
		root plan.Node
		in   value.Table
		want string
	}{
		{
			name: "columns in the order of the projection, rows in the order of the input",
			root: project(scan(), 1, 0),
			in:   board,
			want: "priority BIGINT | id VARCHAR\n20 | t-2\nNULL | t-1\n10 | t-3",
		},
		{
			name: "one column twice",
			root: project(scan(), 0, 0),
			in:   board,
			want: "id VARCHAR | id VARCHAR\nt-2 | t-2\nt-1 | t-1\nt-3 | t-3",
		},
		{
			name: "no rows still has the columns",
			root: project(scan(), 0),
			in:   value.Table{Columns: board.Columns},
			want: "id VARCHAR",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Execute(&plan.Query{Root: c.root}, c.in, nil)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if len(got.Warnings) != 0 {
				t.Errorf("warnings = %+v, want none", got.Warnings)
			}
			if text(got.Table) != c.want {
				t.Errorf("result:\n%s\nwant:\n%s", text(got.Table), c.want)
			}
		})
	}
}

// Execute counts the rows before the LIMIT, and a LIMIT never stops the filter.
func TestExecute_FilterSortLimit(t *testing.T) {
	notNull := &plan.Filter{Input: scan(), Cond: &plan.IsNull{X: column(1), Negated: true}}
	byPriority := &plan.Sort{Input: notNull, Keys: []plan.SortKey{{Expr: column(1)}}}
	cases := []struct {
		name        string
		root        plan.Node
		want        string
		wantMatched int
	}{
		{"filter keeps the order of the input", project(notNull, 0), "id VARCHAR\nt-2\nt-3", 2},
		{"sort by a column that is not selected", project(byPriority, 0), "id VARCHAR\nt-3\nt-2", 2},
		{"limit", project(&plan.Limit{Input: byPriority, Count: 1, HasCount: true}, 0), "id VARCHAR\nt-3", 2},
		{"limit and offset", project(&plan.Limit{Input: scan(), Count: 1, HasCount: true, Offset: 1}, 0), "id VARCHAR\nt-1", 3},
		{"offset past the end", project(&plan.Limit{Input: scan(), Offset: 9}, 0), "id VARCHAR", 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Execute(&plan.Query{Root: c.root}, board, nil)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if text(got.Table) != c.want || got.Matched != c.wantMatched {
				t.Errorf("result:\n%s\nmatched %d, want:\n%s\nmatched %d", text(got.Table), got.Matched, c.want, c.wantMatched)
			}
			var limit *plan.Limit
			if l, ok := c.root.(*plan.Project).Input.(*plan.Limit); ok {
				limit = l
			}
			if got.Limit != limit {
				t.Errorf("Limit = %+v, want %+v", got.Limit, limit)
			}
		})
	}
}

// The keys of a sort count from the first to the last, NULL has its place in
// each, and rows that are equal keep the order of the input.
func TestExecute_Sort(t *testing.T) {
	key := func(e plan.Expr, desc, nullsFirst bool) plan.SortKey {
		return plan.SortKey{Expr: e, Desc: desc, NullsFirst: nullsFirst}
	}
	cases := []struct {
		name string
		keys []plan.SortKey
		want string
	}{
		{"n", []plan.SortKey{key(col("n"), false, false)}, "r4 r1 r2 r3"},
		{"n desc", []plan.SortKey{key(col("n"), true, false)}, "r2 r1 r4 r3"},
		{"n nulls first", []plan.SortKey{key(col("n"), false, true)}, "r3 r4 r1 r2"},
		{"n desc nulls first", []plan.SortKey{key(col("n"), true, true)}, "r3 r2 r1 r4"},
		{"b, n", []plan.SortKey{key(col("b"), false, false), key(col("n"), false, false)}, "r2 r4 r1 r3"},
		{"b desc", []plan.SortKey{key(col("b"), true, false)}, "r1 r4 r2 r3"},
		{"an expression", []plan.SortKey{key(cmp(col("n"), plan.Eq, lit(1)), true, false)}, "r1 r2 r4 r3"},
		// By type first: numbers, then texts (D-013).
		{"a column that mixes types", []plan.SortKey{key(col("m"), false, false)}, "r4 r1 r2 r3"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := &plan.Project{Input: &plan.Sort{Input: cellsScan(), Keys: c.keys}, Items: []plan.Item{{Name: "id", Expr: col("id")}}}
			res, err := Execute(&plan.Query{Root: root}, cells, nil)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			var ids []string
			for _, row := range res.Table.Rows {
				ids = append(ids, row[0].Str())
			}
			if got := strings.Join(ids, " "); got != c.want {
				t.Errorf("order = %s, want %s", got, c.want)
			}
		})
	}
}

// An error names the row of the input, also after other operators have moved
// the rows.
func TestExecute_NamesTheRowOfTheInput(t *testing.T) {
	bad := []plan.Item{{Name: "v", Expr: cast(col("p"), value.DateType)}}
	sorted := &plan.Sort{Input: cellsScan(), Keys: []plan.SortKey{{Expr: col("n"), Desc: true}}}
	filtered := &plan.Filter{Input: cellsScan(), Cond: cmp(col("id"), plan.Eq, lit("r4"))}
	cases := []struct {
		name  string
		input plan.Node
		want  string
	}{
		{"filter", filtered, "row 4 of the input: "},
		{"sort", sorted, "row 2 of the input: "},
		{"offset", &plan.Limit{Input: cellsScan(), Offset: 3}, "row 4 of the input: "},
		{"filter, sort and offset", &plan.Limit{Input: &plan.Sort{Input: filtered, Keys: sorted.Keys}}, "row 4 of the input: "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Execute(&plan.Query{Root: &plan.Project{Input: c.input, Items: bad}}, cells, nil)
			if err == nil || !strings.HasPrefix(err.Error(), c.want) {
				t.Errorf("error = %v, want it to start with %q", err, c.want)
			}
		})
	}
}

// DuckDB runs nothing below a LIMIT of 0, so a row that fails there does not
// stop the query. Any other LIMIT does.
func TestExecute_NoRowFailsBelowALimitOf0(t *testing.T) {
	bad := cast(col("p"), value.DateType)
	fails := cmp(bad, plan.Eq, bad)
	item := []plan.Item{{Name: "id", Expr: col("id")}}
	list := []plan.Item{{Name: "v", Expr: bad}}
	filtered := &plan.Filter{Input: cellsScan(), Cond: fails}
	sorted := &plan.Sort{Input: cellsScan(), Keys: []plan.SortKey{{Expr: bad}}}
	cases := []struct {
		name  string
		root  func(count int64) plan.Node
		wants bool
	}{
		{"filter", func(n int64) plan.Node {
			return &plan.Project{Input: &plan.Limit{Input: filtered, Count: n, HasCount: true}, Items: item}
		}, true},
		{"sort", func(n int64) plan.Node {
			return &plan.Limit{Input: &plan.Project{Input: sorted, Items: item}, Count: n, HasCount: true}
		}, true},
		{"the select list below the limit", func(n int64) plan.Node {
			return &plan.Limit{Input: &plan.Project{Input: cellsScan(), Items: list}, Count: n, HasCount: true, Offset: 1}
		}, true},
		{"an operator that this build does not know", func(n int64) plan.Node {
			return &plan.Project{Input: &plan.Limit{Input: &unknown{}, Count: n, HasCount: true}, Items: item}
		}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := Execute(&plan.Query{Root: c.root(1)}, cells, nil); err == nil {
				t.Fatal("LIMIT 1: no error, and the rows fail")
			}
			res, err := Execute(&plan.Query{Root: c.root(0)}, cells, nil)
			if !c.wants {
				if err == nil {
					t.Error("LIMIT 0: no error, and the query cannot be prepared")
				}
				return
			}
			if err != nil {
				t.Fatalf("LIMIT 0: %v", err)
			}
			if len(res.Table.Rows) != 0 || res.Matched != 0 || res.Limit == nil {
				t.Errorf("LIMIT 0: %d rows of %d with the limit %v, want 0 of 0 with the limit", len(res.Table.Rows), res.Matched, res.Limit)
			}
		})
	}
}

// unknown is an operator that the executor does not have.
type unknown struct{ plan.Scan }

// The query depends on the zone if a time was read or converted in it, and not
// because the input has times.
func TestExecute_ZoneUsed(t *testing.T) {
	cases := []struct {
		name string
		e    plan.Expr
		want bool
	}{
		{"a time of the input", col("u"), false},
		{"two times of the input", cmp(col("u"), plan.Gt, col("u")), false},
		{"a date read as a midnight", cast(col("d"), value.TimestampTZType), true},
		{"a time as a text", cast(col("u"), value.VarcharType), true},
		{"a time as its own text", call("coalesce", col("u"), lit("-")), false},
		{"a date as a text", cast(col("d"), value.VarcharType), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := &plan.Project{Input: cellsScan(), Items: []plan.Item{{Name: "v", Expr: c.e}}}
			res, err := Execute(&plan.Query{Root: root}, cells, tokyo)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if res.ZoneUsed != c.want {
				t.Errorf("ZoneUsed = %v, want %v", res.ZoneUsed, c.want)
			}
			if res.Table.Zone != tokyo {
				t.Errorf("Zone = %v, want that of the query", res.Table.Zone)
			}
		})
	}
}

func TestExecute_LeavesTheInputRowsAlone(t *testing.T) {
	if _, err := Execute(&plan.Query{Root: project(scan(), 1)}, board, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got := board.Rows[0][0].Text() + " " + board.Rows[0][1].Text(); got != "t-2 20" {
		t.Errorf("the first input row is now %q", got)
	}
}

func TestExecute_Errors(t *testing.T) {
	at := diag.Span{Offset: 21, Length: 9}
	cases := []struct {
		name     string
		root     plan.Node
		wantKind diag.Kind
		wantMsg  string
		wantSpan *diag.Span
	}{
		{
			name: "a value that does not convert, with the number of its row",
			root: &plan.Project{Input: scan(), Items: []plan.Item{
				{Name: "d", Expr: &plan.Cast{Span: at, X: column(0), To: value.DateType}},
			}},
			wantKind: diag.Conversion, wantMsg: "row 1 of the input: the string 't-2' cannot be converted to DATE", wantSpan: &at,
		},
		{
			name: "a column the rows do not have",
			root: &plan.Project{Input: scan(), Items: []plan.Item{
				{Name: "lane", Expr: &plan.Column{Index: 2, Name: "lane", Typ: value.VarcharType}},
			}},
			wantKind: diag.Internal, wantMsg: `column "lane" is bound to position 2 of a row with 2 values`,
		},
		{name: "a call that fails without a column", root: &plan.Project{Input: scan(), Items: []plan.Item{{Name: "t", Expr: call("strptime", lit("zz"), lit("%H"))}}},
			wantKind: diag.Conversion, wantMsg: "the string 'zz' does not fit the format '%H': at 'zz', there is no number for %H", wantSpan: &diag.Span{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Execute(&plan.Query{Root: c.root}, board, nil)
			if err == nil {
				t.Fatalf("Execute = %q, want an error", text(got.Table))
			}
			de, ok := errors.AsType[*diag.Error](err)
			if !ok {
				t.Fatalf("error %v is %T, want *diag.Error", err, err)
			}
			if de.Kind != c.wantKind || de.Message != c.wantMsg {
				t.Errorf("error = %q %q, want %q %q", de.Kind, de.Message, c.wantKind, c.wantMsg)
			}
			switch {
			case c.wantSpan == nil && de.Span != nil:
				t.Errorf("Span = %+v, want none", de.Span)
			case c.wantSpan != nil && (de.Span == nil || *de.Span != *c.wantSpan):
				t.Errorf("Span = %+v, want %+v", de.Span, c.wantSpan)
			}
		})
	}
}

// SELECT DISTINCT keeps the first row of each value, in the order of the input,
// and an ORDER BY above it sorts by what its keys are in that row. A key is
// computed for every row all the same.
func TestExecute_DistinctRows(t *testing.T) {
	in := value.Table{
		Columns: []value.Field{{Name: "k", Type: value.VarcharType}, {Name: "v", Type: value.VarcharType}},
		Rows: [][]value.Value{
			{value.Varchar("a"), value.Varchar("1")},
			{value.Null, value.Varchar("3")},
			{value.Varchar("a"), value.Varchar("x")},
			{value.Varchar("b"), value.Varchar("2")},
			{value.Null, value.Varchar("0")},
		},
	}
	k := &plan.Column{Index: 0, Name: "k", Typ: value.VarcharType}
	v := &plan.Column{Index: 1, Name: "v", Typ: value.VarcharType}
	scan := &plan.Scan{Table: "stdin", Cols: in.Columns}
	ks := func(input plan.Node) *plan.Project {
		return &plan.Project{Input: input, Items: []plan.Item{{Name: "k", Expr: k}}}
	}
	run := func(root plan.Node) (string, error) {
		res, err := Execute(&plan.Query{Root: root}, in, nil)
		if err != nil {
			return "", err
		}
		var out []string
		for _, row := range res.Table.Rows {
			out = append(out, row[0].Text())
		}
		return strings.Join(out, " "), nil
	}

	distinct := &plan.DistinctRows{Input: scan, Values: []plan.Expr{k}}
	if got, err := run(ks(distinct)); err != nil || got != "a NULL b" {
		t.Errorf("distinct k = %q, %v; want a NULL b", got, err)
	}
	both := &plan.DistinctRows{Input: scan, Values: []plan.Expr{k, v}}
	if got, err := run(ks(both)); err != nil || got != "a NULL a b NULL" {
		t.Errorf("distinct k, v = %q, %v; want every row", got, err)
	}
	sorted := &plan.Sort{Input: distinct, Keys: []plan.SortKey{{Expr: v, Desc: true}}}
	if got, err := run(ks(sorted)); err != nil || got != "NULL b a" {
		t.Errorf("distinct k order by v desc = %q, %v; want NULL b a, by the v of the first row of each", got, err)
	}

	asNumber := &plan.Cast{X: v, To: value.BigIntType}
	computing := &plan.DistinctRows{Input: scan, Values: []plan.Expr{k}, Computed: []plan.Expr{asNumber}}
	root := ks(&plan.Sort{Input: computing, Keys: []plan.SortKey{{Expr: asNumber}}})
	if _, err := run(root); err == nil || !strings.HasPrefix(err.Error(), "row 3 of the input: ") {
		t.Errorf("error = %v, want one in row 3, which the result leaves out", err)
	}
}
