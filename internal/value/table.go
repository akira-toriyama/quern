package value

import "time"

// Table is a relation: named, typed columns and the rows under them. The
// loader makes one from the input and the executor returns one as the result,
// with the rows in the order the query gives them.
type Table struct {
	Columns []Field
	// Rows holds one slice per row, each with one Value per column. The Value
	// in column i is NULL or of the kind of Columns[i].Type. One thing is
	// neither: an object that has no key in any row is a STRUCT without fields,
	// at a place with the type "NULL" (D-009 in docs/duckdb-differences.md).
	Rows [][]Value
	// Zone is the time zone of the query, which the caller chooses: that of the
	// environment variable TZ, or else that of the machine. A string without an
	// offset is read in it, and a TIMESTAMPTZ that the query computed is printed
	// in it. nil is UTC. It never comes from the input: an offset there says
	// which instant a value is, and not where its reader lives.
	Zone *time.Location
	// Seen says for each column what the loader found in it. It is nil in a
	// table that a query computed.
	Seen []Seen
}

// Seen is what the input has at one place: in a column, in one field of the
// objects there, or in the elements of its lists. It is the material for a
// notice or for --describe to say why a place has its type. All counts are of
// the values that were read, before any condition of a query.
type Seen struct {
	// Nulls is how many values are null. A missing key is not one of them.
	Nulls int
	// Strings to Objects are how many values of each kind of JSON there are.
	Strings, Numbers, Booleans, Lists, Objects int
	// Mixed is the first value of another kind than those before it, where the
	// place began to mix types, or nil.
	Mixed *Example
	// Readings say how the strings read as a date, a time or a UUID, for each
	// type and format in the order in which they are tried. There are none if no
	// value is a string.
	Readings []Reading
	// Offsets are the first few different offsets of the times, as the input
	// writes them: Z, +09:00.
	Offsets []string
	// FractionDigits is the most digits that a second has after the point.
	// Those after the sixth are not in the value.
	FractionDigits int
	// Rounded is how many whole numbers changed because the place is a DOUBLE,
	// and FirstRounded the first of them.
	Rounded      int
	FirstRounded *Example
	// Fields are the keys of the objects, in the order of Type.Fields, and Elem
	// is what the lists hold, or nil without a list.
	Fields []Seen
	Elem   *Seen
}

// Reading is how the strings of a place read as one type.
type Reading struct {
	Kind Kind
	// Format is the format as strptime takes it, or "" for a type that is read in
	// more than one.
	Format string
	// Count is how many strings it reads, and Missed the first that it does not,
	// or nil. A time without an offset does not count as a TIMESTAMPTZ.
	Count  int
	Missed *Example
}

// Example is one value of the input.
type Example struct {
	// Row is the index in Table.Rows that the row has in the table of the loader.
	Row int
	// Text is the value as JSON, so a string has its quotes.
	Text string
}
