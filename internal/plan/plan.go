// Package plan is a query with its names and types resolved: a tree of
// operators over rows, each holding typed expressions. The binder builds it
// from the syntax tree and the columns of the input; the executor runs it.
//
// A plan is complete: every column is an index into its operator's input,
// every implicit conversion is a Cast node, every function is bound to its
// argument types and every default (where NULL sorts) is filled in. The
// executor therefore decides nothing about names or types. One conversion is
// no Cast, because the type to convert to depends on the row: a value of a
// mixed column (type JSON) beside a number or a boolean. The comparison is
// marked Mixed instead.
//
// Each expression keeps the Span of the SQL it came from, and Query keeps the
// SQL, so the executor can quote the query in a warning or a run-time error.
//
// The package only describes: nothing here evaluates an expression or reads a
// row.
package plan

import (
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/value"
)

// Query is a bound query.
type Query struct {
	// SQL is the query text. Every Span in the plan indexes into it.
	SQL string
	// Root is the operator whose rows are the result.
	Root Node
}

// Node is an operator: it turns the rows of its input into its own rows.
//
// An operator can hold Wanted: what is asked of a row before the operator
// computes anything in it, written for a row of the input of the operator.
// Those are the conditions that DuckDB 2.0.1 tests below the operator (the
// binder has the rules). Where the query of the operator is the table of
// another one, the queries around it ask the sides of their WHERE, and the
// sides of their HAVING that are tested with it. The WHERE and the HAVING of
// its own query ask their sides that read no column, as `1 = 2`, and the HAVING
// what an OR of it says of the keys alone, as `zone = 'x' or zone = 'al'` for
// `zone = 'x' or zone = 'al' and count(*) > 0`, so an operator of any query can
// hold Wanted. A row for which Wanted is false or NULL is no row of the result,
// so what fails in it stops nothing: where the operator cannot compute such a
// row, the executor leaves the row out. It computes Wanted only then, so a run
// in which nothing fails is the same with and without it. The Wanted of an
// Aggregate reads only what the query groups by, and so it is one value for the
// rows of a group. Where DuckDB computes a part of an operator before it tests
// Wanted, what fails in that part counts in every row: the WHERE over an unnest
// of FROM is such an operator, and holds the sides of Wanted that are tested
// before that part too (Filter, First).
type Node interface {
	// Columns are the names and types of the rows the node produces.
	Columns() []value.Field
	node()
}

// Scan produces the rows of the table of FROM, unchanged. It is the leaf of the
// plan of one query.
//
// The table is the input, or the rows of another query: one in parentheses in
// FROM, or one of WITH. From is then the plan of that query, and the Scan
// stands between the two queries: the operators above it are those of the outer
// one, and the rows that they read as their input are the rows of the inner one.
//
// Whole is set where the binder has put the select list of the inner query into
// the expressions of the outer one, as DuckDB does: a column of that list is then
// computed only in the rows that the outer query needs it in, and one that it
// does not use in none. From ends below that select list, Cols are the columns
// that the list read, and Whole is the plan of the inner query with the list. It
// says what that query is, and it is not run.
//
// Names are then the names that the outer query wrote for the expressions of
// that list that it computes: for each one, the span of its name, such as
// `sub.amt`. Each name has an expression of its own. A column of the list is not
// here, because it has the span of its name itself. A notice about the outer
// query speaks of the name, which is all that query can write.
type Scan struct {
	// Table is the name the query gave the table: stdin, or an alias.
	Table string
	Cols  []value.Field
	From  Node
	Whole Node
	Names map[Expr]diag.Span
}

