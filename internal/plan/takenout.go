package plan

import (
	"slices"

	"github.com/akira-toriyama/quern/internal/value"
)

// This file says where DuckDB 2.0.1 takes a part out of an OR.
//
// DuckDB writes an OR every side of which has the same part as that part AND
// the OR of what is left (DistributivityRule in
// src/optimizer/rule/distributivity.cpp): `(k and a) or (k and b)` becomes `k
// and (a or b)`, and `k or (k and a)` becomes `k`. A part of a side is a side of
// the AND that the side is, or the side itself. DuckDB does so before it takes a
// condition into a query in FROM, with its other rewrites, from the inside of
// an expression to the outside and again until nothing changes
// (ExpressionRewriter). So it takes a part out of an OR that the query writes,
// and out of one that it made of a NOT (Not.Split), before a NOT around that OR
// is written into it.
//
// The value of the condition stays the same. What changes is what a filter
// computes for a row, and so where a part that fails stops the query:
//
//   - An OR below the top of a condition computes the part first, for each row
//     that reaches the OR: `id = 7 or not ((s = 'p' or p > 100) and (id = 1 or
//     p > 100))` computes `p <= 100` also in a row with the s 'p' and the id 1,
//     which neither side of the OR that is written would compute p for. Shared
//     finds such parts.
//   - An OR that is a filter of its own becomes two filters, the part and what
//     is left, as the sides of an AND that is written there are. Nothing has to
//     be known of it.
//   - The NOT of an OR out of which DuckDB took a part is no AND of filters:
//     `not ((k and a) or (k and b))` is `not k or (not a and not b)`, one filter
//     that tests its parts in that order, and not the two filters `not k or not
//     a` and `not k or not b`, of which each could drop a row before the other
//     fails in it. OneFilter says where that is so.
//
// DuckDB keeps the parts that it takes out in a set without an order, so the
// order in which it tests two of them is not known: of forty ORs that differ in
// one number, it tested `p <= 100` before `id <> N` in fifteen and after it in
// twenty-five (measured). What reads this file computes each of them.
//
// Two parts are the same to DuckDB after its other rewrites. Measured: a
// constant under a conversion is its value (`p > '100'::int` is `p > 100`), a
// conversion to the type that the value has is left out, the NOT of a
// comparison is the opposite comparison, `not like` is the NOT of `like`, the
// sides of an AND or an OR count in any order, and the case of a name does not.
// Not the same are `p > 100` and `100 < p`, `p = 1` and `p in (1)`, two IN with
// the entries in another order, and `x is not null` and `not (x is null)`.
// Alike says yes to those that are the same, and to a little more, as to the
// last pair. That is the safe side: a part that is taken for shared where
// DuckDB does not share it is computed in more rows, and stops a query that
// DuckDB answers. It never makes quern answer where DuckDB stops.
//
// Alike does not follow the rest of those rewrites, which is no short list:
// `(p > 100) = true`, `p::bigint > 100`, `p > 1e2`, `coalesce(p) > 100` and
// `try_cast(p as integer) > 100` are `p > 100` to DuckDB, a LIKE without a
// wildcard is `=`, and `p is not distinct from null` is `p is null` (all
// measured). Sides that write one part in two such ways share nothing here, and
// quern answers where DuckDB stops (D-029 in docs/duckdb-differences.md).
//
// DuckDB looks for the part once, where the rewriter comes to the OR from
// below, and again where the OR or something around it has changed. A side that
// reads no column and is FALSE is taken out of the OR without a word to the
// rewriter (ConjunctionSimplificationRule), after DistributivityRule has found
// no part in the three sides. So of `not (a or b or 1 = 2)`, whose NOT is
// written into the OR next, DuckDB takes no part out (measured), and of the
// same OR below an AND it does, once a rule above has changed something. What
// reads this file looks at the sides that are left either way, and stops in
// the first form where DuckDB answers (D-029).

// Run returns the sides of the AND or the OR e as DuckDB has them: the sides of
// the run of ANDs or of ORs at the top of e, in their order. An AND or an OR
// that a NOT became is one side of it (Logic.Apart).
func Run(e *Logic) []Expr { return RunOf(e, nil) }

