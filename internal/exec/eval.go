package exec

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// evaluator computes an expression for one row. Its error is a *diag.Error with
// the span of the expression that failed. A run has one goroutine, and an
// evaluator may keep state between rows.
type evaluator func(row []value.Value) (value.Value, error)

// compiler turns the expressions over one operator's input into evaluators.
type compiler struct {
	run *run
	// width is the number of columns of a row.
	width int
	// notFirst says that the expression is in a side of an AND or OR that is not
	// its first one, in an argument of COALESCE that is not its first one, or
	// below one of these. DuckDB leaves an IN there as it is
	// (InClauseRewriter::VisitExpression in src/optimizer/in_clause_rewriter.cpp).
	// The sides of an AND at the top of a condition are each a filter of their
	// own, and none of them is such a side.
	notFirst bool
	// pending are the queries inside the expression being compiled, which its
	// evaluator computes first (subquery.go), or nil outside such an expression.
	pending *pending
	// ordered says that the condition is the part of HAVING that is tested for a
	// group. An AND there stops at the first side that is not true, in the order
	// that the binder gave the sides (bind's having), as in DuckDB: an error in a
	// side after it does not count, and one in a side before it does.
	ordered bool
	// asWritten says that the condition is in a side of a filter with a part
	// that reads no column and has no value. A NOT there is computed as the
	// query writes it, and not as what DuckDB makes of it (part).
	asWritten bool
	// made says that the condition is what DuckDB makes of a NOT (plan.Not,
	// Split). An AND in it below a side of a filter is in that one filter, and
	// DuckDB tests its sides from the left there: an error in a side counts
	// where the sides before it keep the row (part).
	made bool
	// frames are the lambdas around the expression being compiled, the innermost
	// last (each).
	frames []*frame
}

// frame is what a lambda is being computed for: an element of a list, and its
// place there, which counts from 1.
type frame struct{ elem, place value.Value }

func (r *run) compiler(input plan.Node) compiler {
	return compiler{run: r, width: len(input.Columns())}
}

// compile returns the evaluator of e. What depends on no row is computed once,
// when the first row needs it: a constant that does not convert is an error only
// then.
func (c compiler) compile(e plan.Expr) (evaluator, error) {
	if c.pending == nil && hasSubquery(e) {
		return c.eagerly(e, compiler.compile)
	}
	switch e := e.(type) {
	case *plan.Column:
		if e.Index < 0 || e.Index >= c.width {
			return nil, diag.Errorf(diag.Internal, "column %q is bound to position %d of a row with %d values", e.Name, e.Index, c.width)
		}
		at := e.Index
		return func(row []value.Value) (value.Value, error) { return row[at], nil }, nil
	case *plan.Const:
		return func([]value.Value) (value.Value, error) { return e.Value, nil }, nil
	case *plan.Field:
		return c.field(e)
	case *plan.Element:
		return c.element(e)
	case *plan.Slice:
		return c.slice(e)
	case *plan.Cast:
		return c.cast(e)
	case *plan.Compare:
		return c.compare(e)
	case *plan.Logic:
		return c.reduced(c.reduce(e))
	case *plan.Not:
		return c.map1(e.X, value.Not)
	case *plan.IsNull:
		return c.map1(e.X, func(v value.Value) value.Value { return value.Boolean(v.IsNull() != e.Negated) })
	case *plan.IsBool:
		return c.map1(e.X, func(v value.Value) value.Value {
			return value.Boolean((!v.IsNull() && v.Bool() == e.Value) != e.Negated)
		})
	case *plan.In:
		return c.in(e, false)
	case *plan.EqualsAny:
		return c.equalsAny(e)
	case *plan.Like:
		return c.like(e)
	case *plan.Call:
		return c.call(e)
	case *plan.Subquery:
		return c.subquery(e)
	case *plan.Param:
		if e.Up < 0 || e.Up >= len(c.frames) {
			return nil, diag.Errorf(diag.Internal, "the parameter %q is bound to lambda %d of %d", e.Name, e.Up, len(c.frames))
		}
		of := c.frames[len(c.frames)-1-e.Up]
		if e.Place {
			return func([]value.Value) (value.Value, error) { return of.place, nil }, nil
		}
		return func([]value.Value) (value.Value, error) { return of.elem, nil }, nil
	case *plan.Lambda:
		return nil, diag.Errorf(diag.Internal, "the plan holds a lambda outside the call that computes it")
	default:
		return nil, diag.Errorf(diag.Internal, "the plan holds an expression this build does not know: %T", e)
	}
}