// Unnest makes rows out of the elements of lists. Each row of its input is
// there once for each element: its own columns first, and then one column for
// each expression of Lists, with the element. A list that is NULL has no
// elements, as an empty one.
//
// FromTable says which of the two places of an UNNEST the node is:
//
//   - A table of FROM (`stdin, unnest(tags) as t(tag)`), with FromTable set. It
//     has one list, and stands over the Scan or over another such Unnest, below
//     the WHERE. A row whose list has no element is left out, unless Outer is
//     set, for LEFT JOIN … ON TRUE: then it is there once, with NULL in the place
//     of the element.
//   - The calls of unnest in the select list (`select id, unnest(tags)`), which
//     stand side by side: row i has element i of each list, and NULL for a list
//     that has fewer. A row whose lists are all without an element is left out.
//     The node stands over the WHERE, and below everything that reads the select
//     list. In a query that groups by them, it stands below the Aggregate.
//
// A list whose type is "NULL" has no element in any row.
type Unnest struct {
	Input Node
	Lists []Expr
	// Names are the names of the columns that the node adds, one for each list.
	Names     []string
	Outer     bool
	FromTable bool
	// Entries says that the node is a json_each of FROM. Its one list then holds
	// an entry for each key, a STRUCT, and the node adds a column for each field
	// of that STRUCT in place of the one column of the element. Names are theirs.
	Entries bool
	// Calls are the spans of the calls of unnest, one for each list:
	// `unnest(tags)`, without an alias.
	Calls []diag.Span
	// Keep is the table of FROM that keeps the rows whose lists have no element,
	// for a warning that counts them: `left join unnest(tags) as t(tag) on true`.
	// For the call of unnest in the select list, KeepAs is then the column of that
	// table, which the select list reads in the place of the call. Keep is "" where
	// no table keeps the same rows: for the calls of unnest side by side.
	Keep, KeepAs string
	// Wanted is what is asked of a row of Input before it is computed here, or
	// nil (Node).
	Wanted Expr
}

// Filter keeps the rows for which Cond is true, and drops those for which it
// is false or NULL.
//
// A Filter over a Scan is the WHERE, and Grouped are then the sides of HAVING
// that read what the query groups by and no aggregate, written for a row of the
// input: DuckDB tests them with the WHERE, before it groups. A row passes if
// both are true. Without a WHERE, Cond has those sides and Having is set.
//
// A Filter over an Aggregate is the rest of HAVING, with Having set. The sides
// of its ANDs are in an order close to the one in which DuckDB tests them, which
// the binder describes, and the first one that is not true drops the group.
//
// Also are computed for each row that passes, and nothing reads their values.
// They are of the select list of a query in FROM, whose list the outer query
// computes where it uses it (Scan.Whole): the queries inside that list, and the
// items of it that the outer query reads and that can fail. DuckDB computes
// such a query and such an item for each row that the WHERE keeps, also where
// the outer query reads no value of it in the row, and an error in it stops the
// query.
type Filter struct {
	Input   Node
	Cond    Expr
	Grouped Expr
	Having  bool
	Also    []Expr
	// Wanted is what is asked of a row of Input before it is computed here, or
	// nil (Node).
	Wanted Expr
	// First are the sides of Wanted that DuckDB 2.0.1 tests before it computes
	// Cond, in a WHERE over an unnest of FROM, or nil: its planner moves them
	// below the unnest before its optimizer runs, and the optimizer tests them
	// before the sides of Cond (the binder says which sides are such ones). A
	// row that one of them drops is left out where Cond fails in it, whatever of
	// Cond DuckDB computes ahead of the rest of Wanted.
	First Expr
}

// Aggregate makes one row for each group of the rows of its input: the rows for
// which every expression of Groups gives the same value, where two NULLs are the
// same. The row has the values of Groups and then the results of Calls. The
// groups keep the order in which the input has their first rows.
//
// Without Groups all the rows are one group, and there is one row even if the
// input has none.
type Aggregate struct {
	Input  Node
	Groups []Expr
	Calls  []AggCall
	// Names are the names of the columns, which are for a message only.
	Names []string
	// Wanted is what is asked of a row of Input before it is computed here, or
	// nil (Node). The executor asks it of the first row of a group.
	Wanted Expr
}

// AggCall is one call of an aggregate. Its expressions read a row of the input
// of the Aggregate.
type AggCall struct {
	Span diag.Span
	Func *fn.Func
	// Impl is what Func bound to, and Args have the types that it asks for.
	Impl *fn.Impl
	Args []Expr
	// Distinct says that rows whose Args are the same values count once.
	Distinct bool
	// Filter is the condition of FILTER, or nil. Only rows for which it is true
	// count.
	Filter Expr
	// OrderBy is the order in which the rows of a group are given to the
	// aggregate. Without it, that is the order of the input.
	OrderBy []SortKey
	// Sorted says that the call has an ORDER BY as the query wrote it, also one
	// of numbers alone, which leaves no key in OrderBy: list(distinct 1 order by
	// 1).
	Sorted bool
}

