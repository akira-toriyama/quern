package gen

import (
	"bytes"
	"encoding/json/jsontext"
	"fmt"
	"iter"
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
	at, hidden := keyColumns(sorted, columnNames(right))
	for start, end := range sameKeysGroups(right.Rows, at) {
		if !sameRows(right, got, start, end) {
			return problem
		}
	}
	if hidden == "" {
		return ""
	}
	return fmt.Sprintf("%s, and maybe only among rows with the same keys: the key %s of ORDER BY is no column of the result, so which rows have the same keys is not known\n"+
		"    with the key in the select list, or a last key that differs in every row, the order can be compared", problem, hidden)
}

// paged compares the rows of a query of a list that has LIMIT or OFFSET, after
// Results found other rows in the two: problem. A LIMIT that cuts the rows with
// the same keys of ORDER BY at the end of the result lets DuckDB keep any of them,
// and so does an OFFSET at the start. cut says that the two differ only there:
// they have as many rows, the same keys in the same order, and the same rows
// with all other keys. Rows with the same keys may differ in a column that is no
// key, so a row of quern may still be wrong there. A key that is no column of the
// result hides which rows have the same keys: then cut is false, and the problem
// says that the rows may differ only there. It returns the problem.
func paged(sorted *ast.Query, right *oracle.Result, got *compare.Output, problem string) (_ string, cut bool) {
	names := columnNames(right)
	if sorted.Limit == nil && sorted.Offset == nil || len(right.Rows) != len(got.Rows) || !slices.Equal(names, got.Columns) {
		return problem, false
	}
	at, hidden := keyColumns(sorted, names)
	if wantKeys, gotKeys := keysOf(right, got, at); compare.Results(wantKeys, gotKeys, true) != "" {
		return problem, false
	}
	// A LIMIT of n cuts nothing if the result has fewer rows, and an OFFSET of 0
	// cuts nothing. A LIMIT or an OFFSET that is no number may cut.
	limits := sorted.Limit != nil && wholeNumber(sorted.Limit) <= len(right.Rows)
	offsets := sorted.Offset != nil && wholeNumber(sorted.Offset) != 0
	var limited, offset bool
	for start, end := range sameKeysGroups(right.Rows, at) {
		if sameRows(right, got, start, end) {
			continue
		}
		atStart, atEnd := start == 0 && offsets, end == len(right.Rows) && limits
		if !atStart && !atEnd {
			return problem, false
		}
		offset, limited = offset || atStart, limited || atEnd
	}
	where := "LIMIT cuts"
	switch {
	case !offset && !limited: // no group differs: Results did not compare rows
		return problem, false
	case offset && limited:
		where = "OFFSET and LIMIT cut"
	case offset:
		where = "OFFSET cuts"
	}
	_, rows, _ := strings.Cut(problem, "\n")
	if hidden != "" {
		return fmt.Sprintf("the rows differ, and maybe only among rows with the same keys where %s them: the key %s of ORDER BY is no column of the result, so which rows have the same keys is not known\n"+
			"    with the key in the select list, or a last key that differs in every row, the rows can be compared\n%s", where, hidden, rows), false
	}
	return fmt.Sprintf("the rows differ only among rows with the same keys of ORDER BY where %s them: DuckDB keeps any of them, and quern may have kept others, or a row of quern may be wrong in a column that is no key\n%s", where, rows), true
}

// wholeNumber returns the value of a whole number that is written as one, and -1
// for anything else.
func wholeNumber(e ast.Expr) int {
	if lit, ok := e.(*ast.Literal); ok && lit.Kind == ast.LiteralNumber {
		if n, err := strconv.Atoi(lit.Text); err == nil {
			return n
		}
	}
	return -1
}

// columnNames returns the names of the columns of DuckDB's result.
func columnNames(right *oracle.Result) []string {
	names := make([]string, len(right.Columns))
	for i, col := range right.Columns {
		names[i] = col.Name
	}
	return names
}

// sameKeysGroups yields the start and the end of each group of rows of DuckDB
// that have the same values in the columns at. DuckDB has sorted its rows, so the
// rows with the same keys are next to each other.
func sameKeysGroups(rows [][]jsontext.Value, at []int) iter.Seq2[int, int] {
	return func(yield func(int, int) bool) {
		start := 0
		for end := 1; end <= len(rows); end++ {
			if end < len(rows) && sameKeys(rows[start], rows[end], at) {
				continue
			}
			if !yield(start, end) {
				return
			}
			start = end
		}
	}
}

// sameRows reports whether the rows from start up to end are the same rows in
// both, in any order.
func sameRows(right *oracle.Result, got *compare.Output, start, end int) bool {
	part := &oracle.Result{Columns: right.Columns, Rows: right.Rows[start:end]}
	mine := &compare.Output{Columns: got.Columns, Rows: got.Rows[start:end]}
	return compare.Results(part, mine, false) == ""
}

// keysOf returns the columns at of the two results, which have as many rows.
func keysOf(right *oracle.Result, got *compare.Output, at []int) (*oracle.Result, *compare.Output) {
	keys, mine := &oracle.Result{}, &compare.Output{}
	for _, i := range at {
		keys.Columns = append(keys.Columns, right.Columns[i])
		mine.Columns = append(mine.Columns, got.Columns[i])
	}
	for r := range right.Rows {
		var row []jsontext.Value
		var cells []string
		for _, i := range at {
			row = append(row, right.Rows[r][i])
			cells = append(cells, got.Rows[r][i])
		}
		keys.Rows = append(keys.Rows, row)
		mine.Rows = append(mine.Rows, cells)
	}
	return keys, mine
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
