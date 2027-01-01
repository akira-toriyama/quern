package bind

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/keyword"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// find returns the index in names of the one that name means: the one with the
// same spelling, or else the only one that differs in nothing but case. It is -1
// if there is none, and also if there are several, which it then returns
// (D-015 in docs/duckdb-differences.md).
func find(names []string, name string) (at int, several []string) {
	if at = slices.Index(names, name); at >= 0 {
		return at, nil
	}
	for i, n := range names {
		if value.EqualName(n, name) {
			at = i
			several = append(several, n)
		}
	}
	if len(several) > 1 {
		return -1, several
	}
	return at, nil
}

// ambiguous is the error for a name that find has several names for. what says
// what those are.
func ambiguous(name ast.Ident, what string, several []string) error {
	return diag.Errorf(diag.ColumnNotFound, "%q could be any of the %s that differ from it only in case (%s): use the spelling of one of them",
		name.Name, what, quoted(several)).
		At(name.Span).
		WithCandidates(several...)
}

// ref binds a name or a dotted run of names. In a query inside an expression,
// a name that the query does not have is one of the query around it
// (subquery.go).
func (b *binder) ref(ref *ast.ColumnRef) (plan.Expr, error) {
	x, err := b.ownRef(ref)
	switch {
	case errors.Is(err, errOuter):
		return b.outerRef(ref)
	case err == nil && b.outer != nil:
		b.ownRefs++
	}
	return x, err
}

// ownRef binds a name or a dotted run of names of the tables of b.
func (b *binder) ownRef(ref *ast.ColumnRef) (plan.Expr, error) {
	path := ref.Path
	if len(path) == 1 {
		return b.single(path[0])
	}
	if err := b.clash(path); err != nil {
		return nil, err
	}
	if b.within == "FROM" {
		// In FROM a parameter goes before the tables too (lambda.go).
		if x, err := b.paramFields(path); x != nil || err != nil {
			return x, err
		}
	}
	schema := b.schema(path)
	if schema > 0 && schema+1 < len(path) {
		// DuckDB looks for the table furthest to the right first, so this goes
		// before a column called main. The column after the table may not be loaded,
		// because Reads does not know a schema.
		if at, several := find(b.names(), path[schema+1].Name); at >= 0 || len(several) > 0 {
			return nil, schemaInFront(b.sql, path[0].Span, path[schema])
		}
	}
	for _, table := range b.tables {
		if n := len(table); table.starts(path) && n < len(path) {
			if col, err := b.column(path[n], path[0].Span); col != nil || err != nil {
				return b.fields(col, err, path, n+1)
			}
		}
	}
	list := b.listTable(path[0].Name)
	if list != nil {
		if _, ok := list.has(path[1].Name); ok {
			return b.fields(b.listRef(list, path[1], path[0].Span), nil, path, 2)
		}
	}
	if x, err := b.paramFields(path); x != nil || err != nil {
		return x, err
	}
	// Over an open source any name can be a column, so what else the first one
	// can be goes first.
	if col, err := b.named(path[0], path[0].Span); col != nil || err != nil {
		return b.fields(col, err, path, 1)
	}
	if list != nil && !b.src.Open {
		return nil, b.noListColumn(list, path[1])
	}
	if name, ok := aliasName(path); ok {
		if x, err := b.alias(name); x != nil || err != nil {
			return x, err
		}
	}
	if schema > 0 {
		return nil, schemaInFront(b.sql, path[0].Span, path[schema])
	}
	if b.src.Open {
		return b.fields(b.trust(path[0], path[0].Span), nil, path, 1)
	}
	if b.isTable(path...) {
		return nil, b.wholeRow(path)
	}
	for _, table := range b.tables {
		if table.starts(path) {
			return nil, b.unknownColumn(path[len(table)])
		}
	}
	return nil, b.unknownParent(path)
}

// A tableName is a name of the table in front of a column, which can have dots.
type tableName []string

