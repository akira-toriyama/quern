// Package ast is the syntax tree of one query: what the SQL says, before any
// name is looked up. The parser builds it and the binder reads it.
//
// Every node carries its Span in the SQL text, so an error or a warning raised
// by any later layer can point at the text that caused it. A node's span runs
// from its first token to its last. It leaves out the parentheses around the
// node itself and holds the ones around its operands, so the span of
// `(a or b) != c` starts at the parenthesis although the span of its Left does
// not. A SelectItem and an OrderItem hold every token of the entry.
//
// The tree records what was written and decides nothing: whether a name is a
// column or a table, which type a number has and whether a function exists are
// the binder's questions. The nodes are the ones that the stages of quern's
// SQL need so far (select, where, group by, having, order by, limit, unnest as
// a table of FROM, a query in FROM or in WITH, a query inside an expression
// that reads the lists of a row, and a lambda or a list comprehension over the
// elements of a list); a later stage adds its own. A call of unnest
// in the select list is a Call like any other.
//
// A query that stands inside another one is a Query of its own, with the same
// Text, so its spans count in the whole SQL too.
package ast

import "github.com/akira-toriyama/quern/internal/diag"

// Query is one SELECT statement: the one that came in, or one that stands
// inside it, in FROM, in WITH or in an expression (Subquery). The Span of an
// inner one leaves out the parentheses around it.
type Query struct {
	Span diag.Span
	// Text is the SQL as given. Every Span in the tree indexes into it.
	Text string
	// With are the queries that WITH defines in front of SELECT, in their order.
	// Each can be the table of the ones after it and of the query itself. No two
	// have the same name, in any case of the letters.
	With []*With
	// Select is never empty. Distinct is SELECT DISTINCT, which leaves out the
	// rows of the result that repeat.
	Select   []SelectItem
	Distinct bool
	// From is the one table the query reads, or nil when FROM is absent: the
	// input, a query of WITH, or a query in parentheses. Unnests are the lists
	// that FROM opens after it, in their order. A query of a Subquery has no
	// From, and its FROM starts with the first of the Unnests.
	From    *TableRef
	Unnests []*Unnest
	// Where is the condition after WHERE, or nil.
	Where Expr
	// GroupBy are the entries of GROUP BY. GroupByAll is GROUP BY ALL, which has
	// no entries: the binder finds what it groups by. Grouping is the span of the
	// clause, from GROUP on, and its Length is 0 without one.
	GroupBy    []Expr
	GroupByAll bool
	Grouping   diag.Span
	// Having is the condition after HAVING, or nil.
	Having Expr
	// OrderBy are the entries of ORDER BY. ORDER BY ALL is one entry whose Expr is
	// a Star, as DuckDB reads it: it sorts by every column of the result, the
	// first one first, with its direction and its NULLS.
	OrderBy []OrderItem
	// Limit and Offset are the expressions after LIMIT and OFFSET, or nil.
	Limit  Expr
	Offset Expr
	// Paging is the span of the LIMIT and OFFSET clauses together, from the first
	// keyword on. Its Length is 0 if the query has neither.
	Paging diag.Span
}

// SelectItem is one entry of the select list: an expression, or a Star, with
// an optional alias.
type SelectItem struct {
	Span  diag.Span
	Expr  Expr
	Alias *Ident
}

// With is one query of WITH: `name as (query)`, or `name(a, b) as (query)`,
// whose Columns rename the first columns of the query.
type With struct {
	Span    diag.Span
	Name    Ident
	Columns []Ident
	Query   *Query
}

