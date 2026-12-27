package exec

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// lists is an input with lists of every length: one with a NULL in it, an empty
// one and one that is NULL, and beside them a list of lists.
var lists = value.Table{
	Columns: []value.Field{
		{Name: "id", Type: value.VarcharType},
		{Name: "tags", Type: value.ListOf(value.VarcharType)},
		{Name: "sizes", Type: value.ListOf(value.BigIntType)},
		{Name: "grid", Type: value.ListOf(value.ListOf(value.BigIntType))},
		{Name: "none", Type: value.NullType},
	},
	Rows: [][]value.Value{
		{
			value.Varchar("a"), value.List([]value.Value{value.Varchar("web"), value.Null}),
			value.List([]value.Value{value.BigInt(1), value.BigInt(2), value.BigInt(3)}),
			value.List([]value.Value{value.List([]value.Value{value.BigInt(7), value.BigInt(8)}), value.List(nil)}), value.Null,
		},
		{value.Varchar("b"), value.List(nil), value.List([]value.Value{value.BigInt(4)}), value.List(nil), value.Null},
		{value.Varchar("c"), value.Null, value.Null, value.Null, value.Null},
		{
			value.Varchar("d"), value.List([]value.Value{value.Varchar("cli")}), value.List(nil),
			value.List([]value.Value{value.Null, value.List([]value.Value{value.BigInt(9)})}), value.Null,
		},
	},
}

func listsScan() *plan.Scan { return &plan.Scan{Table: "stdin", Cols: lists.Columns} }

// at is the column at a place of the rows of node.
func at(node plan.Node, i int) *plan.Column {
	c := node.Columns()[i]
	return &plan.Column{Index: i, Name: c.Name, Typ: c.Type}
}

// fromUnnest is an UNNEST of FROM over input, of the column at the place list.
func fromUnnest(input plan.Node, list int, name string, outer bool) *plan.Unnest {
	return &plan.Unnest{Input: input, Lists: []plan.Expr{at(input, list)}, Names: []string{name}, Outer: outer, FromTable: true}
}

// picked projects the columns of node at the places cols.
func picked(node plan.Node, cols ...int) *plan.Project {
	p := &plan.Project{Input: node}
	for _, i := range cols {
		p.Items = append(p.Items, plan.Item{Name: node.Columns()[i].Name, Expr: at(node, i)})
	}
	return p
}

func TestExecute_Unnest(t *testing.T) {
	tags := fromUnnest(listsScan(), 1, "tag", false)
	grid := fromUnnest(listsScan(), 3, "line", false)
	beside := &plan.Unnest{
		Input: listsScan(),
		Lists: []plan.Expr{at(listsScan(), 1), at(listsScan(), 2)},
		Names: []string{"unnest(tags)", "unnest(sizes)"},
	}
	cases := []struct {
		name string
		root plan.Node
		want string
	}{
		{
			"a row for each element, and none for a list that is empty or NULL",
			picked(tags, 0, 5),
			"id VARCHAR | tag VARCHAR\na | web\na | NULL\nd | cli",
		},
		{
			"LEFT JOIN keeps a row without elements, with a NULL",
			picked(fromUnnest(listsScan(), 1, "tag", true), 0, 5),
			"id VARCHAR | tag VARCHAR\na | web\na | NULL\nb | NULL\nc | NULL\nd | cli",
		},
		{
			"a list of lists opens one level: a row for each inner list",
			picked(grid, 0),
			"id VARCHAR\na\na\nd\nd",
		},
		{
			"an UNNEST over the elements of another one",
			picked(fromUnnest(grid, 5, "x", false), 0, 6),
			"id VARCHAR | x BIGINT\na | 7\na | 8\nd | 9",
		},
		{
			"LEFT JOIN over the elements of another one",
			picked(fromUnnest(grid, 5, "x", true), 0, 6),
			"id VARCHAR | x BIGINT\na | 7\na | 8\na | NULL\nd | NULL\nd | 9",
		},
		{
			"two UNNESTs of the input are every pair of their elements",
			picked(fromUnnest(tags, 2, "size", false), 0, 5, 6),
			"id VARCHAR | tag VARCHAR | size BIGINT\na | web | 1\na | web | 2\na | web | 3\na | NULL | 1\na | NULL | 2\na | NULL | 3",
		},
		{
			"a column that is NULL in every row has no elements",
			picked(fromUnnest(listsScan(), 4, "x", false), 0, 5),
			`id VARCHAR | x "NULL"`,
		},
		{
			"LEFT JOIN of a column that is NULL in every row",
			picked(fromUnnest(listsScan(), 4, "x", true), 0, 5),
			"id VARCHAR | x \"NULL\"\na | NULL\nb | NULL\nc | NULL\nd | NULL",
		},
		{
			"the lists of the select list stand side by side, the shorter ones with NULL",
			picked(beside, 0, 5, 6),
			"id VARCHAR | unnest(tags) VARCHAR | unnest(sizes) BIGINT\na | web | 1\na | NULL | 2\na | NULL | 3\nb | NULL | 4\nd | cli | NULL",
		},
		{
			"the lists of the select list over the rows of an UNNEST of FROM",
			picked(&plan.Unnest{Input: tags, Lists: []plan.Expr{at(tags, 2)}, Names: []string{"unnest(sizes)"}}, 0, 5, 6),
			"id VARCHAR | tag VARCHAR | unnest(sizes) BIGINT\na | web | 1\na | web | 2\na | web | 3\na | NULL | 1\na | NULL | 2\na | NULL | 3",
		},
		{
			"WHERE over the elements, then ORDER BY and LIMIT",
			picked(&plan.Limit{
				Input: &plan.Sort{
					Input: &plan.Filter{Input: fromUnnest(listsScan(), 2, "size", false), Cond: cmp(at(fromUnnest(listsScan(), 2, "size", false), 5), plan.Gt, lit(1))},
					Keys:  []plan.SortKey{{Expr: at(fromUnnest(listsScan(), 2, "size", false), 5), Desc: true}},
				},
				Count: 2, HasCount: true,
			}, 0, 5),
			"id VARCHAR | size BIGINT\nb | 4\na | 3",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Execute(&plan.Query{Root: c.root}, lists, nil)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if text(got.Table) != c.want {
				t.Errorf("result:\n%s\nwant:\n%s", text(got.Table), c.want)
			}
		})
	}
}