// tableNames returns the names of the table of from, the longest first. With an
// alias it is that alone, as in DuckDB, and hidden are the other names. Without
// one it is the name of the input, and for a place in it, such as
// `stdin.data.items`, also the whole of that and its last name (D-023 in
// docs/duckdb-differences.md).
func tableNames(from *ast.TableRef, input string) (names, hidden []tableName) {
	names = []tableName{{input}}
	if n := len(from.Place); n > 0 {
		whole := tableName{input}
		for _, name := range from.Place {
			whole = append(whole, name.Name)
		}
		names = []tableName{whole, whole[n:], {input}}
	}
	if from.Alias != nil {
		return []tableName{{from.Alias.Name}}, names
	}
	return names, nil
}

// starts reports whether path begins with the name.
func (t tableName) starts(path []ast.Ident) bool {
	return len(t) <= len(path) && slices.EqualFunc(t, path[:len(t)], func(name string, part ast.Ident) bool {
		return value.EqualName(name, part.Name)
	})
}

// aliasName returns the part of path that can be an alias: x of `x`, and also of
// `alias.x`, which DuckDB 2.0 has for an alias. ok is false for any other path.
func aliasName(path []ast.Ident) (name ast.Ident, ok bool) {
	switch {
	case len(path) == 1:
		return path[0], true
	case len(path) == 2 && value.EqualName(path[0].Name, "alias"):
		return path[1], true
	}
	return ast.Ident{}, false
}

// fields binds the names of path from the one at next on, as fields of the
// column that the names before it are. It passes on the error of that column.
func (b *binder) fields(col *plan.Column, err error, path []ast.Ident, next int) (plan.Expr, error) {
	if err != nil {
		return nil, err
	}
	var x plan.Expr = col
	for _, name := range path[next:] {
		if x, err = b.field(x, name, path[0].Span.Cover(name.Span)); err != nil {
			return nil, err
		}
	}
	return x, nil
}

// sqlValues are the names that DuckDB computes a value for if no column has
// them, apart from user and the like, which quern reads as a column only (D-021
// in docs/duckdb-differences.md).
var sqlValues = []string{"current_date", "current_time", "current_timestamp", "localtime", "localtimestamp"}

// single binds a name alone.
func (b *binder) single(name ast.Ident) (plan.Expr, error) {
	if p := b.param(name); p != nil {
		return p, nil
	}
	if g := b.agg; g != nil && g.having && !b.src.Open {
		// In HAVING a name is a column that the query groups by, then an alias, and
		// only then any other column.
		if col, _ := b.named(name, name.Span); col == nil || b.placeOf(col) < 0 {
			if x, err := b.alias(name); x != nil || err != nil {
				return x, err
			}
		}
	}
	if col, err := b.named(name, name.Span); err != nil {
		return nil, err
	} else if col != nil {
		return col, nil
	}
	// Over an open source, a name of the table is a column too: a key can have it,
	// and the same query has to run on the day when no row shows that key.
	if b.isTable(name) && !b.src.Open {
		return nil, b.wholeRow([]ast.Ident{name})
	}
	if list := b.listTable(name.Name); list != nil && !b.src.Open {
		return nil, b.wholeList(list, name)
	}
	if x, err := b.alias(name); x != nil || err != nil {
		return x, err
	}
	switch word := lower(name.Name); {
	case slices.Contains(sqlValues, word):
		return nil, cannot(name.Span, "tell the time ("+word+")", "write the day itself, as in due < '2026-12-31'")
	case b.src.Open:
		return b.trust(name, name.Span), nil
	}
	return nil, b.unknownColumn(name)
}

// isTable reports whether path is a name of the table and no more.
func (b *binder) isTable(path ...ast.Ident) bool {
	return slices.ContainsFunc(b.tables, func(t tableName) bool { return len(t) == len(path) && t.starts(path) })
}