// TableRef is the table of FROM, with an optional alias: a name, or a query in
// parentheses, as in `from (select id from stdin) as t`. Whether a name is the
// input or a query of WITH is the binder's question.
type TableRef struct {
	Span diag.Span
	// Name is the table. For a query in parentheses it has no Name and the Span of
	// the query with its parentheses.
	Name Ident
	// Place is the names after the dots of `stdin.data.items`, or nil: the
	// place in the input that holds the rows. DuckDB reads a schema and a table
	// there, so `main.stdin` has a Place too, and the binder tells them apart.
	Place []Ident
	Alias *Ident
	// Query is the query in parentheses, or nil for a name. Columns are the names
	// in parentheses after its alias, as in `t(a, b)`: they rename the first
	// columns of the query.
	Query   *Query
	Columns []Ident
}

// Unnest is `unnest(list)` as a table of FROM, after the table of the input or
// after another Unnest: `stdin, unnest(tags) as t(tag)`. Each row in front of it
// is there once for each element of its list, with that element as one more
// column. List can read the columns of every table in front of it, with or
// without LATERAL, which the tree does not keep.
type Unnest struct {
	// Span holds the call, the alias and the names of the columns, and not the
	// join in front of them or its ON. Call is the span of `unnest(list)` alone.
	Span diag.Span
	Call diag.Span
	List Expr
	// Alias names the table, or is nil. Columns are the names in parentheses after
	// it, as in `t(tag)`: the first one names the column, and DuckDB reads the
	// others without a use for them.
	Alias   *Ident
	Columns []Ident
	// Left says that it is the right side of a LEFT JOIN … ON TRUE, which keeps a
	// row whose list has no element, with NULL in the place of one.
	Left bool
	// Each says that the table is `json_each(value)` and not an unnest: each row in
	// front of it is there once for each key of the object that List is, with the
	// columns key, value and type. Columns then name those, in that order.
	Each bool
}

// NullsOrder is where an ORDER BY entry puts NULL.
type NullsOrder uint8

// The NULL placements. NullsDefault means the query did not say.
const (
	NullsDefault NullsOrder = iota
	NullsFirst
	NullsLast
)

// OrderItem is one entry of ORDER BY.
type OrderItem struct {
	Span diag.Span
	Expr Expr
	Desc bool
	// Asc says that ASC is written, which only the name of a column shows.
	Asc   bool
	Nulls NullsOrder
}

// Ident is a name as written. Name has the quotes removed and a doubled quote
// undone; it keeps the case it was written in, because matching names without
// regard to case is the binder's job.
type Ident struct {
	Span   diag.Span
	Name   string
	Quoted bool
}

// Expr is an expression node.
type Expr interface {
	// Pos is the node's span in the SQL text.
	Pos() diag.Span
	expr()
}

// Star is `*` or `table.*` in the select list, with the columns that EXCLUDE
// leaves out of it, or nil. In ORDER BY it is the ALL of ORDER BY ALL, without a
// Table and an Exclude. An excluded column is a name, or a dotted run of
// names as in a ColumnRef. No two of them are spelled the same, but `id` and
// `ID` can be: whether they are one column is the binder's question, because an
// input can have both keys. DuckDB refuses to exclude one column twice.
type Star struct {
	Span    diag.Span
	Table   *Ident
	Exclude []*ColumnRef
}

// ColumnRef is a name or a dotted run of names: `lane`, `stdin.lane`,
// `checklist.text`. The parser cannot tell a table from a column from a
// struct field, so it keeps the parts in order and the binder splits them.
type ColumnRef struct {
	Span diag.Span
	Path []Ident
}

// Field is `.name` after an expression that is not a plain name, as in
// `checklist[1].text`: there the name can only be a field.
type Field struct {
	Span diag.Span
	X    Expr
	Name Ident
}

// Index is `x[i]`.
type Index struct {
	Span  diag.Span
	X     Expr
	Index Expr
}

// Slice is `x[begin:end]`, a part of a list or of a text. Begin or End is nil
// where the query leaves it out, as in `tags[2:]`.
type Slice struct {
	Span       diag.Span
	X          Expr
	Begin, End Expr
}

// LiteralKind is the lexical class of a Literal.
type LiteralKind uint8

// The literal classes.
const (
	LiteralNull LiteralKind = iota
	LiteralBoolean
	LiteralNumber
	LiteralString
)

