// Package diag holds what quern tells its caller when a query cannot run or
// ran with a caveat: the Error that stops a query and the Warning that
// accompanies a result. Every other layer builds these values; only the
// command-line adapter decides how they are printed and which exit code an
// Error maps to.
//
// It imports no other quern package and does no I/O.
package diag

import "fmt"

// Span is a range of the SQL text: Offset is the 0-based index of its first
// byte and Length its size in bytes. Bytes, not characters, because DuckDB's
// error position counts bytes too, so the two can be compared directly.
type Span struct {
	Offset int `json:"offset"`
	Length int `json:"length"`
}

// End is the offset just past the span.
func (s Span) End() int { return s.Offset + s.Length }

// Cover returns the smallest span that holds both s and t.
func (s Span) Cover(t Span) Span {
	start := min(s.Offset, t.Offset)
	return Span{Offset: start, Length: max(s.End(), t.End()) - start}
}

// Kind is the class of an Error: the field a caller branches on. The list is
// closed; docs/design.md documents it, so a kind added here is added there.
type Kind string

// The error kinds. A caller's next step differs between the first two:
// UnsupportedSyntax means the SQL is fine and quern cannot run it yet, so the
// caller switches tools; SQLSyntax means the SQL itself must be fixed.
const (
	UnsupportedSyntax Kind = "unsupported-syntax"
	SQLSyntax         Kind = "sql-syntax"
	TableNotFound     Kind = "table-not-found"
	ColumnNotFound    Kind = "column-not-found"
	FunctionNotFound  Kind = "function-not-found"
	// DuplicateColumn: two columns have the same name where an object is made of
	// them, which cannot keep both: the result written as JSON, and a row of a
	// query in FROM as one value.
	DuplicateColumn  Kind = "duplicate-column"
	TypeMismatch     Kind = "type-mismatch"
	ZeroIndex        Kind = "zero-index"
	ValueNotInSchema Kind = "value-not-in-schema"
	Conversion       Kind = "conversion"
	InputParse       Kind = "input-parse"
	// TooManyRows: a query in the place of a value gave more than one row for a
	// row of the query around it.
	TooManyRows Kind = "too-many-rows"
	// InputTooLarge: the input is valid, and the values that the query uses are
	// more than quern keeps in memory, or a row is nested too deep.
	InputTooLarge Kind = "input-too-large"
	SchemaParse   Kind = "schema-parse"
	Usage         Kind = "usage"
	// Internal is a bug in quern or a failed read or write: nothing the caller
	// wrote is at fault.
	Internal Kind = "internal"
)

// Error is why a query did not run. Every error that leaves a quern layer is
// an *Error, classified where the failure is understood; an error of any other
// type that reaches the adapter is treated as Internal.
type Error struct {
	Kind    Kind
	Message string
	// Span is where in the SQL the error is, or nil when it is not about the
	// SQL text (a broken input, an unreadable stream).
	Span *Span
	// Candidates are the names the caller probably meant, best first.
	Candidates []string
	// Hint is a corrected SQL fragment or the next command to run.
	Hint string
	// Other is a query that gives another answer than the query asks for, and
	// Lead says what it is the query with, as "As a text". They are for the end
	// of the message, and not for Hint, which a reader may run without reading
	// the message. A layer that cannot tell whether the query runs sets them, and
	// package quern puts "<Lead>: <Other>" at the end of the message if the parser
	// and the binder take the query, and leaves it out if not. Either way both are
	// empty in an error that leaves package quern.
	Other, Lead string
}

func (e *Error) Error() string { return e.Message }

// Errorf returns an Error of the given kind. Add the optional parts with At,
// WithCandidates and WithHint.
func Errorf(kind Kind, format string, args ...any) *Error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// Elsewhere ends a message where nothing that quern runs comes near what the
// query asks for.
const Elsewhere = "use jq or DuckDB"

// Cannot returns the error for SQL that DuckDB runs and this build does not. what
// completes "quern cannot" and names the construct in parentheses where it has a
// name ("group rows (GROUP BY)"), and instead says what to do: another way to
// write it, or Elsewhere. Each layer refuses what it cannot handle this way, never
// with Internal and never by guessing, so a query quern only partly understands
// still stops.
func Cannot(at Span, what, instead string) *Error {
	return Errorf(UnsupportedSyntax, "quern cannot %s in this version: %s", what, instead).At(at)
}