// wholeRow is the error for the table in the place of a value.
func (b *binder) wholeRow(table []ast.Ident) error {
	at := table[0].Span.Cover(table[len(table)-1].Span)
	return cannot(at, "use a whole row as one value ("+textOf(b.sql, at)+")", "write its columns, or * for all of them. --json prints each row as an object")
}

// schema returns the index in path of the table, if the names in front of it are
// the ones that DuckDB gives to the database and the schema of a table, and
// otherwise 0. A table with an alias has none, and neither has the result of
// another query.
func (b *binder) schema(path []ast.Ident) int {
	if b.table != b.src.Name || b.derived {
		return 0
	}
	is := func(i int, name string) bool { return i < len(path) && value.EqualName(path[i].Name, name) }
	switch {
	case (is(0, "main") || is(0, "memory")) && is(1, b.table):
		return 1
	case is(0, "memory") && is(1, "main") && is(2, b.table):
		return 2
	}
	return 0
}

// column finds the column called name, whose table is at table or which starts
// there itself. Without one, it is nil, or over an open source a new column.
func (b *binder) column(name ast.Ident, start diag.Span) (*plan.Column, error) {
	if b.src.Open {
		return b.trust(name, start), nil
	}
	at, several := find(fieldNames(b.scan.Cols), name.Name)
	switch {
	case len(several) > 0:
		return nil, ambiguous(name, "columns", several)
	case at >= 0:
		return b.columnAt(at, start.Cover(name.Span)), nil
	}
	return nil, nil
}

func (b *binder) columnAt(at int, span diag.Span) *plan.Column {
	col := b.scan.Cols[at]
	return &plan.Column{Span: span, Index: at, Name: col.Name, Typ: col.Type}
}

// trust returns a column of the NULL type called name. Nothing says which
// columns an input without rows has, so the name is taken on trust. No row will
// ever be read through it, and it is null in every row that there is, as a
// column that DuckDB has as a "NULL" too.
func (b *binder) trust(name ast.Ident, start diag.Span) *plan.Column {
	at := slices.IndexFunc(b.scan.Cols, func(f value.Field) bool { return f.Name == name.Name })
	if at < 0 {
		at = len(b.scan.Cols)
		b.scan.Cols = append(b.scan.Cols[:at:at], value.Field{Name: name.Name, Type: value.Type{NullInDuckDB: true}})
	}
	return b.columnAt(at, start.Cover(name.Span))
}

// alias returns the expression that an earlier item of the select list, or in
// another clause any item, gives the alias name to. Without one it is nil. An
// alias with the same spelling goes before one in another case (D-015 in
// docs/duckdb-differences.md). Of several, only the last counts, as in DuckDB: if
// that is this item or a later one, it is an error, even if an earlier one has
// the alias too. Over an open source it is none, because a column can have the
// name.
//
// A column of the same name goes first, so the caller asks for that before.
func (b *binder) alias(name ast.Ident) (plan.Expr, error) {
	if x, err := b.lastAlias(name, func(alias string) bool { return alias == name.Name }); x != nil || err != nil {
		return x, err
	}
	return b.lastAlias(name, func(alias string) bool { return value.EqualName(alias, name.Name) })
}

func (b *binder) lastAlias(name ast.Ident, is func(alias string) bool) (plan.Expr, error) {
	for _, item := range b.later {
		if !b.src.Open && item.Alias != nil && is(item.Alias.Name) {
			if !slices.ContainsFunc(b.outputs, func(o output) bool { return o.isAlias && value.EqualName(o.name, name.Name) }) {
				// No earlier item has the alias in any case, so another name for it would not help.
				err := b.missing(name)
				err.Message += fmt.Sprintf(". Only the items after the one with the alias %q can use that alias", item.Alias.Name)
				return nil, err
			}
			return nil, diag.Errorf(diag.ColumnNotFound, "%q means the last alias of that name, which only the items after it can use, and there is no column of that name: give that alias another name", name.Name).
				At(name.Span).
				WithCandidates(similar(b.names(), name.Name)...)
		}
	}
	for _, o := range slices.Backward(b.outputs) {
		if o.isAlias && is(o.name) {
			if err := b.unnestedAlias(o, name); err != nil {
				return nil, err
			}
			return b.aliased(o)
		}
	}
	return nil, nil
}

