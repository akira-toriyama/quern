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
	// DuplicateColumn: two columns of the result have the same name, and the
	// output is JSON, where an object cannot keep both.
	DuplicateColumn  Kind = "duplicate-column"
	TypeMismatch     Kind = "type-mismatch"
	ZeroIndex        Kind = "zero-index"
	ValueNotInSchema Kind = "value-not-in-schema"
	Conversion       Kind = "conversion"
	InputParse       Kind = "input-parse"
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
//
// It holds only what is printed as {"warning":{…}}. The number of rows, the
// time zone, the size of the output and the line that says quern still waits
// for its input are plain text, and the command-line adapter writes them.
type WarningKind string

// The warning kinds. A warning never changes the result: it reports something
// the query did without saying so. A kind stands for one thing to do next, so
// two causes with the same remedy share a kind.
const (
	// About the input.

	// InputEmpty: standard input held no bytes, which often means that the
	// command in front of the pipe failed.
	InputEmpty WarningKind = "input-empty"
	// InputNull: the input is only null, which counts as no rows.
	InputNull WarningKind = "input-null"
	// ColumnsUnchecked: a name in the query could not be checked, and it is
	// NULL. Either the input had no rows and no schema, or no row shows a value
	// under the object that the name is looked up in.
	ColumnsUnchecked WarningKind = "columns-unchecked"

	// About the query alone. These need no row.

	// NullComparison: the query compares with a written NULL (= null,
	// not in (1, null)), which is never true.
	NullComparison WarningKind = "null-comparison"
	// SubstringSearch: x in 'text' looked for x inside the text.
	SubstringSearch WarningKind = "substring-search"
	// LiteralChanged: a literal was converted to a value that it does not show:
	// '2.5' became 3, a time of day was dropped, or '26-12-16' became the year
	// 26.
	LiteralChanged WarningKind = "literal-changed"
	// StringIsAKey: a string stands where a column of the same name was
	// probably meant: 'lane' = 'ready'.
	StringIsAKey WarningKind = "string-is-a-key"
	// MissingComma: an alias without AS has the name of a column, as in
	// select id lane.
	MissingComma WarningKind = "missing-comma"
	// AliasNotUsed: a condition names both an alias and a column of the input,
	// and it read the column.
	AliasNotUsed WarningKind = "alias-not-used"
	// MinutesInDate: a format of strptime has %M, the minutes, where %m, the
	// month, was probably meant.
	MinutesInDate WarningKind = "minutes-in-date"

	// About the rows that a condition dropped or kept.

	// RowsDroppedByNull: a condition was NULL for these rows and dropped them,
	// and it would have kept them with the empty value of the type (false, 0,
	// an empty text, an empty list) in place of the NULL. Rows that would have
	// gone either way are not counted.
	RowsDroppedByNull WarningKind = "rows-dropped-by-null"
	// NoRowsMatched: the result is empty; the warning says which condition
	// matched nothing and which values the column does hold.
	NoRowsMatched WarningKind = "no-rows-matched"
	// KeyCase: these rows spell the key with other upper and lower case, so the
	// column is NULL in them.
	KeyCase WarningKind = "key-case"
	// MissingKey: a test for NULL treated the rows without the key and the rows
	// where it is null alike, and the input has both.
	MissingKey WarningKind = "missing-key"
	// EmptyText: a test for NULL did not match these rows, where the text is
	// empty.
	EmptyText WarningKind = "empty-text"
	// ColumnIsAValue: a name in double quotes was read as a column, and the
	// column that it is compared with also holds that name as a value:
	// lane = "ready".
	ColumnIsAValue WarningKind = "column-is-a-value"
	// ComparedAsText: dates or numbers were compared or sorted as text, and
	// that gave these rows another answer.
	ComparedAsText WarningKind = "compared-as-text"
	// DateReadAsMidnight: a date without a time stood for its midnight, and the
	// condition dropped rows from later that day.
	DateReadAsMidnight WarningKind = "date-read-as-midnight"
	// TimeRounded: times that differ below a microsecond became equal.
	TimeRounded WarningKind = "time-rounded"
	// NumberRounded: the query compared or sorted numbers of the input that a
	// DOUBLE could not hold exactly.
	NumberRounded WarningKind = "number-rounded"
	// LikeBackslash: a pattern has a backslash and no ESCAPE, so it was an
	// ordinary character.
	LikeBackslash WarningKind = "like-backslash"

	// About the cells of the output.

	// Clipped: --short cut these cells.
	Clipped WarningKind = "clipped"
	// NumberPrecision: these cells print every digit, but a reader that stores
	// numbers as 64-bit floats will round them.
	NumberPrecision WarningKind = "number-precision"
	// NonFiniteNumber: a number is NaN or an infinity, in the output or in a
	// comparison.
	NonFiniteNumber WarningKind = "non-finite-number"
	// HiddenCharacters: these cells hold characters that do not show, such as
	// ESC.
	HiddenCharacters WarningKind = "hidden-characters"
	// SameColumnName: two columns of the result have the same name. With JSON
	// output that is the error DuplicateColumn.
	SameColumnName WarningKind = "duplicate-column"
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
