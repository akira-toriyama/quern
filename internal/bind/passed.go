package bind

import (
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file says what a query may do with the text that coalesce makes of a
// date, a time or a UUID of the input and a text beside it, as in
// coalesce(due, '-') (value.Type.Written, D-022 in docs/duckdb-differences.md).
//
// quern has each value of it as a text: the string of the input, or the text
// beside it. DuckDB 2.0.1 has the DATE there. It stops at the text when a row
// needs it, and refuses the call where the text is a column. Printed, the two
// are the same rows. Read, they are not: as a DATE, '2026-01-05' is after
// '2026-01-1', and two spellings of one time are one value. So a query does
// with such a text only what has one answer under both:
//
//   - It prints it: as an item of the select list, alone or in a list.
//   - It tests it with IS NULL.
//   - It passes it on unchanged: through coalesce, through an aggregate that
//     keeps a value (passesOn), through a list of them, and through a query in
//     FROM or WITH and an alias.
//
// Everything else stops with type-mismatch before a row is read: on every day,
// and not only on one where the text is compared with a value that it orders
// another way. The message names the two ways to write the query, and ends with
// the query that makes a text of the date in DuckDB too, with ::varchar after
// it. That query gives another answer than DuckDB gives to the query that came
// in, so it is no hint (diag.Error.Other).
//
// The rule is in the places where the one for a JSON that a query made is
// (document.go): operand asks passed of each part whose type holds such a text,
// and the keys of ORDER BY and GROUP BY and the columns of DISTINCT
// (unordered), a conversion that the query did not write (convert) and the two
// sides of a comparison (agree) refuse by themselves.

// passesOn reports whether the function called name returns its argument i,
// from 0, of the type t, without looking at the value: what it returns of a
// value that a query only prints is such a value.
func passesOn(name string, i int, t value.Type) bool {
	switch name {
	case "coalesce":
		return true
	case "count", "list", "any_value", "first", "last", "arg_max", "arg_min", "arg_max_null", "arg_min_null":
		return i == 0
	case "len", "length", "list_extract", "list_filter", "list_transform":
		// A list of them is a list as any other.
		return i == 0 && t.Kind == value.KindList
	}
	return false
}

// passed is the error for part, a part of the expression whole that is bound to
// x, whose type is a text that a query only prints and passes on or holds one,
// or nil where the query may have it there (see the top of this file). whole is
// nil for an expression that is no part of another: an item of the select list,
// a key of ORDER BY, the WHERE.
func (b *binder) passed(whole, part ast.Expr, x plan.Expr) error {
	text := x.Type().Kind == value.KindVarchar
	switch whole := whole.(type) {
	case nil, *ast.IsNull, *ast.Subquery:
		return nil
	case *ast.ColumnRef:
		// An alias, which is bound as the item that it names.
		return nil
	case *ast.Cast:
		return b.onlyPrinted(part.Pos(), textOf(b.sql, part.Pos()), x, "convert %s")
	case *ast.Field, *ast.Index, *ast.Slice:
		if !text {
			return nil // a list or an object that holds one: field, element and slice say what it has
		}
		return b.onlyPrinted(part.Pos(), textOf(b.sql, part.Pos()), x, "take a part of %s")
	case *ast.Binary:
		switch {
		case isArrow(whole):
			return b.onlyPrinted(part.Pos(), textOf(b.sql, part.Pos()), x, "read %s as a JSON")
		case whole.Op == ast.OpAnd || whole.Op == ast.OpOr:
			return b.onlyPrinted(part.Pos(), textOf(b.sql, part.Pos()), x, "use %s as a condition")
		}
		return b.onlyPrinted(part.Pos(), textOf(b.sql, part.Pos()), x, "compare %s")
	case *ast.In, *ast.InList, *ast.InText, *ast.EqualsAny, *ast.Like:
		return b.onlyPrinted(part.Pos(), textOf(b.sql, part.Pos()), x, "compare %s")
	case *ast.IsBool:
		return b.onlyPrinted(part.Pos(), textOf(b.sql, part.Pos()), x, "use %s as a condition")
	case *ast.Unary:
		if whole.Op == ast.OpNot {
			return b.onlyPrinted(part.Pos(), textOf(b.sql, part.Pos()), x, "use %s as a condition")
		}
	case *ast.Comprehension:
		if part == whole.List && !text || part == whole.Result {
			return nil
		}
		if part == whole.If {
			return b.onlyPrinted(part.Pos(), textOf(b.sql, part.Pos()), x, "use %s as a condition")
		}
	case *ast.Call:
		return b.passedArgument(whole, part, x)
	}
	return b.onlyPrinted(part.Pos(), textOf(b.sql, part.Pos()), x, "use %s here")
}

// passedArgument is passed for a part of the call whole.
func (b *binder) passedArgument(whole *ast.Call, part ast.Expr, x plan.Expr) error {
	if isUnnest(whole) {
		return nil // unnest says what it opens
	}
	i := slices.Index(whole.Args, part)
	if i < 0 {
		for _, arg := range whole.Args {
			if lambda, ok := arg.(*ast.Lambda); ok && lambda.Body == part {
				// What the lambda gives for an element: the function converts a
				// condition (convert), and keeps any other value.
				return nil
			}
		}
		if whole.Filter == part {
			return b.onlyPrinted(part.Pos(), textOf(b.sql, part.Pos()), x, "use %s as a condition")
		}
		// A key of the ORDER BY in the call.
		return b.onlyPrinted(part.Pos(), textOf(b.sql, part.Pos()), x, "sort by %s")
	}
	name := lower(whole.Name.Name)
	if f, ok := b.funcs.Lookup(whole.Name.Name); ok {
		name = f.Name
	}
	switch {
	case whole.Distinct:
		return b.onlyPrinted(part.Pos(), textOf(b.sql, part.Pos()), x, "tell apart the values of %s (DISTINCT)")
	case passesOn(name, i, x.Type()):
		return nil
	}
	return b.onlyPrinted(part.Pos(), textOf(b.sql, part.Pos()), x, "give %s to "+name)
}

// onlyPrinted is the error for x at the span at, a text that a query only
// prints and passes on or a value that holds one, where the query reads it.
// shown is x as the query has it there, and what says what the query does with
// it, with %s for shown: "compare %s".
//
// The message names the two ways to write the query: the date itself, which
// compares and sorts as one, and ::varchar after it, which makes the coalesce a
// text in DuckDB too. Where x says which coalesce made the text (writtenDates),
// the query with ::varchar is at the end of the message.
func (b *binder) onlyPrinted(at diag.Span, shown string, x plan.Expr, what string) *diag.Error {
	is := "it is"
	if x.Type().Kind != value.KindVarchar {
		is = "it holds"
	}
	dates := b.writtenDates(x, nil)
	if len(dates) == 0 {
		// A column of a query in FROM, the element of a list in a lambda: the
		// coalesce is not in this expression.
		return diag.Errorf(diag.TypeMismatch, "quern does not %s: %s a text here, a date, a time or a UUID as the input wrote it or the text beside it in a coalesce, and no text in DuckDB, which stops at that text or refuses it. %s By itself, the date compares and sorts as one, and ::varchar after it in the coalesce makes a text of it in DuckDB too, which compares, sorts and converts as any text",
			fmt.Sprintf(what, shown), is, onlyPrintedUses).At(at)
	}
	names, types := make([]string, len(dates)), make([]value.Type, len(dates))
	sql := b.sql
	for i, d := range slices.Backward(dates) {
		names[i], types[i] = textOf(b.sql, d.Pos()), d.X.Type()
		sql = rewrite(sql, d.Pos(), operandOf(d.X, names[i])+"::varchar")
	}
	them, alone, each := "it", "By itself, "+names[0]+" compares and sorts as "+a(types[0].Made()), "it"
	if len(names) > 1 {
		them, alone, each = "them", "By themselves, "+andList(names)+" compare and sort as what they are", "each"
	}
	return diag.Errorf(diag.TypeMismatch, "quern does not %s: %s a text here, %s as the input wrote %s or the text beside %s, and %s in DuckDB, which stops at that text or refuses it. %s %s, and ::varchar after %s in the coalesce makes a text of it in DuckDB too, which compares, sorts and converts as any text",
		fmt.Sprintf(what, shown), is, orList(names), them, them, inDuckDB(types), onlyPrintedUses, alone, each).
		At(at).WithOther(asTextLead, sql)
}

// onlyPrintedUses says what a query does with a text that it only prints and
// passes on.
const onlyPrintedUses = "A query prints such a value, tests it with IS NULL and passes it on."

// writtenDates returns the arguments of the calls of coalesce in x that are a
// date, a time or a UUID of the input as a text: the casts that keep the string
// of the input (plan.Cast.AsWritten), in the order of the query. It looks where
// x passes such a text on, also through an aggregate of the query, and finds
// none where the coalesce is not in x.
func (b *binder) writtenDates(x plan.Expr, out []*plan.Cast) []*plan.Cast {
	switch x := x.(type) {
	case *plan.Cast:
		if x.AsWritten {
			return append(out, x)
		}
	case *plan.Call:
		for _, arg := range x.Args {
			out = b.writtenDates(arg, out)
		}
	case *plan.Field:
		return b.writtenDates(x.X, out)
	case *plan.Element:
		return b.writtenDates(x.X, out)
	case *plan.Slice:
		return b.writtenDates(x.X, out)
	case *plan.Lambda:
		return b.writtenDates(x.Body, out)
	case *plan.Column:
		// The column of a group that stands for a call of an aggregate.
		if g := b.agg; g != nil && slices.Contains(g.refs, x) {
			for _, arg := range g.calls[x.Index].Args {
				out = b.writtenDates(arg, out)
			}
		}
	}
	return out
}

// operandOf is text, the SQL of x, in parentheses if a :: after it could take
// only a part of it.
func operandOf(x plan.Expr, text string) string {
	switch x.(type) {
	case *plan.Column, *plan.Field, *plan.Element, *plan.Slice, *plan.Param, *plan.Call:
		return text
	}
	return "(" + text + ")"
}

// inDuckDB names what DuckDB has in the place of a text that coalesce made of
// values of the types: the type that they share there, with its article, or "no
// text" where DuckDB has no such type and refuses the call.
func inDuckDB(types []value.Type) string {
	common := types[0].Made()
	for _, t := range types[1:] {
		mixed, ok := value.MixType(common, t.Made())
		if !ok {
			return "no text"
		}
		common = mixed
	}
	return a(common)
}

// orList lists names for a message: "a, b or c".
func orList(names []string) string { return listed(names, " or ") }

// andList lists names for a message: "a, b and c".
func andList(names []string) string { return listed(names, " and ") }

func listed(names []string, last string) string {
	if n := len(names); n > 1 {
		return strings.Join(names[:n-1], ", ") + last + names[n-1]
	}
	return names[0]
}
