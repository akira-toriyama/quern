package value

import "time"

// Table is a relation: named, typed columns and the rows under them. The
// loader makes one from the input and the executor returns one as the result,
// with the rows in the order the query gives them.
type Table struct {
	Columns []Field
	// Rows holds one slice per row, each with one Value per column. The Value
	// in column i is NULL or of the kind of Columns[i].Type.
	Rows [][]Value
	// Zone is the time zone of the query: the one offset that every
	// TIMESTAMPTZ in the input was written with. A string without an offset is
	// read in it, and a TIMESTAMPTZ that the query computed is printed in it.
	// It is nil when the input has no such value or several offsets. The zone
	// is then UTC, and a calculation that depends on it warns with
	// diag.TimeZoneAssumed. An input written only with Z has time.UTC, which is
	// one offset and no reason to warn. The zone of the machine is never used.
	Zone *time.Location
}
