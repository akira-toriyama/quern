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
	TypeMismatch      Kind = "type-mismatch"
	ZeroIndex         Kind = "zero-index"
	ValueNotInSchema  Kind = "value-not-in-schema"
	Conversion        Kind = "conversion"
	InputParse        Kind = "input-parse"
	SchemaParse       Kind = "schema-parse"
	Usage             Kind = "usage"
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
}

func (e *Error) Error() string { return e.Message }

// Errorf returns an Error of the given kind. Add the optional parts with At,
// WithCandidates and WithHint.
func Errorf(kind Kind, format string, args ...any) *Error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// Unsupported returns the error for a construct that DuckDB accepts and this
// layer cannot handle yet. what names the construct ("GROUP BY", "a JOIN").
// Each layer refuses what it cannot handle this way, never with Internal and
// never by guessing, so a query quern only partly understands still stops.
func Unsupported(at Span, what string) *Error {
	return Errorf(UnsupportedSyntax, "%s is not supported yet", what).At(at)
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

// WarningKind is the class of a Warning. The list is closed, like Kind.
type WarningKind string

// The warning kinds. A warning never changes the result: it reports something
// the query did without saying so.
const (
	// RowsDroppedByNull: a negated comparison (!=, <>, NOT IN) evaluated to
	// NULL and dropped rows that IS DISTINCT FROM would have kept.
	RowsDroppedByNull WarningKind = "rows-dropped-by-null"
	// ColumnsUnchecked: the input had no rows and no schema, so the column
	// names in the query could not be checked.
	ColumnsUnchecked WarningKind = "columns-unchecked"
	// NoRowsMatched: the result is empty; the warning says which condition
	// matched nothing and which values the column does hold.
	NoRowsMatched WarningKind = "no-rows-matched"
	// TimeZoneAssumed: a calculation depended on the time zone, the data did
	// not have exactly one offset to take it from, and UTC was used.
	TimeZoneAssumed WarningKind = "time-zone-assumed"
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
	// Candidates are the values or names the caller probably meant.
	Candidates []string
	// Hint is the rewritten SQL fragment that avoids the warning.
	Hint string
}