// DistinctRows keeps the first row of each set of rows for which every
// expression of Values gives the same value, where two NULLs are the same: the
// rows of SELECT DISTINCT, whose Values are the items of the select list. The
// rows keep the order of the input.
//
// Computed are expressions that are computed for every row of the input, and
// whose values are then left: the keys of the ORDER BY above, which sorts the
// rows that are kept by what the keys are in them. DuckDB computes a key that is
// no item for every row, and takes its value in one row of each set with
// first() (src/execution/physical_plan/plan_distinct.cpp of DuckDB 2.0.1): the
// first row when one thread reads the input, and it can be another one when
// several do (D-007 in docs/duckdb-differences.md). A value that does not
// convert stops the query in any row.
type DistinctRows struct {
	Input    Node
	Values   []Expr
	Computed []Expr
	// Wanted is what is asked of a row of Input before it is computed here, or
	// nil (Node).
	Wanted Expr
}

// Sort orders the rows by Keys, the first key first. Rows that compare equal
// on every key keep the order of the input.
//
// All is the entry of ORDER BY ALL, with its direction and its NULLS, whose keys
// are the items of the select list. It has no length for any other ORDER BY.
type Sort struct {
	Input Node
	Keys  []SortKey
	All   diag.Span
	// Wanted is what is asked of a row of Input before it is computed here, or
	// nil (Node).
	Wanted Expr
}

// SortKey is one ORDER BY entry. NullsFirst is always decided: the binder
// fills in DuckDB's default (NULL last, ascending or descending) when the
// query does not say.
type SortKey struct {
	Expr       Expr
	Desc       bool
	NullsFirst bool
}

// Limit skips Offset rows and then keeps Count rows, or every remaining row
// when HasCount is false. Span covers the LIMIT and OFFSET clauses.
type Limit struct {
	Span     diag.Span
	Input    Node
	Count    int64
	HasCount bool
	Offset   int64
}

// Project computes one row of Items from each input row.
//
// Also are computed for each input row too, and nothing reads their values. They
// are the queries inside the items that no query around this one reads, where
// this is the select list of a query in FROM: DuckDB computes no such item, but
// still the rows of a query inside it, and stops where that query fails or gives
// a second row. Such an item is a NULL in Items. Where this list computes the
// list of the query in its FROM (Scan.Whole), they are also the items of that
// list that it reads and that can fail: DuckDB computes such an item for each
// row of this list, also where an item here reads its value in no row.
//
// Lazy says, for each item, that the queries around read it only in sides of
// their WHERE that DuckDB 2.0.1 tests below this list, where this is the select
// list of a query in FROM. DuckDB then does not compute the item in the list:
// such a side has the item in the place of its column, and computes it in the
// rows in which it needs its value, so not where an `or` or a coalesce has a
// value without it. Readers are those sides, written for a row of Input. Where
// such an item fails in a row, the executor computes Readers for the row. If
// they keep it, it is a NULL in that row: none of them read the item there, or
// the one that did is a side of an AND whose other side is false or NULL there,
// which the error does not count in (D-029 in docs/duckdb-differences.md). If
// they drop it, the row is left out. If they fail, as they do where one of them
// needs the item, the error of the item counts. Lazy and Readers are nil where
// no item is such a one.
type Project struct {
	Input Node
	Items []Item
	Also  []Expr
	// Wanted is what is asked of a row of Input before it is computed here, or
	// nil (Node).
	Wanted  Expr
	Lazy    []bool
	Readers Expr
}

// Item is one output column of a Project: its name in the result and the
// expression that computes it. Span is the entry of the select list that the
// column comes from, with its alias, so the columns of one `*` share a Span.
type Item struct {
	Span diag.Span
	Name string
	Expr Expr
}

// Columns returns the columns of the table.
func (n *Scan) Columns() []value.Field { return n.Cols }

// Columns returns the input's columns, and then one for each list, with the
// type of its elements. A json_each has one for each field of an entry instead.
func (n *Unnest) Columns() []value.Field {
	in := n.Input.Columns()
	cols := make([]value.Field, len(in), len(in)+len(n.Lists))
	copy(cols, in)
	if n.Entries {
		for i, f := range ElementType(n.Lists[0].Type()).Fields {
			if i < len(n.Names) {
				f.Name = n.Names[i]
			}
			cols = append(cols, f)
		}
		return cols
	}
	for i, list := range n.Lists {
		name := ""
		if i < len(n.Names) {
			name = n.Names[i]
		}
		cols = append(cols, value.Field{Name: name, Type: ElementType(list.Type())})
	}
	return cols
}

