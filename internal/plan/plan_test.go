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

// show prints a condition of columns, ANDs, ORs and NOTs.
func show(e Expr) string {
	switch e := e.(type) {
	case nil:
		return "nothing"
	case *Column:
		return e.Name
	case *Not:
		return "not " + show(e.X)
	case *Logic:
		op := " and "
		if e.Op == Or {
			op = " or "
		}
		return "(" + show(e.Left) + op + show(e.Right) + ")"
	}
	return "?"
}

// DuckDB writes a NOT into the AND or the OR below it, and into those below
// that. What is neither stays one value, below one NOT or two.
func TestSplitNot(t *testing.T) {
	col := func(name string) Expr { return &Column{Name: name, Typ: value.BooleanType} }
	and := func(l, r Expr) Expr { return &Logic{Op: And, Left: l, Right: r} }
	or := func(l, r Expr) Expr { return &Logic{Op: Or, Left: l, Right: r} }
	split := func(x Expr) Expr { return &Not{X: x, Split: SplitNot(x)} }
	asWritten := func(x Expr) Expr { return &Not{X: x} }
	a, b, c := col("a"), col("b"), col("c")
	for _, tc := range []struct {
		name string
		x    Expr
		want string
	}{
		{"an and is the or of the nots", and(a, b), "(not a or not b)"},
		{"an or is the and of them", or(a, b), "(not a and not b)"},
		{"a run of three", and(and(a, b), c), "((not a or not b) or not c)"},
		{"an or below the and", and(a, or(b, c)), "(not a or (not b and not c))"},
		{"a not that DuckDB wrote into its or gives the or back", and(a, split(or(b, c))), "(not a or (not not b or not not c))"},
		{"and is nothing alone below another", split(or(a, b)), "(not not a or not not b)"},
		{"a not that DuckDB left as it is stays one value", and(a, asWritten(or(b, c))), "(not a or not not (b or c))"},
		{"nothing for a column", a, "nothing"},
		{"nor for the not of one", asWritten(a), "nothing"},
		{"nor for a not that DuckDB left as it is", asWritten(or(a, b)), "nothing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := show(SplitNot(tc.x)); got != tc.want {
				t.Errorf("not %s is %s, want %s", show(tc.x), got, tc.want)
			}
		})
	}
}

// What DuckDB made of a NOT follows what comes into the place of a column below
// it: that is one value there, also where it is an AND or an OR.
func TestNot_WithX(t *testing.T) {
	col := func(name string) Expr { return &Column{Name: name, Typ: value.BooleanType} }
	and := func(l, r Expr) Expr { return &Logic{Op: And, Left: l, Right: r} }
	or := func(l, r Expr) Expr { return &Logic{Op: Or, Left: l, Right: r} }
	split := func(x Expr) *Not { return &Not{X: x, Split: SplitNot(x)} }
	a, b, c, d := col("a"), col("b"), col("c"), col("d")
	for _, tc := range []struct {
		name string
		not  *Not
		x    Expr
		want string
	}{
		{"another column", split(and(a, b)), and(a, c), "(not a or not c)"},
		{"an and in the place of a column is one value", split(and(a, b)), and(a, and(c, d)), "(not a or not (c and d))"},
		{"so is an or", split(or(a, b)), or(or(c, d), b), "(not (c or d) and not b)"},
		{"and a not that DuckDB wrote into its own or", split(and(a, b)), and(a, split(or(c, d))), "(not a or not not (c or d))"},
		{"below a not in it", split(and(a, split(or(b, c)))), and(a, &Not{X: or(and(c, d), b)}), "(not a or (not not (c and d) or not not b))"},
		{"nothing where the and is no longer one", split(and(a, b)), c, "nothing"},
		{"nor where it is an or", split(and(a, b)), or(a, c), "nothing"},
		{"nor where a not in it is none", split(and(a, split(or(b, c)))), and(a, d), "nothing"},
		{"a not that DuckDB left as it is stays so", &Not{X: and(a, b)}, and(a, c), "nothing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.not.WithX(tc.x)
			if got.X != tc.x {
				t.Errorf("X is %s, want %s", show(got.X), show(tc.x))
			}
			if s := show(got.Split); s != tc.want {
				t.Errorf("not %s with %s is %s, want %s", show(tc.not.X), show(tc.x), s, tc.want)
			}
		})
	}
	not := split(and(a, b))
	if got := not.WithX(not.X); got.Split != not.Split {
		t.Errorf("the same X made another Split: %s", show(got.Split))
	}
}
