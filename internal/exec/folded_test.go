package exec

import (
	"testing"

	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// TestFolded checks what DuckDB 2.0.1 makes of the parts of an expression that
// read no column, before it decides where it tests a condition: a value, or
// none (measured with a query in FROM whose item fails, as in
// testdata/parity/subquery.json).
func TestFolded(t *testing.T) {
	zz := func() plan.Expr { return cast(lit("zz"), value.IntegerType) }
	null := func() plan.Expr { return cast(lit(nil), value.IntegerType) }
	fails := func() plan.Expr { return &plan.IsNull{X: cast(lit("zz"), value.DateType)} }
	n := func() plan.Expr { return cmp(col("n"), plan.Gt, lit(0)) }
	// nc is a column that is NULL in every row, which has the type NULL.
	nc := func() plan.Expr { return &plan.Column{Name: "nc", Typ: value.NullType} }
	cases := []struct {
		name string
		e    plan.Expr
		// constant says that e becomes a constant, of the value want. without
		// says that a part of e has no value.
		constant bool
		want     value.Value
		without  bool
	}{
		{"a constant that converts", cast(lit("5"), value.IntegerType), true, value.Integer(5), false},
		{"one that does not", zz(), false, value.Null, true},
		{"a function of constants that fails", call("strptime", lit("zz"), lit("%Y")), false, value.Null, true},
		{"and the part around it", &plan.IsNull{X: call("strptime", lit("zz"), lit("%Y"))}, false, value.Null, true},
		{"a function of constants that has a value", &plan.IsNull{X: call("strptime", lit("2026"), lit("%Y"))}, true, value.Boolean(false), false},
		{"coalesce computes no argument after its first value", call("coalesce", lit(1), zz()), true, value.BigInt(1), false},
		{"but those before it", call("coalesce", lit(nil), zz()), false, value.Null, true},
		{"coalesce that reads a column keeps its arguments", call("coalesce", lit(1), col("n"), zz()), false, value.Null, true},
		{"coalesce computes an and before its first value with every side", call("coalesce", and(fails(), lit(false)), lit(true)), false, value.Null, true},
		{"and an or", call("coalesce", cast(or(fails(), lit(true)), value.IntegerType), lit(5)), false, value.Null, true},
		{"but no and after its first value", call("coalesce", lit(nil), lit(true), and(fails(), lit(false))), true, value.Boolean(true), false},
		{"false first in an and is its value", and(lit(false), fails()), true, value.Boolean(false), false},
		{"true first in an or is its value", or(lit(true), fails()), true, value.Boolean(true), false},
		{"a side without a value first ends it: the and computes every side", and(fails(), lit(false)), false, value.Null, true},
		{"so does it in an or", or(fails(), lit(true)), false, value.Null, true},
		{"true in an and is taken out, and the next side looked at", and(lit(true), fails()), false, value.Null, true},
		{"a NULL ends it", and(lit(nil), fails()), false, value.Null, true},
		{"every side a constant", and(lit(nil), lit(false)), true, value.Boolean(false), false},
		{"false first in an and that reads a column is its value", and(n(), and(lit(false), fails())), true, value.Boolean(false), false},
		{"false in an or is taken out, and the next side looked at", or(n(), or(lit(false), fails())), false, value.Null, true},
		{"a comparison with a part that has a value", cmp(col("n"), plan.Gt, call("coalesce", lit(1), zz())), false, value.Null, false},
		{"an and whose first side decides below another part", &plan.IsNull{X: and(lit(false), fails())}, true, value.Boolean(false), false},
		{"one whose first side fails", &plan.IsNull{X: and(fails(), lit(false))}, false, value.Null, true},
		{"a comparison whose first operand is NULL is NULL", cmp(null(), plan.Ne, zz()), true, value.Null, false},
		{"also where the other operand reads a column", cmp(null(), plan.Ne, cast(cast(col("s"), value.VarcharType), value.IntegerType)), true, value.Null, false},
		{"and where the operand becomes NULL", cmp(call("length", cast(lit(nil), value.VarcharType)), plan.Gt, zz()), true, value.Null, false},
		{"but not where the NULL is second", cmp(zz(), plan.Ne, null()), false, value.Null, true},
		{"nor in IS DISTINCT FROM", cmp(null(), plan.Distinct, zz()), false, value.Null, true},
		{"a like whose text is NULL is NULL", &plan.Like{X: cast(lit(nil), value.VarcharType), Pattern: cast(zz(), value.VarcharType)}, true, value.Null, false},
		{"a column that is NULL in every row reads a column, and is no NULL first", cmp(nc(), plan.Ne, zz()), false, value.Null, true},
		{"nor converted", cmp(cast(nc(), value.IntegerType), plan.Gt, zz()), false, value.Null, true},
		{"nor as the text of a like", &plan.Like{X: cast(nc(), value.VarcharType), Pattern: cast(zz(), value.VarcharType)}, false, value.Null, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Folded(c.e, nil)
			if without := withoutValue(got); without != c.without {
				t.Errorf("a part without a value: %t, want %t (%#v)", without, c.without, got)
			}
			k, isConst := got.(*plan.Const)
			switch {
			case isConst != c.constant:
				t.Errorf("a constant: %t, want %t (%#v)", isConst, c.constant, got)
			case !isConst:
			case k.Value.IsNull() != c.want.IsNull(), !k.Value.IsNull() && (value.Compare(k.Value, c.want) != 0 || k.Value.Kind() != c.want.Kind()):
				t.Errorf("got the constant %v, want %v", k.Value, c.want)
			}
		})
	}
}