// ElementType returns the type of the elements of a list of the type list, which
// an Unnest makes rows of. It is "NULL" for a list that is not a LIST: one of the
// type "NULL", which no row has a value for (value.NullIn).
func ElementType(list value.Type) value.Type {
	if list.Kind == value.KindList && list.Elem != nil {
		return *list.Elem
	}
	return value.NullIn(list)
}

// Columns returns the input's columns: a filter changes no column.
func (n *Filter) Columns() []value.Field { return n.Input.Columns() }

// Columns returns one column for each group and then one for each call.
func (n *Aggregate) Columns() []value.Field {
	cols := make([]value.Field, 0, len(n.Groups)+len(n.Calls))
	for i, g := range n.Groups {
		cols = append(cols, value.Field{Name: n.name(i), Type: g.Type()})
	}
	for i, c := range n.Calls {
		cols = append(cols, value.Field{Name: n.name(len(n.Groups) + i), Type: c.Impl.Result})
	}
	return cols
}

func (n *Aggregate) name(i int) string {
	if i < len(n.Names) {
		return n.Names[i]
	}
	return ""
}

// Columns returns the input's columns: it leaves out rows, and no column.
func (n *DistinctRows) Columns() []value.Field { return n.Input.Columns() }

// Columns returns the input's columns: a sort changes no column.
func (n *Sort) Columns() []value.Field { return n.Input.Columns() }

// Columns returns the input's columns: a limit changes no column.
func (n *Limit) Columns() []value.Field { return n.Input.Columns() }

// Columns returns one column per item, named and typed after it.
func (n *Project) Columns() []value.Field {
	cols := make([]value.Field, len(n.Items))
	for i, it := range n.Items {
		cols[i] = value.Field{Name: it.Name, Type: it.Expr.Type()}
	}
	return cols
}

func (*Scan) node()         {}
func (*Unnest) node()       {}
func (*Filter) node()       {}
func (*Aggregate) node()    {}
func (*DistinctRows) node() {}
func (*Sort) node()         {}
func (*Limit) node()        {}
func (*Project) node()      {}

// Expr is a typed expression over one input row.
type Expr interface {
	// Type is the type of the value the expression computes.
	Type() value.Type
	// Pos is the span of the SQL the expression came from.
	Pos() diag.Span
	expr()
}

// Column reads column Index of the input row.
type Column struct {
	Span  diag.Span
	Index int
	Name  string
	Typ   value.Type
}

// Const is a value known before any row is read: a literal, or a literal the
// binder has already converted to the type it is compared with. A literal that
// does not convert stays under a Cast, because DuckDB fails only when a row
// needs the value: coalesce(due, '-') runs while no due is NULL.
//
// CanFail says that the binder converted the literal by a conversion that can
// fail for another value, as that of '1' to a number. DuckDB 2.0.1 has the
// value only once its optimizer runs. Its planner, which runs before, still has
// the conversion, and counts the expression with it as one that can fail (the
// binder says where that matters).
type Const struct {
	Span    diag.Span
	Value   value.Value
	Typ     value.Type
	CanFail bool
}

// Field reads the field Name of X. When X is a STRUCT, Index is the field's
// position in its type. When X is JSON, the field is looked up by Name in
// each row and Index is -1. A name after a MAP is a key: that is an Element.
type Field struct {
	Span  diag.Span
	X     Expr
	Name  string
	Index int
	Typ   value.Type
}

// Element is `X[Index]`. What it reads depends on the type of X: an element of
// a LIST or of an array in a JSON, the value under a key of a MAP, or a
// character of a VARCHAR. Index is a whole number that counts from 1, or from
// the end when it is negative; for a MAP it has the type of the keys, and for a
// JSON it may be a VARCHAR, the key of an object. What is not there is NULL, but
// the empty string for a character. All of it is as in DuckDB, except that
// DuckDB counts the elements of a JSON from 0 (D-013 in
// docs/duckdb-differences.md).
type Element struct {
	Span  diag.Span
	X     Expr
	Index Expr
	Typ   value.Type
}