// Literal is a constant. Text is "true" or "false" for a boolean, the token
// as written for a number (which type it has is the binder's question, and a
// sign is a Unary around it), the decoded contents for a string and empty for
// NULL.
type Literal struct {
	Span diag.Span
	Kind LiteralKind
	Text string
}

// UnaryOp is a prefix operator.
type UnaryOp uint8

// The prefix operators.
const (
	OpNot UnaryOp = iota + 1
	OpNeg
)

// Unary is a prefix operator and its operand: `not x`, `-1`.
type Unary struct {
	Span diag.Span
	Op   UnaryOp
	X    Expr
}

// BinaryOp is an infix operator.
type BinaryOp uint8

// The infix operators. OpNe is both `<>` and `!=`; OpDistinct and
// OpNotDistinct are `IS DISTINCT FROM` and `IS NOT DISTINCT FROM`. OpArrow and
// OpArrowText are `->` and `->>`, which read a value in a JSON: Left is the
// JSON, and Right a key, a path or the place of an element.
const (
	OpEq BinaryOp = iota + 1
	OpNe
	OpLt
	OpLe
	OpGt
	OpGe
	OpDistinct
	OpNotDistinct
	OpAnd
	OpOr
	OpArrow
	OpArrowText
)

// Binary is an infix operator and its operands. OpSpan covers the operator
// alone (`!=`, `is distinct from`), so that a later layer can quote the
// condition with another operator in its place.
type Binary struct {
	Span        diag.Span
	OpSpan      diag.Span
	Op          BinaryOp
	Left, Right Expr
}

// IsNull is `x IS NULL`, or `x IS NOT NULL` when Not is set.
type IsNull struct {
	Span diag.Span
	X    Expr
	Not  bool
}

// IsBool is `x IS TRUE` or `x IS FALSE`, as Value says, and with NOT in between
// when Not is set. It is never NULL: `x IS NOT TRUE` is true when x is false or
// NULL.
type IsBool struct {
	Span  diag.Span
	X     Expr
	Value bool
	Not   bool
}

// In is `x IN (a, b, …)`, or `x NOT IN (…)` when Not is set.
type In struct {
	Span diag.Span
	X    Expr
	List []Expr
	Not  bool
}

// InList is `x IN list`, or `x NOT IN list` when Not is set, where list is an
// expression without parentheses: DuckDB looks for x in the list, as
// contains(list, x). In is the span of the keyword IN.
type InList struct {
	Span diag.Span
	In   diag.Span
	X    Expr
	List Expr
	Not  bool
}

// InText is `x IN 'text'`, or `x NOT IN 'text'` when Not is set: a search for x
// inside the text, and not a list of one. Text is a string literal.
type InText struct {
	Span diag.Span
	X    Expr
	Text *Literal
	Not  bool
}

// EqualsAny is `x = ANY(list)`: whether an element of the list equals x. List
// is any expression, with or without the parentheses.
type EqualsAny struct {
	Span diag.Span
	X    Expr
	List Expr
}

// Like is `x LIKE pattern`, or `x NOT LIKE pattern` when Not is set. IgnoreCase
// says that it was written ILIKE. Escape is the expression after ESCAPE, or nil.
type Like struct {
	Span       diag.Span
	X          Expr
	Pattern    Expr
	Escape     Expr
	Not        bool
	IgnoreCase bool
}

// TypeKind is a type that a Cast converts to.
type TypeKind uint8

// The types of a Cast. A type with several names has one kind: TEXT and STRING
// are TypeVarchar, INT is TypeInteger, and TIMESTAMP WITH TIME ZONE is
// TypeTimestampTZ.
const (
	TypeVarchar TypeKind = iota + 1
	TypeBoolean
	TypeInteger
	TypeBigInt
	TypeHugeInt
	TypeDouble
	TypeDecimal
	TypeDate
	TypeTime
	TypeTimestamp
	TypeTimestampTZ
	TypeUUID
)