// RunOf is Run, but an AND or an OR for which whole is true is one side too.
func RunOf(e *Logic, whole func(*Logic) bool) []Expr {
	var out []Expr
	var add func(side Expr)
	add = func(side Expr) {
		// The tree of a long run is as deep to the left as the run is long.
		var rights []Expr
		for {
			l, ok := side.(*Logic)
			if !ok || l.Op != e.Op || l.Apart || whole != nil && whole(l) {
				break
			}
			rights = append(rights, l.Right)
			side = l.Left
		}
		out = append(out, side)
		for _, right := range slices.Backward(rights) {
			add(right)
		}
	}
	add(e.Left)
	add(e.Right)
	return out
}

// Shared returns the entries of the first list that every other list has too
// (Alike), in their order. Each list has the parts of one side of an OR.
func Shared(lists [][]Expr) []Expr {
	var out []Expr
	for _, x := range lists[0] {
		if !slices.ContainsFunc(lists[1:], func(list []Expr) bool { return !has(list, x) }) {
			out = append(out, x)
		}
	}
	return out
}

// has reports whether list has an entry that is x to DuckDB (Alike).
func has(list []Expr, x Expr) bool {
	return slices.ContainsFunc(list, func(y Expr) bool { return Alike(x, y) })
}

// OneFilter reports whether e is an AND that DuckDB made of the NOT of an OR
// (Logic.Apart) out of which it had taken a part. DuckDB then has one filter, `k
// or (a and b)`, where Split has the AND of `k or a` and `k or b`: the sides of
// e are no filters of their own, and e tests them in their order.
//
// It is none where a side of e has nothing but such parts. The OR was then
// `k or (k and a)`, of which DuckDB kept `k` alone: what is left of the other
// sides is never computed, which the sides of e as filters of their own say
// too, in a row that `not k` drops.
func OneFilter(e Expr) bool {
	and, ok := e.(*Logic)
	if !ok || and.Op != And || !and.Apart {
		return false
	}
	sides := Run(and)
	lists := make([][]Expr, len(sides))
	for i, side := range sides {
		lists[i] = []Expr{side}
		if or, ok := side.(*Logic); ok && or.Op == Or {
			lists[i] = Run(or)
		}
	}
	shared := Shared(lists)
	if len(shared) == 0 {
		return false
	}
	return !slices.ContainsFunc(lists, func(list []Expr) bool {
		return !slices.ContainsFunc(list, func(x Expr) bool { return !has(shared, x) })
	})
}