// Slice is a part of a list or of a text X: from the element Begin to the
// element End, both counted from 1 and both in it. A negative bound counts from
// the end, -1 being the last element, and a bound past an end stops there. A
// bound that the query leaves out is nil. Typ is the type of X.
type Slice struct {
	Span       diag.Span
	X          Expr
	Begin, End Expr
	Typ        value.Type
}

// Cast converts X to the type To. Implicit marks a conversion the binder added
// to make two types agree, which the query did not write. Try marks TRY_CAST: a
// value that cannot be converted is NULL, where a Cast stops the query.
//
// AsWritten is only for a cast to VARCHAR that a function asked for
// (fn.Impl.AsWritten). A date, a time or a UUID of the input then becomes the
// string that the input has, and not DuckDB's form of the value.
//
// Hint is the query as it should be if the conversion fails, where only the
// binder can tell: it knows why the query converts X.
type Cast struct {
	Span      diag.Span
	X         Expr
	To        value.Type
	Implicit  bool
	Try       bool
	AsWritten bool
	Hint      string
}

// CompareOp is a comparison operator.
type CompareOp uint8

// The comparisons. All but the last two are NULL when either side is NULL;
// Distinct and NotDistinct are IS DISTINCT FROM and IS NOT DISTINCT FROM,
// which treat NULL as a value and are never NULL.
const (
	Eq CompareOp = iota + 1
	Ne
	Lt
	Le
	Gt
	Ge
	Distinct
	NotDistinct
)

// Compare compares Left with Right, which the binder has brought to one type.
// OpSpan covers the operator alone, so a warning can quote the comparison with
// `is distinct from` in its place.
//
// Mixed says that they are not of one type, because the type in which they
// compare is none that a plan has (value.CompareType gives a value.KindNumber).
// The executor converts both sides for each row. There are two such pairs:
//
//   - One side is a value of a mixed column (type JSON), and the other is a
//     number or a boolean. Each row then compares by the type of the other side.
//     A JSON number compares with a number as numbers, without rounding, and a
//     JSON boolean with a boolean. A JSON string is converted to the type of the
//     other side, and one that cannot be is a conversion error, but only if the
//     comparison reaches the row. Beside a text there is no mark: the binder
//     puts a Cast to VARCHAR around the JSON side.
//   - One side is a HUGEINT and the other a DECIMAL. They compare as the
//     numbers they are, and no HUGEINT is too large for that.
type Compare struct {
	Span        diag.Span
	OpSpan      diag.Span
	Op          CompareOp
	Left, Right Expr
	Mixed       bool
}

// LogicOp is AND or OR.
type LogicOp uint8

// The logical operators, with SQL's three-valued logic.
const (
	And LogicOp = iota + 1
	Or
)

// Logic is `Left AND Right` or `Left OR Right`.
//
// Made and Apart are set only in what DuckDB makes of a NOT (Not.Split). Made
// is set on every AND and OR there: it is none that the query writes, and an
// AND of them tests its sides in their order below an OR. A side of Split says
// so too where it is read without the NOT, as a filter of its own.
//
// Apart is set on the AND or the OR that a NOT became: the one at the top of
// Split, and one below it that a NOT inside was written into. DuckDB keeps such
// an AND or OR as one side of an AND or an OR of the same kind around it, where
// the sides of a written `a or (b or c)` are three sides of one OR (Run).
type Logic struct {
	Span        diag.Span
	Op          LogicOp
	Left, Right Expr
	Made, Apart bool
}

