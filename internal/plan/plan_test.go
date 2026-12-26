package plan

import (
	"testing"

	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/value"
)

func sameColumns(t *testing.T, got, want []value.Field) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("Columns() has %d columns, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].Name != want[i].Name || !got[i].Type.Equal(want[i].Type) {
			t.Errorf("column %d = %s %s, want %s %s", i, got[i].Name, got[i].Type, want[i].Name, want[i].Type)
		}
	}
}

// The operators that only choose or reorder rows report their input's columns.
func TestColumns_PassThroughRowOperators(t *testing.T) {
	cols := []value.Field{{Name: "id", Type: value.VarcharType}, {Name: "priority", Type: value.BigIntType}}
	scan := &Scan{Table: "stdin", Cols: cols}
	id := &Column{Index: 0, Name: "id", Typ: value.VarcharType}

	var root Node = &Filter{Input: scan, Cond: &IsNull{X: id, Negated: true}}
	root = &Sort{Input: root, Keys: []SortKey{{Expr: id}}}
	root = &Limit{Input: root, Count: 5, HasCount: true}

	sameColumns(t, root.Columns(), cols)
}

// A projection names each column after its item and types it after the item's
// expression, whatever kind of expression that is.
func TestColumns_ProjectTakesNameAndTypeFromItems(t *testing.T) {
	scan := &Scan{Table: "stdin", Cols: []value.Field{{Name: "priority", Type: value.BigIntType}}}
	priority := &Column{Index: 0, Name: "priority", Typ: value.BigIntType}
	call := &Call{
		Func: &fn.Func{Name: "coalesce"},
		Impl: &fn.Impl{Result: value.DecimalOf(11, 1)},
		Args: []Expr{priority},
	}
	project := &Project{Input: scan, Items: []Item{
		{Name: "p", Expr: priority},
		{Name: "wide", Expr: &Cast{X: priority, To: value.HugeIntType, Implicit: true}},
		{Name: "has", Expr: &Compare{Op: Gt, Left: priority, Right: &Const{Value: value.BigInt(1), Typ: value.BigIntType}}},
		{Name: "is_true", Expr: &IsBool{X: priority, Value: true}},
		{Name: "any", Expr: &EqualsAny{X: priority, List: priority}},
		{Name: "coalesce(priority, 2.5)", Expr: call},
	}}

	sameColumns(t, project.Columns(), []value.Field{
		{Name: "p", Type: value.BigIntType},
		{Name: "wide", Type: value.HugeIntType},
		{Name: "has", Type: value.BooleanType},
		{Name: "is_true", Type: value.BooleanType},
		{Name: "any", Type: value.BooleanType},
		{Name: "coalesce(priority, 2.5)", Type: value.DecimalOf(11, 1)},
	})
}

// An Aggregate has a column for each group and then one for each call, with the
// type of the expression and of what the aggregate returns.
func TestColumns_AggregateHasGroupsAndThenCalls(t *testing.T) {
	scan := &Scan{Table: "stdin", Cols: []value.Field{{Name: "lane", Type: value.VarcharType}, {Name: "n", Type: value.BigIntType}}}
	lane := &Column{Index: 0, Name: "lane", Typ: value.VarcharType}
	n := &Column{Index: 1, Name: "n", Typ: value.BigIntType}
	groups := &Aggregate{
		Input:  scan,
		Groups: []Expr{lane, &Compare{Op: Gt, Left: n, Right: &Const{Value: value.BigInt(1), Typ: value.BigIntType}}},
		Calls: []AggCall{
			{Func: &fn.Func{Name: "sum"}, Impl: &fn.Impl{Result: value.HugeIntType}, Args: []Expr{n}},
			{Func: &fn.Func{Name: "list"}, Impl: &fn.Impl{Result: value.ListOf(value.BigIntType)}, Args: []Expr{n}},
		},
		Names: []string{"lane", "(n > 1)", "sum(n)", "list(n)"},
	}
	want := []value.Field{
		{Name: "lane", Type: value.VarcharType},
		{Name: "(n > 1)", Type: value.BooleanType},
		{Name: "sum(n)", Type: value.HugeIntType},
		{Name: "list(n)", Type: value.ListOf(value.BigIntType)},
	}
	sameColumns(t, groups.Columns(), want)

	// A HAVING and an ORDER BY over it change no column.
	var root Node = &Filter{Input: groups, Cond: &IsNull{X: &Column{Index: 2, Name: "sum(n)", Typ: value.HugeIntType}, Negated: true}, Having: true}
	root = &Sort{Input: root, Keys: []SortKey{{Expr: &Column{Index: 0, Name: "lane", Typ: value.VarcharType}}}}
	sameColumns(t, root.Columns(), want)
}
