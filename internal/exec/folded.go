package exec

import (
	"slices"
	"time"

	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// Folded returns e as DuckDB 2.0.1 has it once it has computed the parts that
// read no column, before it runs the query and before it decides where it tests
// a condition: each such part that has a value is a constant, and one without a
// value stays as the query wrote it (folded). zone is the time zone of the
// query.
//
// The binder asks it where DuckDB decides by what is left of an expression: in
// what it takes through a select list below, and in what it writes into the AND
// or the OR below a NOT. It is the one place that says which such part has a
// value, so that a part is computed here as it is in a row.
func Folded(e plan.Expr, zone *time.Location) plan.Expr {
	c := compiler{run: &run{query: &plan.Query{}, zone: &value.Zone{Loc: zone}}}
	return c.folded(e)
}

// folded is Folded in the run of c. DuckDB computes the parts of e from the
// inside out (ExpressionRewriter in src/optimizer/expression_rewriter.cpp):
//
//   - A part that reads no column is computed once its operands are constants
//     (ConstantFoldingRule), and is a constant if it has a value. A part with
//     an operand that has no value has none either: DuckDB computes every
//     operand of a function, a conversion, a comparison and an IN, and every
//     side of an AND and an OR, before it gives the part a value. coalesce alone
//     computes no argument after its first value, so `coalesce(1, 'zz'::int)`
//     is 1 (measured). The executor is asked only for a part whose operands
//     that DuckDB computes are constants (computes).
//   - A comparison or a LIKE whose first operand reads no column and is NULL is
//     NULL, whatever the other operands are (nullFirst).
//   - Of an AND or an OR that has no value so, DuckDB looks at its first side
//     that reads no column, in the order of the query, and at the next one only
//     where it takes that one out (ConjunctionSimplificationRule, whose matcher
//     takes the first such side). It takes out TRUE in an AND and FALSE in an
//     OR. FALSE in an AND and TRUE in an OR are the value of the whole, and a
//     NULL or a side without a value ends it. So `false and 'zz'::date is null`
//     is FALSE, and `'zz'::date is null and false` has no value (measured).
//
// That is not what the AND or the OR computes in a row (reduce): there a side
// that decides takes out the other one in either order, as DuckDB does later,
// once it has decided where it tests the condition. A part without a value
// stays where DuckDB decided that, so it counts where it stands (withoutValue).
func (c compiler) folded(e plan.Expr) plan.Expr {
	var out plan.Expr
	switch x := e.(type) {
	case *plan.Const:
		return e
	case *plan.Logic:
		return c.foldedLogic(x)
	case *plan.Slice:
		slice := *x
		slice.X = c.folded(x.X)
		if x.Begin != nil {
			slice.Begin = c.folded(x.Begin)
		}
		if x.End != nil {
			slice.End = c.folded(x.End)
		}
		out = &slice
	case *plan.Call:
		if x.Impl.Each == nil {
			out = rebuilt(e, c.folded)
			break
		}
		// The call reads the element of each lambda, and has no value before the
		// query runs. A part of it that reads neither has one.
		call := *x
		call.Args = make([]plan.Expr, len(x.Args))
		for i, arg := range x.Args {
			call.Args[i] = c.folded(arg)
		}
		return &call
	case *plan.Lambda:
		lambda := *x
		lambda.Body = c.folded(x.Body)
		return &lambda
	case *plan.Subquery:
		query := *x
		query.Outer = make([]plan.Expr, len(x.Outer))
		for i, outer := range x.Outer {
			query.Outer[i] = c.folded(outer)
		}
		return &query
	default:
		out = rebuilt(e, c.folded)
	}
	if nullFirst(out) {
		return &plan.Const{Span: e.Pos(), Value: value.Null, Typ: e.Type()}
	}
	if !foldable(out) || !computes(out) {
		return out
	}
	if v, ok := c.foldKnown(out); ok {
		return &plan.Const{Span: e.Pos(), Value: v, Typ: e.Type()}
	}
	return out
}

// foldedLogic is folded of an AND or an OR, whose sides are those of the run at
// its top (plan.Run): DuckDB has such a run as one AND or OR.
func (c compiler) foldedLogic(e *plan.Logic) plan.Expr {
	sides := plan.Run(e)
	changed := false
	for i, s := range sides {
		sides[i] = c.folded(s)
		changed = changed || sides[i] != s
	}
	if !slices.ContainsFunc(sides, func(x plan.Expr) bool { return !isConst(x) }) {
		// Every side is a constant, and the AND or the OR is computed.
		v := sides[0].(*plan.Const).Value
		for _, s := range sides[1:] {
			if e.Op == plan.Or {
				v = value.Or(v, s.(*plan.Const).Value)
			} else {
				v = value.And(v, s.(*plan.Const).Value)
			}
		}
		return &plan.Const{Span: e.Span, Value: v, Typ: value.BooleanType}
	}
	for {
		at := slices.IndexFunc(sides, foldable)
		if at < 0 {
			break
		}
		k, ok := sides[at].(*plan.Const)
		if !ok || k.Value.Kind() != value.KindBoolean {
			break
		}
		if k.Value.Bool() == (e.Op == plan.Or) {
			return &plan.Const{Span: e.Span, Value: k.Value, Typ: value.BooleanType}
		}
		sides, changed = slices.Delete(sides, at, at+1), true
		if len(sides) == 1 {
			return sides[0]
		}
	}
	if !changed {
		return e
	}
	out := sides[0]
	for _, s := range sides[1:] {
		out = &plan.Logic{Span: out.Pos().Cover(s.Pos()), Op: e.Op, Left: out, Right: s, Made: e.Made}
	}
	out.(*plan.Logic).Apart = e.Apart
	return out
}

// computes reports whether every operand of e, which reads no column, that
// DuckDB computes to give e a value is a constant, as folded returns the
// operands: an operand without a value stops DuckDB there, and the executor,
// which is asked for the value of e then, is not to find one in its own way (an
// AND or an OR in the operand computes its sides in either order there:
// reduce). coalesce computes its arguments up to its first one that is not
// NULL, so `coalesce(('zz'::date is null and false)::int, 5)` has no value
// (measured).
func computes(e plan.Expr) bool {
	if call, ok := e.(*plan.Call); ok && call.Func.Name == "coalesce" {
		for _, arg := range call.Args {
			k, ok := arg.(*plan.Const)
			if !ok {
				return false
			}
			if !k.Value.IsNull() {
				return true
			}
		}
		return true
	}
	return !slices.ContainsFunc(operands(e), func(x plan.Expr) bool { return !isConst(x) })
}

// nullFirst reports whether e is a comparison or a LIKE whose first operand
// reads no column and is NULL (alwaysNull), as folded returns the operands.
// DuckDB makes a NULL of such a comparison, and what stands after the operand
// goes, also a part without a value (ComparisonSimplificationRule, which looks
// at the first operand that reads no column, and at no other): `null <>
// 'zz'::int` is NULL, and `'zz'::int <> null` has no value (measured). The
// executor computes no other operand of either (compare, like).
//
// A column that is NULL in every row is no such operand: it reads a column, and
// `nc <> 'zz'::int` and `nc::varchar like 'zz'::int::varchar` have no value in
// DuckDB (measured), where the executor computes no other operand all the same.
// DuckDB makes a NULL of `nc like 'zz'::int::varchar`, whose nc has the type
// NULL (the function binder, whose NULL of an argument folded does not copy),
// and quern stops there.
func nullFirst(e plan.Expr) bool {
	switch x := e.(type) {
	case *plan.Compare:
		return x.Op != plan.Distinct && x.Op != plan.NotDistinct && foldable(x.Left) && alwaysNull(x.Left)
	case *plan.Like:
		return foldable(x.X) && alwaysNull(x.X)
	}
	return false
}

// withoutValue reports whether e, as folded returns it, has a part that reads no
// column and has no value: one that folded left as the query wrote it.
func withoutValue(e plan.Expr) bool {
	if isConst(e) {
		return false
	}
	if foldable(e) {
		return true
	}
	return slices.ContainsFunc(operands(e), withoutValue)
}

func isConst(e plan.Expr) bool {
	_, ok := e.(*plan.Const)
	return ok
}
