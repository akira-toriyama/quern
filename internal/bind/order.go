package bind

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// sorted returns rows in the order that ORDER BY asks for. items are the columns
// of the result.
func (b *binder) sorted(q *ast.Query, rows plan.Node, items []plan.Item) (plan.Node, error) {
	if len(q.OrderBy) == 0 {
		return rows, nil
	}
	sort := &plan.Sort{Input: rows}
	for _, o := range q.OrderBy {
		if _, all := o.Expr.(*ast.Star); all {
			// ORDER BY ALL, which is alone in ORDER BY.
			sort.All = o.Span
			for _, item := range items {
				if err := b.unordered(o.Span, item.Expr.Type(), "sort by every column (ORDER BY ALL), of which one is"); err != nil {
					return nil, err
				}
				sort.Keys = append(sort.Keys, plan.SortKey{Expr: item.Expr, Desc: o.Desc, NullsFirst: o.Nulls == ast.NullsFirst})
			}
			continue
		}
		x, err := b.sortKey(o.Expr, items)
		if err != nil {
			return nil, err
		}
		if err := b.unordered(o.Expr.Pos(), x.Type(), "sort by"); err != nil {
			return nil, b.orAsText(err, o.Expr)
		}
		// NULL goes last without a word about it, even with DESC.
		sort.Keys = append(sort.Keys, plan.SortKey{Expr: x, Desc: o.Desc, NullsFirst: o.Nulls == ast.NullsFirst})
	}
	return sort, nil
}

// sortKey binds an entry of ORDER BY: the number of a column of the result, a
// name, or an expression.
func (b *binder) sortKey(e ast.Expr, items []plan.Item) (plan.Expr, error) {
	if ref, ok := e.(*ast.ColumnRef); ok {
		if x, err := b.output(ref.Path); x != nil || err != nil {
			return settled(x), err
		}
		return b.expr(ref)
	}
	c, ok := constant(e)
	if !ok {
		return b.expr(e)
	}
	if kind := c.Typ.Kind; kind != value.KindInteger && kind != value.KindBigInt {
		return nil, diag.Errorf(diag.SQLSyntax, "ORDER BY %s does nothing: it takes a name, or the number of a column of the result", textOf(b.sql, c.Span)).At(c.Span)
	}
	n := c.Value.Int64()
	if n < 1 || n > int64(len(items)) {
		err := diag.Errorf(diag.ColumnNotFound, "ORDER BY %d names no column: the result has %d, counted from 1%s", n, len(items), fromTheEnd(n)).At(c.Span)
		if i := meant(n, len(items)); i > 0 {
			err = err.WithHint(rewrite(b.sql, c.Span, strconv.Itoa(i)))
		}
		return nil, err
	}
	return items[n-1].Expr, nil
}

// limitFirst is the LIMIT from which DuckDB computes the select list before it
// cuts (LimitPushdown in src/optimizer/limit_pushdown.cpp of DuckDB 2.0.1).
const limitFirst = 8192

// limited returns the result: the select list items of rows, cut to what LIMIT
// and OFFSET leave.
//
// Without an OFFSET the Limit is always below the Project. From limitFirst on
// DuckDB has it above, and computes the select list for whole chunks of up to
// 2,048 rows until it has the last row it needs: a row that fails after that row
// in the same chunk stops DuckDB and not quern. With an OFFSET it computes the
// rows that OFFSET skips too, and quern then computes every row: a row that fails
// after that chunk stops quern and not DuckDB. Both take a LIMIT of limitFirst or
// more, and an input that goes on after it.
func (b *binder) limited(q *ast.Query, rows plan.Node, items []plan.Item) (plan.Node, error) {
	count, hasCount, err := b.rowCount(q.Limit, "LIMIT")
	if err != nil {
		return nil, err
	}
	offset, hasOffset, err := b.rowCount(q.Offset, "OFFSET")
	if err != nil {
		return nil, err
	}
	if !hasCount && !hasOffset {
		return &plan.Project{Input: rows, Items: items}, nil
	}
	limit := &plan.Limit{Span: q.Paging, Input: rows, Count: count, HasCount: hasCount, Offset: offset}
	// DuckDB computes a query inside an item for every row, and the select list
	// of a query inside an expression for each of its rows (subquery.go).
	inside := b.outer != nil || slices.ContainsFunc(items, func(it plan.Item) bool { return hasSubquery(it.Expr) })
	if len(q.OrderBy) > 0 || offset > 0 && (!hasCount || count >= limitFirst) || inside {
		limit.Input = &plan.Project{Input: rows, Items: items}
		return limit, nil
	}
	return &plan.Project{Input: limit, Items: items}, nil
}

// rowCount is the number of rows after LIMIT or OFFSET. As in DuckDB, NULL is as
// good as no clause, and any other constant is converted: '2' is 2 rows. A
// conversion that package value does not have yet is refused there.
func (b *binder) rowCount(e ast.Expr, clause string) (n int64, given bool, err error) {
	if e == nil {
		return 0, false, nil
	}
	c, ok := constant(e)
	if !ok {
		if _, isName := e.(*ast.ColumnRef); isName {
			return 0, false, diag.Errorf(diag.SQLSyntax, "%s takes a number of rows and cannot read a column: write the number itself, as in %s 10", clause, strings.ToLower(clause)).At(e.Pos())
		}
		return 0, false, cannot(e.Pos(), "calculate a number for "+clause, "write the number itself, as in "+strings.ToLower(clause)+" 10")
	}
	v, err := toBigInt(c)
	if err != nil || v.IsNull() {
		return 0, false, err
	}
	if v.Int64() < 0 {
		return 0, false, diag.Errorf(diag.SQLSyntax, "%s cannot be negative: write 0 or more", clause).At(c.Span)
	}
	return v.Int64(), true, nil
}

// constant returns the value of a literal, or of a number with signs in front of
// it. ok is false for any other expression.
func constant(e ast.Expr) (c *plan.Const, ok bool) {
	c = &plan.Const{Span: e.Pos()}
	if n, minus := number(e); n != nil {
		if c.Value, c.Typ, ok = value.NumberLiteral(n.Text); minus {
			c.Value, c.Typ = value.NegateLiteral(c.Value, c.Typ)
		}
		return c, ok
	}
	lit, ok := e.(*ast.Literal)
	if !ok {
		return nil, false
	}
	switch lit.Kind {
	case ast.LiteralBoolean:
		c.Value, c.Typ = value.Boolean(lit.Text == "true"), value.BooleanType
	case ast.LiteralString:
		c.Value, c.Typ = value.Varchar(lit.Text), value.VarcharType
	case ast.LiteralNull:
		// A "NULL" in DuckDB too, as a column of it is where a query in FROM has
		// `null as x`.
		c.Typ.NullInDuckDB = true
	}
	return c, true
}

// toBigInt converts a constant to a BIGINT as DuckDB does.
func toBigInt(c *plan.Const) (value.Value, error) {
	v, err := value.Cast(c.Value, c.Typ, value.BigIntType, nil)
	if e, ok := errors.AsType[*diag.Error](err); ok {
		return v, e.At(c.Span)
	}
	return v, err
}