// aliased returns the expression that the alias of o stands for where its name
// is used. A query that groups binds it again there, because it reads a row of
// the input in WHERE, in GROUP BY and inside an aggregate, and a group anywhere
// else. Inside its own expression the name is no alias.
func (b *binder) aliased(o output) (plan.Expr, error) {
	if b.agg == nil || o.written == nil {
		return o.expr, nil
	}
	if slices.Contains(b.aliasing, o.name) {
		return nil, nil
	}
	if i := b.groupOf(o.written); i >= 0 && !b.agg.above && hasUnnest(o.written) {
		// The group that an unnest makes, over a row: that unnest has bound it, and
		// another would open the list once more.
		return b.agg.groups[i], nil
	}
	// The expression of an alias stands outside the lambda that reads the alias,
	// and its names mean no parameter of it.
	lambdas := b.lambdas
	b.aliasing, b.lambdas = append(b.aliasing, o.name), nil
	x, err := b.operand(o.written)
	b.aliasing, b.lambdas = b.aliasing[:len(b.aliasing)-1], lambdas
	return x, err
}

// output returns the column of the result that `x` or `alias.x` in ORDER BY
// means, or nil if there is none. One with the same spelling goes first, and an
// alias goes before the column of the input whose name it has.
//
// A column that the result has twice under its own name is none of them. DuckDB
// then reads the name as the select list does (OrderBinder in
// src/planner/expression_binder/order_binder.cpp takes such a column only if it
// is the only one), so `alias.x` is the field x of a column called alias, or an
// error.
func (b *binder) output(path []ast.Ident) (plan.Expr, error) {
	name, ok := aliasName(path)
	if !ok {
		return nil, nil
	}
	for _, isAlias := range [...]bool{true, false} {
		for _, o := range slices.Backward(b.outputs) {
			if o.isAlias != isAlias || o.name != name.Name {
				continue
			}
			if !isAlias && b.twice(o.name) {
				if len(path) == 1 {
					return nil, nil
				}
				// An alias in another case is left, as in DuckDB.
				return b.alias(name)
			}
			return o.expr, nil
		}
	}
	var alias plan.Expr
	var several []string
	for _, o := range b.outputs {
		if !value.EqualName(o.name, name.Name) {
			continue
		}
		if !slices.Contains(several, o.name) {
			several = append(several, o.name)
		}
		if o.isAlias {
			alias = o.expr
		}
	}
	switch {
	case len(several) > 1:
		return nil, ambiguous(name, "columns of the result", several)
	case alias != nil:
		return alias, nil
	case len(several) == 1 && !b.twice(several[0]):
		// It is a column of the input, and that may have one with this very
		// spelling that is not in the result. A query that groups reads it from a
		// row of the plan.Aggregate, as operand does.
		x, err := b.single(name)
		if err != nil || b.agg == nil || !b.agg.above {
			return x, err
		}
		return b.lifted(x, path[0].Span.Cover(name.Span))
	}
	return nil, nil
}

// twice reports whether the result has the column of the input called name more
// than once under that name.
func (b *binder) twice(name string) bool {
	n := 0
	for _, o := range b.outputs {
		if !o.isAlias && o.name == name {
			n++
		}
	}
	return n > 1
}