// Not is `NOT X`.
//
// Split is what DuckDB 2.0.1 makes of the NOT before it runs the query, or nil
// where it leaves the NOT as it is written. It writes the NOT of an AND as the OR
// of the NOTs of its sides, and the NOT of an OR as the AND of them
// (NotConjunctionSimplificationRule in
// src/optimizer/rule/not_conjunction_simplification.cpp), unless a side can fail,
// and it does so again for a side that is an AND, an OR or such a NOT itself. So
// Split is an AND or an OR, whose sides are such ANDs and ORs again, down to the
// expressions that the NOT was written over: each of those is below a NOT, once
// where the NOTs around it make it false for true, and twice where they do not,
// which says that it is one value there.
//
// DuckDB writes the NOT that way before it takes a condition into a query in
// FROM, so what decides is the NOT as its own query has it: an item of the list
// of that query, which comes into the place of a column later, is one value
// below the NOT, also where it is an AND or an OR itself. Split keeps that: it
// is made once, where the NOT is bound (SplitNot), and follows X from then on
// (WithX).
//
// The two are the same value for every row. They differ in what is computed
// where the NOT is a condition of a filter: an OR there stops at the first side
// that is true, and each side of an AND is a filter of its own. Where the value
// of the NOT is wanted, X is computed, whole.
//
// DuckDB also takes a part that every side of an OR has out of that OR
// (takenout.go). Split does not show that: it has each OR as the query wrote
// it. What reads Split asks for it where it counts (Shared, OneFilter).
//
// Split is nil too where DuckDB makes an AND of which quern does not know the
// order in which DuckDB tests its sides: two of them can fail once the items are
// in place (the binder says which). X is computed there, whole.
type Not struct {
	Span  diag.Span
	X     Expr
	Split Expr
}

// SplitNot returns what DuckDB makes of NOT x (Not.Split), for an x that is an
// AND, an OR, or a NOT with a Split of its own, and nil for any other x. x is as
// its query wrote it: every AND and OR in it, down to the first expression that
// is neither, is one that DuckDB writes the NOT into. Whether DuckDB does so at
// all, which it does not where a side can fail, is for the caller to say.
func SplitNot(x Expr) Expr {
	switch x := x.(type) {
	case *Logic:
		return apart(split(x, true))
	case *Not:
		if x.Split != nil {
			return split(x, true)
		}
	}
	return nil
}

// split returns x below an odd number of NOTs (not) or an even one, with those
// NOTs written into its ANDs and ORs.
func split(x Expr, not bool) Expr {
	switch x := x.(type) {
	case *Logic:
		return &Logic{Span: x.Span, Op: below(x.Op, not), Left: split(x.Left, not), Right: split(x.Right, not), Made: true}
	case *Not:
		if x.Split != nil {
			return apart(split(x.X, !not))
		}
	}
	return oneValue(x, not)
}

// apart marks made, which split made of the AND or the OR below a NOT, as what
// that NOT became (Logic.Apart).
func apart(made Expr) Expr {
	if logic, ok := made.(*Logic); ok {
		logic.Apart = true
	}
	return made
}

// below returns what op is below an odd number of NOTs (not) that are written
// into it, or an even one: the other of AND and OR, or op.
func below(op LogicOp, not bool) LogicOp {
	if not {
		return And + Or - op
	}
	return op
}

// oneValue returns x below one NOT (not) or two. Two are there to say that x is
// one value, also after an AND or an OR has come into its place.
func oneValue(x Expr, not bool) Expr {
	out := &Not{Span: x.Pos(), X: x}
	if not {
		return out
	}
	return &Not{Span: x.Pos(), X: out}
}

// WithX returns e with x in the place of X. Split follows: x has the ANDs, ORs
// and NOTs that X has, and other expressions below them, as it does after an
// item of a select list has come into the place of a column. A Split that x
// does not fit is left out, and the NOT is then computed as it is written.
func (e *Not) WithX(x Expr) *Not {
	out := *e
	out.X = x
	if e.Split != nil && x != e.X {
		out.Split = resplit(e.Split, x, true)
	}
	return &out
}

// resplit returns the Split that was is, for x in the place of the expression
// that was was made of. not says that x is below an odd number of NOTs there.
// was says how far down the NOTs are written into x, and x what they make of
// it. It is nil where x is not built as that expression was.
func resplit(was, x Expr, not bool) Expr {
	logic, ok := was.(*Logic)
	if !ok {
		return oneValue(x, not)
	}
	switch x := x.(type) {
	case *Logic:
		if below(x.Op, not) != logic.Op {
			return nil
		}
		left, right := resplit(logic.Left, x.Left, not), resplit(logic.Right, x.Right, not)
		if left == nil || right == nil {
			return nil
		}
		return &Logic{Span: x.Span, Op: logic.Op, Left: left, Right: right, Made: logic.Made, Apart: logic.Apart}
	case *Not:
		return resplit(was, x.X, !not)
	}
	return nil
}

// IsNull is `X IS NULL`, or `X IS NOT NULL` when Negated is set.
type IsNull struct {
	Span    diag.Span
	X       Expr
	Negated bool
}

