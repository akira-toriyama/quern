// Package exec runs a plan over the rows of the input and returns the rows of
// the result. It also counts what a query drops without saying so (a row lost
// to a comparison with NULL) and reports the count as a warning.
//
// It trusts the plan: names and types were settled by the binder, so nothing
// here looks a name up or converts a type the plan did not ask for. It returns
// values, never text: how a result is printed is not its concern.
//
// An operator or an expression it cannot run yet is refused with
// unsupported-syntax. This build runs a projection of columns over the scan.
package exec

import (
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// Run executes q over the rows of in, whose columns are the ones q's Scan was
// bound to. Without an ORDER BY the result keeps the order of the input. The
// input rows are not changed. The error is a *diag.Error.
func Run(q *plan.Query, in value.Table) (value.Table, []diag.Warning, error) {
	rows, err := run(q.Root, in)
	if err != nil {
		return value.Table{}, nil, err
	}
	return value.Table{Columns: q.Root.Columns(), Rows: rows, Zone: in.Zone}, nil, nil
}

func run(n plan.Node, in value.Table) ([][]value.Value, error) {
	switch n := n.(type) {
	case *plan.Scan:
		return in.Rows, nil
	case *plan.Project:
		rows, err := run(n.Input, in)
		if err != nil {
			return nil, err
		}
		out := make([][]value.Value, len(rows))
		for i, row := range rows {
			out[i] = make([]value.Value, len(n.Items))
			for j, item := range n.Items {
				if out[i][j], err = eval(item.Expr, row); err != nil {
					return nil, err
				}
			}
		}
		return out, nil
	case *plan.Filter:
		return nil, diag.Unsupported(n.Cond.Pos(), "WHERE")
	case *plan.Sort:
		return nil, diag.Unsupported(n.Keys[0].Expr.Pos(), "ORDER BY")
	case *plan.Limit:
		return nil, diag.Unsupported(n.Span, "LIMIT")
	default:
		return nil, diag.Errorf(diag.Internal, "the plan holds an operator this build does not know: %T", n)
	}
}

func eval(e plan.Expr, row []value.Value) (value.Value, error) {
	col, ok := e.(*plan.Column)
	if !ok {
		return value.Null, diag.Unsupported(e.Pos(), "an expression other than a column")
	}
	if col.Index < 0 || col.Index >= len(row) {
		return value.Null, diag.Errorf(diag.Internal, "column %q is bound to position %d of a row with %d values", col.Name, col.Index, len(row))
	}
	return row[col.Index], nil
}
