package exec

import (
	"slices"
	"testing"

	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// What a run keeps for the notices: which rows the condition kept, for which it
// was NULL, and the counts around the LIMIT.
func TestFacts(t *testing.T) {
	// where n > 0 order by n desc limit 1
	where := &plan.Filter{Input: cellsScan(), Cond: cmp(col("n"), plan.Gt, lit(0))}
	order := &plan.Sort{Input: where, Keys: []plan.SortKey{{Expr: col("n"), Desc: true}}}
	limit := &plan.Limit{Input: order, Count: 1, HasCount: true}
	q := &plan.Query{Root: &plan.Project{Input: limit, Items: []plan.Item{{Name: "id", Expr: col("id")}}}}
	res, r, err := execute(q, cells, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	f := r.facts(len(res.Table.Rows))
	if f.query != q || f.where != where || f.order != order || len(f.in.Rows) != len(cells.Rows) {
		t.Errorf("facts = %+v, want the parts of the query", f)
	}
	if !slices.Equal(f.kept, []int{0, 1}) || !slices.Equal(f.null, []int{2}) {
		t.Errorf("kept %v and null %v, want [0 1] and [2]", f.kept, f.null)
	}
	if f.matched != 2 || f.rows != 1 {
		t.Errorf("matched %d and rows %d, want 2 and 1", f.matched, f.rows)
	}
}

// A condition over groups is not the WHERE, and a query without a LIMIT matched
// the rows that it returns.
func TestFacts_OnlyTheFilterOverTheInput(t *testing.T) {
	ids := &plan.Project{Input: cellsScan(), Items: []plan.Item{{Name: "id", Expr: col("id")}}}
	having := &plan.Filter{Input: ids, Cond: cmp(&plan.Column{Index: 0, Name: "id", Typ: value.VarcharType}, plan.Eq, lit("r1"))}
	res, r, err := execute(&plan.Query{Root: having}, cells, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	f := r.facts(len(res.Table.Rows))
	if f.where != nil || f.kept != nil || f.null != nil || f.order != nil {
		t.Errorf("facts = %+v, want no condition and no order", f)
	}
	if f.matched != 1 || f.rows != 1 {
		t.Errorf("matched %d and rows %d, want 1 and 1", f.matched, f.rows)
	}
}

// A notice computes an expression of its own over a row of the input, and that
// does not count as a use of the time zone by the query.
func TestFacts_Eval(t *testing.T) {
	q := &plan.Query{Root: &plan.Project{Input: cellsScan(), Items: []plan.Item{{Name: "id", Expr: col("id")}}}}
	res, r, err := execute(q, cells, tokyo)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	f := r.facts(len(res.Table.Rows))
	midnight, err := f.eval(cast(col("d"), value.TimestampTZType))
	if err != nil {
		t.Fatalf("eval: %v", err)
	}
	v, err := midnight(f.in.Rows[0])
	if err != nil {
		t.Fatalf("compute: %v", err)
	}
	if got := show(t, v, value.TimestampTZType); got != "2026-12-16 00:00:00+09" {
		t.Errorf("value = %s, want 2026-12-16 00:00:00+09", got)
	}
	if r.zone.Used {
		t.Errorf("the notice counts as a use of the time zone")
	}
	number, err := f.eval(cast(col("x"), value.BigIntType))
	if err != nil {
		t.Fatalf("eval: %v", err)
	}
	if v, err := number(f.in.Rows[1]); err == nil {
		t.Errorf("value = %v, want an error for a row that does not convert", v)
	}
	// The same x beside a side that is false.
	cond, err := f.eval(and(cmp(cast(col("x"), value.BigIntType), plan.Gt, lit(1)), col("b")))
	if err != nil {
		t.Fatalf("eval: %v", err)
	}
	if v, err := cond(f.in.Rows[1]); err != nil || v.IsNull() || v.Bool() {
		t.Errorf("condition = %v, %v, want false", v, err)
	}
}
