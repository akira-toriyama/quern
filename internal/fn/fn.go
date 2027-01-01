// Package fn is the table of SQL functions: for each name, how a call is
// typed and how it is computed. The binder looks a function up and asks it to
// bind to the arguments; the executor runs what the binding returned; the
// help text lists the table.
//
// Each family of functions has its own file, which declares one Group. This
// file joins the groups into the built-in Table, so a function is added by
// editing only its family's file.
//
// It knows no SQL syntax: a function sees types and values, never the query.
package fn

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// Family names a group of functions in the help text.
type Family string

// The families, one per file.
const (
	FamilyUtility   Family = "utility"
	FamilyString    Family = "string"
	FamilyRegexp    Family = "regexp"
	FamilyDateTime  Family = "datetime"
	FamilyList      Family = "list"
	FamilyJSON      Family = "json"
	FamilyAggregate Family = "aggregate"
)

// Group is one family's functions.
type Group struct {
	Family Family
	Funcs  []*Func
}

// Func is one SQL function.
type Func struct {
	// Name is how the function is called, in lower case. A call matches it
	// without regard to case.
	Name string
	// Usage is the call as the help text shows it: "coalesce(value, ...)". It is
	// empty for a function that has no line of its own: another name of one that
	// has, or one that the Summary of another names.
	Usage string
	// Summary is one line saying what the function returns.
	Summary string
	// Bind checks the arguments of one call and returns how to run it. It fails
	// with a *diag.Error that has no Span, to which the binder adds the span of the
	// call, or with a *Mistake.
	Bind func(args []Operand) (*Impl, error)
	// Lambda says that the last argument of a call is a lambda, as in
	// list_filter(tags, lambda x: x = 'web'). Bind gets, in its place, the type of
	// the expression of the lambda, and returns an Impl with Each.
	Lambda bool
	// Keeps says what the result is of the arguments whose values the function
	// returns unchanged, and is nil for a function that makes its result (Keep).
	Keeps *Keep
}

// Keep is what the result of a function is of some of its arguments, whose
// values it returns unchanged (Func.Keeps). The binder gives the type of such a
// result the mark of a value of the input (value.Type.Inferred) where every
// argument that the result can come from has it, so that D-022 in
// docs/duckdb-differences.md applies to the value however the query carries it:
// coalesce(list_max(dues), '-') as coalesce(max(due), '-'). The result of a
// function without a Keep has no mark, and neither has a value that a
// conversion of an argument makes.
type Keep struct {
	// Shape is how the result holds the values of the arguments.
	Shape Shape
	// Of are the places of the arguments that the result can come from, from 0,
	// and nil for all of them.
	Of []int
}

// Shape is how the result of a function holds the values of its arguments
// (Keep).
type Shape uint8

// The shapes.
const (
	// Itself is one of the arguments, as coalesce and max return one.
	Itself Shape = iota
	// AnElement is an element of a list that is an argument, as list_max returns
	// one.
	AnElement
	// Elements is a list of elements of lists that are arguments, as list_sort,
	// list_filter and concat of lists give. A result that is no list, as that of
	// concat of texts, keeps nothing.
	Elements
	// ListOf is a list of the values of an argument, as list and list_transform
	// give.
	ListOf
)

// Operand is what is known about one argument before any row is read.
type Operand struct {
	// Type is the type of the argument. That of a quoted string is
	// value.StringLiteralType and not VARCHAR, because it converts where a
	// VARCHAR column does not; Params and Result never have that type.
	// value.Type.Inferred marks a value of the input, whose type no schema
	// declares: a date in it was a string in the JSON (D-022 in
	// docs/duckdb-differences.md).
	Type value.Type
	// Const is the value of a literal, and nil for any other argument. The
	// format of strptime has to be one, because it decides the type of the
	// result.
	Const *value.Value
	// Null says that the argument is NULL before any row is read: a NULL, a
	// place that no row has, a call that is NULL so (Impl.Null), or a cast of one
	// of them, such as NULL::DATE. A function that does what DuckDB does with it
	// calls nullCall.
	Null bool
	// PerRow says that the argument has a value for each row, which DuckDB
	// does not compute before it reads one: it reads a column or a parameter of
	// a lambda, or holds a query or `= any`. An argument that DuckDB needs as a
	// constant cannot be one (constantText). A constant that DuckDB computes
	// first, as upper('-'), is none.
	PerRow bool
}

// isNull reports whether the argument is a NULL before any row is read: NULL
// itself, or one that Null marks. A column of the type "NULL" is none, because
// it can hold objects without keys (D-009 in docs/duckdb-differences.md).
func (a Operand) isNull() bool {
	return a.Null || a.Const != nil && a.Const.IsNull()
}

// byType is a Bind that needs nothing but the types of the arguments.
func byType(bind func(args []value.Type) (*Impl, error)) func([]Operand) (*Impl, error) {
	return func(args []Operand) (*Impl, error) { return bind(typesOf(args)) }
}

// typesOf returns the types of the arguments.
func typesOf(args []Operand) []value.Type {
	types := make([]value.Type, len(args))
	for i, a := range args {
		types[i] = a.Type
	}
	return types
}