// The elements are those of the input, and the rows of the input stay as they
// are.
func TestExecute_UnnestLeavesTheInputRowsAlone(t *testing.T) {
	before := text(lists)
	root := picked(fromUnnest(fromUnnest(listsScan(), 3, "line", true), 5, "x", true), 0, 6)
	if _, err := Execute(&plan.Query{Root: root}, lists, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got := text(lists); got != before {
		t.Errorf("the input is now\n%s\nwant\n%s", got, before)
	}
}

// An error names the row of the input that the element came from, and not the
// place of the element among all of them.
func TestExecute_UnnestNamesTheRowOfTheInput(t *testing.T) {
	tags := fromUnnest(listsScan(), 1, "tag", false)
	bad := cast(at(tags, 5), value.DateType)
	beside := &plan.Unnest{Input: listsScan(), Lists: []plan.Expr{at(listsScan(), 1)}, Names: []string{"unnest(tags)"}}
	cases := []struct {
		name string
		root plan.Node
		want string
	}{
		{"in the select list", &plan.Project{Input: tags, Items: []plan.Item{{Name: "v", Expr: bad}}}, "row 1 of the input: "},
		{
			"in WHERE", picked(&plan.Filter{Input: tags, Cond: cmp(bad, plan.Eq, lit(read("2026-12-16", value.DateType), value.DateType))}, 0),
			"row 1 of the input: ",
		},
		{
			"after a WHERE that keeps the elements of a later row",
			&plan.Project{Input: &plan.Filter{Input: tags, Cond: cmp(at(tags, 0), plan.Eq, lit("d"))}, Items: []plan.Item{{Name: "v", Expr: bad}}},
			"row 4 of the input: ",
		},
		{
			"over the elements of the select list",
			&plan.Project{Input: &plan.Filter{Input: listsScan(), Cond: cmp(at(listsScan(), 0), plan.Eq, lit("d"))}, Items: []plan.Item{{Name: "id", Expr: at(listsScan(), 0)}}},
			"",
		},
		{
			"the elements of the select list of a later row",
			&plan.Project{
				Input: &plan.Unnest{Input: &plan.Filter{Input: listsScan(), Cond: cmp(at(listsScan(), 0), plan.Eq, lit("d"))}, Lists: beside.Lists, Names: beside.Names},
				Items: []plan.Item{{Name: "v", Expr: cast(at(beside, 5), value.DateType)}},
			},
			"row 4 of the input: ",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Execute(&plan.Query{Root: c.root}, lists, nil)
			switch {
			case c.want == "" && err != nil:
				t.Errorf("error = %v, want none", err)
			case c.want != "" && (err == nil || !strings.HasPrefix(err.Error(), c.want)):
				t.Errorf("error = %v, want it to start with %q", err, c.want)
			}
		})
	}
}

// The rows of an UNNEST of FROM are what the rest of the run reads as the input,
// and the calls of the select list leave that alone.
func TestRun_UnnestIsTheInput(t *testing.T) {
	tags := fromUnnest(listsScan(), 1, "tag", false)
	beside := &plan.Unnest{Input: listsScan(), Lists: []plan.Expr{at(listsScan(), 1)}, Names: []string{"unnest(tags)"}}
	cases := []struct {
		name      string
		root      plan.Node
		wantRows  int
		wantInput bool
	}{
		{"an UNNEST of FROM", picked(tags, 0, 5), 3, true},
		{"the select list", picked(beside, 0, 5), 4, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, r, err := execute(&plan.Query{Root: c.root}, lists, nil)
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			if len(r.in.Rows) != c.wantRows || len(r.source.Rows) != len(lists.Rows) {
				t.Errorf("the run reads %d rows of %d, want %d of %d", len(r.in.Rows), len(r.source.Rows), c.wantRows, len(lists.Rows))
			}
			if got := readsInput(c.root.(*plan.Project).Input); got != c.wantInput {
				t.Errorf("readsInput = %t, want %t", got, c.wantInput)
			}
			if c.wantInput {
				for i, want := range []int{0, 0, 3} {
					if got := r.inputRow(i); got != want {
						t.Errorf("inputRow(%d) = %d, want %d", i, got, want)
					}
				}
			}
		})
	}
}