// IsBool is `X IS TRUE` or `X IS FALSE`, as Value says, or with NOT in between
// when Negated is set. X is a BOOLEAN, and the result is never NULL: a NULL is
// neither true nor false.
type IsBool struct {
	Span    diag.Span
	X       Expr
	Value   bool
	Negated bool
}

// In is `X IN (List…)`, or `X NOT IN (List…)` when Negated is set. X and every
// entry of List have one type, unless Mixed is set: then X compares with each
// entry in the type that value.CompareType gives the two, and the executor
// converts both. The binder sets it where a Compare would be marked Mixed, and
// for an X of the type "NULL", whose entries need no common type.
type In struct {
	Span    diag.Span
	X       Expr
	List    []Expr
	Negated bool
	Mixed   bool
}

// EqualsAny is `X = ANY(List)`: whether an element of List, which is a LIST,
// equals X. It is the only comparison with a list that is false, and not NULL,
// when List is NULL. An empty List gives false too, even if X is NULL.
// Otherwise it is IN over the elements: true if one equals X, NULL if none does
// and X or an element is NULL, and else false.
//
// X and the elements have one type, unless Mixed is set. Then either X or the
// elements are values of a column that mixes types, and a number and a boolean equal
// only their own type (fn.OfOneType), or X and the elements are a HUGEINT and a
// DECIMAL, which compare as the sides of a Compare that is marked Mixed.
type EqualsAny struct {
	Span  diag.Span
	X     Expr
	List  Expr
	Mixed bool
}

// Like is `X LIKE Pattern`, or `X NOT LIKE Pattern` when Negated is set. All of
// it is VARCHAR. IgnoreCase marks ILIKE, which lets upper case match lower case.
// Escape is the ESCAPE expression, or nil.
type Like struct {
	Span       diag.Span
	X          Expr
	Pattern    Expr
	Escape     Expr
	Negated    bool
	IgnoreCase bool
}

// Call calls a function. Impl is what Func bound to for the types of Args,
// and each argument already has the type Impl.Params asks for.
type Call struct {
	Span diag.Span
	Func *fn.Func
	Impl *fn.Impl
	Args []Expr
}

// Subquery is a query inside an expression that reads lists of the row around
// it: `exists (select … from unnest(tags) as t …)`, or a query in the place of a
// value, as in `(select t.v from unnest(items) as t where t.k = 'x')`.
//
// Root is the plan of the query. Its leaf is a Scan without From, of one row:
// the values of Outer, each computed over the row around it. Those are the
// columns of that row that the query reads, or what it reads of them, and the
// Unnests of its FROM stand over that Scan.
//
// Exists says that the value is whether the query has a row. Root then computes
// nothing of the select list, as in DuckDB. Otherwise the value is that of the
// one column of the one row of the query: NULL if it has no row, and an error if
// it has more than one, as in DuckDB 2.0.1.
//
// Column is the item of the select list as the query has it, for the message
// about more than one row.
//
// DuckDB computes such a query for every row that reaches the operator it
// stands in, and not only where the expression around it needs its value
// (exec).
type Subquery struct {
	Span   diag.Span
	Exists bool
	Outer  []Expr
	Root   Node
	Typ    value.Type
	Column string
}

// Lambda is the expression that a call computes for each element of a list, as
// an argument after the list of that call (fn.Impl.Each): `lambda x: x.a = 1` in
// list_filter(items, lambda x: x.a = 1). Body reads the row that the call reads,
// and the element and its place in the list as a Param. Its type is that of
// Body. It has no value for a row by itself.
type Lambda struct {
	Span diag.Span
	Body Expr
}

// Param is the element that a Lambda is computed for, or with Place its place in
// the list, which counts from 1. Name is the name that the query gives it.
//
// Up counts the Lambdas between the Param and its own: 0 is the innermost one
// that the Param stands in. A call with a Lambda that reads no Param of another
// one means the same wherever it stands, also inside another Lambda, which is
// where the binder can put the column of a query in FROM.
type Param struct {
	Span  diag.Span
	Name  string
	Up    int
	Place bool
	// Typ is the type of the elements of the list, which keeps its mark of a
	// value of the input (value.Type.Inferred), or BIGINT for the place.
	Typ value.Type
}

