package bind

import (
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file binds what compares two values: the comparison operators, IN,
// = ANY, LIKE and `x in 'text'`. The types follow DuckDB 2.0.1
// (value.CompareType), with three differences that come from
// docs/duckdb-differences.md:
//
//   - D-020: two sides that cannot be brought to one type stop here, and so does
//     a quoted string that is no value of the type of the other side, or that
//     becomes another one. DuckDB stops only when a row reaches the comparison,
//     and compares with the changed value.
//   - D-013: a value of a column that mixes types (the type JSON) compares by the
//     other side. Beside a text it gets a Cast to VARCHAR. Beside a number or a
//     BOOLEAN the type depends on the row, so the comparison is marked Mixed and
//     keeps both sides as they are.
//   - D-011: a HUGEINT beside a DECIMAL is marked Mixed too. DuckDB reads a
//     column of large whole numbers as a DOUBLE, which it compares with any
//     DECIMAL. As DECIMAL(38, scale), a HUGEINT of 38 digits would fail.
//
// Such a column is a HUGEINT with a mark (value.Type.DoubleInDuckDB). A quoted
// string beside it that is no whole number is the DOUBLE that DuckDB reads
// (readBeside), so D-020 does not stop at n > '0.5' there: nothing is rounded. A text
// of the input beside it is marked Mixed, and the two compare as numbers.
//
// silent.go has what else stops here.

// side is one operand of a comparison: what it was bound to, and where the
// query wrote it. The two differ for an alias, which is bound to the expression
// of the select list.
type side struct {
	x  plan.Expr
	at ast.Expr
}

// comparison is two operands that are compared, with what an error about them
// needs.
type comparison struct {
	// span is the whole comparison.
	span diag.Span
	// op is the operator as the query wrote it, and "" for IN and = ANY, which a
	// hint cannot write another way.
	op          string
	left, right side
	// ordering is set for <, <=, > and >=.
	ordering bool
	// sides are X and every entry of an IN, and nil for any other comparison.
	sides []side
}

var compareOps = map[ast.BinaryOp]plan.CompareOp{
	ast.OpEq: plan.Eq, ast.OpNe: plan.Ne, ast.OpLt: plan.Lt, ast.OpLe: plan.Le, ast.OpGt: plan.Gt, ast.OpGe: plan.Ge,
	ast.OpDistinct: plan.Distinct, ast.OpNotDistinct: plan.NotDistinct,
}

func (b *binder) compare(e *ast.Binary) (plan.Expr, error) {
	op, ok := compareOps[e.Op]
	if !ok {
		return nil, diag.Errorf(diag.Internal, "the parser passed an operator that is no comparison").At(e.OpSpan)
	}
	left, err := b.compared(e.Left)
	if err != nil {
		return nil, err
	}
	right, err := b.compared(e.Right)
	if err != nil {
		return nil, err
	}
	if err := b.quotedName(e.Span, e.Left, e.Right); err != nil {
		return nil, err
	}
	if err := b.withNull(e); err != nil {
		return nil, err
	}
	out := &plan.Compare{Span: e.Span, OpSpan: e.OpSpan, Op: op}
	out.Left, out.Right, out.Mixed, err = b.agree(comparison{
		span: e.Span, op: textOf(b.sql, e.OpSpan),
		left: side{left, e.Left}, right: side{right, e.Right},
		ordering: op == plan.Lt || op == plan.Le || op == plan.Gt || op == plan.Ge,
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// agree returns the two sides of c as values of the type in which they compare.
// mixed says that there is no such type before a row is read, and that the
// sides are as they were (plan.Compare).
func (b *binder) agree(c comparison) (left, right plan.Expr, mixed bool, err error) {
	c.left.x, c.right.x = readBeside(c.left.x, c.right.x.Type()), readBeside(c.right.x, c.left.x.Type())
	lt, rt := c.left.x.Type(), c.right.x.Type()
	for _, s := range [...]side{c.left, c.right} {
		if s.x.Type().HoldsDocument() {
			// Every comparison ends here, also one that admitted does not see.
			return nil, nil, false, b.notCompared(c.span, s.at)
		}
		if s.x.Type().HoldsWritten() {
			return nil, nil, false, b.onlyPrinted(s.at.Pos(), b.text(s), s.x, "compare %s")
		}
	}
	common, ok := value.CompareType(lt, rt, c.ordering)
	if !ok {
		// DuckDB refuses the pair too, whatever the rows hold.
		left, right := aEach(lt, rt)
		err := diag.Errorf(diag.TypeMismatch, "%s is %s, and %s is %s: %s does not order two values of these types",
			b.text(c.left), left, b.text(c.right), right, c.op).At(c.span)
		if b.untypedError(err, c) {
			// The type is the one that the rows lack, and not the form of the other
			// side (apart).
			return nil, nil, false, err
		}
		err.Message += b.apart(c)
		if _, plain := value.CompareType(withoutMark(lt), withoutMark(rt), c.ordering); plain {
			err.Message += b.asDouble([]plan.Expr{c.left.x, c.right.x}, []ast.Expr{c.left.at, c.right.at})
		}
		return nil, nil, false, err
	}
	if common.Kind == value.KindNumber {
		// No type of a plan holds both sides without rounding one of them.
		return c.left.x, c.right.x, true, nil
	}
	if (lt.Kind == value.KindJSON || rt.Kind == value.KindJSON) && c.ordering && (lt.Kind == value.KindUUID || rt.Kind == value.KindUUID) {
		// DuckDB orders the JSON text of the value, with its quotes, against the
		// UUID. No rule of D-013 says how the two compare.
		return nil, nil, false, cannot(c.span, "sort a UUID among the values of a column that mixes types", "= and <> compare them, and ::varchar makes a text of each")
	}
	if left, err = b.bring(c, c.left, c.right, common); err != nil {
		return nil, nil, false, err
	}
	if right, err = b.bring(c, c.right, c.left, common); err != nil {
		return nil, nil, false, err
	}
	return left, right, false, nil
}

// readBeside returns x as it is read beside a value of the type other. Only a
// quoted string changes, and only beside a HUGEINT that DuckDB has as a DOUBLE:
// it is the DOUBLE that it shows (value.DoubleBeside).
func readBeside(x plan.Expr, other value.Type) plan.Expr {
	if c, ok := x.(*plan.Const); ok && isLiteral(x) {
		if d, ok := value.DoubleBeside(c.Value.Str(), other); ok {
			return &plan.Const{Span: c.Span, Value: d, Typ: value.DoubleType, CanFail: true}
		}
	}
	return x
}

// readBesideAll returns the sides of an IN as each is read beside the others:
// readBeside applies if one of them is a HUGEINT that DuckDB has as a DOUBLE.
func readBesideAll(sides []side) []side {
	at := slices.IndexFunc(sides, func(s side) bool { return s.x.Type().DoubleInDuckDB })
	if at < 0 {
		return sides
	}
	out := slices.Clone(sides)
	for i := range out {
		out[i].x = readBeside(out[i].x, sides[at].x.Type())
	}
	return out
}

// bring converts s, a side of the comparison c, to the type common, in which
// the comparison is made because of the side by.
func (b *binder) bring(c comparison, s, by side, common value.Type) (plan.Expr, error) {
	other := beside{is: b.text(by) + " is " + a(by.x.Type()), asInstant: b.operandText(by.at) + "::timestamptz"}
	return b.quoted(s.x, s.at, common, other, func() error { return b.incomparable(c, by, s, common) })
}

// quoted converts x, a side of a comparison that the query has at at, to the type
// common. A quoted string has to be a value of that type (refuse) and has to stay
// the value that it shows (changed, where other says what x is compared with).
func (b *binder) quoted(x plan.Expr, at ast.Expr, common value.Type, other beside, refuse func() error) (plan.Expr, error) {
	lit, ok := x.(*plan.Const)
	ok = ok && isLiteral(x)
	if ok && !shaped(lit.Value.Str(), common) {
		return nil, refuse()
	}
	out, err := b.convert(x, common, refuse)
	if err != nil || !ok {
		return out, err
	}
	if err := b.changed(lit, at, out, common, other); err != nil {
		return nil, err
	}
	return out, nil
}

// shaped reports whether a quoted string can be a value of the type t, as far as
// that shows without the conversion: DuckDB reads a list from a text in
// brackets and an object from one in braces, and quern reads neither yet. Any
// other text is no such value, which is a clearer answer than "not supported".
func shaped(text string, t value.Type) bool {
	text = strings.TrimSpace(text)
	switch t.Kind {
	case value.KindList:
		return strings.HasPrefix(text, "[")
	case value.KindStruct, value.KindMap:
		return strings.HasPrefix(text, "{")
	}
	return true
}

// incomparable is the error of D-020 for bad, a side of the comparison c that
// cannot become a value of the type common. by is the side that has that type.
//
// Where a place that is null in every row gave a side its type, and a cast of
// the place makes the sides compare, the error says so in place of the form to
// write the other side in, and the hint is the query with the cast (untyped.go).
func (b *binder) incomparable(c comparison, by, bad side, common value.Type) error {
	byText, badText := b.text(by), b.text(bad)
	var e *diag.Error
	switch byType, badType := by.x.Type(), bad.x.Type(); {
	case byType.Kind == value.KindList && badType.Kind != value.KindList:
		e = diag.Errorf(diag.TypeMismatch, "%s is a list, and %s is not: list_contains(%s, value) looks for a value in the list, and len(%s) counts its elements",
			byText, badText, byText, byText).WithHint(b.listHint(c, by, bad))
	case byType.Kind == value.KindStruct && badType.Kind != value.KindStruct:
		e = diag.Errorf(diag.TypeMismatch, "%s is an object, and %s is not: compare a field of the object", byText, badText)
		if len(byType.Fields) > 0 {
			e.Message += ", such as " + byText + "." + afterDot(byType.Fields[0].Name)
		} else {
			e.Message += ". " + capital(noKeys(byText))
		}
	case isLiteral(bad.x):
		because := ""
		if inferred(by.x) && fromText(byType) {
			// The values are strings in the JSON.
			because = " because every value of it looks like one"
		}
		e = diag.Errorf(diag.TypeMismatch, "%s is %s%s, and %s %s", byText, a(byType), because, badText, misfit(bad.x, common))
		_, constant := by.x.(*plan.Const)
		switch example := literalOf(byType); {
		case b.untypedError(e, c):
		case example != "":
			// As texts, the two would compare letter by letter, which orders no date
			// that is written another way. So the hint does not choose: only the
			// reader knows whether the column is one of dates (docs/limits.md).
			e.Message += ": write it in the form of " + example
			if !constant && b.asVarchar(by) != "" {
				e.Message += ", or compare texts with " + b.operandText(by.at) + "::varchar"
			}
		case !constant:
			e.Hint = b.asVarchar(by)
		default:
			e.Message += ": write '" + byText + "', in quotes, to compare texts"
		}
	default:
		// In the order of the query.
		first, second := by, bad
		if bad.at.Pos().Offset < by.at.Pos().Offset {
			first, second = bad, by
		}
		firstType, secondType := aEach(first.x.Type(), second.x.Type())
		what := "the two"
		if byType.Kind == value.KindStruct {
			what = "a field that both have"
		}
		e = diag.Errorf(diag.TypeMismatch, "%s is %s, and %s is %s: %s cannot be compared",
			b.text(first), firstType, b.text(second), secondType, what)
		switch {
		case b.untypedError(e, c):
		case byType.Kind == value.KindList:
			e.Message += b.apart(c)
			e.Hint = b.listHint(c, by, bad)
		default:
			e.Message += b.apart(c)
		}
	}
	return e.At(c.span)
}

// literalOf is how a query writes a value of the type t that has a date or a time,
// and "" for any other type.
func literalOf(t value.Type) string {
	switch t.Kind {
	case value.KindDate:
		return "'2026-12-31'"
	case value.KindTime:
		return "'12:30:00'"
	case value.KindTimestamp, value.KindTimestampTZ:
		return "'2026-12-31 12:30:00'"
	}
	return ""
}

// apart says what to write for the two sides of c, which have no type in common:
// the date that a bare number was meant to be, the number that a text holds, or
// the texts of both.
func (b *binder) apart(c comparison) string {
	for _, s := range [2][2]side{{c.left, c.right}, {c.right, c.left}} {
		one, other := s[0], s[1]
		_, constant := other.x.(*plan.Const)
		switch ot := other.x.Type(); {
		case literalOf(one.x.Type()) != "" && constant && value.CheckCast(ot, value.DoubleType) == nil && ot.Kind != value.KindVarchar:
			return ". " + strings.ToUpper(valueOf(one.x.Type())[:1]) + valueOf(one.x.Type())[1:] + " is in single quotes, as in " + literalOf(one.x.Type())
		case one.x.Type().Kind == value.KindVarchar && valueOf(ot) == aNumber:
			return ". try_cast(" + b.text(one) + " as double) is the number that a text holds, and NULL for any other text"
		}
	}
	for _, s := range [2][2]side{{c.left, c.right}, {c.right, c.left}} {
		switch one, other := s[0], s[1]; {
		case one.x.Type().Kind == value.KindList && other.x.Type().Kind != value.KindList:
			return ". len(" + b.text(one) + ") counts the elements of the list, and list_contains(" + b.text(one) + ", value) looks for one"
		case one.x.Type().Kind == value.KindStruct && other.x.Type().Kind != value.KindStruct:
			if fields := one.x.Type().Fields; len(fields) > 0 {
				return ". Compare a field of the object, such as " + b.text(one) + "." + afterDot(fields[0].Name)
			}
			return ". Compare a field of the object. " + capital(noKeys(b.text(one)))
		}
	}
	if value.CheckCast(c.left.x.Type(), value.VarcharType) == nil && value.CheckCast(c.right.x.Type(), value.VarcharType) == nil {
		return ". ::varchar after each compares them as texts"
	}
	return ""
}

// asElement says how to give x, a value of the type t, the type elem of the
// elements that it is compared with, or "" if no cast does that.
func (b *binder) asElement(x ast.Expr, t, elem value.Type) string {
	if !named(elem) || value.CheckCast(t, elem) != nil {
		return ""
	}
	return ". " + b.operandText(x) + "::" + strings.ToLower(elem.String()) + " has the type of the elements"
}

// named reports whether a query can name the type t in a cast.
func named(t value.Type) bool {
	switch t.Kind {
	case value.KindNumber, value.KindStringLiteral, value.KindNull, value.KindJSON, value.KindList, value.KindStruct, value.KindMap:
		return false
	}
	return true
}

// fromText reports whether a value of the type t is a string in JSON, which the
// input wrote in a form that quern reads as t.
func fromText(t value.Type) bool {
	switch t.Kind {
	case value.KindDate, value.KindTime, value.KindTimestamp, value.KindTimestampTZ, value.KindUUID:
		return true
	}
	return false
}

// text is the side as the query wrote it.
func (b *binder) text(s side) string { return textOf(b.sql, s.at.Pos()) }

// withoutMark is t without the mark of a HUGEINT that DuckDB has as a DOUBLE
// (value.Type.DoubleInDuckDB), also on the elements of a list.
func withoutMark(t value.Type) value.Type {
	t.DoubleInDuckDB = false
	if t.Elem != nil {
		elem := withoutMark(*t.Elem)
		t.Elem = &elem
	}
	return t
}

// asDouble says why an error names a HUGEINT where one would pass: DuckDB has
// the first of xs with the mark (value.Type.DoubleInDuckDB) as a DOUBLE, and the
// error is the one that DuckDB gives for that DOUBLE (D-011 in
// docs/duckdb-differences.md). written are the expressions as the query has
// them. It is "" without such an x. The caller has found that the same types
// without the mark pass.
func (b *binder) asDouble(xs []plan.Expr, written []ast.Expr) string {
	for i, x := range xs {
		switch t := x.Type(); {
		case t.DoubleInDuckDB:
			return ". DuckDB has " + textOf(b.sql, written[i].Pos()) + " as a DOUBLE, and not a HUGEINT, because one of its values is 2^64 or more, or below -2^63"
		case t.Kind == value.KindList && t.Elem.DoubleInDuckDB:
			return ". DuckDB has " + textOf(b.sql, written[i].Pos()) + " as a list of DOUBLE, and not of HUGEINT, because one of its values is 2^64 or more, or below -2^63"
		}
	}
	return ""
}

// a is the type t in a message, with its article: "a BIGINT", "an INTEGER", "a
// list".
func a(t value.Type) string {
	switch t.Kind {
	case value.KindList:
		return "a list"
	case value.KindStruct:
		return "an object"
	case value.KindMap:
		return "a map"
	case value.KindJSON:
		return "a value of a column that mixes types"
	case value.KindNull:
		return "a NULL"
	case value.KindStringLiteral, value.KindVarchar:
		return "a text"
	}
	name := t.String()
	if name == "" {
		return "a value"
	}
	if strings.ContainsRune("AEIO", rune(name[0])) {
		return "an " + name
	}
	return "a " + name
}

// aEach is a of two types in one message. Two lists differ in their elements.
func aEach(s, t value.Type) (string, string) {
	if s.Kind == value.KindList && t.Kind == value.KindList {
		return "a list of " + s.Elem.String(), "a list of " + t.Elem.String()
	}
	return a(s), a(t)
}

// misfit says why the quoted string x is no value of the type t: it is none of
// that kind, or it is a number that t does not hold.
func misfit(x plan.Expr, t value.Type) string {
	is := valueOf(t)
	if c, ok := x.(*plan.Const); ok && is == aNumber {
		if _, err := value.Cast(c.Value, value.VarcharType, value.DoubleType, nil); err == nil {
			return "does not fit in " + a(t)
		}
	}
	return "is not " + is
}

const aNumber = "a number"

// valueOf is what a value of the type t is called: "a number", "a date".
func valueOf(t value.Type) string {
	switch t.Kind {
	case value.KindBoolean:
		return "true or false"
	case value.KindInteger, value.KindBigInt, value.KindHugeInt, value.KindUHugeInt, value.KindDouble, value.KindDecimal, value.KindBigNum:
		return aNumber
	case value.KindDate:
		return "a date"
	case value.KindTime:
		return "a time of day"
	case value.KindTimestamp, value.KindTimestampTZ:
		return "a date with a time"
	}
	return a(t)
}

// asVarchar is the query with ::varchar after the side s, which makes the
// comparison one of texts. It is "" if s has no text.
func (b *binder) asVarchar(s side) string {
	if value.CheckCast(s.x.Type(), value.VarcharType) != nil {
		return ""
	}
	return rewrite(b.sql, s.at.Pos(), b.operandText(s.at)+"::varchar")
}

// listHint is the query with what the comparison of a list and one value was
// probably meant to be: list_contains for a value that the list can hold, and
// len for a number beside a list of something else. It is "" if neither fits.
func (b *binder) listHint(c comparison, list, v side) string {
	elem, vt := *list.x.Type().Elem, v.x.Type()
	equality := c.op == "=" || c.op == "!=" || c.op == "<>"
	switch {
	case c.op == "":
	case equality && b.holds(elem, v.x):
		call := "list_contains(" + b.text(list) + ", " + b.text(v) + ")"
		if c.op != "=" {
			call = "not " + call
		}
		return rewrite(b.sql, c.span, call)
	case vt.Kind == value.KindInteger || vt.Kind == value.KindBigInt:
		return rewrite(b.sql, list.at.Pos(), "len("+b.text(list)+")")
	}
	return ""
}

// holds reports whether a list of the type elem can hold the value v, as
// list_contains asks.
func (b *binder) holds(elem value.Type, v plan.Expr) bool {
	if elem.Kind == value.KindNull {
		return true
	}
	v = readBeside(v, elem)
	if _, ok := value.MixType(elem, v.Type()); !ok {
		return false
	}
	if _, err := b.convert(v, elem, func() error { return errNoValue }); err != nil {
		return false
	}
	lit, ok := v.(*plan.Const)
	if !ok || !isLiteral(v) {
		return true
	}
	how, _ := value.ChangeIn(lit.Value.Str(), elem)
	return how == value.Unchanged
}

// errNoValue only says that a conversion was refused.
var errNoValue = diag.Errorf(diag.TypeMismatch, "no value of that type")

func (b *binder) in(e *ast.In) (plan.Expr, error) {
	x, err := b.compared(e.X)
	if err != nil {
		return nil, err
	}
	sides := []side{{x, e.X}}
	for _, entry := range e.List {
		bound, err := b.compared(entry)
		if err != nil {
			return nil, err
		}
		sides = append(sides, side{bound, entry})
	}
	if err := b.quotedName(e.Span, e.X, e.List...); err != nil {
		return nil, err
	}
	if err := b.inNull(e.Span, e.Not, e.X, e.List...); err != nil {
		return nil, err
	}
	sides = readBesideAll(sides)
	common, ok := oneType(sides)
	c := comparison{span: e.Span, left: sides[0], right: sides[1], sides: sides}
	out := &plan.In{Span: e.Span, Negated: e.Not, Mixed: !ok}
	if out.Mixed {
		if common.Kind == value.KindDecimal {
			// A text is still read as the type of all sides: beside the HUGEINT
			// alone, '1.6' would be 2.
			read := slices.Clone(sides)
			for i, s := range sides {
				if k := s.x.Type().Kind; k != value.KindVarchar && k != value.KindStringLiteral {
					continue
				}
				if read[i].x, err = b.bring(c, s, decides(sides, i, common), common); err != nil {
					return nil, err
				}
			}
			sides = read
		}
		// Each entry compares with X by the types of the two, as in a comparison
		// of its own. The executor converts X for each entry, so only a quoted
		// string is converted here.
		out.X = settled(sides[0].x)
		for _, entry := range sides[1:] {
			_, right, _, err := b.agree(comparison{span: e.Span, left: sides[0], right: entry, sides: sides})
			if err != nil {
				return nil, err
			}
			if !isLiteral(entry.x) {
				right = entry.x
			}
			out.List = append(out.List, right)
		}
		return out, nil
	}
	for i, s := range sides {
		bound, err := b.bring(c, s, decides(sides, i, common), common)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			out.X = bound
		} else {
			out.List = append(out.List, bound)
		}
	}
	return out, nil
}

// oneType returns the type to which X and every entry of an IN are brought.
// DuckDB joins the types from the left, each with the next. ok is false where
// X compares with each entry by the types of the two instead:
//
//   - A side is a value of a column that mixes types (D-013).
//   - X has the type "NULL". The entries then need no common type, and a quoted
//     string among them is not read as a number. DuckDB answers NULL for
//     `closed in (1, 'a')` over a column that is null in every row, and does
//     not convert 'a' (D-020 does not cover such a column).
//   - The type is a DECIMAL, and a side is a HUGEINT, which it may not hold.
//   - X is a HUGEINT that DuckDB has as a DOUBLE, and an entry is a text of the
//     input. The two compare as numbers, as they do with = (D-011).
//
// Such a HUGEINT among the entries counts as the DOUBLE that DuckDB has, if a
// text of the input is a side too: every side is then read as a DOUBLE, the
// text also beside the entries that are no such HUGEINT.
func oneType(sides []side) (common value.Type, ok bool) {
	common = sides[0].x.Type()
	if common.Kind == value.KindNull {
		return common, false
	}
	asDouble := slices.ContainsFunc(sides, func(s side) bool { return s.x.Type().DoubleInDuckDB }) &&
		slices.ContainsFunc(sides, func(s side) bool { return s.x.Type().Kind == value.KindVarchar })
	if asDouble && common.DoubleInDuckDB {
		return value.Type{Kind: value.KindNumber}, false
	}
	huge := false
	for _, s := range sides[1:] {
		t := s.x.Type()
		if common.Kind == value.KindJSON || t.Kind == value.KindJSON {
			return value.JSONType, false
		}
		if asDouble && t.DoubleInDuckDB {
			t = value.DoubleType
		}
		scale := max(common.Scale, t.Scale)
		if common, _ = value.CompareType(common, t, false); common.Kind == value.KindNumber {
			common, huge = value.DecimalOf(38, scale), true
		}
	}
	return common, !huge || common.Kind != value.KindDecimal
}

// decides returns the side that gives the comparison its type common: the first
// one of that kind, apart from the side at not, which is the one that does not
// fit.
func decides(sides []side, not int, common value.Type) side {
	for i, s := range sides {
		t := s.x.Type()
		if i != not && (t.Kind == common.Kind || t.DoubleInDuckDB && common.Kind == value.KindDouble) {
			return s
		}
	}
	if not == 0 {
		return sides[1]
	}
	return sides[0]
}

// equalsAny binds `x = any(list)`. DuckDB brings x and the elements to one type
// as it does for <, and not as for =: a text and a number do not compare.
func (b *binder) equalsAny(e *ast.EqualsAny) (plan.Expr, error) {
	x, err := b.compared(e.X)
	if err != nil {
		return nil, err
	}
	list, err := b.expr(e.List)
	if err != nil {
		return nil, err
	}
	out := &plan.EqualsAny{Span: e.Span, X: settled(x), List: list}
	lt, listText := list.Type(), textOf(b.sql, e.List.Pos())
	switch lt.Kind {
	case value.KindList:
	case value.KindNull:
		// No row has a list here, and = ANY of no list is false.
		return out, nil
	case value.KindStruct:
		return nil, cannot(e.List.Pos(), "look into an object with = any", "json_keys(meta) gives its keys as a list. For its values, "+elsewhere)
	case value.KindVarchar:
		return nil, diag.Errorf(diag.TypeMismatch, "= ANY looks for a value in a list, and %s is a text: contains(%s, part) looks for a part of it", listText, listText).At(e.List.Pos())
	default:
		return nil, diag.Errorf(diag.TypeMismatch, "= ANY looks for a value in a list, and %s is %s: = compares with one value", listText, a(lt)).At(e.List.Pos())
	}
	elem := *lt.Elem
	x = readBeside(x, elem)
	out.X = settled(x)
	xt := x.Type()
	if err := b.timeAmongMixed(e.Span, "= ANY", side{x, e.X}, side{list, e.List}, func(sought string) string {
		return sought + " = any(" + listText + ")"
	}); err != nil {
		return nil, err
	}
	common, ok := value.CompareType(xt, elem, true)
	if !ok {
		if u, ok := b.untypedOf(x, func(y plan.Expr) bool {
			_, ok := value.CompareType(y.Type(), elem, true)
			return ok
		}); ok {
			xText := textOf(b.sql, e.X.Pos())
			return nil, diag.Errorf(diag.TypeMismatch, "%s is %s, and %s is a list of %s: = ANY does not compare values of these types%s",
				xText, a(xt), listText, elem, b.whyUntyped(u, xText)).At(e.Span).WithHint(b.castHint(u))
		}
		why := ""
		if _, plain := value.CompareType(withoutMark(xt), withoutMark(elem), true); plain {
			why = b.asDouble([]plan.Expr{x, list}, []ast.Expr{e.X, e.List})
		}
		return nil, diag.Errorf(diag.TypeMismatch, "%s is %s, and %s is a list of %s: = ANY does not compare values of these types%s%s",
			textOf(b.sql, e.X.Pos()), a(xt), listText, elem, b.asElement(e.X, xt, elem), why).At(e.Span)
	}
	if common.Kind == value.KindNumber {
		out.Mixed = true
		return out, nil
	}
	refuse := func() error {
		xText := textOf(b.sql, e.X.Pos())
		if isLiteral(x) {
			wrong, want := misfit(x, common), valueOf(common)
			if strings.HasPrefix(wrong, "does not fit") {
				want += " in the range of " + a(common)
			}
			return diag.Errorf(diag.TypeMismatch, "%s is a list of %s, and %s %s: look for %s", listText, elem, xText, wrong, want).At(e.Span)
		}
		return diag.Errorf(diag.TypeMismatch, "%s is %s, and %s is a list of %s: the two cannot be compared%s", xText, a(xt), listText, elem, b.asElement(e.X, xt, elem)).At(e.Span)
	}
	if out.X, err = b.quoted(x, e.X, common, beside{is: listText + " is a list of " + elem.String()}, refuse); err != nil {
		return nil, err
	}
	if out.List, err = b.convert(list, value.ListOf(common), refuse); err != nil {
		return nil, err
	}
	return out, nil
}

// inList binds `x in list`, where list has no parentheses: DuckDB looks for x
// in the list, as list_contains(list, x) does. The right side has to be a list
// or a NULL: beside a text, or a value of a column that mixes types, DuckDB
// looks for x inside the text, as it does beside a text in the query, and quern
// stops (D-033 in docs/duckdb-differences.md). Beside any other value, as in
// `n in 5`, both stop. `n in null` and `n not in null`, with the word NULL,
// stop as `n in (null)` and `n not in (null)` do (D-044).
func (b *binder) inList(e *ast.InList) (plan.Expr, error) {
	list, err := b.expr(e.List)
	if err != nil {
		return nil, err
	}
	switch t := list.Type(); t.Kind {
	case value.KindList:
	case value.KindNull:
		if writtenNull(e.List) {
			// x goes first, as it does in parentheses, so a mistake in it is told
			// the same way in both.
			if _, err := b.compared(e.X); err != nil {
				return nil, err
			}
			return nil, b.inNull(e.Span, e.Not, e.X, e.List)
		}
	case value.KindVarchar, value.KindStringLiteral, value.KindJSON:
		return nil, b.inside(e.Span, e.X, e.List, e.Not, t)
	default:
		return nil, b.notList(e, list)
	}
	call, err := b.expr(&ast.Call{Span: e.Span, Name: ast.Ident{Span: e.In, Name: "list_contains"}, Args: []ast.Expr{e.List, e.X}, ArgsEnd: e.Span.End()})
	if err != nil || !e.Not {
		return call, err
	}
	return &plan.Not{Span: e.Span, X: call}, nil
}

// notList is the error for `x in y` without parentheses, where y is neither a
// list nor a text: a number, a date, a boolean or an object, as in `n in 5`.
// DuckDB finds no contains for it, and stops too. As beside a text (inside),
// the hint puts a value that the query writes in the parentheses of a list,
// and compares the whole value of any other y.
func (b *binder) notList(e *ast.InList, y plan.Expr) error {
	if _, err := b.compared(e.X); err != nil {
		return err
	}
	xText, yText := textOf(b.sql, e.X.Pos()), textOf(b.sql, e.List.Pos())
	not, op := "", "="
	if e.Not {
		not, op = "not ", "<>"
	}
	err := diag.Errorf(diag.TypeMismatch, "%s %sin %s looks for %s in a list, and %s is %s: in takes a list, or values in parentheses",
		xText, not, yText, xText, yText, a(y.Type())).At(e.Span)
	if _, written := constant(e.List); written {
		return err.WithHint(rewrite(b.sql, e.List.Pos(), "("+yText+")"))
	}
	compare := b.operandText(e.List) + " " + op + " " + b.operandText(e.X)
	err.Message += ", and " + compare + " compares the whole value"
	return err.WithHint(rewrite(b.sql, e.Span, compare))
}

// inText is the error for `x in 'text'`. DuckDB reads it as contains('text', x),
// and the parentheses of a list are missing far more often than such a search is
// meant (D-033 in docs/duckdb-differences.md).
func (b *binder) inText(e *ast.InText) error {
	return b.inside(e.Span, e.X, e.Text, e.Not, value.StringLiteralType)
}

// inside is the error for `x in y` without parentheses at span, where y, of the
// type yt, is a text or a value of a column that mixes types: DuckDB looks for
// x inside the text of y, as contains(y, x), so x is found in a longer text too,
// and an empty x in every text (D-033 in docs/duckdb-differences.md). Beside a
// text in the query the parentheses of a list are missing, and the hint puts
// them in. Beside any other y the hint compares the whole value. An x that is
// no text is a type-mismatch, as DuckDB finds no contains for it either, and
// beside any y but a text in the query, the hint compares the text of x.
func (b *binder) inside(span diag.Span, xe, ye ast.Expr, negated bool, yt value.Type) error {
	x, err := b.compared(xe)
	if err != nil {
		return err
	}
	xText, yText := textOf(b.sql, xe.Pos()), textOf(b.sql, ye.Pos())
	not, op := "", "="
	if negated {
		not, op = "not ", "<>"
	}
	// What DuckDB searches, what it finds that a comparison would not, and how
	// to compare the whole value instead.
	of, found := "the text "+yText, "it is found in a longer text too"
	compare := yText + " " + op + " " + xText
	whole, hint := compare+" compares the whole value", rewrite(b.sql, span, compare)
	switch yt.Kind {
	case value.KindStringLiteral:
		found = "a part of it and an empty text are found too"
		whole, hint = "a list of values is in parentheses", rewrite(b.sql, ye.Pos(), "("+yText+")")
	case value.KindJSON:
		of, found = "the text of "+yText+", "+a(yt), "a list is searched as its JSON text, and a longer text is found too"
	}
	if xt := x.Type(); !textual(xt) {
		err := diag.Errorf(diag.TypeMismatch, "%s %sin %s looks for a text inside %s, and %s is %s",
			xText, not, yText, of, xText, a(xt)).At(span)
		if yt.Kind == value.KindStringLiteral {
			err.Message += ": " + whole
			return err.WithHint(hint)
		}
		// x compares with the text of y only as a text, if it has one.
		if value.CheckCast(xt, value.VarcharType) != nil {
			return err
		}
		compare = yText + " " + op + " " + b.operandText(xe) + "::varchar"
		err.Message += ": " + compare + " compares the whole value"
		return err.WithHint(rewrite(b.sql, span, compare))
	}
	return diag.Errorf(diag.SQLSyntax, "%s %sin %s looks for %s inside %s, where %s: %s, and %scontains(%s, %s) is the search",
		xText, not, yText, xText, of, found, whole, not, yText, xText).At(span).WithHint(hint)
}

// textual reports whether DuckDB passes a value of the type t where a function
// or an operator takes a text. A NULL fits everywhere (D-010 in
// docs/duckdb-differences.md), and a value of a column that mixes types is read
// as its text (D-013).
func textual(t value.Type) bool {
	switch t.Kind {
	case value.KindVarchar, value.KindStringLiteral, value.KindNull, value.KindJSON:
		return true
	}
	return false
}

// notText says what to write where LIKE has x, a value of the type t that no
// cast makes a text of. is names a part that is not the value in front of LIKE.
func (b *binder) notText(x ast.Expr, t value.Type, is string) string {
	text := textOf(b.sql, x.Pos())
	switch {
	case is == "the pattern ":
		return ": a pattern is a text, as in 'a%'"
	case is != "":
		return `: it is one character in quotes, as in escape '\'`
	case t.Kind == value.KindList && t.Elem != nil && textual(*t.Elem):
		return ": concat_ws(' ', " + text + ") is the texts of the list as one text, and list_contains(" + text + ", value) looks for a whole element"
	case t.Kind == value.KindList:
		return ": list_contains(" + text + ", value) looks for an element of the list"
	case t.Kind == value.KindStruct && len(t.Fields) > 0:
		return ": compare a field of the object, such as " + text + "." + afterDot(t.Fields[0].Name)
	case t.NoKeys():
		return ": " + noKeys(text)
	}
	return ""
}

func (b *binder) like(e *ast.Like) (plan.Expr, error) {
	word := "LIKE"
	if e.IgnoreCase {
		word = "ILIKE"
	}
	out := &plan.Like{Span: e.Span, Negated: e.Not, IgnoreCase: e.IgnoreCase}
	for _, part := range [...]struct {
		at  ast.Expr
		to  *plan.Expr
		is  string
		fix bool
	}{{e.X, &out.X, "", true}, {e.Pattern, &out.Pattern, "the pattern ", false}, {e.Escape, &out.Escape, "the escape character ", false}} {
		if part.at == nil {
			continue
		}
		x, err := b.compared(part.at)
		if err != nil {
			return nil, err
		}
		if !textual(x.Type()) {
			err := diag.Errorf(diag.TypeMismatch, "%s compares texts, and %s%s is %s", word, part.is, textOf(b.sql, part.at.Pos()), a(x.Type())).At(part.at.Pos())
			if part.fix {
				err = err.WithHint(b.asVarchar(side{x, part.at}))
			}
			if err.Hint == "" {
				err.Message += b.notText(part.at, x.Type(), part.is)
			}
			return nil, err
		}
		if *part.to, err = b.convert(x, value.VarcharType, nil); err != nil {
			return nil, err
		}
	}
	if err := b.quotedName(e.Span, e.X, e.Pattern); err != nil {
		return nil, err
	}
	if pattern, ok := e.Pattern.(*ast.Literal); ok && e.Escape == nil && pattern.Kind == ast.LiteralString {
		if err := b.backslash(e, word, pattern.Text); err != nil {
			return nil, err
		}
	}
	return out, nil
}
