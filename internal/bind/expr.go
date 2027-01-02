package bind

import (
	"errors"
	"slices"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// expr binds an expression over the columns of the input, as a value of its
// own: a quoted string is a VARCHAR.
func (b *binder) expr(e ast.Expr) (plan.Expr, error) {
	x, err := b.operand(e)
	if err != nil {
		return nil, err
	}
	return settled(x), nil
}

// operand binds an expression that stands beside another one. A quoted string
// comes back as a Const of the type value.StringLiteralType, because it takes
// the type of what it is compared or mixed with. No plan keeps that type: the
// caller converts the Const (convert), or calls expr instead.
//
// A JSON that the query made stops here where the expression around e may not
// have it (admitted in document.go), and so does a text that a query only
// prints and passes on (passed in passed.go).
func (b *binder) operand(e ast.Expr) (plan.Expr, error) {
	whole := b.whole
	b.whole = e
	x, err := b.bound(e)
	b.whole = whole
	if err != nil {
		return nil, err
	}
	if x.Type().HoldsDocument() {
		if err := b.admitted(whole, e, x); err != nil {
			return nil, err
		}
	}
	if x.Type().HoldsWritten() {
		if err := b.passed(whole, e, x); err != nil {
			return nil, err
		}
	}
	return x, nil
}

// bound is operand without the look at the expression around e.
func (b *binder) bound(e ast.Expr) (plan.Expr, error) {
	above := b.agg != nil && b.agg.above
	if above {
		if x := b.group(e); x != nil {
			return x, nil
		}
	}
	switch e := e.(type) {
	case *ast.ColumnRef:
		x, err := b.ref(e)
		if err != nil || !above {
			return x, err
		}
		return b.lifted(x, e.Span)
	case *ast.Field:
		x, err := b.expr(e.X)
		if err != nil {
			return nil, err
		}
		return b.field(x, e.Name, e.Span)
	case *ast.Index:
		x, err := b.expr(e.X)
		if err != nil {
			return nil, err
		}
		return b.element(x, e)
	case *ast.Slice:
		x, err := b.expr(e.X)
		if err != nil {
			return nil, err
		}
		return b.slice(x, e)
	case *ast.Literal:
		return literal(e)
	case *ast.Unary:
		if e.Op == ast.OpNot {
			x, err := b.condition(e.X)
			if err != nil {
				return nil, err
			}
			not := &plan.Not{Span: e.Span, X: x}
			if !b.failsAsWritten(x) {
				// DuckDB writes the NOT into an AND or an OR below it, but for one
				// with a side that can fail. Whether one can is asked of x as
				// this query has it, before an item of a query in FROM comes into
				// the place of a column, as DuckDB asks it. A part that reads no
				// column and has no value is one that can: what is made of the
				// NOT here is used before the executor knows of such a part.
				//
				// Nor is it made where two sides of an AND in it can fail once
				// those items are in place (twoCanFail).
				if split := plan.SplitNot(x); split != nil && !b.twoCanFail(split) {
					not.Split = split
				}
			}
			return not, nil
		}
		if n, _ := number(e); n != nil {
			return literal(e)
		}
		return nil, cannot(e.Span, "calculate (-)", elsewhere)
	case *ast.Binary:
		switch e.Op {
		case ast.OpAnd, ast.OpOr:
			return b.logic(e)
		case ast.OpArrow, ast.OpArrowText:
			return b.arrow(e)
		}
		return b.compare(e)
	case *ast.IsNull:
		x, err := b.expr(e.X)
		if err != nil {
			return nil, err
		}
		return &plan.IsNull{Span: e.Span, X: x, Negated: e.Not}, nil
	case *ast.IsBool:
		x, err := b.condition(e.X)
		if err != nil {
			return nil, err
		}
		return &plan.IsBool{Span: e.Span, X: x, Value: e.Value, Negated: e.Not}, nil
	case *ast.In:
		return b.in(e)
	case *ast.InText:
		return nil, b.inText(e)
	case *ast.InList:
		return b.inList(e)
	case *ast.EqualsAny:
		return b.equalsAny(e)
	case *ast.Like:
		return b.like(e)
	case *ast.Cast:
		return b.cast(e)
	case *ast.Call:
		return b.call(e)
	case *ast.Subquery:
		return b.subquery(e)
	case *ast.Lambda:
		return nil, strayLambda(e)
	case *ast.Comprehension:
		return b.comprehension(e)
	}
	return nil, cannot(e.Pos(), "run this expression", elsewhere)
}

// literal is the constant that a literal is, or a number with signs in front of
// it. A quoted string has the type value.StringLiteralType.
func literal(e ast.Expr) (plan.Expr, error) {
	c, ok := constant(e)
	if !ok {
		return nil, diag.Errorf(diag.Internal, "the parser passed a literal that is no value").At(e.Pos())
	}
	if c.Typ.Kind == value.KindVarchar {
		c.Typ = value.StringLiteralType
	}
	return c, nil
}

// isLiteral reports whether x is a quoted string whose type is still open.
func isLiteral(x plan.Expr) bool { return x.Type().Kind == value.KindStringLiteral }

// settled returns x with a type that a plan can keep: a quoted string that met
// nothing which decides its type is a VARCHAR, as in DuckDB.
func settled(x plan.Expr) plan.Expr {
	if c, ok := x.(*plan.Const); ok && isLiteral(x) {
		return &plan.Const{Span: c.Span, Value: c.Value, Typ: value.VarcharType}
	}
	return x
}

// condition binds an expression that is read as true or false: the WHERE, a side
// of AND and OR, and what stands after NOT or before IS TRUE. DuckDB converts it
// to a BOOLEAN, so `where n` keeps the rows whose n is not 0, and `where lane`
// stops at the first lane that is neither true nor false.
func (b *binder) condition(e ast.Expr) (plan.Expr, error) {
	x, err := b.operand(e)
	if err != nil {
		return nil, err
	}
	out, err := b.convert(x, value.BooleanType, nil)
	if err != nil && x.Type().HoldsDocument() {
		return nil, b.orAsText(err, e)
	}
	return out, err
}

var logicOps = map[ast.BinaryOp]plan.LogicOp{ast.OpAnd: plan.And, ast.OpOr: plan.Or}

// logic binds AND and OR. The parser makes a run of them a tree that is as deep
// to the left as the run is long, so this goes down the left sides in a loop:
// a WHERE of 100,000 conditions is bound without a call for each.
//
// Above the groups, the loop stops at a left side that the query groups by, if it
// is an AND below an OR or an OR below an AND: DuckDB looks up each side of a run
// among the groups, and after `group by a = 1 or b = 2` finds the group in `(a = 1
// or b = 2) and count(*) > 0`. A left side below the same one is a part of the run
// (sidesOf), which neither looks up: both refuse `(a = 1 or b = 2) or count(*) >
// 0` there.
func (b *binder) logic(e *ast.Binary) (plan.Expr, error) {
	var chain []*ast.Binary
	var first ast.Expr = e
	above := b.agg != nil && b.agg.above
	for {
		link, ok := first.(*ast.Binary)
		if !ok || logicOps[link.Op] == 0 {
			break
		}
		if above && link != e && link.Op != chain[len(chain)-1].Op && b.groupOf(link) >= 0 {
			break
		}
		chain = append(chain, link)
		first = link.Left
	}
	x, err := b.condition(first)
	if err != nil {
		return nil, err
	}
	for _, link := range slices.Backward(chain) {
		right, err := b.condition(link.Right)
		if err != nil {
			return nil, err
		}
		x = &plan.Logic{Span: link.Span, Op: logicOps[link.Op], Left: x, Right: right}
	}
	return x, nil
}

// castTypes are the types that a query can convert to, by their name in the
// syntax tree. It is the only place that says which type a name is. A DECIMAL
// has its digits in the name.
var castTypes = map[ast.TypeKind]value.Type{
	ast.TypeVarchar:     value.VarcharType,
	ast.TypeBoolean:     value.BooleanType,
	ast.TypeInteger:     value.IntegerType,
	ast.TypeBigInt:      value.BigIntType,
	ast.TypeHugeInt:     value.HugeIntType,
	ast.TypeDouble:      value.DoubleType,
	ast.TypeDate:        value.DateType,
	ast.TypeTime:        value.TimeType,
	ast.TypeTimestamp:   value.TimestampType,
	ast.TypeTimestampTZ: value.TimestampTZType,
	ast.TypeUUID:        value.UUIDType,
}

// cast binds CAST, :: and TRY_CAST. The conversion is left to the rows, also of
// a constant: DuckDB fails only when a row needs the value.
func (b *binder) cast(e *ast.Cast) (plan.Expr, error) {
	to, ok := castTarget(e.Type)
	if !ok {
		return nil, cannot(e.Type.Span, "convert to this type", elsewhere)
	}
	x, err := b.expr(e.X)
	if err != nil {
		return nil, err
	}
	if err := b.castable(x.Type(), to, e.Span); err != nil {
		return nil, err
	}
	return &plan.Cast{Span: e.Span, X: x, To: to, Try: e.Try}, nil
}

// castTarget returns the type that a query names in a cast, and false for one
// that quern does not convert to.
func castTarget(name ast.TypeName) (value.Type, bool) {
	if name.Kind == ast.TypeDecimal {
		return value.DecimalOf(name.Width, name.Scale), true
	}
	to, ok := castTypes[name.Kind]
	return to, ok
}

// castable is the error for a conversion that cannot be planned, at the span at.
// One that quern lacks stops here, and so does one that DuckDB refuses before it
// reads a row. One that DuckDB has no rule for is no error: DuckDB says so only
// when it meets a value that is not NULL, and value.Cast does the same.
func (b *binder) castable(from, to value.Type, at diag.Span) error {
	err := value.CheckCast(from, to)
	if err == nil || kindOf(err) == diag.TypeMismatch && !refusedForNull(from, to) {
		return nil
	}
	return located(err, at)
}

// refusedForNull reports whether a conversion that value.CheckCast refuses fails
// for a NULL too, which is how DuckDB treats two STRUCTs that share no field.
func refusedForNull(from, to value.Type) bool {
	_, err := value.Cast(value.Null, from, to, nil)
	return err != nil
}

// convert returns x as a value of the type to, with the cast that the query did
// not write. A constant is converted here, unless the result depends on the
// time zone: the executor then sees that the zone was used.
//
// refuse is for the two sides of a comparison (D-020 in
// docs/duckdb-differences.md). It returns the error for an x that cannot become a
// to: there is no such conversion, or x is a quoted string that is no value of
// that type. Without it, both are left to the rows, as in DuckDB: the string
// stays under a Cast, which fails when a row needs it.
func (b *binder) convert(x plan.Expr, to value.Type, refuse func() error) (plan.Expr, error) {
	quoted := isLiteral(x)
	x = settled(x)
	from := x.Type()
	if from.Equal(to) {
		return x, nil
	}
	if from.HoldsDocument() {
		// DuckDB reads the text of the JSON where it needs another type, and no
		// query of quern asks for that without a word (document.go).
		return nil, cannot(x.Pos(), "read a JSON as "+a(to), documentUses)
	}
	if from.HoldsWritten() {
		// DuckDB converts the date that it has there (passed.go).
		return nil, b.onlyPrinted(x.Pos(), textOf(b.sql, x.Pos()), x, "read %s as "+a(to))
	}
	switch err := value.CheckCast(from, to); {
	case err == nil:
	case kindOf(err) != diag.TypeMismatch:
		return nil, located(err, x.Pos())
	case refuse != nil:
		return nil, refuse()
	case refusedForNull(from, to):
		return nil, located(err, x.Pos())
	}
	if c, ok := x.(*plan.Const); ok {
		zone := &value.Zone{Loc: b.src.Zone}
		v, err := value.Cast(c.Value, from, to, zone)
		switch {
		case err == nil && !zone.Used:
			return &plan.Const{Span: c.Span, Value: v, Typ: to, CanFail: c.CanFail || castFails(from, to, false)}, nil
		case err != nil && kindOf(err) == diag.UnsupportedSyntax:
			return nil, located(err, c.Span)
		case err != nil && quoted && refuse != nil:
			return nil, refuse()
		}
	}
	return &plan.Cast{Span: x.Pos(), X: x, To: to, Implicit: true}, nil
}

// kindOf is the kind of an error of another package, or Internal.
func kindOf(err error) diag.Kind {
	if de, ok := errors.AsType[*diag.Error](err); ok {
		return de.Kind
	}
	return diag.Internal
}

// located returns an error of package value or fn, which has no span, with the
// span at.
func located(err error, at diag.Span) error {
	de, ok := errors.AsType[*diag.Error](err)
	if !ok {
		return diag.Errorf(diag.Internal, "%v", err).At(at)
	}
	out := *de
	return out.At(at)
}

// inferred reports whether x is a value of the input, which has the type that
// the values of the input gave it, as no schema declares one. Its type says so
// (value.Type.Inferred), however the query wrote it: a column, a field, an
// element or a slice of one, an element of a list that a list comprehension
// keeps of one, a column of a query in FROM that is one of them, and what a
// function returns of one unchanged, as max, list_max and list_sort do (kept).
// A value that any other function, a cast or a constant makes is none.
func inferred(x plan.Expr) bool {
	return x.Type().Inferred
}