// field binds `x.name`, which is at span.
func (b *binder) field(x plan.Expr, name ast.Ident, span diag.Span) (plan.Expr, error) {
	t, parent := x.Type(), textOf(b.sql, x.Pos())
	if keyless(t) {
		// No row has a value here, so nothing says what it would be (D-009).
		if readInEachRow(x) {
			// The field is NULL in every row, and reads x in each, as DuckDB does.
			f := &plan.Field{Span: span, X: x, Name: name.Name, Index: -1, Typ: value.NullIn(t)}
			if b.spelled == nil {
				b.spelled = map[*plan.Field]ast.Ident{}
			}
			b.spelled[f] = name
			return f, nil
		}
		c := null(span, value.NullIn(t))
		if b.nullFields == nil {
			b.nullFields = map[*plan.Const]nullField{}
		}
		b.nullFields[c] = nullField{x: x, name: name}
		return c, nil
	}
	switch t.Kind {
	case value.KindStruct, value.KindJSON:
		names := fieldNames(t.Fields)
		at, several := find(names, name.Name)
		var f *plan.Field
		switch {
		case len(several) > 0:
			return nil, ambiguous(name, "keys of "+parent, several)
		case t.Kind == value.KindStruct && at >= 0:
			f = &plan.Field{Span: span, X: x, Name: names[at], Index: at, Typ: t.Fields[at].Type}
		case at >= 0:
			f = &plan.Field{Span: span, X: x, Name: names[at], Index: -1, Typ: t.Fields[at].Type}
		case t.Kind == value.KindJSON:
			f = &plan.Field{Span: span, X: x, Name: name.Name, Index: -1, Typ: value.JSONType}
		}
		if f != nil {
			if b.spelled == nil {
				b.spelled = map[*plan.Field]ast.Ident{}
			}
			b.spelled[f] = name
			return f, nil
		}
		return nil, diag.Errorf(diag.ColumnNotFound, "no object in %s has the key %q%s", parent, name.Name, keysText("Its keys are", "Its only key is", names)).
			At(name.Span).
			WithCandidates(similar(names, lower(name.Name))...)
	case value.KindList:
		return nil, diag.Errorf(diag.TypeMismatch, "%s is a list, and a list has no fields: %s[1] is its first element", parent, parent).At(name.Span)
	}
	return nil, diag.Errorf(diag.TypeMismatch, "%s is %s, and only an object has fields: write %s by itself", parent, a(t), parent).At(name.Span)
}

func null(span diag.Span, t value.Type) *plan.Const {
	return &plan.Const{Span: span, Value: value.Null, Typ: t}
}

// keyless reports whether a value of the type t has no key for a name after a
// dot to find: what quern has as a NULL, and an object that has no key in any
// row (value.Type.NoKeys). A field of either is NULL in every row (D-009 in
// docs/duckdb-differences.md).
func keyless(t value.Type) bool {
	return t.Kind == value.KindNull || t.NoKeys()
}

// noKeys says in a message that x, as the query writes it, is an object that
// has no key in any row (value.Type.NoKeys), and so nothing for an example to
// name.
func noKeys(x string) string {
	return "no object in " + x + " has a key in this input"
}

// capital returns text with its first letter in upper case, to begin a sentence.
func capital(text string) string {
	return strings.ToUpper(text[:1]) + text[1:]
}

// readInEachRow reports whether DuckDB 2.0.1 reads a place in x, a value in
// which quern has nothing to find (keyless, or a NULL in the place of a list), in
// each row: a field of it, or an element.
//
// It does not where x is a "NULL" to DuckDB too (value.Type.NullInDuckDB), as a
// column that is null in every row is. A place in such a value is a NULL before
// DuckDB reads a row, and a condition on it goes everywhere, also below a LIMIT
// (measured). The plan then has it as a constant, and so it has a place in a
// NULL that is a constant already.
//
// It does where x is anything else, which is an object without a key in any
// row, an element of a list that has none in any row, or a place in either:
// DuckDB has x as a JSON, looks the place up in each row, and converts what it
// finds, so a condition on it stays above a select list (measured, D-009). The
// plan then has the place as a Field or an Element of x, which is NULL in every
// row: what reads it reads x, and wanted.go and unread.go see that as they see
// any other value of a row.
func readInEachRow(x plan.Expr) bool {
	_, constant := x.(*plan.Const)
	return !constant && !x.Type().NullInDuckDB
}

