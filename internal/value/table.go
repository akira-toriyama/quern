package value

// Table is a relation: named, typed columns and the rows under them. The
// loader makes one from the input and the executor returns one as the result,
// with the rows in the order the query gives them.
type Table struct {
	Columns []Field
	// Rows holds one slice per row, each with one Value per column. The Value
	// in column i is NULL or of the kind of Columns[i].Type.
	Rows [][]Value
}