// At sets where in the SQL the error is.
func (e *Error) At(s Span) *Error {
	e.Span = &s
	return e
}

// WithCandidates sets the names the caller probably meant, best first.
func (e *Error) WithCandidates(names ...string) *Error {
	e.Candidates = names
	return e
}

// WithHint sets the corrected fragment or the next command.
func (e *Error) WithHint(hint string) *Error {
	e.Hint = hint
	return e
}

// WithOther sets a query that gives another answer than the query asks for, and
// what it is the query with (Error.Other). An empty sql sets nothing.
func (e *Error) WithOther(lead, sql string) *Error {
	if sql != "" {
		e.Other, e.Lead = sql, lead
	}
	return e
}

// WarningKind is the class of a Warning. The list is closed, like Kind.
//
// It holds only what is printed as {"warning":{…}}. The number of rows, the
// time zone, the size of the output and the line that says quern still waits
// for its input are plain text, and the command-line adapter writes them.
type WarningKind string

// The warning kinds. A warning never changes the result: it reports something
// that this run did and its result does not show. There are only these ten, for
// what misleads a reader most. What else can surprise is in docs/limits.md, or it
// is an error that says what to type.
const (
	// About the input.

	// InputEmpty: standard input held no bytes, which often means that the
	// command in front of the pipe failed.
	InputEmpty WarningKind = "input-empty"
	// InputNull: the input is only null, which counts as no rows.
	InputNull WarningKind = "input-null"
	// ColumnsUnchecked: the input has no rows, so its columns are unknown and
	// nothing checked the names in the query. It does not follow InputEmpty or
	// InputNull, which say that there are no rows.
	ColumnsUnchecked WarningKind = "columns-unchecked"

	// About the rows that a condition dropped or kept.

	// RowsDroppedByNull: a condition was NULL for these rows and dropped them,
	// and it would have kept them with the empty value of the type (false, 0,
	// an empty text, an empty list) in place of the NULL. Rows that would have
	// gone either way are not counted.
	RowsDroppedByNull WarningKind = "rows-dropped-by-null"
	// RowsDroppedByUnnest: unnest left out these rows, because their list is []
	// or NULL and has no element to make a row of, as DuckDB does. The warning
	// names the table of FROM that keeps them: LEFT JOIN … ON TRUE. Rows that the
	// WHERE would drop then are not counted.
	RowsDroppedByUnnest WarningKind = "rows-dropped-by-unnest"
	// NoRowsMatched: no row met the WHERE, or no group the HAVING; the warning
	// says which condition matched nothing and which values the column does hold.
	// The result is empty, or it is the one row of a query that aggregates all
	// rows, of no rows, and the warning then begins with what its aggregates are.
	NoRowsMatched WarningKind = "no-rows-matched"
	// ComparedAsText: a column of texts was compared with a literal that is a date
	// or a number, was sorted, or was passed to min or max, and as dates or
	// numbers the answer can be another one.
	ComparedAsText WarningKind = "compared-as-text"

	// About what an aggregate did.

	// ArgSkippedNull: arg_max or arg_min skipped the row with the largest or the
	// smallest order because its value is NULL, and took another row.
	ArgSkippedNull WarningKind = "arg-skipped-null"
	// SingleObject: count(*) counted all rows of an input that is one object, which
	// is one row, and a list in that object holds objects, which are probably the
	// rows that were meant.
	SingleObject WarningKind = "single-object"

	// About the cells of the output.

	// Clipped: --short cut these cells.
	Clipped WarningKind = "clipped"
)

// Warning is something a successful query did that its result does not show.
// It is issued only when it happened in this run, never as a standing notice.
type Warning struct {
	Kind    WarningKind
	Message string
	// Span is the part of the SQL the warning is about, or nil.
	Span *Span
	// Rows is how many rows the warning counts, or 0 when it counts none.
	Rows int
	// Cells is how many cells of the result the warning counts, or 0 when it
	// counts none.
	Cells int
	// Columns are the columns the warning is about, or nil when Message says all
	// there is.
	Columns []string
	// Candidates are the values or names the caller probably meant.
	Candidates []string
	// Hint is the rewritten SQL fragment that avoids the warning.
	Hint string
}