// inNothing reports whether x is a place that the plan reads in each row
// (readInEachRow) and that no row has: a field or an element of an object
// without a key in any row, of what a list without an element holds, or of a
// place in either. It is NULL whatever the row holds.
func inNothing(x plan.Expr) bool {
	switch e := x.(type) {
	case *plan.Field:
		return keyless(e.X.Type())
	case *plan.Element:
		return e.X.Type().Kind == value.KindNull
	}
	return false
}

// element binds `x[i]`.
func (b *binder) element(x plan.Expr, e *ast.Index) (plan.Expr, error) {
	t, parent := x.Type(), textOf(b.sql, x.Pos())
	at := e.Index.Pos()
	elem := value.NullType
	switch t.Kind {
	case value.KindStruct, value.KindJSON, value.KindNull:
		if key, ok := e.Index.(*ast.Literal); ok && key.Kind == ast.LiteralString {
			bracket := strings.LastIndexByte(b.sql[:at.Offset], '[')
			if key.Text == "" {
				return nil, cannot(at, "read the empty key of "+parent+" as a field", "no name in SQL can be empty. json_extract_string("+parent+", '$.\"\"') reads it as a text")
			}
			err := cannot(at, "read a key in brackets", "write it after a dot, as in meta.owner")
			return nil, err.WithHint(b.sql[:bracket] + "." + keyword.Quote(key.Text) + b.sql[e.Span.End():])
		}
		if t.Kind == value.KindStruct {
			key := "name"
			if len(t.Fields) > 0 {
				key = written(t.Fields[0].Name)
			}
			return nil, diag.Errorf(diag.TypeMismatch, "%s is an object, and only a list has a position [n]: a key of the object is after a dot, as in %s.%s", parent, parent, key).At(at)
		}
		if t.Kind == value.KindJSON {
			if elem = value.JSONType; t.Elem != nil {
				elem = *t.Elem
			}
		}
	case value.KindList:
		elem = *t.Elem
	case value.KindVarchar:
		elem = value.VarcharType
	default:
		return nil, diag.Errorf(diag.TypeMismatch, "%s is %s, and only a list has a position [n]: write %s by itself", parent, a(t), parent).At(at)
	}
	index, ok := constant(e.Index)
	if !ok {
		return nil, cannot(at, "calculate the position of an element", "write a number, as in tags[1]")
	}
	switch index.Typ.Kind {
	case value.KindNull, value.KindInteger, value.KindBigInt, value.KindVarchar:
	default:
		return nil, diag.Errorf(diag.TypeMismatch, "%s is no position in a list: [n] takes a whole number, and the first element is [1]", textOf(b.sql, at)).At(at)
	}
	n, err := toBigInt(index)
	switch {
	case err != nil:
		if de, ok := errors.AsType[*diag.Error](err); ok && de.Kind == diag.Conversion {
			de.Message = textOf(b.sql, at) + " is no position in a list: [n] takes a whole number, and the first element is [1]"
		}
		return nil, err
	case n.IsNull() && t.Kind == value.KindList:
		// A "NULL" in DuckDB too, where the type is that of the element for a text
		// and for a value of a column that mixes types.
		return null(e.Span, value.Type{NullInDuckDB: true}), nil
	case n.IsNull() || t.Kind == value.KindNull && n.Int64() != 0 && !readInEachRow(x):
		return null(e.Span, elem), nil
	case n.Int64() == 0:
		part, whole := "element", "list"
		if t.Kind == value.KindVarchar {
			part, whole = "character", "text"
		}
		return nil, diag.Errorf(diag.ZeroIndex, "%s[0] is no %s: a %s starts at [1], and [-1] is the last %s", parent, part, whole, part).
			At(at).
			WithHint(rewrite(b.sql, at, "1"))
	}
	return &plan.Element{Span: e.Span, X: x, Index: &plan.Const{Span: at, Value: n, Typ: value.BigIntType}, Typ: elem}, nil
}

