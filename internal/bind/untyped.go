package bind

import (
	"slices"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file says, in an error about the types of values, that a place which is
// null in every row gave a value its type, and which cast of the place gives the
// value the type that it has on a day when the place holds values (D-010 in
// docs/duckdb-differences.md).
//
// No value of such a place says what it holds. A function of it then has the
// type of the form that DuckDB chooses, which takes a number: epoch_ms(closed) is
// a TIMESTAMP, as of milliseconds, where it is a BIGINT of a time, and
// median(closed) is a DOUBLE, where it is a TIMESTAMPTZ of times. So a query
// that runs on a day with values stops on a day without any. A cast of the place,
// as closed::timestamptz, says what it holds, and the query runs on both days.
//
// One rule covers every error of this kind: a comparison, IN, = ANY, and a call
// of a function, coalesce among them. The binder binds the value again with the
// place cast (recast), to each type that a cast can name (nullCasts), and takes
// the first one with which the value fits where the error was. Where the value
// has its type whatever the place holds, as year(closed) and dayname(closed)
// have, no type fits, and the error says nothing about the place.

// nullCasts are the types of a place of the input that a cast can name, as the
// query writes them, in the order in which they are tried (castTypes has the type
// of each). DuckDB chooses for a NULL the form of a number or of a date, so the
// times come first, and the one with an offset before the others: quern reads a
// time of JSON that has an offset, as most producers write one, as a
// TIMESTAMPTZ.
var nullCasts = [...]struct {
	kind ast.TypeKind
	name string
}{
	{ast.TypeTimestampTZ, "timestamptz"}, {ast.TypeTimestamp, "timestamp"}, {ast.TypeDate, "date"},
	{ast.TypeTime, "time"}, {ast.TypeBigInt, "bigint"}, {ast.TypeDouble, "double"},
	{ast.TypeVarchar, "varchar"}, {ast.TypeBoolean, "boolean"}, {ast.TypeUUID, "uuid"},
}

// untyped is a value whose type a place that is null in every row gave it, and
// the cast of the place that gives it the type that fits.
type untyped struct {
	// place is the place, and name the type of the cast as the query writes it.
	place plan.Expr
	name  string
	// was is the value as the query has it, and is the value with the cast.
	was, is plan.Expr
}

// untypedOf returns the cast of a place in x that is null in every row with
// which x fits, as fits says, and false if there is none. The places go in the
// order of the query, and for each the types in the order of nullCasts.
func (b *binder) untypedOf(x plan.Expr, fits func(plan.Expr) bool) (untyped, bool) {
	for _, p := range b.nullPlaces(x) {
		for _, c := range nullCasts {
			y, ok := b.recast(x, p, castTypes[c.kind])
			if ok && !y.Type().Equal(x.Type()) && fits(y) {
				return untyped{place: p, name: c.name, was: x, is: y}, true
			}
		}
	}
	return untyped{}, false
}

// untypedSide returns the side of c that a cast of a place null in every row
// makes compare with every other side, and false if there is none. The other
// sides are those of an IN too.
func (b *binder) untypedSide(c comparison) (untyped, side, bool) {
	sides := c.sides
	if sides == nil {
		sides = []side{c.left, c.right}
	}
	for i, s := range sides {
		others := slices.Delete(slices.Clone(sides), i, i+1)
		if u, ok := b.untypedOf(s.x, func(y plan.Expr) bool { return b.comparable(y, others, c.ordering) }); ok {
			return u, s, true
		}
	}
	return untyped{}, side{}, false
}

// untypedError adds to e, the error of the comparison c, that a place null in
// every row gave a side its type (untypedSide), with the query with the cast as
// its hint, and reports whether it did.
func (b *binder) untypedError(e *diag.Error, c comparison) bool {
	u, s, ok := b.untypedSide(c)
	if ok {
		e.Message += b.whyUntyped(u, b.text(s))
		e.Hint = b.castHint(u)
	}
	return ok
}

// comparable reports whether y, a side as recast made it, compares with each of
// others, as agree and bring would have it: the two have a type in common, and
// a quoted string among them is a value of it that stays what it shows.
func (b *binder) comparable(y plan.Expr, others []side, ordering bool) bool {
	for _, o := range others {
		common, ok := value.CompareType(y.Type(), o.x.Type(), ordering)
		switch {
		case !ok:
			return false
		case common.Kind == value.KindNumber || !isLiteral(o.x):
			continue
		}
		text := o.x.(*plan.Const).Value.Str()
		if !shaped(text, common) {
			return false
		}
		if _, err := b.convert(o.x, common, func() error { return errNoValue }); err != nil {
			return false
		}
		if how, _ := value.ChangeIn(text, common); how != value.Unchanged {
			return false
		}
	}
	return true
}

// untypedArg returns the argument of a call of f whose type a place null in
// every row gave it, with the cast that makes f take the arguments, and false if
// there is none. args are the arguments before any conversion, and operands what
// f was told of them.
func (b *binder) untypedArg(f *fn.Func, args []plan.Expr, operands []fn.Operand) (untyped, int, bool) {
	for i, arg := range args {
		u, ok := b.untypedOf(arg, func(y plan.Expr) bool {
			as := slices.Clone(operands)
			as[i] = fnOperand(y)
			_, err := f.Bind(as)
			return err == nil
		})
		if ok {
			return u, i, true
		}
	}
	return untyped{}, 0, false
}

// whyUntyped says so, for the end of a message. written is the value as the
// query writes it where the error is, which is its alias there if it has one.
func (b *binder) whyUntyped(u untyped, written string) string {
	place := textOf(b.sql, u.place.Pos())
	return ". " + written + " is " + a(u.was.Type()) + " because " + place + " is null in every row, and no value gives it a type. " +
		"With a cast to the type that " + place + " has on a day with values, as " + place + "::" + u.name + ", " + written + " is " + a(u.is.Type())
}

// castHint is the query with the cast of u.
func (b *binder) castHint(u untyped) string {
	return rewrite(b.sql, u.place.Pos(), textOf(b.sql, u.place.Pos())+"::"+u.name)
}

// nullPlaces returns the places in x that are null in every row (nullPlace),
// also those in what a column of x stands for: an aggregate or a group of a
// query that groups (standsFor), what a query inside an expression reads of the
// row of the query around it (outerOf), and an item of the select list of a
// query in FROM (itemOf).
func (b *binder) nullPlaces(x plan.Expr) []plan.Expr {
	var out []plan.Expr
	var see func(e plan.Expr) plan.Expr
	see = func(e plan.Expr) plan.Expr {
		call, group := b.standsFor(e)
		read, around := b.outerOf(e)
		item, in := b.itemOf(e)
		switch {
		case b.nullPlace(e):
			out = append(out, e)
		case call != nil:
			for _, arg := range call.Args {
				see(arg)
			}
		case group != nil:
			see(group)
		case read != nil:
			out = append(out, around.nullPlaces(read)...)
		case item != nil:
			out = append(out, in.nullPlaces(item)...)
		default:
			rebuilt(e, see)
		}
		return e
	}
	see(x)
	return out
}

// nullPlace reports whether x is a place of the input that is null in every row
// and that DuckDB has as a "NULL" (value.Type.NullInDuckDB): a column, a key of an
// object, or a field of such a column, as closed.owner. An aggregate of one, as
// min(closed), is no place, and neither is an element of one, as closed[1], which
// DuckDB has as a VARCHAR.
func (b *binder) nullPlace(x plan.Expr) bool {
	t := x.Type()
	call, _ := b.standsFor(x)
	return t.Kind == value.KindNull && t.NullInDuckDB && call == nil && b.isPlace(x)
}

// standsFor returns what x, a column of a row of the plan.Aggregate of a query
// that groups, stands for: an aggregate, or an expression that the query groups
// by. Both are nil where x is no such column. Until the query is bound
// (grouping.finish), the column of an aggregate is in refs, and its Index counts
// the calls; after that, it counts the groups too.
func (b *binder) standsFor(x plan.Expr) (*plan.AggCall, plan.Expr) {
	col, ok := x.(*plan.Column)
	g := b.agg
	if !ok || g == nil || !g.made[col] {
		return nil, nil
	}
	switch at := col.Index - len(g.groups); {
	case slices.Contains(g.refs, col):
		return &g.calls[col.Index], nil
	case at < 0:
		return nil, g.groups[col.Index]
	case at < len(g.calls):
		return &g.calls[at], nil
	}
	return nil, nil
}

// outerOf returns what x, a column of a query inside an expression, reads of the
// row of the query around it (outerRef), with the binder of that query, and nil
// where x is no such column.
func (b *binder) outerOf(x plan.Expr) (plan.Expr, *binder) {
	col, ok := x.(*plan.Column)
	if !ok || !b.outerCols[col] {
		return nil, nil
	}
	return b.params[col.Index], b.outer
}

// itemOf returns the item of the select list of the query in FROM that x, a
// column of its result, reads, with the binder of that query, and nil where x is
// no such column. It goes no further than inItems does.
func (b *binder) itemOf(x plan.Expr) (plan.Expr, *binder) {
	col, ok := x.(*plan.Column)
	in := b.below
	if !ok || in == nil || in.open || b.agg != nil && b.agg.made[col] {
		return nil, nil
	}
	list, _ := selectList(in.root)
	if list == nil || col.Index >= len(list.Items) {
		return nil, nil
	}
	return list.Items[col.Index].Expr, in.b
}

// recast returns x as the binder binds it with the place p cast to the type to,
// and false where a function does not take what it then gets, or where that is
// not known: only calls, conversions, and columns that stand for an expression
// (nullPlaces) are bound again. An explicit cast keeps its type.
func (b *binder) recast(x, p plan.Expr, to value.Type) (plan.Expr, bool) {
	switch {
	case x == p:
		return &plan.Cast{Span: p.Pos(), X: p, To: to}, true
	case !slices.Contains(b.nullPlaces(x), p):
		return x, true
	}
	switch e := x.(type) {
	case *plan.Call:
		args, impl, ok := b.rebound(e.Func, e.Args, p, to)
		if !ok {
			return nil, false
		}
		return &plan.Call{Span: e.Span, Func: e.Func, Impl: impl, Args: args}, true
	case *plan.Cast:
		if !e.Implicit {
			return x, true
		}
		return b.recast(e.X, p, to)
	case *plan.Column:
		return b.recastColumn(e, p, to)
	}
	return nil, false
}

// recastColumn is recast for x, a column that stands for an expression with
// the place p in it (nullPlaces): x reads what it reads, with the type that the
// expression has with the cast.
func (b *binder) recastColumn(x *plan.Column, p plan.Expr, to value.Type) (plan.Expr, bool) {
	call, group := b.standsFor(x)
	read, around := b.outerOf(x)
	item, in := b.itemOf(x)
	var t value.Type
	switch {
	case call != nil:
		_, impl, ok := b.rebound(call.Func, call.Args, p, to)
		if !ok {
			return nil, false
		}
		t = impl.Result
	case group != nil:
		y, ok := b.recast(group, p, to)
		if !ok {
			return nil, false
		}
		t = y.Type()
	case read != nil:
		y, ok := around.recast(read, p, to)
		if !ok {
			return nil, false
		}
		t = y.Type()
	case item != nil:
		y, ok := in.recast(item, p, to)
		if !ok {
			return nil, false
		}
		t = y.Type()
	default:
		return nil, false
	}
	col := *x
	col.Typ = t
	return &col, true
}

// rebound binds f again to args, the arguments of a call as the binder converted
// them, with the place p cast to the type to. It returns the arguments as they
// are converted then, and the function bound to them.
func (b *binder) rebound(f *fn.Func, args []plan.Expr, p plan.Expr, to value.Type) ([]plan.Expr, *fn.Impl, bool) {
	if f.Lambda {
		return nil, nil, false // the lambda would have to be bound again too
	}
	args = slices.Clone(args)
	operands := make([]fn.Operand, len(args))
	for i, arg := range args {
		x, ok := b.recast(unconverted(arg), p, to)
		if !ok {
			return nil, nil, false
		}
		args[i], operands[i] = x, fnOperand(x)
	}
	impl, err := f.Bind(operands)
	if err != nil || len(impl.Params) != len(args) {
		return nil, nil, false
	}
	for i, param := range impl.Params {
		if args[i], err = b.convert(args[i], param, nil); err != nil {
			return nil, nil, false
		}
	}
	out := *impl
	out.Result = kept(f, impl.Result, args)
	return args, &out, true
}

// unconverted returns x without the conversions that the binder added to it
// for the type that a function or a comparison asked for.
func unconverted(x plan.Expr) plan.Expr {
	for {
		c, ok := x.(*plan.Cast)
		if !ok || !c.Implicit {
			return x
		}
		x = c.X
	}
}