// Alike reports whether DuckDB may take x and y for the same expression, where
// it looks for a part that every side of an OR has: the two are built of the
// same operators and functions over the same columns and constants, after what
// DuckDB rewrites before it compares them (see the top of this file). Where the
// plan does not tell, as for a constant under a conversion, it says yes.
func Alike(x, y Expr) bool {
	x, notX := positive(x)
	y, notY := positive(y)
	if notX != notY {
		return false
	}
	if free(x) && free(y) {
		a, isConst := x.(*Const)
		b, both := y.(*Const)
		if !isConst || !both {
			// One is under a conversion or a function, whose value only the
			// executor has.
			return true
		}
		return a.Value.Kind() == b.Value.Kind() && value.Compare(a.Value, b.Value) == 0
	}
	// A bound that a slice leaves out and an ESCAPE that a LIKE leaves out are nil.
	same := func(x, y Expr) bool { return x == nil && y == nil || x != nil && y != nil && Alike(x, y) }
	switch x := x.(type) {
	case *Column:
		y, ok := y.(*Column)
		return ok && x.Index == y.Index
	case *Param:
		y, ok := y.(*Param)
		return ok && x.Up == y.Up && x.Place == y.Place
	case *Field:
		y, ok := y.(*Field)
		return ok && x.Index == y.Index && value.EqualName(x.Name, y.Name) && same(x.X, y.X)
	case *Element:
		y, ok := y.(*Element)
		return ok && same(x.X, y.X) && same(x.Index, y.Index)
	case *Slice:
		y, ok := y.(*Slice)
		return ok && same(x.X, y.X) && same(x.Begin, y.Begin) && same(x.End, y.End)
	case *Cast:
		y, ok := y.(*Cast)
		return ok && x.Try == y.Try && x.To.Equal(y.To) && same(x.X, y.X)
	case *Compare:
		y, ok := y.(*Compare)
		return ok && sameOp(x.Op, y.Op) && same(x.Left, y.Left) && same(x.Right, y.Right)
	case *Logic:
		y, ok := y.(*Logic)
		if !ok || x.Op != y.Op {
			return false
		}
		xs, ys := Run(x), Run(y)
		return len(xs) == len(ys) && !slices.ContainsFunc(xs, func(side Expr) bool { return !has(ys, side) }) &&
			!slices.ContainsFunc(ys, func(side Expr) bool { return !has(xs, side) })
	case *IsNull:
		y, ok := y.(*IsNull)
		return ok && same(x.X, y.X)
	case *IsBool:
		y, ok := y.(*IsBool)
		return ok && x.Value == y.Value && same(x.X, y.X)
	case *In:
		y, ok := y.(*In)
		return ok && same(x.X, y.X) && slices.EqualFunc(x.List, y.List, same)
	case *EqualsAny:
		y, ok := y.(*EqualsAny)
		return ok && same(x.X, y.X) && same(x.List, y.List)
	case *Like:
		y, ok := y.(*Like)
		return ok && x.IgnoreCase == y.IgnoreCase && same(x.X, y.X) && same(x.Pattern, y.Pattern) && same(x.Escape, y.Escape)
	case *Call:
		// A function has one Func for each of its names (fn.Func).
		y, ok := y.(*Call)
		return ok && x.Func == y.Func && slices.EqualFunc(x.Args, y.Args, same)
	case *Lambda:
		y, ok := y.(*Lambda)
		return ok && same(x.Body, y.Body)
	case *Subquery:
		return Expr(x) == y
	}
	return false
}

// positive returns what e is the NOT of, or e itself, without the conversions
// to the type that their value has, and whether e is its NOT: below an odd
// number of NOTs, each of which is a NOT around it, the NOT in `is not null`,
// `not in`, `not like` and `is not true`, or the one in a comparison that is
// the opposite of another (positiveOp). Two NOTs count as none: DuckDB keeps
// them where they are not around a comparison, which Alike does not tell apart.
func positive(e Expr) (of Expr, not bool) {
	for {
		switch x := e.(type) {
		case *Not:
			e, not = x.X, !not
			continue
		case *Cast:
			if !x.Try && x.To.Equal(x.X.Type()) {
				e = x.X
				continue
			}
		case *Compare:
			_, opposite := positiveOp(x.Op)
			not = not != opposite
		case *IsNull:
			not = not != x.Negated
		case *IsBool:
			not = not != x.Negated
		case *In:
			not = not != x.Negated
		case *Like:
			not = not != x.Negated
		}
		return e, not
	}
}

// positiveOp returns the comparison that op is, or that it is the opposite of:
// `<>` is the opposite of `=`, `>=` of `<`, `<=` of `>`, and IS DISTINCT FROM of
// IS NOT DISTINCT FROM. DuckDB writes the NOT of a comparison as its opposite.
func positiveOp(op CompareOp) (of CompareOp, opposite bool) {
	switch op {
	case Ne:
		return Eq, true
	case Ge:
		return Lt, true
	case Le:
		return Gt, true
	case Distinct:
		return NotDistinct, true
	}
	return op, false
}

// sameOp reports whether a and b are the same comparison or opposites (positiveOp).
func sameOp(a, b CompareOp) bool {
	a, _ = positiveOp(a)
	b, _ = positiveOp(b)
	return a == b
}

// free reports whether e is a constant, also one under conversions or in a
// function of constants: DuckDB has its value before it compares two parts.
func free(e Expr) bool {
	switch e := e.(type) {
	case *Const:
		return true
	case *Cast:
		return free(e.X)
	case *Call:
		return !slices.ContainsFunc(e.Args, func(arg Expr) bool { return !free(arg) })
	}
	return false
}
