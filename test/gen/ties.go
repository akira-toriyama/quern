package gen

import (
	"bytes"
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/parse"
	"github.com/akira-toriyama/quern/test/compare"
	"github.com/akira-toriyama/quern/test/oracle"
)

// sortedBy parses the query that DuckDB runs for a query of a list, for its
// ORDER BY. It is nil if the query has none, or if it is SQL that quern does not
// read: then the order of the rows is compared row by row.
func sortedBy(sql string) *ast.Query {
	q, err := parse.Parse(sql)
	if err != nil || len(q.OrderBy) == 0 {
		return nil
	}
	return q
}

// inOrder compares the order of the rows of a query of a list, after Results
// found the same rows in both. DuckDB leaves open the order of rows whose keys of
// ORDER BY are the same, so such rows may be in any order. A key that is no column
// of the result hides which rows have the same keys: then a difference that may be
// only among them has a problem of its own. It returns what differs, or "".
func inOrder(sorted *ast.Query, right *oracle.Result, got *compare.Output) string {
	problem := compare.Results(right, got, true)
	if problem == "" {
		return ""
	}
	names := make([]string, len(right.Columns))
	for i, col := range right.Columns {
		names[i] = col.Name
	}
	at, hidden := keyColumns(sorted, names)
	// DuckDB has sorted its rows, so the rows with the same keys are next to each
	// other.
	start := 0
	for end := 1; end <= len(right.Rows); end++ {
		if end < len(right.Rows) && sameKeys(right.Rows[start], right.Rows[end], at) {
			continue
		}
		part := &oracle.Result{Columns: right.Columns, Rows: right.Rows[start:end]}
		mine := &compare.Output{Columns: got.Columns, Rows: got.Rows[start:end]}
		if compare.Results(part, mine, false) != "" {
			return problem
		}
		start = end
	}
	if hidden == "" {
		return ""
	}
	return fmt.Sprintf("%s, and maybe only among rows with the same keys: the key %s of ORDER BY is no column of the result, so which rows have the same keys is not known\n"+
		"    with the key in the select list, or a last key that differs in every row, the order can be compared", problem, hidden)
}

// sameKeys reports whether two rows of DuckDB have the same values in the columns
// at. Values that are written differently are not the same, so a difference
// among them still counts.
func sameKeys(a, b []jsontext.Value, at []int) bool {
	for _, i := range at {
		if !bytes.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

// keyColumns returns the columns of the result that hold the keys of ORDER BY,
// from the first key on and up to one that is no column. hidden is the text of
// that key, or "" if every key is a column. names are the columns of the result.
func keyColumns(q *ast.Query, names []string) (at []int, hidden string) {
	for _, o := range q.OrderBy {
		i := keyColumn(q, o.Expr, names)
		if i < 0 {
			span := o.Expr.Pos()
			return at, q.Text[span.Offset:span.End()]
		}
		at = append(at, i)
	}
	return at, ""
}

// keyColumn returns the column of the result that holds the key, as DuckDB 2.0.1
// binds a key of ORDER BY, or -1. It says -1 where it is not sure: a column it
// returns has the values by which DuckDB sorted.
func keyColumn(q *ast.Query, key ast.Expr, names []string) int {
	// A number is a place in the result, where * has its columns.
	if lit, ok := key.(*ast.Literal); ok && lit.Kind == ast.LiteralNumber {
		n, err := strconv.Atoi(lit.Text)
		if err != nil || n < 1 || n > len(names) {
			return -1
		}
		return n - 1
	}
	name := ""
	if ref, ok := key.(*ast.ColumnRef); ok && len(ref.Path) == 1 {
		name = ref.Path[0].Name
	}
	// An alias comes first, in any case, also before an item that is the same
	// name. DuckDB takes the last of several, and quern stops there (D-015).
	if name != "" {
		item := -1
		for i, s := range q.Select {
			if s.Alias != nil && strings.EqualFold(s.Alias.Name, name) {
				if item >= 0 {
					return -1
				}
				item = i
			}
		}
		if item >= 0 {
			return itemColumn(q, item, names)
		}
	}
	// Then an item with the same expression.
	for i, s := range q.Select {
		if _, star := s.Expr.(*ast.Star); !star && sameExpr(q.Text, s.Expr, key) {
			return itemColumn(q, i, names)
		}
	}
	// Then a column of the input, which * has among its columns. a.* of a struct a
	// has its fields instead, which may have the name of a column, so a * with a
	// name before it finds none.
	star := stars(q)
	if name == "" || star < 0 || q.Select[star].Expr.(*ast.Star).Table != nil {
		return -1
	}
	at := -1
	for i := star; i < len(names)-(len(q.Select)-star-1); i++ {
		if strings.EqualFold(names[i], name) {
			if at >= 0 {
				return -1
			}
			at = i
		}
	}
	return at
}

// sameExpr reports that two expressions are the same, which DuckDB finds when it
// compares them: two names that differ only in case, or the same text. It may
// miss some that DuckDB finds, which then are no column.
func sameExpr(sql string, a, b ast.Expr) bool {
	ra, okA := a.(*ast.ColumnRef)
	rb, okB := b.(*ast.ColumnRef)
	if okA && okB {
		return slices.EqualFunc(ra.Path, rb.Path, func(x, y ast.Ident) bool { return strings.EqualFold(x.Name, y.Name) })
	}
	text := func(e ast.Expr) string { span := e.Pos(); return sql[span.Offset:span.End()] }
	return text(a) == text(b)
}

// itemColumn returns the column of the result that an item of the select list
// has, or -1. * has a column for each column of the input, and EXCLUDE leaves
// some out, so an item after it is counted from the end.
func itemColumn(q *ast.Query, item int, names []string) int {
	star := stars(q)
	switch {
	case star == -2:
		return -1
	case star == -1 && len(names) != len(q.Select):
		return -1
	case star == -1 || item < star:
		return item
	}
	at := len(names) - (len(q.Select) - item)
	if at < star {
		return -1
	}
	return at
}

// stars returns the place of the one * in the select list, -1 if there is none,
// and -2 if there are several.
func stars(q *ast.Query) int {
	at := -1
	for i, s := range q.Select {
		if _, ok := s.Expr.(*ast.Star); ok {
			if at >= 0 {
				return -2
			}
			at = i
		}
	}
	return at
}