// TypeName is a type as written: `date`, `timestamp with time zone`,
// `decimal(5, 2)`.
type TypeName struct {
	Span diag.Span
	Kind TypeKind
	// Width and Scale are those of a TypeDecimal, also where the query leaves
	// them out. Digits is how it writes them: "(05, 2)", or "" without any.
	Width, Scale uint8
	Digits       string
}

// Cast is `CAST(x AS type)` or `x::type`, or `TRY_CAST(x AS type)` when Try is
// set.
type Cast struct {
	Span diag.Span
	X    Expr
	Type TypeName
	Try  bool
}

// Call is a function call: `coalesce(a, b)`. What follows is only there in a
// call of an aggregate, but the parser does not know which function is one:
//
//   - Star is the `*` of `count(*)`, which stands in the place of the arguments.
//   - Distinct is DISTINCT in front of the arguments: `count(distinct lane)`.
//   - OrderBy are the entries of the ORDER BY after them: `list(id order by due)`.
//   - Filter is the condition of the `filter (where …)` after the call, or nil.
//
// Span holds all of it. ArgsEnd is the offset after the parenthesis that closes
// the arguments, where the Span of a call without a FILTER ends.
type Call struct {
	Span     diag.Span
	Name     Ident
	Args     []Expr
	Star     bool
	Distinct bool
	OrderBy  []OrderItem
	Filter   Expr
	ArgsEnd  int
}

// Subquery is a query inside an expression whose FROM opens lists of the row
// around it, and reads no table: `exists (select 1 from unnest(tags) as t where
// t = 'a')`, or `(select t.v from unnest(items) as t where t.k = 'x')` in the
// place of a value. Exists says that it was written EXISTS, and NOT EXISTS is a
// Unary around it. The Span holds the parentheses and EXISTS.
type Subquery struct {
	Span   diag.Span
	Query  *Query
	Exists bool
}

// Lambda is an expression that a function of a list computes for each element:
// `lambda x: x.a = 1`, the second argument of list_filter(items, …). Params are
// the names in front of the colon, the element and then its place in the list,
// which counts from 1. Body may read them, and the columns of the row.
type Lambda struct {
	Span   diag.Span
	Params []Ident
	Body   Expr
}

// Comprehension is a list comprehension, `[x.name for x in labels if x.n > 1]`:
// Result for each element of List that If is true for, or for each element if If
// is nil. Params are the names after FOR, the element and then its place in the
// list, which counts from 1, as those of a Lambda. Result and If may read them,
// and the columns of the row. The Span holds the brackets.
type Comprehension struct {
	Span   diag.Span
	Result Expr
	Params []Ident
	List   Expr
	If     Expr
}

// Pos returns the node's span.
func (n *Comprehension) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *Lambda) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *Star) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *Subquery) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *ColumnRef) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *Field) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *Index) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *Slice) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *InList) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *Literal) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *Unary) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *Binary) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *IsNull) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *In) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *Like) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *IsBool) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *InText) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *EqualsAny) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *Cast) Pos() diag.Span { return n.Span }

// Pos returns the node's span.
func (n *Call) Pos() diag.Span { return n.Span }

func (*Star) expr()          {}
func (*ColumnRef) expr()     {}
func (*Field) expr()         {}
func (*Index) expr()         {}
func (*Slice) expr()         {}
func (*InList) expr()        {}
func (*Literal) expr()       {}
func (*Unary) expr()         {}
func (*Binary) expr()        {}
func (*IsNull) expr()        {}
func (*In) expr()            {}
func (*Like) expr()          {}
func (*IsBool) expr()        {}
func (*InText) expr()        {}
func (*EqualsAny) expr()     {}
func (*Cast) expr()          {}
func (*Call) expr()          {}
func (*Subquery) expr()      {}
func (*Lambda) expr()        {}
func (*Comprehension) expr() {}