// Type returns the type of what the lambda computes.
func (e *Lambda) Type() value.Type { return e.Body.Type() }

// Type returns the type of the element, or BIGINT for its place.
func (e *Param) Type() value.Type { return e.Typ }

// Type returns the column's type.
func (e *Column) Type() value.Type { return e.Typ }

// Type returns the constant's type. A constant is no value of the input, and its
// type has no mark of one (value.Type.Inferred), whatever type it was given.
func (e *Const) Type() value.Type { return e.Typ.Made() }

// Type returns the field's type.
func (e *Field) Type() value.Type { return e.Typ }

// Type returns the element's type.
func (e *Element) Type() value.Type { return e.Typ }

// Type returns the type of the list or the text that the slice is a part of.
func (e *Slice) Type() value.Type { return e.Typ }

// Type returns the type the cast converts to. A cast makes its values, so the
// type has no mark of a value of the input (value.Type.Inferred).
func (e *Cast) Type() value.Type { return e.To.Made() }

// Type returns BOOLEAN.
func (*Compare) Type() value.Type { return value.BooleanType }

// Type returns BOOLEAN.
func (*Logic) Type() value.Type { return value.BooleanType }

// Type returns BOOLEAN.
func (*Not) Type() value.Type { return value.BooleanType }

// Type returns BOOLEAN.
func (*IsNull) Type() value.Type { return value.BooleanType }

// Type returns BOOLEAN.
func (*In) Type() value.Type { return value.BooleanType }

// Type returns BOOLEAN.
func (*Like) Type() value.Type { return value.BooleanType }

// Type returns BOOLEAN.
func (*IsBool) Type() value.Type { return value.BooleanType }

// Type returns BOOLEAN.
func (*EqualsAny) Type() value.Type { return value.BooleanType }

// Type returns the type the bound function returns.
func (e *Call) Type() value.Type { return e.Impl.Result }

// Type returns BOOLEAN for EXISTS, and else the type of the column of the query.
func (e *Subquery) Type() value.Type { return e.Typ }

// Pos returns the expression's span.
func (e *Column) Pos() diag.Span { return e.Span }

// Pos returns the expression's span.
func (e *Const) Pos() diag.Span { return e.Span }

// Pos returns the expression's span.
func (e *Field) Pos() diag.Span { return e.Span }

// Pos returns the expression's span.
func (e *Element) Pos() diag.Span { return e.Span }

// Pos returns the expression's span.
func (e *Slice) Pos() diag.Span { return e.Span }

// Pos returns the expression's span.
func (e *Cast) Pos() diag.Span { return e.Span }

// Pos returns the expression's span.
func (e *Compare) Pos() diag.Span { return e.Span }

// Pos returns the expression's span.
func (e *Logic) Pos() diag.Span { return e.Span }

// Pos returns the expression's span.
func (e *Not) Pos() diag.Span { return e.Span }

// Pos returns the expression's span.
func (e *IsNull) Pos() diag.Span { return e.Span }

// Pos returns the expression's span.
func (e *In) Pos() diag.Span { return e.Span }

// Pos returns the expression's span.
func (e *Like) Pos() diag.Span { return e.Span }

// Pos returns the expression's span.
func (e *IsBool) Pos() diag.Span { return e.Span }

// Pos returns the expression's span.
func (e *EqualsAny) Pos() diag.Span { return e.Span }

// Pos returns the expression's span.
func (e *Call) Pos() diag.Span { return e.Span }

// Pos returns the expression's span.
func (e *Subquery) Pos() diag.Span { return e.Span }

// Pos returns the span of the lambda.
func (e *Lambda) Pos() diag.Span { return e.Span }

// Pos returns the span of the name.
func (e *Param) Pos() diag.Span { return e.Span }

func (*Column) expr()    {}
func (*Const) expr()     {}
func (*Field) expr()     {}
func (*Element) expr()   {}
func (*Slice) expr()     {}
func (*Cast) expr()      {}
func (*Compare) expr()   {}
func (*Logic) expr()     {}
func (*Not) expr()       {}
func (*IsNull) expr()    {}
func (*In) expr()        {}
func (*Like) expr()      {}
func (*IsBool) expr()    {}
func (*EqualsAny) expr() {}
func (*Call) expr()      {}
func (*Subquery) expr()  {}
func (*Lambda) expr()    {}
func (*Param) expr()     {}
