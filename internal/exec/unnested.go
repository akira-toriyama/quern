package exec

import (
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// leftOut are the rows of the input of a plan.Unnest whose lists have no
// element, and which it left out: null says for each whether its list was NULL,
// and not [], and input which row of the input it came from.
type leftOut struct {
	node  *plan.Unnest
	rows  [][]value.Value
	null  []bool
	input []int
}

// unnested is the warning rows-dropped-by-unnest: for each unnest, the rows that it
// left out because their list is [] or NULL, as DuckDB does, and the table of FROM
// that keeps them, LEFT JOIN … ON TRUE.
//
// It is only for a query whose result reads more of a row than its elements
// (readsRow): select distinct unnest(tags) lists the elements, and misses no row
// without one.
//
// A row of an UNNEST of FROM counts only if the table that the warning names
// brings it back: with NULL in the place of an element, the UNNESTs after it and
// the WHERE must keep it. A row that the WHERE drops then is no row that the query
// was missing, and LEFT JOIN would not bring it back. The calls of unnest in the
// select list stand over the WHERE, so every row that they leave out counts.
func unnested(f *facts) []diag.Warning {
	r := f.run
	var out []diag.Warning
	for k, gone := range r.unnested {
		if len(gone.rows) == 0 || len(gone.node.Calls) != len(gone.node.Lists) || !readsRow(f.query.Root, gone.node) {
			// A plan without the spans has nothing to quote.
			continue
		}
		var empty, null []int
		for i := range gone.rows {
			if gone.node.FromTable && !r.bringsBack(k, i) {
				continue
			}
			if gone.null[i] {
				null = append(null, gone.input[i])
			} else {
				empty = append(empty, gone.input[i])
			}
		}
		if len(empty)+len(null) == 0 {
			continue
		}
		out = append(out, r.leftOutWarning(gone, empty, null))
	}
	return out
}

// bringsBack reports whether the same query keeps row i of those that the UNNEST
// of FROM r.unnested[k] left out, if that UNNEST is LEFT JOIN … ON TRUE.
func (r *run) bringsBack(k, i int) bool {
	quiet := *r // as in facts.eval
	quiet.zone = &value.Zone{Loc: r.zone.Loc}
	gone := r.unnested[k]
	made := [][]value.Value{append(slices.Clip(gone.rows[i]), make([]value.Value, len(gone.node.Columns())-len(gone.node.Input.Columns()))...)}
	for _, next := range r.unnested[k+1:] {
		if !next.node.FromTable {
			break
		}
		made = quiet.unnestAgain(next.node, made)
	}
	if f := r.overFrom; f != nil && len(made) > 0 {
		made = quiet.passing(f, made)
	}
	return len(made) > 0
}

// unnestAgain returns the rows that the UNNEST of FROM n makes of rows. A row for
// which its list fails is left out.
func (r *run) unnestAgain(n *plan.Unnest, rows [][]value.Value) [][]value.Value {
	list, err := r.compiler(n.Input).compile(n.Lists[0])
	if err != nil {
		return nil
	}
	added := len(n.Columns()) - len(n.Input.Columns())
	var out [][]value.Value
	for _, row := range rows {
		v, err := list(row)
		if err != nil {
			continue
		}
		var elems []value.Value
		if v.Kind() == value.KindList {
			elems = v.Elems()
		}
		if len(elems) == 0 && n.Outer {
			elems = []value.Value{{}}
		}
		for _, e := range elems {
			made := append(slices.Clip(row), make([]value.Value, added)...)
			switch {
			case !n.Entries:
				made[len(row)] = e
			case !e.IsNull():
				copy(made[len(row):], e.Elems())
			}
			out = append(out, made)
		}
	}
	return out
}

// passing returns the rows for which the filter f is true. A row for which it fails
// is left out.
func (r *run) passing(f *plan.Filter, rows [][]value.Value) [][]value.Value {
	c := r.compiler(f.Input)
	cond, err := c.condition(f.Cond)
	if err != nil {
		return nil
	}
	if f.Grouped != nil {
		grouped, err := c.condition(f.Grouped)
		if err != nil {
			return nil
		}
		cond = eitherFalse(cond, grouped)
	}
	var out [][]value.Value
	for _, row := range rows {
		if v, err := cond(row); err == nil && !v.IsNull() && v.Bool() {
			out = append(out, row)
		}
	}
	return out
}

// leftOutWarning says how many rows the unnest of gone left out, which had [] in
// the rows empty of the input and NULL in the rows null.
//
//	unnest(repos): 2 rows are not in the result: repos is [] in 1 row and NULL in
//	1 row. The first is row 3 of the input. To keep them: left join unnest(repos)
//	as u(repo) on true
func (r *run) leftOutWarning(gone leftOut, empty, null []int) diag.Warning {
	n := gone.node
	c := r.compiler(n.Input)
	calls := make([]string, len(n.Calls))
	for i, at := range n.Calls {
		calls[i] = c.text(at)
	}
	count := len(empty) + len(null)
	first := slices.Min(append(slices.Clone(empty), null...))
	var b strings.Builder
	b.WriteString(strings.Join(calls, ", ") + ": ")
	switch {
	case count == 1 && r.agg != nil:
		b.WriteString("1 row is not aggregated: ")
	case count == 1:
		b.WriteString("1 row is not in the result: ")
	case r.agg != nil:
		fmt.Fprintf(&b, "%d rows are not aggregated: ", count)
	default:
		fmt.Fprintf(&b, "%d rows are not in the result: ", count)
	}
	var columns []string
	if len(n.Lists) == 1 {
		list, none := n.Lists[0], "[]"
		if n.Entries {
			// What has no entry is the value that the json_each opens.
			list, none = eachArgument(list)
		}
		var why []string
		if len(empty) > 0 {
			why = append(why, none+" in "+rowsOf(len(empty)))
		}
		if len(null) > 0 {
			why = append(why, "NULL in "+rowsOf(len(null)))
		}
		if count == 1 {
			why = []string{strings.TrimSuffix(why[0], "1 row") + "row " + itoa(first+1) + " of " + r.of}
		}
		at, place := c.pos(list) // the column of a query in FROM is a place
		b.WriteString(c.text(at) + " is " + strings.Join(why, " and "))
		switch list.(type) {
		case *plan.Column, *plan.Field:
			place = true
		}
		if place {
			columns = []string{c.text(at)}
		}
	} else if count == 1 {
		fmt.Fprintf(&b, "none of the lists has an element in row %d of %s", first+1, r.of)
	} else {
		b.WriteString("none of the lists has an element there")
	}
	if count == 1 {
		b.WriteString(".")
	} else {
		fmt.Fprintf(&b, ". The first is row %d of %s.", first+1, r.of)
	}
	them := "them"
	if count == 1 {
		them = "it"
	}
	switch {
	case n.Keep == "":
	case n.KeepAs == "":
		fmt.Fprintf(&b, " To keep %s: %s", them, n.Keep)
	default:
		fmt.Fprintf(&b, " To keep %s, open the list in FROM with %s, and select %s in the place of %s.", them, n.Keep, n.KeepAs, calls[0])
	}
	at := n.Calls[0]
	return diag.Warning{
		Kind:    diag.RowsDroppedByUnnest,
		Message: b.String(),
		Span:    &at,
		Rows:    count,
		Columns: columns,
		Hint:    n.Keep,
	}
}

// eachArgument returns the value that a json_each opens, whose entries the plan
// has as list, and how a message writes one that has no entry.
func eachArgument(list plan.Expr) (arg plan.Expr, none string) {
	call, ok := list.(*plan.Call)
	if !ok || len(call.Args) != 1 {
		return list, "{}"
	}
	arg = call.Args[0]
	for {
		cast, ok := arg.(*plan.Cast)
		if !ok || !cast.Implicit {
			break
		}
		arg = cast.X
	}
	switch arg.Type().Kind {
	case value.KindList:
		return arg, "[]"
	case value.KindStruct:
		return arg, "{}"
	}
	return arg, "{} or []"
}

// rowsOf is "1 row" or "n rows".
func rowsOf(n int) string {
	if n == 1 {
		return "1 row"
	}
	return itoa(n) + " rows"
}

// readsRow reports whether the result reads more of the rows of n than the
// elements that it adds: a column of its input, read outside the WHERE and the
// lists that unnest opens, by the select list, GROUP BY, an aggregate, ORDER BY
// or DISTINCT.
func readsRow(root plan.Node, n *plan.Unnest) bool {
	width := len(n.Input.Columns())
	var reads func(e plan.Expr) bool
	reads = func(e plan.Expr) bool {
		switch e := e.(type) {
		case *plan.Column:
			return e.Index >= 0 && e.Index < width
		case *plan.Lambda:
			return reads(e.Body)
		case *plan.Call:
			if e.Impl.Each != nil {
				return slices.ContainsFunc(e.Args, reads) // operands takes it whole
			}
		}
		return slices.ContainsFunc(operands(e), reads)
	}
	return slices.ContainsFunc(rowExprs(root, nil), reads)
}

// rowExprs adds to out the expressions above the WHERE that read the rows of the
// tables of FROM, with the columns that the calls of unnest in the select list
// add to them: those that no Project or Aggregate stands between.
func rowExprs(n plan.Node, out []plan.Expr) []plan.Expr {
	switch x := n.(type) {
	case *plan.Project:
		if rowShaped(x.Input) {
			for _, item := range x.Items {
				out = append(out, item.Expr)
			}
		}
		return rowExprs(x.Input, out)
	case *plan.Aggregate:
		out = append(out, x.Groups...)
		for _, call := range x.Calls {
			out = append(out, call.Args...)
			if call.Filter != nil {
				out = append(out, call.Filter)
			}
			for _, key := range call.OrderBy {
				out = append(out, key.Expr)
			}
		}
		return rowExprs(x.Input, out)
	case *plan.Sort:
		if rowShaped(x.Input) {
			for _, key := range x.Keys {
				out = append(out, key.Expr)
			}
		}
		return rowExprs(x.Input, out)
	case *plan.DistinctRows:
		if rowShaped(x.Input) {
			out = append(append(out, x.Values...), x.Computed...)
		}
		return rowExprs(x.Input, out)
	case *plan.Filter:
		return rowExprs(x.Input, out)
	case *plan.Limit:
		return rowExprs(x.Input, out)
	case *plan.Unnest:
		return rowExprs(x.Input, out)
	}
	return out
}

// rowShaped reports whether the rows of n are rows of the tables of FROM, with
// the columns of the calls of unnest in the select list.
func rowShaped(n plan.Node) bool {
	switch x := n.(type) {
	case *plan.Scan, *plan.Unnest:
		return true
	case *plan.Filter:
		return rowShaped(x.Input)
	case *plan.Sort:
		return rowShaped(x.Input)
	case *plan.Limit:
		return rowShaped(x.Input)
	case *plan.DistinctRows:
		return rowShaped(x.Input)
	}
	return false
}