// Impl is a function bound to the arguments of one call. Exactly one of
// Scalar, Aggregate and Each is set.
type Impl struct {
	// Params has one type per argument: the binder casts each argument to it
	// before the call.
	Params []value.Type
	// AsWritten says that a cast of an argument to VARCHAR gives the string that
	// the input has (plan.Cast).
	AsWritten bool
	// Result is the type the call returns.
	Result value.Type
	// Scalar computes the call for one row. It fails with a *diag.Error that
	// has no Span, to which the executor adds the span of the call and the
	// number of the row, or with the error of an argument as Arg returned it.
	Scalar func(args Args) (value.Value, error)
	// Aggregate returns the state for one group of rows.
	Aggregate func() Accumulator
	// Reversed returns the state for one group of rows of a call with ORDER BY
	// inside its parentheses, in place of Aggregate, and is nil where Aggregate
	// takes those rows too. The rows of such a call come sorted the other way
	// round: each key in the other direction, with its NULLs at the other end.
	Reversed func() Accumulator
	// Each computes a call whose last argument is a lambda (Func.Lambda) for one
	// row. list is the first argument, and body computes the lambda for an element.
	// A list comprehension with a condition has two of them (Comprehension). An
	// error of a Body is passed on as it is.
	Each func(list value.Value, body ...Body) (value.Value, error)
	// Null says that the call is NULL in every row, which is known before any row
	// is read. DuckDB makes such a call a constant, so a function of which it is an
	// argument sees a NULL there (Operand.Null).
	Null bool
}

// Body computes a lambda for an element of a list and its place in the list,
// which counts from 1.
type Body func(elem value.Value, place int64) (value.Value, error)

// Args is the argument list of one call. An argument is computed when Arg asks
// for it and not before, because DuckDB does the same: coalesce(a, 10 // b)
// returns a for a row where a is not NULL and b is 0, without the division
// error. A function that needs every argument wraps itself in Eager.
type Args interface {
	Len() int
	Arg(i int) (value.Value, error)
	// Zone is the time zone of the query. A function whose result depends on it
	// takes it into value.Cast, which marks it as used: the reader is then told
	// which zone it was. A result that is the same in every zone leaves it alone.
	Zone() *value.Zone
}

// Values is an Args whose arguments are already computed, in the time zone UTC.
type Values []value.Value

// Len returns the number of arguments.
func (v Values) Len() int { return len(v) }

// Arg returns argument i.
func (v Values) Arg(i int) (value.Value, error) { return v[i], nil }

// Zone returns nil, which is UTC.
func (v Values) Zone() *value.Zone { return nil }

// Eager adapts a function that takes all its arguments computed. The first
// argument that fails ends the call with its error.
func Eager(f func(args []value.Value) (value.Value, error)) func(Args) (value.Value, error) {
	return func(args Args) (value.Value, error) {
		vals := make([]value.Value, args.Len())
		for i := range vals {
			v, err := args.Arg(i)
			if err != nil {
				return value.Null, err
			}
			vals[i] = v
		}
		return f(vals)
	}
}

// strict is Eager for a function that is NULL as soon as an argument is, so f
// sees no NULL.
func strict(f func(args []value.Value) (value.Value, error)) func(Args) (value.Value, error) {
	return Eager(func(args []value.Value) (value.Value, error) {
		for _, a := range args {
			if a.IsNull() {
				return value.Null, nil
			}
		}
		return f(args)
	})
}

// nullCall returns a call that is NULL of the type result, if an argument is
// NULL before any row is read (Operand.isNull), and nil if none is. DuckDB makes
// a call of most functions with such an argument a NULL constant of the type
// that the function declares, after it has chosen the form of the function by
// the types and before it reads the other constants
// (FunctionBinder::BindScalarFunction in src/function/function_binder.cpp). A
// unit, a format, a place or a path that is wrong is then no error, and neither
// is a stop of quern alone. So a Bind calls it after its checks of the types,
// and before it reads a constant.
//
// The call reads no argument, so none is cast, and none fails in a row. Some
// functions read their constants all the same, because DuckDB declares them with
// FunctionNullHandling::SPECIAL_HANDLING: coalesce, concat, concat_ws,
// string_split, the regexp functions, strptime, try_strptime, list_contains,
// and the list functions that DuckDB makes of list_aggr.
func nullCall(args []Operand, result value.Type) *Impl {
	if !slices.ContainsFunc(args, Operand.isNull) {
		return nil
	}
	return nullFor(args, result)
}

// nullFor returns a call of args that is NULL of the type result in every row.
// It reads no argument.
func nullFor(args []Operand, result value.Type) *Impl {
	impl := &Impl{Params: typesOf(args), Result: result, Null: true, Scalar: func(Args) (value.Value, error) { return value.Null, nil }}
	for i, t := range impl.Params {
		if t.Kind == value.KindStringLiteral {
			impl.Params[i] = value.VarcharType
		}
	}
	return impl
}

