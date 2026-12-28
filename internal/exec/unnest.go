package exec

import (
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// unnest makes a row for each element of the lists of n (plan.Unnest): the row
// of its input, and then element i of each list, or NULL for a list that has
// fewer. A list that is NULL has no elements. A row whose lists have none is
// left out, or with n.Outer kept once.
//
// The rows of an UNNEST of FROM take the place of the input for all that runs
// above it: they are what the WHERE reads and what a notice counts, and a row of
// the result is made from one of them. base says which row of the input each of
// them came from, for a message that names a row.
func (r *run) unnest(n *plan.Unnest) (rows, error) {
	in, err := r.node(n.Input)
	if err != nil {
		return rows{}, err
	}
	c := r.compiler(n.Input)
	lists, err := c.compileAll(n.Lists...)
	if err != nil {
		return rows{}, err
	}
	// The elements are those of the input, which are not copied, so this takes
	// one slice header for each list of a row.
	elems := make([][]value.Value, len(in.vals)*len(lists))
	counts := make([]int, len(in.vals))
	total := 0
	gone := leftOut{node: n}
	for i, row := range in.vals {
		null := false
		for j, list := range lists {
			v, err := list(row)
			if err != nil {
				return rows{}, r.inRow(err, in.input(i))
			}
			if v.Kind() == value.KindList {
				elems[i*len(lists)+j] = v.Elems()
				counts[i] = max(counts[i], len(v.Elems()))
			}
			null = v.IsNull()
		}
		switch {
		case counts[i] > 0:
		case n.Outer:
			counts[i] = 1
		default:
			gone.rows, gone.null = append(gone.rows, row), append(gone.null, null)
			gone.input = append(gone.input, r.inputRow(in.input(i)))
		}
		total += counts[i]
	}
	r.unnested = append(r.unnested, gone)
	width := c.width + len(lists)
	out := rows{vals: make([][]value.Value, 0, total), from: make([]int, 0, total)}
	cells := make([]value.Value, total*width)
	for i, row := range in.vals {
		for k := range counts[i] {
			made := cells[:width:width]
			cells = cells[width:]
			copy(made, row)
			for j := range lists {
				if list := elems[i*len(lists)+j]; k < len(list) {
					made[c.width+j] = list[k]
				}
			}
			out.vals, out.from = append(out.vals, made), append(out.from, in.input(i))
		}
	}
	if !n.FromTable {
		return out, nil
	}
	for i, at := range out.from {
		out.from[i] = r.inputRow(at)
	}
	r.in, r.base, r.blocks = value.Table{Columns: n.Columns(), Rows: out.vals, Zone: r.in.Zone}, out.from, nil
	return rows{vals: out.vals}, nil
}

// inputRow returns the row of the input that row at of r.in came from: at
// itself, unless an UNNEST of FROM or a query in FROM made the rows. The input
// is what r.of names.
func (r *run) inputRow(at int) int {
	if r.base == nil {
		return at
	}
	return r.base[at]
}

// rowName names row at of r.in in a message: "row 3 of the input".
func (r *run) rowName(at int) string {
	return "row " + itoa(r.inputRow(at)+1) + " of " + r.of
}

// isFrom reports whether the rows of n are those of the tables of FROM: the
// Scan, or an UNNEST of FROM over it. The Scan can be the rows of another query.
func isFrom(n plan.Node) bool {
	for {
		switch x := n.(type) {
		case *plan.Scan:
			return true
		case *plan.Unnest:
			if !x.FromTable {
				return false
			}
			n = x.Input
		default:
			return false
		}
	}
}