// compileAll compiles each of es.
func (c compiler) compileAll(es ...plan.Expr) ([]evaluator, error) {
	out := make([]evaluator, len(es))
	for i, e := range es {
		var err error
		if out[i], err = c.compile(e); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// map1 is an expression over one value that cannot fail.
func (c compiler) map1(x plan.Expr, f func(value.Value) value.Value) (evaluator, error) {
	arg, err := c.compile(x)
	if err != nil {
		return nil, err
	}
	return func(row []value.Value) (value.Value, error) {
		v, err := arg(row)
		if err != nil {
			return value.Null, err
		}
		return f(v), nil
	}, nil
}

// map2 is an expression over two values that cannot fail. Both are computed,
// also when the first decides the result: so does DuckDB, and an error in the
// second is then the same in both.
func map2(x, y evaluator, f func(x, y value.Value) value.Value) evaluator {
	return func(row []value.Value) (value.Value, error) {
		a, err := x(row)
		if err != nil {
			return value.Null, err
		}
		b, err := y(row)
		if err != nil {
			return value.Null, err
		}
		return f(a, b), nil
	}
}

// constant reports whether e has the same value for every row. A Call does not
// count: the table of functions does not say whether two calls agree.
func constant(e plan.Expr) bool {
	switch e := e.(type) {
	case *plan.Const:
		return true
	case *plan.Cast:
		return constant(e.X)
	}
	return false
}

// foldable reports whether e reads no column, which makes it a constant for
// DuckDB. A call is one too: quern has no function that DuckDB calls volatile.
// An = ANY is not one, because DuckDB runs it as a subquery.
func foldable(e plan.Expr) bool {
	return readsOnly(e, func(*plan.Column) bool { return false })
}

// readsOnly reports whether e reads no column but those for which ok is true,
// as foldable does for none. It is false for an = ANY, a query inside an
// expression and a lambda, which DuckDB does not compute as it computes the
// rest of e.
func readsOnly(e plan.Expr, ok func(*plan.Column) bool) bool {
	return readsOnlyIn(e, ok, false)
}

// readsOnlyIn is readsOnly, which with lambdas looks into a lambda too: the
// expression of a lambda reads the row that its call reads, and its parameters
// are no columns.
func readsOnlyIn(e plan.Expr, ok func(*plan.Column) bool, lambdas bool) bool {
	all := func(es ...plan.Expr) bool {
		return !slices.ContainsFunc(es, func(e plan.Expr) bool { return !readsOnlyIn(e, ok, lambdas) })
	}
	switch e := e.(type) {
	case *plan.Lambda:
		return lambdas && all(e.Body)
	case *plan.Param:
		return lambdas
	case *plan.Column:
		return ok(e)
	case *plan.Const:
		return true
	case *plan.Field:
		return all(e.X)
	case *plan.Element:
		return all(e.X, e.Index)
	case *plan.Slice:
		return all(e.X) && (e.Begin == nil || all(e.Begin)) && (e.End == nil || all(e.End))
	case *plan.Cast:
		return all(e.X)
	case *plan.Compare:
		return all(e.Left, e.Right)
	case *plan.Logic:
		return all(e.Left, e.Right)
	case *plan.Not:
		return all(e.X)
	case *plan.IsNull:
		return all(e.X)
	case *plan.IsBool:
		return all(e.X)
	case *plan.In:
		return all(e.X) && all(e.List...)
	case *plan.Like:
		return all(e.X, e.Pattern) && (e.Escape == nil || all(e.Escape))
	case *plan.Call:
		return all(e.Args...)
	}
	return false
}

// once keeps what a constant expression gives the first time, an error included.
func (c compiler) once(eval evaluator) evaluator {
	var done bool
	var v value.Value
	var err error
	return func(row []value.Value) (value.Value, error) {
		if !done {
			v, err = eval(row)
			done = true
			if err != nil {
				c.run.ofQuery = append(c.run.ofQuery, err)
			}
		}
		return v, err
	}
}

// null is the evaluator of a value that is NULL for every row.
func null([]value.Value) (value.Value, error) { return value.Null, nil }

// alwaysNull reports whether DuckDB knows before it reads a row that e is NULL:
// e has the type NULL, as a column that is null in every row has, or is a NULL
// that the plan holds as a constant, or is a cast of such a value. The binder
// makes a constant of a written NULL and of a place in a column that is null in
// every row (nc.owner, nc[1]), and gives it the type of the other operand.
//
// DuckDB computes the operands of a comparison, of LIKE and of a function from
// the left, and stops at one that is NULL in this way: the result is NULL, and
// what stands after the operand is not computed, so it cannot fail. An operand
// before it is computed, and its error shows. DuckDB goes further for a NULL
// constant after an operand that reads a column: it takes the comparison out,
// where quern stops at `x::date = nc.owner` (D-038).
func alwaysNull(e plan.Expr) bool {
	if e.Type().Kind == value.KindNull {
		return true
	}
	switch e := e.(type) {
	case *plan.Const:
		return e.Value.IsNull()
	case *plan.Cast:
		return alwaysNull(e.X)
	}
	return false
}

// reduce returns e without the sides of AND and OR that DuckDB takes out before
// it runs the query (ConjunctionSimplificationRule in
// src/optimizer/rule/conjunction_simplification.cpp), or e itself if it has none.
// A side that reads no column and has a value is such a side:
//
//   - TRUE in an OR and FALSE in an AND are the result, whatever the other side
//     is. The other side is not computed, so it cannot fail.
//   - FALSE in an OR and TRUE in an AND change nothing, and the other side is
//     left. That side then stands where the AND or the OR stood, which decides
//     whether an IN in it stops early (lazyIn).
//
// A side that is NULL or that fails stays, and so does a side that reads a
// column, also if it is the same for every row.
//
// The NOT of an AND or an OR that is TRUE or FALSE in this way is the other of
// the two, and a side as any other that reads no column: DuckDB has the answer
// of the AND or the OR before it looks at the NOT.
func (c compiler) reduce(e plan.Expr) plan.Expr {
	e, _ = c.reducing(e)
	return e
}

// reducing is reduce, and reports whether what it returns reads no column
// (foldable). An AND or an OR reads none where neither of its sides does, so a
// run of ANDs is looked through once, and not once more for each AND in it,
// which would take time in the square of its length.
func (c compiler) reducing(e plan.Expr) (plan.Expr, bool) {
	logic, ok := e.(*plan.Logic)
	if !ok {
		if not, isNot := e.(*plan.Not); isNot {
			// `not (id = 2 or 1 = 1)` is FALSE, and no side of an OR around it.
			if x, _ := c.reducing(not.X); x != not.X {
				if known, isConst := x.(*plan.Const); isConst && known.Value.Kind() == value.KindBoolean {
					return &plan.Const{Span: not.Span, Value: value.Not(known.Value), Typ: value.BooleanType}, true
				}
			}
		}
		return e, foldable(e)
	}
	left, leftFolds := c.reducing(logic.Left)
	right, rightFolds := c.reducing(logic.Right)
	for _, sides := range []struct {
		side, other       plan.Expr
		folds, otherFolds bool
	}{{left, right, leftFolds, rightFolds}, {right, left, rightFolds, leftFolds}} {
		if !sides.folds {
			continue
		}
		v, ok := c.foldKnown(sides.side)
		if !ok || v.Kind() != value.KindBoolean {
			continue
		}
		if v.Bool() == (logic.Op == plan.Or) {
			return &plan.Const{Span: logic.Span, Value: v, Typ: value.BooleanType}, true
		}
		if other, ok := sides.other.(*plan.Logic); ok && logic.Apart && !other.Apart {
			// What a NOT became stays one side of what is around it.
			apart := *other
			apart.Apart = true
			return &apart, sides.otherFolds
		}
		return sides.other, sides.otherFolds
	}
	folds := leftFolds && rightFolds
	if left == logic.Left && right == logic.Right {
		return e, folds
	}
	return &plan.Logic{Span: logic.Span, Op: logic.Op, Left: left, Right: right, Made: logic.Made, Apart: logic.Apart}, folds
}

// folded is the value of an expression that reads no column, if it has one.
type folded struct {
	v  value.Value
	ok bool
}

// fold returns the value of e, which reduce returned, if e reads no column and
// has a value. Its error is not one of the run: the query fails with it only if a
// row needs e.
//
// An IN in e computes every entry (notFirst), wherever e stands: DuckDB folds
// before it writes any IN as comparisons.
//
// The run keeps the answer. An AND or an OR below another expression, as in
// `null or not (null or not (…))`, is folded as a side and reduced again where
// its value is wanted, and would take twice as long with each such level.
func (c compiler) fold(e plan.Expr) (value.Value, bool) {
	if !foldable(e) {
		return value.Null, false
	}
	return c.foldKnown(e)
}

// foldKnown is fold of an e that is known to read no column (foldable).
func (c compiler) foldKnown(e plan.Expr) (value.Value, bool) {
	if was, ok := c.run.folds[e]; ok {
		return was.v, was.ok
	}
	if c.run.folds == nil {
		c.run.folds = map[plan.Expr]folded{}
	}
	scratch := *c.run
	scratch.ofQuery = nil
	var is folded
	if eval, err := (compiler{run: &scratch, width: c.width, notFirst: true}).reduced(e); err == nil {
		is.v, err = eval(nil)
		is.ok = err == nil
	}
	c.run.folds[e] = is
	return is.v, is.ok
}

func (c compiler) field(e *plan.Field) (evaluator, error) {
	switch t := e.X.Type(); {
	case t.Kind == value.KindJSON:
		return c.map1(e.X, func(v value.Value) value.Value {
			if v.IsNull() {
				return value.Null
			}
			return value.JSONField(v.Str(), e.Name)
		})
	case t.Kind == value.KindNull, t.NoKeys():
		// An object that has no key in any row, or a place in one.
		return c.map1(e.X, func(value.Value) value.Value { return value.Null })
	}
	return c.map1(e.X, func(v value.Value) value.Value {
		if v.IsNull() {
			return value.Null
		}
		return v.Elems()[e.Index]
	})
}

func (c compiler) element(e *plan.Element) (evaluator, error) {
	args, err := c.compileAll(e.X, e.Index)
	if err != nil {
		return nil, err
	}
	var pick func(x, at value.Value) value.Value
	switch kind := e.X.Type().Kind; kind {
	case value.KindList:
		pick = func(x, at value.Value) value.Value {
			elems, n := x.Elems(), at.Int64()
			if n < 0 {
				n += int64(len(elems)) + 1
			}
			if n < 1 || n > int64(len(elems)) {
				return value.Null
			}
			return elems[n-1]
		}
	case value.KindMap:
		pick = func(x, at value.Value) value.Value {
			for entries := x.Elems(); len(entries) > 1; entries = entries[2:] {
				if value.Compare(entries[0], at) == 0 {
					return entries[1]
				}
			}
			return value.Null
		}
	case value.KindVarchar:
		return c.textElement(e, args[0], args[1]), nil
	case value.KindJSON:
		pick = func(x, at value.Value) value.Value {
			if at.Kind() == value.KindVarchar {
				return value.JSONField(x.Str(), at.Str())
			}
			return value.JSONElement(x.Str(), at.Int64())
		}
	case value.KindNull:
		pick = func(value.Value, value.Value) value.Value { return value.Null }
	default:
		return nil, diag.Errorf(diag.Internal, "the plan takes an element of a %s", e.X.Type())
	}
	return map2(args[0], args[1], func(x, at value.Value) value.Value {
		if x.IsNull() || at.IsNull() {
			return value.Null
		}
		return pick(x, at)
	}), nil
}

// slice is a part of a list or of a text (plan.Slice). DuckDB counts as
// list_slice does: a bound of 0 is the place before the first element, a negative
// one counts from the end, and the part is empty if it ends before it begins.
func (c compiler) slice(e *plan.Slice) (evaluator, error) {
	x, err := c.compile(e.X)
	if err != nil {
		return nil, err
	}
	bound := func(b plan.Expr) (evaluator, error) {
		if b == nil {
			return nil, nil
		}
		return c.compile(b)
	}
	begin, err := bound(e.Begin)
	if err != nil {
		return nil, err
	}
	end, err := bound(e.End)
	if err != nil {
		return nil, err
	}
	text := e.Typ.Kind == value.KindVarchar
	return func(row []value.Value) (value.Value, error) {
		v, err := x(row)
		if err != nil || v.IsNull() {
			return value.Null, err
		}
		var runes []rune
		var elems []value.Value
		n := int64(0)
		if text {
			runes = []rune(v.Str())
			n = int64(len(runes))
		} else {
			elems = v.Elems()
			n = int64(len(elems))
		}
		from, to := int64(1), n
		for _, b := range [...]struct {
			eval evaluator
			at   *int64
		}{{begin, &from}, {end, &to}} {
			if b.eval == nil {
				continue
			}
			w, err := b.eval(row)
			if err != nil || w.IsNull() {
				return value.Null, err
			}
			if *b.at = w.Int64(); *b.at < 0 {
				*b.at += n + 1
			}
		}
		from, to = max(from, 1), min(to, n)
		if to < from {
			from, to = 1, 0
		}
		if text {
			return value.Varchar(string(runes[from-1 : to])), nil
		}
		return value.List(elems[from-1 : to : to]), nil
	}, nil
}

// The places [n] of a character that DuckDB reads in a text. It computes
// `x[n]` of a text as substring(x, n, 1) (StringExtractBind), which stops at a
// place outside these, in each row with a text, also where the text has no
// character there (measured): `g[4294967296]` over "abc". A list has no such
// bound: `tags[4294967296]` is NULL.
const (
	firstCharacter = -1 << 32
	lastCharacter  = 1<<32 - 1
)

// textElement is the character [n] of a text (plan.Element). A row whose text or
// place is NULL gives NULL, and stops nowhere, as in DuckDB.
func (c compiler) textElement(e *plan.Element, x, at evaluator) evaluator {
	eval := func(row []value.Value) (value.Value, error) {
		s, err := x(row)
		if err != nil {
			return value.Null, err
		}
		n, err := at(row)
		if err != nil || s.IsNull() || n.IsNull() {
			return value.Null, err
		}
		if n.Int64() < firstCharacter || n.Int64() > lastCharacter {
			return value.Null, c.pastText(e, n.Int64())
		}
		return value.Varchar(character(s.Str(), n.Int64())), nil
	}
	if constant(e.X) {
		// Of the query, and not of a row: 'abc'[4294967296].
		return c.once(eval)
	}
	return eval
}

// pastText is the error of the character [n] of a text at a place that DuckDB
// does not read (firstCharacter, lastCharacter). The hint reads the nearest place
// that it does, which no text reaches either: it gives "" where the query stopped.
func (c compiler) pastText(e *plan.Element, n int64) error {
	nearest := int64(lastCharacter)
	if n < 0 {
		nearest = firstCharacter
	}
	of := c.text(e.Span)
	if of == "" {
		of = "the place [" + strconv.FormatInt(n, 10) + "]"
	}
	de := diag.Errorf(diag.Conversion, "%s is out of range: a place [n] in a text is from [%d] to [%d], and [-1] is the last character", of, int64(firstCharacter), int64(lastCharacter))
	at := e.Index.Pos()
	if c.text(at) == "" {
		return de
	}
	return de.At(at).WithHint(c.spliced(diag.Span{Offset: 0, Length: len(c.run.query.SQL)}, []edit{{at, strconv.FormatInt(nearest, 10)}}))
}

// character returns character n of s, counting from 1, or from the end when n is
// negative, and "" when there is none.
func character(s string, n int64) string {
	if n < 0 {
		n += int64(utf8.RuneCountInString(s)) + 1
	}
	for at := range s {
		if n--; n == 0 {
			_, size := utf8.DecodeRuneInString(s[at:])
			return s[at : at+size]
		}
	}
	return ""
}

func (c compiler) cast(e *plan.Cast) (evaluator, error) {
	arg, err := c.compile(e.X)
	if err != nil {
		return nil, err
	}
	from, zone := e.X.Type(), c.run.zone
	eval := func(row []value.Value) (value.Value, error) {
		v, err := arg(row)
		if err != nil {
			return value.Null, err
		}
		// A null of the input has a source too.
		if e.AsWritten && !v.IsNull() {
			if text, ok := v.Source(); ok {
				return value.Varchar(text), nil
			}
		}
		out, err := value.Cast(v, from, e.To, zone)
		if err == nil || e.Try && failsForTheValue(err, from, e.To) {
			return out, nil
		}
		de := located(err, e.Span)
		if de.Kind != diag.Conversion {
			return value.Null, de
		}
		of := c.text(c.at(e.X))
		tried := "try_cast(" + of + " as " + strings.ToLower(e.To.String()) + ")"
		switch {
		case of == "":
		case !e.Implicit:
			if !c.literal(e.X) {
				de.Message = "in " + of + ", " + de.Message
			}
			de.Message += otherForm(from, e.To, of, v)
			de.Hint = c.everyCast(e, tried)
		case c.literal(e.X):
			// The query has a text where the values beside it ask for another type.
			de.Message += ", the type that the query needs there"
			de.Hint = e.Hint
		default:
			de.Message = "in " + of + ", " + de.Message + ", the type that the query needs there"
			if named(e.To) {
				de.Hint = c.everyCast(e, tried)
			}
		}
		return value.Null, de
	}
	if constant(e.X) {
		eval = c.once(eval)
	}
	return eval, nil
}

// everyCast returns the query with tried in place of e, and of every other cast
// that converts the same value to the same type in the same way, written or not
// (sameOperand): one over the same expression of the same row, however the query
// writes it and names its columns (`upper(v)::int` and `UPPER(stdin.v)::int`, or
// `s.k::int` and `k::int` for a column that a query in FROM computes), also in
// the list or the lambda of a call with a lambda. The value that stops one of
// them stops the next, so a query with only the first one corrected would stop
// again. Each other cast keeps its own name of the column. It is "" when the
// query has no such text.
//
// Above the groups, the query writes what it groups by and its aggregates once
// more, and the plan reads their values there (bind's grouping): `t::int` in
// `select t::int as k … group by t::int` is no cast, but the column of the group.
// Such an expression takes the new text of its group or aggregate, or it would
// no longer be written as one, and the query of the hint would not bind.
func (c compiler) everyCast(e *plan.Cast, tried string) string {
	text := c.text(e.Span)
	if text == "" {
		return ""
	}
	g := c.castsOf()
	edits := []edit{{e.Span, tried}}
	at := slices.IndexFunc(g.casts, func(s castAt) bool { return s.cast == e })
	for _, s := range g.casts {
		cast := s.cast
		if at < 0 || cast.Implicit != e.Implicit || cast.Try || cast.To.String() != e.To.String() || overlaps(edits, cast.Span) {
			continue
		}
		name := c.text(c.at(cast.X))
		if name != "" && c.sameOperand(g, e.X, g.casts[at].where, cast.X, s.where) {
			edits = append(edits, edit{cast.Span, "try_cast(" + name + " as " + strings.ToLower(cast.To.String()) + ")"})
		}
	}
	if g.agg != nil {
		edits = c.regrouped(edits, g.agg, g.refs)
	}
	return c.spliced(diag.Span{Offset: 0, Length: len(c.run.query.SQL)}, edits)
}

// sameOperand reports whether x, an operand of an expression at a, and y, one
// of an expression at b, hold the same value in each row (sameValue), so that
// the value that stops one stops the other. x has a text in the query.
func (c compiler) sameOperand(g hintable, x plan.Expr, a where, y plan.Expr, b where) bool {
	return c.text(c.at(x)) != "" && c.sameValue(g, x, a, y, b)
}

// hintable are the expressions of a query that a hint can change, as castsOf finds
// them.
type hintable struct {
	casts []castAt
	// strptimes are the calls of strptime.
	strptimes []callAt
	// agg is the Aggregate of a query that groups, and refs are the columns that
	// read its rows: the groups and the aggregates that the query wrote above it.
	agg  *plan.Aggregate
	refs []*plan.Column
	// calls has the call that each lambda is an argument of.
	calls map[*plan.Lambda]*plan.Call
}

// oneList reports whether the lambdas x and y are computed for the same
// elements: they are one lambda, or two of one call, which are the condition and
// the value of a list comprehension that computes both for every element
// (fn.Comprehension).
func (h hintable) oneList(x, y *plan.Lambda) bool {
	return x == y || h.calls[x] != nil && h.calls[x] == h.calls[y]
}

// group returns the expression of the group that x reads, where x is a column
// of a group over a row of the Aggregate (at.above): the group over a row of the
// input, which no lambda is around. It is nil for anything else.
func (h hintable) group(x plan.Expr, at where) plan.Expr {
	col, ok := x.(*plan.Column)
	if !ok || !at.above || h.agg == nil || col.Index < 0 || col.Index >= len(h.agg.Groups) {
		return nil
	}
	return h.agg.Groups[col.Index]
}

// castAt is a cast, and where castsOf found it.
type castAt struct {
	cast *plan.Cast
	where
}

// callAt is a call of strptime, and where castsOf found it.
type callAt struct {
	call *plan.Call
	where
}

// where says of an expression that castsOf found whether it reads a row of the
// Aggregate (above) or one of the input, and in the body of which lambdas it
// stands, the outermost first.
type where struct {
	above   bool
	lambdas []*plan.Lambda
}

// in is where the body of the lambda l is, which stands at w.
func (w where) in(l *plan.Lambda) where {
	return where{w.above, append(slices.Clip(w.lambdas), l)}
}

// castsOf returns the casts and the calls of strptime of the query of the run,
// and the columns of the groups above them. A query in FROM is a run of its own,
// unless this query computes its select list, and a query inside an expression
// is left out. Of a call with a lambda, it looks into the lists and into the body
// of the lambda, which reads the row too (plan.Lambda).
func (c compiler) castsOf() hintable {
	out := hintable{calls: map[*plan.Lambda]*plan.Call{}}
	// Everything over the Aggregate reads its rows, if the query has one.
	above := true
	var look func(x plan.Expr, at where)
	look = func(x plan.Expr, at where) {
		switch x := x.(type) {
		case *plan.Cast:
			out.casts = append(out.casts, castAt{x, at})
		case *plan.Call:
			if x.Func.Name == "strptime" {
				out.strptimes = append(out.strptimes, callAt{x, at})
			}
			if x.Impl.Each != nil {
				for _, arg := range x.Args {
					if l, ok := arg.(*plan.Lambda); ok {
						out.calls[l] = x
						look(l.Body, at.in(l))
					} else {
						look(arg, at)
					}
				}
				return
			}
		case *plan.Column:
			if at.above {
				out.refs = append(out.refs, x)
			}
		}
		for _, part := range operands(x) {
			look(part, at)
		}
	}
	top := func(x plan.Expr) { look(x, where{above: above}) }
	for n := c.run.query.Root; n != nil; {
		switch node := n.(type) {
		case *plan.Unnest:
			for _, list := range node.Lists {
				top(list)
			}
			n = node.Input
		case *plan.Filter:
			top(node.Cond)
			if node.Grouped != nil {
				top(node.Grouped)
			}
			n = node.Input
		case *plan.Aggregate:
			out.agg, above = node, false
			for _, group := range node.Groups {
				top(group)
			}
			for _, call := range node.Calls {
				for _, arg := range call.Args {
					top(arg)
				}
				for _, key := range call.OrderBy {
					top(key.Expr)
				}
				if call.Filter != nil {
					top(call.Filter)
				}
			}
			n = node.Input
		case *plan.DistinctRows:
			// The values and the keys are those of the Project and the Sort above.
			n = node.Input
		case *plan.Sort:
			for _, key := range node.Keys {
				top(key.Expr)
			}
			n = node.Input
		case *plan.Project:
			for _, item := range node.Items {
				top(item.Expr)
			}
			n = node.Input
		case *plan.Limit:
			n = node.Input
		default:
			n = nil
		}
	}
	if out.agg == nil {
		for i := range out.casts {
			out.casts[i].above = false
		}
		for i := range out.strptimes {
			out.strptimes[i].above = false
		}
		out.refs = nil
	}
	return out
}

// regrouped returns edits with one more for each column of refs, over a row of
// agg, that the query wrote as a group or an aggregate that the edits change:
// the column takes the new text of the group or the aggregate, so that it stays
// written as that one. A column with the place of a group, as the select list
// has where the query groups by its number or by its alias, is changed there.
func (c compiler) regrouped(edits []edit, agg *plan.Aggregate, refs []*plan.Column) []edit {
	written := make([]diag.Span, 0, len(agg.Groups)+len(agg.Calls))
	for _, group := range agg.Groups {
		// A column of a query in FROM is written as its name (pos).
		written = append(written, c.at(group))
	}
	for _, call := range agg.Calls {
		written = append(written, call.Span)
	}
	casts := len(edits)
	for _, ref := range refs {
		if ref.Index < 0 || ref.Index >= len(written) || c.text(ref.Span) == "" || overlaps(edits, ref.Span) {
			continue
		}
		at := written[ref.Index]
		var inside []edit
		for _, cast := range edits[:casts] {
			if at.Offset <= cast.at.Offset && cast.at.End() <= at.End() {
				inside = append(inside, cast)
			}
		}
		if len(inside) > 0 && c.text(at) != "" {
			edits = append(edits, edit{ref.Span, c.spliced(at, inside)})
		}
	}
	return edits
}

// samePlace reports whether x and y read the same column of a row, or the same
// field in it. A name of a query in FROM is the same as another one for what
// that query computes in the same item of its select list (pos): each name has a
// copy of the item, with the place where the query wrote it. It is the same too
// for another item of that list with the same text, which computes the same
// value: `s.k` and `s.k2` of `(select upper(t) as k, upper(t) as k2 from stdin)
// s`. The same text in the list of another query in FROM can read other columns.
func (c compiler) samePlace(x, y plan.Expr) bool {
	if c.isNamed(x) || c.isNamed(y) {
		if !c.isNamed(x) || !c.isNamed(y) {
			return false
		}
		text := c.text(x.Pos())
		return x.Pos() == y.Pos() || text != "" && text == c.text(y.Pos()) && c.run.depth[x] == c.run.depth[y]
	}
	switch x := x.(type) {
	case *plan.Column:
		y, ok := y.(*plan.Column)
		return ok && x.Index == y.Index && x.Name == y.Name
	case *plan.Field:
		y, ok := y.(*plan.Field)
		return ok && x.Index == y.Index && x.Name == y.Name && c.samePlace(x.X, y.X)
	}
	return false
}

// sameValue reports whether x, at a, and y, at b, hold the same value in each
// row, for a hint that changes each place where the value stops (sameOperand).
// It compares the expressions as the binder has read them, and not their text:
// the same operators and functions (sameNode) over the same columns, constants
// and elements of lists, whatever the space between them, the case of the
// names, and the name that the query gives a column.
//
//   - A column is its place in the row: `t` and `stdin.t`. A query in FROM whose
//     select list this query computes reads the same row, and a name of it
//     stands for its expression there (pos): `s.k` and `s.k2` of `(select
//     upper(t) as k, upper(stdin.t) as k2 from stdin) s`. So the same text in
//     another query can be another value: `t` of `select t::int as a, s.n from
//     (select v as t, t::int as n from stdin) s` is v in the outer query, and t
//     in the one in FROM.
//   - Above the groups, a column of a group is the group (hintable.group), and
//     one of an aggregate is the same only as one of the same aggregate.
//   - A constant is the same literal (sameLiteral), wherever the query writes
//     it: `group by x > 1 or cast('zz' as bigint) > 1 having (x > 1 or cast('zz'
//     as bigint) > 1)`.
//   - A Param is the element of a list, which is the same only in the body of the
//     same lambda, in the bodies of the lambdas of one call (hintable.oneList),
//     or in the bodies of two lambdas that the comparison takes for the same at
//     once: the t of `lambda t: t::int = 1` is no column t, and the x of one
//     lambda is not the x of another.
//
// A conversion that the binder added is a conversion as one that the query
// wrote: the value is the same.
func (c compiler) sameValue(g hintable, x plan.Expr, a where, y plan.Expr, b where) bool {
	// pairs are the lambdas whose bodies the comparison is in on both sides.
	var pairs [][2]*plan.Lambda
	var same func(x plan.Expr, a where, y plan.Expr, b where) bool
	same = func(x plan.Expr, a where, y plan.Expr, b where) bool {
		if group := g.group(x, a); group != nil {
			return same(group, where{}, y, b)
		}
		if group := g.group(y, b); group != nil {
			return same(x, a, group, where{})
		}
		switch x := x.(type) {
		case *plan.Column:
			y, ok := y.(*plan.Column)
			return ok && a.above == b.above && x.Index == y.Index
		case *plan.Const:
			y, ok := y.(*plan.Const)
			return ok && c.sameLiteral(x, y)
		case *plan.Field:
			// The field of a JSON is the key with the very name (plan.Field).
			y, ok := y.(*plan.Field)
			return ok && x.Index == y.Index && x.Name == y.Name && same(x.X, a, y.X, b)
		case *plan.Lambda:
			y, ok := y.(*plan.Lambda)
			if !ok {
				return false
			}
			pairs = append(pairs, [2]*plan.Lambda{x, y})
			defer func() { pairs = pairs[:len(pairs)-1] }()
			return same(x.Body, a.in(x), y.Body, b.in(y))
		case *plan.Param:
			y, ok := y.(*plan.Param)
			if !ok || x.Place != y.Place || x.Up >= len(a.lambdas) || y.Up >= len(b.lambdas) {
				return false
			}
			lx, ly := a.lambdas[len(a.lambdas)-1-x.Up], b.lambdas[len(b.lambdas)-1-y.Up]
			return g.oneList(lx, ly) || slices.Contains(pairs, [2]*plan.Lambda{lx, ly})
		}
		return sameNode(x, y, func(x, y plan.Expr) bool { return same(x, a, y, b) })
	}
	return same(x, a, y, b)
}

// An edit is another text for a part of the query.
type edit struct {
	at   diag.Span
	text string
}

// overlaps reports whether an edit has a part of the span at.
func overlaps(edits []edit, at diag.Span) bool {
	return slices.ContainsFunc(edits, func(e edit) bool { return e.at.Offset < at.End() && at.Offset < e.at.End() })
}

// spliced returns the text at a span with the edits made, which are inside it and
// do not overlap.
func (c compiler) spliced(at diag.Span, edits []edit) string {
	edits = slices.Clone(edits)
	slices.SortStableFunc(edits, func(a, b edit) int { return a.at.Offset - b.at.Offset })
	var b strings.Builder
	from := at.Offset
	for _, e := range edits {
		b.WriteString(c.text(diag.Span{Offset: from, Length: e.at.Offset - from}))
		b.WriteString(e.text)
		from = e.at.End()
	}
	b.WriteString(c.text(diag.Span{Offset: from, Length: at.End() - from}))
	return b.String()
}

// otherForm says how to read a text as a date or a time that is not in the form
// of a cast, and "" for any other conversion. of is the text as the query has it,
// and v the value that the cast did not read: the format of the example has its
// form if one reads it.
func otherForm(from, to value.Type, of string, v value.Value) string {
	if from.Kind != value.KindVarchar {
		return ""
	}
	var lead, format string
	switch to.Kind {
	case value.KindDate:
		lead, format = ". A cast reads YYYY-MM-DD", exampleFormat
	case value.KindTimestamp, value.KindTimestampTZ:
		lead, format = ". A cast reads YYYY-MM-DD hh:mm:ss", exampleFormat+" %H:%M"
	default:
		return ""
	}
	if like, ok := formatLike(slices.Values([]string{v.Str()})); ok {
		format = like
	}
	return lead + ", and strptime reads any other form, as in strptime(" + of + ", '" + format + "')"
}

// named reports whether a query can name the type t in a cast. A type that only a
// comparison makes has no name.
func named(t value.Type) bool {
	switch t.Kind {
	case value.KindNumber, value.KindStringLiteral, value.KindNull, value.KindJSON, value.KindList, value.KindStruct, value.KindMap:
		return false
	}
	return true
}

// failsForTheValue reports whether a cast failed because of the value, which
// TRY_CAST turns into NULL. DuckDB has no conversion from some types to others,
// but for a value of most of them says so only when it meets one.
func failsForTheValue(err error, from, to value.Type) bool {
	de, ok := errors.AsType[*diag.Error](err)
	if !ok {
		return false
	}
	if de.Kind == diag.TypeMismatch {
		_, refused := value.Cast(value.Null, from, to, nil)
		return refused == nil
	}
	return de.Kind == diag.Conversion
}

// located returns err with the span at, unless it has one already.
func located(err error, at diag.Span) *diag.Error {
	de, ok := errors.AsType[*diag.Error](err)
	if !ok {
		return diag.Errorf(diag.Internal, "%v", err).At(at)
	}
	if de.Span != nil {
		return de
	}
	out := *de
	return out.At(at)
}

// text returns the part of the query at a span, and "" when it has no such part.
func (c compiler) text(at diag.Span) string {
	sql := c.run.query.SQL
	if at.Offset < 0 || at.Length <= 0 || at.End() > len(sql) {
		return ""
	}
	return sql[at.Offset:at.End()]
}

// pos returns where the query has e, and whether that is a name that stands for
// it: the name of a column of a query in FROM whose select list this query
// computes (run.names). A notice treats such an expression as that column, which
// is all that the query can write: it speaks of the name, and does not look into
// the expression.
func (c compiler) pos(e plan.Expr) (at diag.Span, named bool) {
	if at, named = c.run.names[e]; named {
		return at, true
	}
	return e.Pos(), false
}

// at is where pos says the query has e.
func (c compiler) at(e plan.Expr) diag.Span {
	at, _ := c.pos(e)
	return at
}

// isNamed reports whether the query has a name for e (pos).
func (c compiler) isNamed(e plan.Expr) bool {
	_, named := c.run.names[e]
	return named
}

// literal reports whether e is a constant that the query wrote where it stands.
// A constant of a query in FROM that the query has a name for is a column to it
// (pos): a message speaks of the name, as it does of any column.
func (c compiler) literal(e plan.Expr) bool {
	switch x := e.(type) {
	case *plan.Const:
		return !c.isNamed(x)
	case *plan.Cast:
		return !c.isNamed(x) && c.literal(x.X)
	}
	return false
}

// everyStrptime returns the query with try_strptime in place of the call of
// strptime e, and of every other one over the same text with the same format
// (sameOperand), for a hint, or "" when the query has no text for it: `strptime(t,
// '%Y')` and `strptime(stdin.t, '%Y')`. The value that stops one of them stops
// the next. Where e is a group or in an aggregate, the query writes it once more
// above the groups, and that text takes the new one too, as in everyCast:
// `select try_strptime(t, '%Y') as d … group by try_strptime(t, '%Y')`.
func (c compiler) everyStrptime(e *plan.Call) string {
	text := c.text(e.Span)
	if text == "" {
		return ""
	}
	g := c.castsOf()
	edits := []edit{{e.Span, "try_" + text}}
	at := slices.IndexFunc(g.strptimes, func(s callAt) bool { return s.call == e })
	for _, s := range g.strptimes {
		call := s.call
		if at < 0 || len(call.Args) != len(e.Args) || overlaps(edits, call.Span) {
			continue
		}
		same := c.text(call.Span) != ""
		for i, arg := range call.Args {
			same = same && c.sameOperand(g, e.Args[i], g.strptimes[at].where, arg, s.where)
		}
		if same {
			edits = append(edits, edit{call.Span, "try_" + c.text(call.Span)})
		}
	}
	if g.agg != nil {
		edits = c.regrouped(edits, g.agg, g.refs)
	}
	return c.spliced(diag.Span{Offset: 0, Length: len(c.run.query.SQL)}, edits)
}

var comparisons = map[plan.CompareOp]func(a, b value.Value) value.Value{
	plan.Eq: value.Eq, plan.Ne: value.Ne, plan.Lt: value.Lt, plan.Le: value.Le, plan.Gt: value.Gt, plan.Ge: value.Ge,
	plan.Distinct: value.Distinct, plan.NotDistinct: value.NotDistinct,
}

func (c compiler) compare(e *plan.Compare) (evaluator, error) {
	op, ok := comparisons[e.Op]
	if !ok {
		return nil, diag.Errorf(diag.Internal, "the plan holds a comparison this build does not know: %d", e.Op)
	}
	sides, err := c.compileAll(e.Left, e.Right)
	if err != nil {
		return nil, err
	}
	if alwaysNull(e.Left) && e.Op != plan.Distinct && e.Op != plan.NotDistinct {
		return null, nil
	}
	if e.Mixed {
		ordering := e.Op == plan.Lt || e.Op == plan.Le || e.Op == plan.Gt || e.Op == plan.Ge
		if sides[0], sides[1], err = c.mixed(e.Left, sides[0], e.Right, sides[1], ordering); err != nil {
			return nil, err
		}
	}
	return map2(sides[0], sides[1], op), nil
}

// mixed brings the two sides of a comparison that is marked Mixed to the type in
// which they compare, as D-013 in docs/duckdb-differences.md says.
func (c compiler) mixed(left plan.Expr, l evaluator, right plan.Expr, r evaluator, ordering bool) (evaluator, evaluator, error) {
	common, err := mixedType(left.Type(), right.Type(), ordering, left.Pos().Cover(right.Pos()))
	if err != nil {
		return nil, nil, err
	}
	return c.converted(left, l, common), c.converted(right, r, common), nil
}

func mixedType(a, b value.Type, ordering bool, at diag.Span) (value.Type, error) {
	common, ok := value.CompareType(a, b, ordering)
	if !ok {
		return common, diag.Errorf(diag.TypeMismatch, "a value of the type %s cannot be compared with one of the type %s: convert one side, for example with ::varchar", a, b).At(at)
	}
	return common, nil
}

// converted returns eval, the evaluator of e, with a conversion to the type to
// after it. An error has the span of e.
func (c compiler) converted(e plan.Expr, eval evaluator, to value.Type) evaluator {
	from, zone := e.Type(), c.run.zone
	out := func(row []value.Value) (value.Value, error) {
		v, err := eval(row)
		if err != nil {
			return value.Null, err
		}
		if v, err = value.Cast(v, from, to, zone); err != nil {
			de := located(err, c.at(e))
			if of := c.text(c.at(e)); de.Kind == diag.Conversion && of != "" && !c.literal(e) {
				de.Message = "in " + of + ", " + de.Message
				if to.Kind == value.KindNumber {
					de.Message += ": try_cast(" + of + " as double) is NULL where the value is no number"
				}
			}
			return value.Null, de
		}
		return v, nil
	}
	if constant(e) {
		return c.once(out)
	}
	return out
}

// reduced compiles what reduce returned, where the value of an AND or an OR is
// wanted. condition has the other way to compute them.
//
// It does not call compile for an AND or an OR in a side: that would reduce the
// side again, and fold calls this for each side that reads no column. A chain of
// such sides that have no value, as in `a or (null or null or …)`, would then
// take twice as long with each side more.
func (c compiler) reduced(e plan.Expr) (evaluator, error) {
	logic, ok := e.(*plan.Logic)
	if !ok {
		return c.compile(e)
	}
	left, err := c.reduced(logic.Left)
	if err != nil {
		return nil, err
	}
	c.notFirst = true
	right, err := c.reduced(logic.Right)
	if err != nil {
		return nil, err
	}
	if logic.Op == plan.Or {
		return map2(left, right, value.Or), nil
	}
	return map2(left, right, value.And), nil
}

// condition compiles the condition of a filter. It differs from compile in the
// AND, OR and IN that decide whether a row passes: there an error counts only if
// it can decide that.
//
//   - A row for which one side of an AND is false or NULL does not pass, and an
//     error in the other side says nothing about it. `where kind = 'port' and v >
//     1` runs although another kind holds texts, whichever side is written first.
//     DuckDB does the same for most queries, but not for all (D-029 in
//     docs/duckdb-differences.md): it gives the simple sides, such as kind =
//     'port', to the scan, and sorts the others by an estimate of their cost and
//     by the time that they took.
//   - An OR stops at the first side that is true, as in DuckDB, which keeps the
//     order of the sides here.
//   - An IN without NOT stops at the first entry that equals X, where DuckDB
//     does (lazyIn).
//   - The NOT of an AND or an OR is the OR or the AND that DuckDB makes of it,
//     where it makes one (plan.Not, Split): `not (a and b)` stops at `not a`
//     where that is true, and each side of `not (a or b)` is a side of an AND,
//     which stops at the first side that is not true below an OR (made).
//     What the NOT was written over is one value there, with every part computed.
//     Not in an OR with a part that reads no column and has no value, as a
//     function of constants that fails: DuckDB leaves such a side above the
//     select list of a query in FROM, and computes there each item that the
//     side reads, in each row. So does quern (bind's withoutValue, which asks
//     folded), and where it has such an item in the side still, it computes the
//     NOT whole, with those that it reads.
func (c compiler) condition(e plan.Expr) (evaluator, error) { return c.part(c.reduce(e), split) }

// place is where a part of a condition stands. It decides whether an IN stops at
// the first entry that equals X (lazyIn).
type place uint8

const (
	// split is the condition itself, or a side of an AND at its top. DuckDB
	// filters by each of those sides on its own.
	split place = iota
	// first is the first side of an AND or OR below that, however deep.
	first
	// later is any other side.
	later
)

// lazyIn reports whether an IN at a place in a condition stops at the first entry
// that equals X, so that an entry after it cannot fail for the row.
//
// DuckDB 2.0.1 writes `x in (a, b)` as `x = a or x = b` before it runs the query
// (InClauseRewriter in src/optimizer/in_clause_rewriter.cpp), and an OR that a
// filter selects rows by stops at the first side that is true. Three kinds of IN
// compute every entry all the same:
//
//   - A later side of an AND or OR. The rewrite looks at the first side alone.
//     The sides of an AND at the top are not later sides: each of them is a
//     filter of its own.
//   - NOT IN, which DuckDB reads as NOT (x IN …), and an IN below NOT, IS TRUE or
//     any other expression. The OR is then computed as a value, with every side.
//   - Five entries or more that are all foldable. DuckDB looks X up in a table
//     of them, and keeps the IN if one of them fails.
func lazyIn(e *plan.In, at place) bool {
	return !e.Negated && at != later && asComparisons(e)
}

// asComparisons reports whether DuckDB writes the IN as one comparison for each
// entry, where it looks at the IN at all (compiler.notFirst): it does not for
// five entries or more that are all foldable.
func asComparisons(e *plan.In) bool {
	const lookup = 5
	return len(e.List) < lookup || slices.ContainsFunc(e.List, func(entry plan.Expr) bool { return !foldable(entry) })
}

// part compiles a part of a condition that stands at a place in it.
func (c compiler) part(e plan.Expr, at place) (evaluator, error) {
	// An AND that DuckDB made of the NOT of an OR out of which it took a part is
	// one filter, and no AND of filters.
	one := at == split && plan.OneFilter(e)
	if logic, isLogic := e.(*plan.Logic); at == split && c.pending == nil && (!isLogic || logic.Op != plan.And || one) && hasSubquery(e) {
		// A side of its own computes its queries first, also where an OR in it
		// stops early.
		return c.eagerly(e, func(c compiler, e plan.Expr) (evaluator, error) { return c.part(e, split) })
	}
	if one {
		// It tests its sides in their order, as an AND below an OR does.
		at, c.made = first, true
	}
	if at == later {
		c.notFirst = true
	}
	var logic *plan.Logic
	switch e := e.(type) {
	case *plan.In:
		return c.in(e, lazyIn(e, at))
	case *plan.Logic:
		// Also where a side of what DuckDB made of a NOT is a filter of its own,
		// which the queries around ask of a row (wanted.go).
		logic, c.made = e, c.made || e.Made
	case *plan.Not:
		if e.Split == nil || c.asWritten {
			return c.compile(e)
		}
		// The AND or the OR that DuckDB makes of the NOT stands where the NOT
		// stands.
		c.made = true
		return c.part(c.reduce(e.Split), at)
	default:
		return c.compile(e)
	}
	if at == split && logic.Op == plan.Or && !c.asWritten && hasSplit(logic) {
		c.asWritten = !c.folds(logic)
	}
	if logic.Op == plan.Or {
		return c.anyOf(logic, at)
	}
	leftAt, rightAt := first, later
	switch {
	case at == later:
		leftAt = later
	case at == split && logic.Op == plan.And:
		leftAt, rightAt = split, split
	}
	left, err := c.part(logic.Left, leftAt)
	if err != nil {
		return nil, err
	}
	right, err := c.part(logic.Right, rightAt)
	if err != nil {
		return nil, err
	}
	if c.ordered || c.made && at != split {
		return func(row []value.Value) (value.Value, error) {
			l, err := left(row)
			if err != nil || l.IsNull() || !l.Bool() {
				return l, err
			}
			return right(row)
		}, nil
	}
	return eitherFalse(left, right), nil
}

// anyOf compiles the OR or of a condition, which stands at a place in it: the
// sides of the run of ORs at its top (sidesOf), from the first to the one that
// is true.
//
// Below the top of the condition, it first computes the parts that DuckDB takes
// out of the OR (takenOut), for each row that reaches it. An OR at the top
// needs none of that: DuckDB filters by such a part on its own, and it counts
// in the rows that the rest of the OR keeps, which are the rows that a side
// here computes it in.
func (c compiler) anyOf(or *plan.Logic, at place) (evaluator, error) {
	sides := c.sidesOf(or)
	var ahead []evaluator
	if at != split {
		for _, part := range c.takenOut(sides) {
			eval, err := c.part(part, later)
			if err != nil {
				return nil, err
			}
			ahead = append(ahead, eval)
		}
	}
	evals := make([]evaluator, len(sides))
	for i, side := range sides {
		sideAt := later
		if i == 0 && at != later {
			sideAt = first
		}
		eval, err := c.part(side, sideAt)
		if err != nil {
			return nil, err
		}
		evals[i] = eval
	}
	return func(row []value.Value) (value.Value, error) {
		for _, part := range ahead {
			if _, err := part(row); err != nil {
				return value.Null, err
			}
		}
		out, err := evals[0](row)
		for _, side := range evals[1:] {
			if err != nil || !out.IsNull() && out.Bool() {
				break
			}
			var v value.Value
			if v, err = side(row); err == nil {
				out = value.Or(out, v)
			}
		}
		if err != nil {
			return value.Null, err
		}
		return out, nil
	}, nil
}

// sidesOf returns the sides of the AND or the OR e as DuckDB has them
// (plan.Run). The column of a query in FROM is one side, whatever its
// expression is (pos), and so is an AND or an OR that the query does not write
// inside e, as one that an alias stands for: DuckDB reads `a or (b or c)` as one
// OR of three, and no more than that.
func (c compiler) sidesOf(e *plan.Logic) []plan.Expr {
	return plan.RunOf(e, func(side *plan.Logic) bool { return c.isNamed(side) || !within(side.Span, e.Span) })
}

// takenOut returns the parts that DuckDB 2.0.1 takes out of an OR with the
// sides sides and computes before them (DistributivityRule, at the top of
// internal/plan/takenout.go): the parts that every side has, as a side of the
// AND that it is or as itself. A part that fails there stops the query also in a
// row for which no side would compute it. Where DuckDB takes out two, it tests
// them in an order that is not known, so each of them is computed.
//
// DuckDB computes what is left of a side only in the rows that the part keeps.
// The sides here are computed as they are written, after the part, so what
// stands before the part in a side still fails in a row that the part drops,
// where DuckDB answers. To drop that row at the part, the part would have to be
// one that DuckDB takes out for sure: plan.Alike says yes to more than that,
// which only computes a part in more rows, and a row that is dropped at a part
// that DuckDB does not take out is one in which DuckDB computes the side.
//
// It returns them only where one of the sides is an AND that DuckDB made of a
// NOT, which stops as in DuckDB. In an OR of ANDs that are all written, an
// error in a side of such an AND counts only if the other sides of it keep the
// row (D-029 in docs/duckdb-differences.md), and the part is such a side.
func (c compiler) takenOut(sides []plan.Expr) []plan.Expr {
	lists := make([][]plan.Expr, len(sides))
	made := false
	for i, side := range sides {
		var ofNot bool
		lists[i], ofNot = c.partsOf(side)
		made = made || ofNot
	}
	if !made {
		return nil
	}
	return slices.DeleteFunc(plan.Shared(lists), foldable)
}

// partsOf returns the sides of the AND that e, a side of an OR, is to DuckDB,
// or e alone, and whether DuckDB made that AND of a NOT (plan.Not, Split).
func (c compiler) partsOf(e plan.Expr) (parts []plan.Expr, made bool) {
	and, made := e, c.made
	if not, ok := e.(*plan.Not); ok && not.Split != nil && !c.asWritten {
		// Without the sides that DuckDB took out of it (reduce), as part has it.
		and, made = c.reduce(not.Split), true
	}
	if logic, ok := and.(*plan.Logic); ok && logic.Op == plan.And && !c.isNamed(e) {
		return c.sidesOf(logic), made
	}
	return []plan.Expr{e}, false
}

// hasSplit reports whether e has a NOT of which DuckDB makes an AND or an OR
// (plan.Not, Split), in a place where it is a condition: a side of the ANDs and
// ORs of e.
func hasSplit(e plan.Expr) bool {
	switch e := e.(type) {
	case *plan.Logic:
		return hasSplit(e.Left) || hasSplit(e.Right)
	case *plan.Not:
		return e.Split != nil
	}
	return false
}

// eitherFalse is the AND of two sides of a condition, of which an error counts
// only if the other side is true (D-029 in docs/duckdb-differences.md).
func eitherFalse(left, right evaluator) evaluator {
	return func(row []value.Value) (value.Value, error) {
		l, lerr := left(row)
		if lerr == nil && !l.IsNull() && !l.Bool() {
			return l, nil
		}
		r, rerr := right(row)
		switch {
		case lerr == nil && rerr == nil:
			return value.And(l, r), nil
		case lerr == nil && l.IsNull():
			return l, nil
		case rerr == nil && (r.IsNull() || !r.Bool()):
			return r, nil
		case lerr != nil:
			return value.Null, lerr
		}
		return value.Null, rerr
	}
}

// in compiles IN. Where its value is wanted, it computes every entry, as DuckDB
// does: an entry that fails is an error even if an earlier one equals X. lazy is
// for a condition, and says that it stops at the first entry that equals X.
func (c compiler) in(e *plan.In, lazy bool) (evaluator, error) {
	x, err := c.compile(e.X)
	if err != nil {
		return nil, err
	}
	// Each entry with its own X, because the two can be converted for each other.
	type pair struct{ x, entry evaluator }
	pairs := make([]pair, len(e.List))
	for i, item := range e.List {
		entry, err := c.compile(item)
		if err != nil {
			return nil, err
		}
		pairs[i] = pair{x: x, entry: entry}
		if e.Mixed {
			if pairs[i].x, pairs[i].entry, err = c.mixed(e.X, x, item, entry, false); err != nil {
				return nil, err
			}
		}
	}
	if alwaysNull(e.X) && asComparisons(e) && !c.notFirst {
		// Each comparison is NULL before its entry is computed. An IN that DuckDB
		// leaves as it is computes every entry, so an entry of it can fail: a
		// table of the entries is built before X is looked up, and where DuckDB
		// does not look at the IN, each entry is computed with X.
		return null, nil
	}
	return func(row []value.Value) (value.Value, error) {
		found := value.Boolean(false)
		for _, p := range pairs {
			v, err := p.x(row)
			if err != nil {
				return value.Null, err
			}
			entry, err := p.entry(row)
			if err != nil {
				return value.Null, err
			}
			found = value.Or(found, value.Eq(v, entry))
			if lazy && !found.IsNull() && found.Bool() {
				break
			}
		}
		if e.Negated {
			return value.Not(found), nil
		}
		return found, nil
	}, nil
}

func (c compiler) equalsAny(e *plan.EqualsAny) (evaluator, error) {
	args, err := c.compileAll(e.X, e.List)
	if err != nil {
		return nil, err
	}
	if e.Mixed {
		if list := e.List.Type(); list.Kind == value.KindList {
			common, err := mixedType(e.X.Type(), *list.Elem, false, e.Span)
			if err != nil {
				return nil, err
			}
			if xType := e.X.Type(); list.Elem.Kind == value.KindJSON || xType.Kind == value.KindJSON {
				return map2(args[0], args[1], func(x, elems value.Value) value.Value {
					elems, x = fn.OfOneType(elems, x, list, xType, common)
					return equalsAny(x, elems)
				}), nil
			}
			args[0], args[1] = c.converted(e.X, args[0], common), c.converted(e.List, args[1], value.ListOf(common))
		}
	}
	return map2(args[0], args[1], equalsAny), nil
}

func equalsAny(x, list value.Value) value.Value {
	found := value.Boolean(false)
	for _, elem := range list.Elems() {
		found = value.Or(found, value.Eq(x, elem))
	}
	return found
}

func (c compiler) call(e *plan.Call) (evaluator, error) {
	if e.Impl.Each != nil {
		return c.each(e)
	}
	if e.Impl.Scalar == nil {
		return nil, diag.Cannot(e.Span, "compute one value from many rows ("+e.Func.Name+")", diag.Elsewhere)
	}
	rest := c
	rest.notFirst = c.notFirst || e.Func.Name == "coalesce"
	args := make([]evaluator, len(e.Args))
	for i, arg := range e.Args {
		of := c
		if i > 0 {
			of = rest
		}
		var err error
		if args[i], err = of.compile(arg); err != nil {
			return nil, err
		}
	}
	// Without a column among the arguments, no row is to blame for an error.
	ofQuery, slot := !slices.ContainsFunc(e.Args, func(arg plan.Expr) bool { return !constant(arg) }), len(c.run.ofQuery)
	c.run.ofQuery = append(c.run.ofQuery, nil) // one for all rows: an AND can drop a million rows that fail here
	// One list for all rows: a call is not inside itself.
	list := &arguments{evals: args, zone: c.run.zone}
	return func(row []value.Value) (value.Value, error) {
		list.row = row
		v, err := e.Impl.Scalar(list)
		if err != nil {
			de := located(err, e.Span)
			if e.Func.Name == "strptime" && de.Kind == diag.Conversion && de.Hint == "" && *de.Span == e.Span {
				// A format without a % fits no text, so try_strptime would run and give
				// NULL for every row. The message says what a format is made of.
				if format, ok := constantText(e.Args[len(e.Args)-1]); !ok || strings.Contains(format, "%") {
					de.Hint = c.everyStrptime(e)
				}
				if of := c.text(c.at(e.Args[0])); of != "" && !c.literal(e.Args[0]) {
					de.Message = "in " + of + ", " + de.Message
				}
			}
			if ofQuery {
				c.run.ofQuery[slot] = de
			}
			return value.Null, de
		}
		return v, nil
	}, nil
}

// each compiles a call whose arguments after the list are lambdas
// (fn.Impl.Each): one for a function such as list_filter, and the condition and
// the value of a list comprehension (fn.Comprehension). A lambda reads the row
// of the call, and its element from a frame that the call fills for each
// element: one frame for all rows and all lambdas of the call, because a call is
// not inside itself.
func (c compiler) each(e *plan.Call) (evaluator, error) {
	if len(e.Args) < 2 {
		return nil, diag.Errorf(diag.Internal, "%s is bound to no lambda", e.Func.Name)
	}
	list, err := c.compile(e.Args[0])
	if err != nil {
		return nil, err
	}
	of, inside := &frame{}, c
	inside.notFirst = true
	inside.frames = append(slices.Clone(c.frames), of)
	bodies := make([]evaluator, len(e.Args)-1)
	for i, arg := range e.Args[1:] {
		lambda, ok := arg.(*plan.Lambda)
		if !ok {
			return nil, diag.Errorf(diag.Internal, "%s is bound to no lambda", e.Func.Name)
		}
		if bodies[i], err = inside.compile(lambda.Body); err != nil {
			return nil, err
		}
	}
	return func(row []value.Value) (value.Value, error) {
		l, err := list(row)
		if err != nil {
			return value.Null, err
		}
		lambdas := make([]fn.Body, len(bodies))
		for i, body := range bodies {
			lambdas[i] = func(elem value.Value, place int64) (value.Value, error) {
				of.elem, of.place = elem, value.BigInt(place)
				return body(row)
			}
		}
		v, err := e.Impl.Each(l, lambdas...)
		if err != nil {
			return value.Null, located(err, e.Span)
		}
		return v, nil
	}, nil
}

// constantText returns the text that e is for every row, and false if it is no
// such text.
func constantText(e plan.Expr) (string, bool) {
	for {
		switch x := e.(type) {
		case *plan.Cast:
			e = x.X
		case *plan.Const:
			if x.Value.IsNull() || x.Value.Kind() != value.KindVarchar {
				return "", false
			}
			return x.Value.Str(), true
		default:
			return "", false
		}
	}
}

// arguments computes an argument of a call when the function asks for it.
type arguments struct {
	evals []evaluator
	row   []value.Value
	zone  *value.Zone
}

func (a *arguments) Len() int { return len(a.evals) }

func (a *arguments) Zone() *value.Zone { return a.zone }

func (a *arguments) Arg(i int) (value.Value, error) { return a.evals[i](a.row) }

func itoa(n int) string { return strconv.Itoa(n) }