// slice binds `x[a:b]`. A bound is a whole number that the query writes, or
// NULL, as the position of an element is.
func (b *binder) slice(x plan.Expr, e *ast.Slice) (plan.Expr, error) {
	t, parent := x.Type(), textOf(b.sql, x.Pos())
	switch t.Kind {
	case value.KindList, value.KindVarchar, value.KindNull:
	case value.KindJSON:
		// DuckDB takes a part of the JSON text of each value.
		return nil, diag.Errorf(diag.TypeMismatch, "[a:b] is a part of a list or of a text, and %s is a list in some rows and another value in others: jq takes a part of such a value", parent).At(x.Pos())
	case value.KindStruct:
		return nil, diag.Errorf(diag.TypeMismatch, "%s is an object, and only a list or a text has a part [a:b]: a key of the object is after a dot", parent).At(x.Pos())
	default:
		return nil, diag.Errorf(diag.TypeMismatch, "%s is %s, and only a list or a text has a part [a:b]: write %s by itself", parent, a(t), parent).At(x.Pos())
	}
	out := &plan.Slice{Span: e.Span, X: x, Typ: t}
	for _, bound := range [...]struct {
		to *plan.Expr
		e  ast.Expr
	}{{&out.Begin, e.Begin}, {&out.End, e.End}} {
		if bound.e == nil {
			continue
		}
		at := bound.e.Pos()
		c, ok := constant(bound.e)
		if !ok {
			return nil, cannot(at, "calculate a bound of a slice", "write a number, as in tags[2:3]")
		}
		switch c.Typ.Kind {
		case value.KindNull, value.KindInteger, value.KindBigInt, value.KindVarchar:
		default:
			// DuckDB rounds it to a whole number.
			return nil, cannot(at, "read a bound of a slice that is no whole number", "write a whole number, as in tags[2:3]")
		}
		n, err := toBigInt(c)
		if err != nil {
			if de, ok := errors.AsType[*diag.Error](err); ok && de.Kind == diag.Conversion {
				de.Message = textOf(b.sql, at) + " is no bound of a slice: [a:b] takes whole numbers, and the first element is 1"
			}
			return nil, err
		}
		*bound.to = &plan.Const{Span: at, Value: n, Typ: value.BigIntType}
	}
	return out, nil
}

// names are the names of all columns of the input.
func (b *binder) names() []string {
	if b.src.Names != nil {
		return b.src.Names
	}
	return fieldNames(b.src.Columns)
}

func (b *binder) unknownColumn(name ast.Ident) error {
	if b.outer != nil {
		return errOuter
	}
	return b.missing(name)
}

// unknownParent is the error for a path whose first name is neither a column nor
// the table.
func (b *binder) unknownParent(path []ast.Ident) error {
	if b.outer != nil {
		return errOuter
	}
	for _, table := range b.hidden {
		if table.starts(path) {
			at := path[0].Span.Cover(path[len(table)-1].Span)
			return diag.Errorf(diag.TableNotFound, "table %q not found: this query calls it %s", strings.Join(table, "."), b.from).
				At(at).
				WithCandidates(b.table).
				WithHint(rewrite(b.sql, at, b.from))
		}
	}
	if len(path) > 1 && len(b.places(path[0].Name)) == 0 {
		// `t.id` without a t in FROM.
		if at, _ := find(b.names(), path[1].Name); at >= 0 {
			return diag.Errorf(diag.ColumnNotFound, "%q is neither a column nor the table: this query calls it %s", path[0].Name, b.from).
				At(path[0].Span).
				WithCandidates(b.from).
				WithHint(rewrite(b.sql, path[0].Span, b.from))
		}
	}
	return b.missing(path[0])
}
