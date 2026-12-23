package exec

import (
	"errors"
	"strings"
	"testing"
	"time"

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

func TestRun_Project(t *testing.T) {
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
			got, warnings, err := Run(&plan.Query{Root: c.root}, c.in)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(warnings) != 0 {
				t.Errorf("warnings = %+v, want none", warnings)
			}
			if text(got) != c.want {
				t.Errorf("result:\n%s\nwant:\n%s", text(got), c.want)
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
		})
	}
}

// The renderer prints a computed TIMESTAMPTZ in the zone of the input.
func TestRun_KeepsTheZoneOfTheInput(t *testing.T) {
	in := board
	in.Zone = time.FixedZone("", 9*60*60)
	got, _, err := Run(&plan.Query{Root: project(scan(), 0)}, in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got.Zone != in.Zone {
		t.Errorf("Zone = %v, want the zone of the input", got.Zone)
	}
}

func TestRun_LeavesTheInputRowsAlone(t *testing.T) {
	if _, _, err := Run(&plan.Query{Root: project(scan(), 1)}, board); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := board.Rows[0][0].Text() + " " + board.Rows[0][1].Text(); got != "t-2 20" {
		t.Errorf("the first input row is now %q", got)
	}
}

func TestRun_Errors(t *testing.T) {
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
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _, err := Run(&plan.Query{Root: c.root}, board)
			if err == nil {
				t.Fatalf("Run = %q, want an error", text(got))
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