// Mistake is what Bind returns for an argument that no row can make right, if
// it knows which one it is: a constant in the query, or one that has to be a
// constant and is not (constantText). The binder makes the hint and the place
// of the error from it, because this package never sees the query.
type Mistake struct {
	Err *diag.Error
	// Arg is the argument at fault.
	Arg int
	// Instead is the SQL to write in place of some arguments. An empty text
	// leaves out the argument, which is the last of several. It is nil if there is
	// nothing to suggest, and the error then has no hint.
	Instead map[int]string
	// Order is the argument to write at each place, for arguments in the wrong
	// order, and nil to keep the order. Instead then gives another text for an
	// argument, by the place where the query has it.
	Order []int
	// Name is the function that takes the arguments as they are, and "" if this
	// one is the right one.
	Name string
	// Call is the SQL to write in place of the whole call, as the Call of a
	// Replacement writes it: $1 is the first argument as the query has it. It is
	// "" to keep the call, and it leaves Instead, Order and Name unused.
	Call string
}

func (m *Mistake) Error() string { return m.Err.Message }

// Unwrap returns the *diag.Error, which has no Span.
func (m *Mistake) Unwrap() error { return m.Err }

// quoted is a text as a query writes it.
func quoted(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// types returns the types of args, for a message: "DATE, VARCHAR".
func types(args []Operand) string {
	names := make([]string, len(args))
	for i, a := range args {
		names[i] = describe(a.Type)
	}
	return strings.Join(names, ", ")
}

// describe is the name of a type in a message. The type of a quoted string has
// a name only inside quern.
func describe(t value.Type) string {
	if t.Kind == value.KindStringLiteral {
		return value.VarcharType.String()
	}
	return t.String()
}

// refuse is the error for arguments that no form of the function f takes. want
// says what it does take.
func refuse(f, want string, args []Operand) error {
	if len(args) == 0 {
		return diag.Errorf(diag.TypeMismatch, "%s needs an argument: %s", f, want)
	}
	return diag.Errorf(diag.TypeMismatch, "%s does not take (%s): %s", f, types(args), want)
}

// isText reports whether t is a string, or fits one: a NULL (D-010) and a value
// of a column that mixes types, which every text function reads as text (D-013
// in docs/duckdb-differences.md).
func isText(t value.Type) bool {
	switch t.Kind {
	case value.KindVarchar, value.KindStringLiteral, value.KindNull, value.KindJSON:
		return true
	}
	return false
}

// Accumulator is the state of an aggregate over one group: Step takes the
// arguments of each row in turn, and Result returns the aggregate once the
// group has no more rows.
type Accumulator interface {
	Step(args []value.Value) error
	Result() (value.Value, error)
}

// Repeater is an Accumulator that takes the same arguments for several rows at
// once, as DuckDB takes a value that reads no column: once for each block of rows
// that it passes on together. For a sum of DOUBLE it adds the value times the
// number of rows, which rounds otherwise than adding it once for each row. The
// caller calls Repeat only where DuckDB does, and Step everywhere else. Repeat
// cannot fail.
type Repeater interface {
	Accumulator
	Repeat(args []value.Value, n int64)
}

// Table is a set of functions, looked up by name.
type Table struct {
	groups     []Group
	byName     map[string]*Func
	aggregates map[*Func]bool
}

// NewTable joins groups into a Table. A function with no name, a name that is
// not lower case, no Bind or a name another function has is an error.
func NewTable(groups ...Group) (*Table, error) {
	t := &Table{groups: groups, byName: map[string]*Func{}, aggregates: map[*Func]bool{}}
	for _, g := range groups {
		for _, f := range g.Funcs {
			switch {
			case f.Name == "" || f.Name != strings.ToLower(f.Name):
				return nil, fmt.Errorf("fn: %s function %q: the name must be lower case and not empty", g.Family, f.Name)
			case f.Bind == nil:
				return nil, fmt.Errorf("fn: %s function %q has no Bind", g.Family, f.Name)
			case t.byName[f.Name] != nil:
				return nil, fmt.Errorf("fn: function %q is declared twice", f.Name)
			}
			t.byName[f.Name] = f
			t.aggregates[f] = g.Family == FamilyAggregate
		}
	}
	return t, nil
}

// Lookup returns the function called name, without regard to case.
func (t *Table) Lookup(name string) (*Func, bool) {
	f, ok := t.byName[strings.ToLower(name)]
	return f, ok
}

// Aggregate reports whether f is a function of the aggregate family, which
// computes one value from the rows of a group.
func (t *Table) Aggregate(f *Func) bool { return t.aggregates[f] }

// Groups returns the families in their declared order, for the help text and
// for suggesting a name close to a misspelled one.
func (t *Table) Groups() []Group { return t.groups }

var builtins = sync.OnceValue(func() *Table {
	t, err := NewTable(utilityFuncs, stringFuncs, regexpFuncs, dateTimeFuncs, listFuncs, jsonFuncs, aggregateFuncs)
	if err != nil {
		// A family file declares a function wrongly: a defect in quern that
		// the first query of any test run meets.
		panic(err)
	}
	return t
})

// Builtins returns the table of the functions quern ships with.
func Builtins() *Table { return builtins() }
