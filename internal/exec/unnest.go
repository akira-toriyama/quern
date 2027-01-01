package exec

import (
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// unnest makes a row for each element of the lists of n (plan.Unnest): the row
// of its input, and then element i of each list, or NULL for a list that has
// fewer. A list that is NULL has no elements. A row whose lists have none is
// left out, or with n.Outer kept once. A json_each (n.Entries) has the fields of
// the entry in the place of the element.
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
	unwanted := r.unwanted(n.Wanted, n.Input)
rows:
	for i, row := range in.vals {
		null := false
		for j, list := range lists {
			v, err := list(row)
			if err != nil {
				if unwanted.drops(err, row) {
					counts[i] = 0
					continue rows
				}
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
	width := len(n.Columns())
	out := rows{vals: make([][]value.Value, 0, total), from: make([]int, 0, total)}
	cells := make([]value.Value, total*width)
	for i, row := range in.vals {
		for k := range counts[i] {
			made := cells[:width:width]
			cells = cells[width:]
			copy(made, row)
			for j := range lists {
				list := elems[i*len(lists)+j]
				switch {
				case k >= len(list):
				case n.Entries:
					copy(made[c.width:], list[k].Elems())
				default:
					made[c.width+j] = list[k]
				}
			}
			out.vals, out.from = append(out.vals, made), append(out.from, in.input(i))
		}
	}
	if !n.FromTable {
		return out, nil
	}
	blocks := r.unnestBlocks(out.from)
	for i, at := range out.from {
		out.from[i] = r.inputRow(at)
	}
	r.in, r.base, r.blocks = value.Table{Columns: n.Columns(), Rows: out.vals, Zone: r.in.Zone}, out.from, blocks
	return rows{vals: out.vals}, nil
}

// unnestBlocks returns run.blocks for the rows that an UNNEST of FROM made out
// of the rows from of r.in. DuckDB unnests each block of vectorSize rows of its
// input on its own: it passes on the rows made of one block in blocks of
// vectorSize, and starts a new one with the next block of the input, also where
// the last one is not full (measured with DuckDB 2.0.1 over 7,000 rows with lists
// of 0 to 4,100 elements). DuckDB joins the elements of a LEFT JOIN with a hash
// join instead, which passes on the rows of an empty list in a block of their
// own, and whose other blocks depend on its hash table and on the number of its
// threads (measured). quern does not follow those.
//
// Nor does quern follow a WHERE over these rows. It makes their blocks before
// the WHERE leaves rows out, and DuckDB after: a WHERE that reads no element
// runs before DuckDB unnests the rows, and one that reads an element makes
// DuckDB join the elements with a hash join, as for LEFT JOIN. With one thread,
// both pass on in blocks of vectorSize the rows of each block of the input that
// the WHERE keeps (measured over 7,000 rows with lists of 0 to 4 elements, with
// where k = 0 and with where v > 1).
func (r *run) unnestBlocks(from []int) []int {
	out := make([]int, len(from))
	block, made, of := -1, 0, -1
	for i, at := range from {
		if b := r.place(at) / vectorSize; b != of || made == vectorSize {
			block, made, of = block+1, 0, b
		}
		out[i], made = block*vectorSize, made+1
	}
	return out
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
