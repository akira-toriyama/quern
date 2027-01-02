package bind

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// grouping is what the binder keeps for a query that groups its rows: one with
// GROUP BY or HAVING, or with an aggregate in the select list or in ORDER BY.
//
// Such a query is computed in two steps. WHERE, the entries of GROUP BY and what
// is inside an aggregate read a row of the input. The select list, HAVING and
// ORDER BY read a row of the plan.Aggregate: the values that the query groups by,
// and then the results of the aggregates. above says which of the two the
// expression being bound reads.
//
// An expression of the second step is what the query groups by if it is written
// as an entry of GROUP BY is, as in DuckDB, which compares the two before it
// looks up a name: lower(lane) is the group of `group by LOWER(stdin.lane)`, and
// lane = 'a' is not that of `group by 'a' = lane`. A column that is not such an
// expression, and is in none, has no value for a group, which is an error.
type grouping struct {
	// written are the entries of GROUP BY as the query has them, and groups are
	// the same over a row of the input. A group that `*`, GROUP BY ALL or a name
	// of HAVING made has no written form.
	written []ast.Expr
	groups  []plan.Expr
	names   []string
	// calls are the aggregates, and aggregates the same as the query has them.
	calls      []plan.AggCall
	aggregates []*ast.Call
	// refs are the columns that stand for the calls. Their Index counts the calls
	// until every group is known (finish).
	refs []*plan.Column
	// made are the columns that read a row of the plan.Aggregate, and fields
	// those of them that stand for a field of a row of the input. DuckDB names
	// such a column as the query writes the field, and finds it by no name.
	made, fields map[*plan.Column]bool
	above        bool
	// all is GROUP BY ALL, which groups by the items of the select list that have
	// no aggregate. mixes says that the item being bound has one: DuckDB then
	// takes no column beside it.
	all, mixes bool
	// having says that HAVING is being bound, where a name is an alias before it
	// is a column that the query does not group by.
	having bool
	// sawCall and sawGroup say what the side of HAVING being bound reads.
	sawCall, sawGroup bool
	// stray is the error for the first column that has no value for a group
	// (strayed), or nil.
	stray *diag.Error
}

// children returns the expressions that e is made of.
func children(e ast.Expr) []ast.Expr {
	switch e := e.(type) {
	case *ast.Field:
		return []ast.Expr{e.X}
	case *ast.Index:
		return []ast.Expr{e.X, e.Index}
	case *ast.Slice:
		out := []ast.Expr{e.X}
		for _, bound := range []ast.Expr{e.Begin, e.End} {
			if bound != nil {
				out = append(out, bound)
			}
		}
		return out
	case *ast.Unary:
		return []ast.Expr{e.X}
	case *ast.Binary:
		return []ast.Expr{e.Left, e.Right}
	case *ast.IsNull:
		return []ast.Expr{e.X}
	case *ast.IsBool:
		return []ast.Expr{e.X}
	case *ast.In:
		return append([]ast.Expr{e.X}, e.List...)
	case *ast.InText:
		return []ast.Expr{e.X}
	case *ast.InList:
		return []ast.Expr{e.X, e.List}
	case *ast.EqualsAny:
		return []ast.Expr{e.X, e.List}
	case *ast.Like:
		if e.Escape == nil {
			return []ast.Expr{e.X, e.Pattern}
		}
		return []ast.Expr{e.X, e.Pattern, e.Escape}
	case *ast.Cast:
		return []ast.Expr{e.X}
	case *ast.Lambda:
		return []ast.Expr{e.Body}
	case *ast.Comprehension:
		if e.If == nil {
			return []ast.Expr{e.Result, e.List}
		}
		return []ast.Expr{e.Result, e.List, e.If}
	case *ast.Call:
		out := slices.Clone(e.Args)
		for _, o := range e.OrderBy {
			out = append(out, o.Expr)
		}
		if e.Filter != nil {
			out = append(out, e.Filter)
		}
		return out
	}
	return nil
}

// isAggregate reports whether e calls an aggregate.
func (b *binder) isAggregate(e ast.Expr) bool {
	call, ok := e.(*ast.Call)
	if !ok {
		return false
	}
	f, ok := b.funcs.Lookup(call.Name.Name)
	return ok && b.funcs.Aggregate(f)
}

// hasAggregate reports whether e has an aggregate in it, or behind an alias that
// an earlier item of the select list gave.
func (b *binder) hasAggregate(e ast.Expr) bool {
	if b.isAggregate(e) {
		return true
	}
	if ref, ok := e.(*ast.ColumnRef); ok && len(ref.Path) == 1 && !b.src.Open {
		if found, _ := b.isNamed(ref.Path[0].Name); found {
			return false
		}
		for _, o := range slices.Backward(b.outputs) {
			if o.isAlias && o.written != nil && value.EqualName(o.name, ref.Path[0].Name) {
				return b.hasAggregate(o.written)
			}
		}
		return false
	}
	return slices.ContainsFunc(children(e), b.hasAggregate)
}

// settledBy reports that x has one value for each value of the arguments args,
// as DuckDB 2.0.1 asks of what a DISTINCT aggregate sorts by
// (IsFunctionallyDependent): x is one of them, reads no column, or is made of
// parts that each are settled by them, as unicode(s) is by s. quern has no
// function whose value changes from call to call, which DuckDB also refuses.
func (b *binder) settledBy(x ast.Expr, args []ast.Expr) bool {
	return b.settledWithin(x, args, nil)
}

// settledWithin is settledBy inside lambdas and list comprehensions whose names
// are params. Such a name reads the element, and no column: DuckDB counts only
// the list and the columns that the lambda reads as its parts, and sorts
// list(distinct tags order by [upper(x) for x in tags]). A field is a part made
// of what it is a field of, as struct_extract(meta, 'owner') is to DuckDB, which
// sorts list(distinct meta order by meta.owner).
func (b *binder) settledWithin(x ast.Expr, args []ast.Expr, params []ast.Ident) bool {
	if !readsColumn(x) || slices.ContainsFunc(args, func(arg ast.Expr) bool { return b.same(x, arg) }) {
		return true
	}
	kids := children(x)
	switch x := x.(type) {
	case *ast.ColumnRef:
		if slices.ContainsFunc(params, func(p ast.Ident) bool { return value.EqualName(p.Name, x.Path[0].Name) }) {
			return true
		}
		if len(x.Path) > 1 {
			kids = []ast.Expr{&ast.ColumnRef{Span: x.Span, Path: x.Path[:len(x.Path)-1]}}
		}
	case *ast.Lambda:
		params = append(slices.Clip(params), x.Params...)
	case *ast.Comprehension:
		inner := append(slices.Clip(params), x.Params...)
		return b.settledWithin(x.List, args, params) && b.settledWithin(x.Result, args, inner) &&
			(x.If == nil || b.settledWithin(x.If, args, inner))
	}
	return len(kids) > 0 && !slices.ContainsFunc(kids, func(kid ast.Expr) bool { return !b.settledWithin(kid, args, params) })
}

// readsColumn reports whether e has a name in it.
func readsColumn(e ast.Expr) bool {
	if _, ok := e.(*ast.ColumnRef); ok {
		return true
	}
	return slices.ContainsFunc(children(e), readsColumn)
}

// readsInput reports whether e reads a column of the input, also behind the alias
// of one of before, the items of the select list in front of it. An alias stands
// for its expression there (aliased), so GROUP BY ALL does not group by an item
// that reads only the alias of a constant, as k = 1 in `select 1 as k, k = 1 as
// j`, which DuckDB binds to no column. A name that is neither is an error later.
func (b *binder) readsInput(e ast.Expr, before []ast.SelectItem) bool {
	ref, ok := e.(*ast.ColumnRef)
	if !ok {
		return slices.ContainsFunc(children(e), func(kid ast.Expr) bool { return b.readsInput(kid, before) })
	}
	if len(ref.Path) != 1 || b.src.Open {
		return true
	}
	name := ref.Path[0].Name
	if found, several := b.isNamed(name); found || several {
		return true
	}
	if i := lastWithAlias(before, name); i >= 0 {
		return b.readsInput(before[i].Expr, before[:i])
	}
	return true
}

// groups reports whether q groups its rows.
//
// GROUP BY ALL groups by the items of the select list that read a column and
// have no aggregate. With none, and with no aggregate and no HAVING, DuckDB makes
// no group, and `select 1 as k from stdin group by all` has a row for each row of
// the input (Binder::BindSelectNode in
// src/planner/binder/query_node/bind_select_node.cpp of DuckDB 2.0.1).
func (b *binder) groups(q *ast.Query) bool {
	if len(q.GroupBy) > 0 || q.Having != nil {
		return true
	}
	for i, item := range q.Select {
		if _, star := item.Expr.(*ast.Star); star {
			if q.GroupByAll {
				return true
			}
			continue
		}
		if b.hasAggregate(item.Expr) || q.GroupByAll && b.readsInput(item.Expr, q.Select[:i]) {
			return true
		}
	}
	return slices.ContainsFunc(q.OrderBy, func(o ast.OrderItem) bool { return b.hasAggregate(o.Expr) })
}

// perRow binds, with bind, what reads a row of the input in a query that may
// group: WHERE, an entry of GROUP BY, or what is inside an aggregate. within
// names it for the error of an aggregate that stands there.
func (b *binder) perRow(within string, bind func() error) error {
	was := b.within
	b.within = within
	var above bool
	if b.agg != nil {
		above, b.agg.above = b.agg.above, false
	}
	err := bind()
	b.within = was
	if b.agg != nil {
		b.agg.above = above
	}
	return err
}

// groupBy binds the entries of GROUP BY.
func (b *binder) groupBy(q *ast.Query) error {
	for _, entry := range q.GroupBy {
		written, err := b.groupEntry(q, entry)
		if err != nil {
			return err
		}
		if err := b.addGroup(written); err != nil {
			return err
		}
	}
	return nil
}

// addGroup makes written, which reads a row of the input, a group, unless it is
// one already.
func (b *binder) addGroup(written ast.Expr) error {
	g := b.agg
	return b.perRow("GROUP BY", func() error {
		x, err := b.expr(written)
		if err != nil {
			return err
		}
		if b.placeOf(x) < 0 && !slices.ContainsFunc(g.written, func(w ast.Expr) bool { return w != nil && b.same(written, w) }) {
			g.add(written, x, label(b.sql, written))
		}
		return nil
	})
}

// groupEntry returns what an entry of GROUP BY groups by: the item of the select
// list that a number counts to, the item that has the entry as its alias if no
// column has that name, and else the entry itself.
//
// A number is what it is in ORDER BY (sortKey): a whole number with its signs,
// as -1, - 1 and -(-1), that fits a BIGINT. DuckDB folds the signs into the
// constant and counts the items with what fits an int64 (ReplaceSelectRef in
// src/planner/expression_binder/group_binder.cpp of DuckDB 2.0.1). 1.5 and
// 99999999999999999999 are constants, by which every row is in one group.
func (b *binder) groupEntry(q *ast.Query, entry ast.Expr) (ast.Expr, error) {
	if n, _ := number(entry); n != nil {
		c, ok := constant(entry)
		if !ok || c.Typ.Kind != value.KindInteger && c.Typ.Kind != value.KindBigInt {
			return entry, nil
		}
		return b.groupItem(q, c)
	}
	ref, ok := entry.(*ast.ColumnRef)
	if !ok || len(ref.Path) != 1 || b.src.Open {
		return entry, nil
	}
	name := ref.Path[0].Name
	if found, several := b.isNamed(name); found || several {
		return entry, nil
	}
	if i := lastWithAlias(q.Select, name); i >= 0 {
		return q.Select[i].Expr, nil
	}
	return entry, nil
}

// groupItem returns the item of the select list that the number c of GROUP BY
// counts to. A number below 1 names no item, also beside a *, which quern cannot
// count.
func (b *binder) groupItem(q *ast.Query, c *plan.Const) (ast.Expr, error) {
	n := c.Value.Int64()
	star := slices.ContainsFunc(q.Select, func(item ast.SelectItem) bool {
		_, is := item.Expr.(*ast.Star)
		return is
	})
	switch {
	case n < 1 && star:
		return nil, diag.Errorf(diag.ColumnNotFound, "GROUP BY %d names no item of the select list, whose items are counted from 1%s", n, fromTheEnd(n)).At(c.Span)
	case star:
		return nil, cannot(c.Span, "count the columns of a * for GROUP BY "+textOf(b.sql, c.Span), "name what to group by")
	case n < 1 || n > int64(len(q.Select)):
		err := diag.Errorf(diag.ColumnNotFound, "GROUP BY %d names no item of the select list, which has %d, counted from 1%s", n, len(q.Select), fromTheEnd(n)).At(c.Span)
		// Only an item without an aggregate can be a group.
		if i := meant(n, len(q.Select)); i > 0 && !b.hasAggregate(q.Select[i-1].Expr) {
			err = err.WithHint(rewrite(b.sql, c.Span, strconv.Itoa(i)))
		}
		return nil, err
	}
	return q.Select[n-1].Expr, nil
}

// fromTheEnd ends the message of a number in GROUP BY or ORDER BY that names no
// item: a negative one does not count from the end, as [-1] does in a list.
func fromTheEnd(n int64) string {
	if n < 0 {
		return " and not from the end"
	}
	return ""
}

// meant is the number of the item that a number n of GROUP BY or ORDER BY names
// if it counts as a position in a list: -1 the last of count items, as [-1] is
// the last element, and 0 the first, as a list starts at [1]. It is 0 where n
// names none that way either.
func meant(n int64, count int) int {
	switch {
	case n == 0 && count > 0:
		return 1
	case n < 0 && n >= -int64(count):
		return count + 1 + int(n)
	}
	return 0
}

// lastWithAlias returns the index of the last of items that has the alias name,
// in the same case first, or -1.
func lastWithAlias(items []ast.SelectItem, name string) int {
	for _, is := range [...]func(alias string) bool{
		func(alias string) bool { return alias == name },
		func(alias string) bool { return value.EqualName(alias, name) },
	} {
		for i, item := range slices.Backward(items) {
			if _, star := item.Expr.(*ast.Star); !star && item.Alias != nil && is(item.Alias.Name) {
				return i
			}
		}
	}
	return -1
}

// add makes x a group and returns its index.
func (g *grouping) add(written ast.Expr, x plan.Expr, name string) int {
	g.written, g.groups, g.names = append(g.written, written), append(g.groups, x), append(g.names, name)
	return len(g.groups) - 1
}

// placeOf returns the index of the group that is the column or the field x of a
// row of the input, or -1.
func (b *binder) placeOf(x plan.Expr) int {
	return slices.IndexFunc(b.agg.groups, func(group plan.Expr) bool { return b.samePlace(x, group) })
}

// samePlace reports whether x and y are the same column of a row of the input,
// or the same field in it. DuckDB compares the names of the fields as the query
// writes them, and the names of the columns in any case: t.owner is the group of
// `group by T.owner`, and t.OWNER is not, also where both read the key owner.
// DuckDB makes the two struct_extract(t, 'owner') and struct_extract(t,
// 'OWNER'), and compares the texts. A field of what is null in every row, and one
// of an object that has no key in any row, has no key to find, and is compared
// the same way.
func (b *binder) samePlace(x, y plan.Expr) bool {
	return b.matchPlace(x, y, func(a, c string) bool { return a == c })
}

// matchPlace is samePlace with is to compare the names of two fields as the query
// writes them. Two fields of an object also read the same key: m.K and m.k of
// the keys k and K are two, also where m holds values of several types.
func (b *binder) matchPlace(x, y plan.Expr, is func(a, c string) bool) bool {
	nx, of, _ := b.fieldOf(x)
	ny, alsoOf, _ := b.fieldOf(y)
	switch x := x.(type) {
	case *plan.Column:
		y, ok := y.(*plan.Column)
		return ok && x.Index == y.Index
	case *plan.Call:
		// The input is one table, so two whole rows are the same one.
		return isRow(x) && isRow(y)
	case *plan.Field:
		y, ok := y.(*plan.Field)
		if !ok || x.Index != y.Index {
			return false
		}
		// A field of a NULL, or of an object without a key in any row, has no key,
		// and its name is the one that the query writes, which is compares.
		null := keyless(x.X.Type()) && keyless(y.X.Type())
		return (null || x.Name == y.Name) && is(nx.Name, ny.Name) && b.matchPlace(of, alsoOf, is)
	case *plan.Const:
		_, ok := y.(*plan.Const)
		return ok && of != nil && alsoOf != nil && is(nx.Name, ny.Name) && b.matchPlace(of, alsoOf, is)
	}
	return false
}

// fieldOf returns the name of the field x as the query writes it, and what x is
// a field of: an object, or what is null in every row. of is nil if x is no
// field. A field that `*` made has the name of the key, and written is false:
// the query has no name for it.
func (b *binder) fieldOf(x plan.Expr) (name ast.Ident, of plan.Expr, written bool) {
	switch x := x.(type) {
	case *plan.Field:
		if name, ok := b.spelled[x]; ok {
			return name, x.X, true
		}
		return ast.Ident{Name: x.Name}, x.X, false
	case *plan.Const:
		if f, ok := b.nullFields[x]; ok {
			return f.name, f.x, true
		}
	}
	return ast.Ident{}, nil, false
}

// isPlace reports whether x is a column of a row of the input, or a field in it,
// also one of what is null in every row. A field of anything else, as of the
// element of a lambda, is no place: a field of an object there is a value of
// the element, and one of what is null there is a NULL like any other.
func (b *binder) isPlace(x plan.Expr) bool {
	parts, _ := b.partsOf(x)
	_, column := parts[len(parts)-1].(*plan.Column)
	return column
}

// partsOf returns x and what it is a field of, down to what is no field: the
// NULLs of fields of what is null in every row first, nulls of them, and then
// the fields of an object.
func (b *binder) partsOf(x plan.Expr) (parts []plan.Expr, nulls int) {
	parts = []plan.Expr{x}
	for {
		part := parts[len(parts)-1]
		_, of, _ := b.fieldOf(part)
		if of == nil {
			return parts, nulls
		}
		if _, null := part.(*plan.Const); null {
			nulls++
		}
		parts = append(parts, of)
	}
}

// A respelling is the query with a field written as a group of the query that
// differs from it only in case.
type respelling struct {
	sql string
	// was and is are the field as the query writes it, and as the group does.
	was, is string
}

// respelled returns the respelling of the longest of parts, x and what it is a
// field of, that is a group in another case, or nil if there is none. A field
// that `*` made has no name in the query to write in another case.
func (b *binder) respelled(parts []plan.Expr) *respelling {
	for _, part := range parts {
		for _, group := range b.agg.groups {
			if !b.matchPlace(part, group, value.EqualName) {
				continue
			}
			// The names from the last on, so that a change leaves the place of
			// the ones before it as it is.
			sql, at := b.sql, part.Pos()
			for x, y := part, group; ; {
				nx, of, written := b.fieldOf(x)
				ny, alsoOf, _ := b.fieldOf(y)
				if of == nil {
					break
				}
				if nx.Name != ny.Name {
					if !written {
						return nil
					}
					text := afterDot(ny.Name)
					sql = rewrite(sql, nx.Span, text)
					at.Length += len(text) - nx.Span.Length
				}
				x, y = of, alsoOf
			}
			return &respelling{sql: sql, was: textOf(b.sql, part.Pos()), is: textOf(sql, at)}
		}
	}
	return nil
}

// ref returns a column that reads group i of a row of the plan.Aggregate.
func (g *grouping) ref(i int, span diag.Span, name string) *plan.Column {
	col := &plan.Column{Span: span, Index: i, Name: name, Typ: g.groups[i].Type()}
	g.made[col], g.sawGroup = true, true
	return col
}

// group returns the group that e is written as, as a column of a row of the
// plan.Aggregate, or nil.
func (b *binder) group(e ast.Expr) plan.Expr {
	if i := b.groupOf(e); i >= 0 {
		return b.agg.ref(i, e.Pos(), label(b.sql, e))
	}
	return nil
}

// groupOf returns the index of the group that e is written as, or -1. A name is
// not looked at here: lifted has the columns.
func (b *binder) groupOf(e ast.Expr) int {
	g := b.agg
	if _, ok := e.(*ast.ColumnRef); ok || g.all && g.mixes || b.mentionsParam(e) {
		return -1
	}
	return slices.IndexFunc(g.written, func(written ast.Expr) bool { return written != nil && b.same(e, written) })
}

// lifted returns x, a column of the input or a field in one, as an expression
// over a row of the plan.Aggregate: the group that it is, or a field of the group
// that it is in. at is where the query has it. Anything else is already such an
// expression: an alias, which is bound for the place where it is used.
//
// A field of what is null in every row is a NULL (field), and stays one. The
// query must still group by it or by a part of it, as by a field of an object,
// as DuckDB asks: `select count(*), size.owner from stdin group by id` is an
// error where size is null in every row, as size[1] is (D-009 and D-010 in
// docs/duckdb-differences.md).
func (b *binder) lifted(x plan.Expr, at diag.Span) (plan.Expr, error) {
	g := b.agg
	if isRow(x) {
		return b.liftedRow(x, at)
	}
	parts, nulls := b.partsOf(x)
	col, ok := parts[len(parts)-1].(*plan.Column)
	if !ok || g.made[col] {
		return x, nil
	}
	// The longest part that the query groups by: the whole of it first.
	found, depth := -1, 0
	looked := !g.all || !g.mixes
	if looked {
		for depth = range parts {
			if found = b.placeOf(parts[depth]); found >= 0 {
				break
			}
		}
	}
	switch {
	case found >= 0:
	case g.all && g.having:
		// DuckDB groups by a column that the HAVING of GROUP BY ALL names. A
		// field of what is null in every row, too: it has one group, and none
		// where no row is left to group, as in DuckDB.
		found, depth = g.add(nil, x, col.Name), 0
	default:
		err := b.ungrouped(col, at)
		if looked {
			if r := b.respelled(parts); r != nil {
				err.Message += fmt.Sprintf(". A field is the same as a group only in the same case: write %s as %s, which the query groups by", r.was, r.is)
				err = err.WithHint(r.sql)
			}
		}
		return g.strayed(x, err)
	}
	if nulls > 0 {
		return x, nil
	}
	fields := parts[:len(parts)-1]
	name := col.Name
	if depth < len(fields) {
		name = fields[depth].(*plan.Field).Name
	}
	ref := g.ref(found, at, name)
	if depth == 0 && len(fields) > 0 {
		g.fields[ref] = true
	}
	var out plan.Expr = ref
	for _, part := range slices.Backward(fields[:depth]) {
		field := *part.(*plan.Field)
		field.X = out
		out = &field
	}
	return out, nil
}

// strayed keeps err, the error for x, a column that has no value for a group, if
// no column before it had one, and returns x, with which the binder goes on. The
// query stops with the first such error after the rest of it is bound (bind), so
// that another mistake in it comes first.
func (g *grouping) strayed(x plan.Expr, err *diag.Error) (plan.Expr, error) {
	if g.stray == nil {
		g.stray = err
	}
	return x, nil
}

// ungrouped is the error for a column that has no value for a group.
//
// In the list of an unnest of the select list, neither of the usual ways out
// runs: GROUP BY would open the list after the query groups, and any_value out
// of an aggregate (unnestCall). The message then offers only what does.
func (b *binder) ungrouped(col *plan.Column, at diag.Span) *diag.Error {
	g := b.agg
	name := written(col.Name)
	switch {
	case g.all && g.mixes:
		return diag.Errorf(diag.SQLSyntax, "GROUP BY ALL groups by the items of the select list that have no aggregate, and this one has %s beside an aggregate: write %s as an item of its own", name, name).At(at)
	case g.all:
		return diag.Errorf(diag.SQLSyntax, "GROUP BY ALL groups by the items of the select list, and %s is not one of them, so it has no single value for a group: add it to the select list, or take one of its values with any_value(%s)", name, name).At(at)
	case b.opening > 0:
		what := "the query does not group by " + name + ", so it has no single value for a group"
		if len(g.groups) == 0 {
			what = "the query makes one row out of all, with an aggregate, and " + name + " has no single value for it"
		}
		return diag.Errorf(diag.SQLSyntax, "%s. An unnest opens it, and quern cannot open a list after the query groups, or one that any_value(%s) makes: group by the unnest, as in select unnest(tags) as tag, count(*) from %s group by tag, or open the list in FROM, as in from %s, unnest(tags) as t(tag), and group by tag",
			what, name, b.tableText(), b.tableText()).At(at)
	case len(g.groups) == 0:
		return diag.Errorf(diag.SQLSyntax, "the query makes one row out of all, with an aggregate, and %s has no single value for it: take one of its values with any_value(%s), or add GROUP BY %s for a row for each of them", name, name, name).At(at)
	}
	return diag.Errorf(diag.SQLSyntax, "the query does not group by %s, so it has no single value for a group: add it to GROUP BY, or take one of its values with any_value(%s)", name, name).At(at)
}

// starGroups makes the items that a `*` gave, and the columns of the result that
// came with them from outputs[from:], read a row of the plan.Aggregate.
func (b *binder) starGroups(items []plan.Item, from int) ([]plan.Item, error) {
	g := b.agg
	named := b.outputs[from:]
	for i := range items {
		if g.all && b.placeOf(items[i].Expr) < 0 {
			g.add(nil, items[i].Expr, items[i].Name)
		}
		x, err := b.lifted(items[i].Expr, items[i].Expr.Pos())
		if err != nil {
			return nil, err
		}
		items[i].Expr = x
		if len(named) == len(items) {
			named[i].expr = x
		}
	}
	return items, nil
}

// aggregate binds a call of an aggregate, and returns the column of a row of the
// plan.Aggregate that has its result.
func (b *binder) aggregate(e *ast.Call, f *fn.Func) (plan.Expr, error) {
	g := b.agg
	if g == nil || !g.above {
		return nil, b.misplaced(e, f)
	}
	g.sawCall = true
	at := slices.IndexFunc(g.aggregates, func(other *ast.Call) bool { return b.same(e, other) })
	if at < 0 {
		own, outer := b.ownRefs, b.outerRefs
		call, err := b.aggCall(e, f)
		if err == nil {
			err = b.readsOuterAlone(e, own, outer)
		}
		if err != nil {
			return nil, err
		}
		g.calls, g.aggregates = append(g.calls, *call), append(g.aggregates, e)
		at = len(g.calls) - 1
	}
	col := &plan.Column{Span: e.Span, Index: at, Name: label(b.sql, e), Typ: g.calls[at].Impl.Result}
	g.refs, g.made[col] = append(g.refs, col), true
	return col, nil
}

func (b *binder) aggCall(e *ast.Call, f *fn.Func) (*plan.AggCall, error) {
	g := b.agg
	if e.Star && f.Name != "count" {
		return nil, starOutsideCount(e, f)
	}
	if f.Name == "string_agg" && len(e.Args) == 2 && readsColumn(e.Args[1]) {
		// DuckDB takes one separator for the query, and says so before it runs.
		return nil, diag.Errorf(diag.TypeMismatch, "string_agg takes one separator for all the rows, and %s has a value for each row: write the separator as a text in quotes, as in string_agg(%s, ', ')",
			textOf(b.sql, e.Args[1].Pos()), textOf(b.sql, e.Args[0].Pos())).At(e.Args[1].Pos())
	}
	call := &plan.AggCall{Span: e.Span, Func: f, Distinct: e.Distinct, Sorted: len(e.OrderBy) > 0}
	having := g.having
	g.having = false
	defer func() { g.having = having }()
	err := b.perRow("aggregate", func() (err error) {
		if call.Args, call.Impl, err = b.arguments(e, f); err != nil {
			return err
		}
		if call.Impl.Aggregate == nil {
			return diag.Errorf(diag.Internal, "%s is in the aggregate family and is bound to no aggregate", f.Name).At(e.Span)
		}
		for _, o := range e.OrderBy {
			if c, ok := constant(o.Expr); ok {
				if kind := c.Typ.Kind; kind != value.KindInteger && kind != value.KindBigInt {
					return diag.Errorf(diag.SQLSyntax, "ORDER BY %s does nothing: inside an aggregate it takes what to sort the rows of a group by, as in list(id order by due)", textOf(b.sql, c.Span)).At(c.Span)
				}
				continue // DuckDB sorts by the number itself, which changes nothing
			}
			if e.Distinct && !slices.ContainsFunc(e.Args, func(arg ast.Expr) bool { return b.same(o.Expr, arg) }) {
				if !b.settledBy(o.Expr, e.Args) {
					// DuckDB 2.0.1: "In a DISTINCT aggregate, ORDER BY expressions
					// must appear in the argument list".
					return diag.Errorf(diag.SQLSyntax, "a DISTINCT aggregate cannot sort its values by a column outside its arguments, in DuckDB either: sort by an argument, or leave out DISTINCT").At(o.Expr.Pos())
				}
				return cannot(o.Expr.Pos(), "sort the values of a DISTINCT aggregate by anything but one of its arguments", "sort by an argument, or leave out DISTINCT")
			}
			x, err := b.expr(o.Expr)
			if err != nil {
				return err
			}
			call.OrderBy = append(call.OrderBy, plan.SortKey{Expr: x, Desc: o.Desc, NullsFirst: o.Nulls == ast.NullsFirst})
		}
		if call.Impl.Reversed != nil && len(e.OrderBy) > 0 {
			reversed(call)
		}
		return nil
	})
	if err != nil || e.Filter == nil {
		return call, err
	}
	err = b.perRow("FILTER", func() (err error) {
		call.Filter, err = b.condition(e.Filter)
		return err
	})
	return call, err
}

// reversed gives call the rows sorted the other way round, as its aggregate asks
// where ORDER BY is inside the call (fn.Impl.Reversed): each key in the other
// direction, with its NULLs at the other end. An ORDER BY of numbers alone, which
// leaves no key, asks it too.
func reversed(call *plan.AggCall) {
	impl := *call.Impl
	impl.Aggregate, impl.Reversed = impl.Reversed, nil
	call.Impl = &impl
	for i := range call.OrderBy {
		key := &call.OrderBy[i]
		key.Desc, key.NullsFirst = !key.Desc, !key.NullsFirst
	}
}

// misplaced is the error for an aggregate where a row of the input is read.
func (b *binder) misplaced(e *ast.Call, f *fn.Func) error {
	switch b.within {
	case "WHERE":
		return diag.Errorf(diag.SQLSyntax, "WHERE is tested for each row, before the rows are grouped, so it cannot hold an aggregate (%s): test the aggregate in HAVING", f.Name).At(e.Span)
	case "GROUP BY":
		return diag.Errorf(diag.SQLSyntax, "GROUP BY cannot group by an aggregate (%s), which is computed from the groups: group by a column or by an expression of a row", f.Name).At(e.Span)
	case "FILTER":
		return diag.Errorf(diag.SQLSyntax, "the FILTER of an aggregate is tested for each row, so it cannot hold an aggregate (%s): test a column there", f.Name).At(e.Span)
	case "aggregate":
		return diag.Errorf(diag.SQLSyntax, "an aggregate cannot hold another one (%s): quern has no subquery to compute the inner one first", f.Name).At(e.Span)
	}
	return diag.Errorf(diag.SQLSyntax, "an aggregate (%s) cannot stand here: it goes in the select list, HAVING or ORDER BY", f.Name).At(e.Span)
}

// notAggregate is the error for a call of a function that is no aggregate with
// what only an aggregate takes.
func (b *binder) notAggregate(e *ast.Call, f *fn.Func) error {
	what := "FILTER"
	switch {
	case e.Star:
		return starOutsideCount(e, f)
	case e.Distinct:
		what = "DISTINCT"
	case len(e.OrderBy) > 0:
		what = "ORDER BY"
	}
	return diag.Errorf(diag.SQLSyntax, "%s computes a value for each row, and only an aggregate, which computes one from many rows, takes %s: write the call without it", f.Name, what).At(e.Span)
}

// starOutsideCount is the error for a * as the arguments of a function that is
// not count.
func starOutsideCount(e *ast.Call, f *fn.Func) error {
	return diag.Errorf(diag.SQLSyntax, "%s takes values, and * is all the columns of a row: only count(*) takes it, to count the rows", f.Name).At(e.Span)
}

// having binds HAVING, in two parts. grouped are the sides of its ANDs that read
// what the query groups by and no aggregate, as conditions on a row of the
// input: DuckDB tests them before it groups, with the WHERE
// (src/optimizer/pushdown/pushdown_aggregate.cpp of DuckDB 2.0.1). rest are the
// other sides: those that are no comparison first, as they are written, and then
// the comparisons, as they are written. Either is nil if no side is of its kind.
//
// That order is close to the one in which DuckDB tests the sides, and not the
// same (FilterCombiner::GenerateFilters in src/optimizer/filter_combiner.cpp).
// DuckDB counts as a comparison only = and one with a constant on a side, and it
// tests the comparisons of one expression together, where the first of them is
// written. Where a side fails to convert in a group, the two can then stop at
// different queries: DuckDB alone at `count(*) > 2 and max(v)::int >
// min(v)::int`, and quern alone at `count(*) < 9000 and max(v)::int > 100 and
// count(*) > 2`. Neither gives another answer than the other when both answer.
//
// In a query that groups by an unnest of the select list, every side is tested
// on the groups: the Filter below the Aggregate has the rows of the input, from
// before the unnest made its rows.
//
// A HAVING that is written as a group is one side: DuckDB looks the whole of it
// up among the groups before its parts, as anywhere above the groups, and runs
// `group by a = 1 and b = 2 having a = 1 and b = 2`.
func (b *binder) having(cond ast.Expr) (grouped, rest plan.Expr, err error) {
	g := b.agg
	g.having = true
	defer func() { g.having = false }()
	sides := sidesOf(cond, ast.OpAnd)
	if b.groupOf(cond) >= 0 {
		sides = []ast.Expr{cond}
	}
	var first, last []plan.Expr
	for _, side := range sides {
		g.sawCall, g.sawGroup = false, false
		x, err := b.condition(side)
		if err != nil {
			return nil, nil, err
		}
		switch {
		case !g.sawCall && g.sawGroup && len(b.beside) == 0:
			if err := b.perRow("HAVING", func() (err error) {
				x, err = b.condition(side)
				return err
			}); err != nil {
				return nil, nil, err
			}
			grouped = allOf(grouped, x)
		case isComparison(side):
			last = append(last, x)
		default:
			first = append(first, x)
		}
	}
	for _, x := range append(first, last...) {
		rest = allOf(rest, x)
	}
	return grouped, rest, nil
}

// sidesOf returns the sides of the run of ANDs or ORs (op) at the top of e, in
// the order in which they are written. DuckDB makes a run of one of them one
// list of these sides, also where parentheses group them otherwise: `a or (b or
// c)` is the list a, b, c, and so is `(a or b) or c` (ConjunctionExpression in
// src/parser/expression/conjunction_expression.cpp of DuckDB 2.0.1).
func sidesOf(e ast.Expr, op ast.BinaryOp) []ast.Expr {
	var chain []ast.Expr
	for {
		link, ok := e.(*ast.Binary)
		if !ok || link.Op != op {
			break
		}
		chain, e = append(chain, link.Right), link.Left
	}
	sides := []ast.Expr{e}
	for _, right := range slices.Backward(chain) {
		sides = append(sides, sidesOf(right, op)...)
	}
	return sides
}

// isComparison reports whether a side of HAVING is one of the comparisons that
// quern tests after the other sides, with or without NOT. DuckDB tests most of
// them there (having).
func isComparison(e ast.Expr) bool {
	if not, ok := e.(*ast.Unary); ok && not.Op == ast.OpNot {
		e = not.X
	}
	bin, ok := e.(*ast.Binary)
	return ok && bin.Op >= ast.OpEq && bin.Op <= ast.OpGe
}

// allOf returns x AND y, or y if x is nil.
func allOf(x, y plan.Expr) plan.Expr {
	if x == nil {
		return y
	}
	return &plan.Logic{Span: x.Pos().Cover(y.Pos()), Op: plan.And, Left: x, Right: y}
}

// finish gives node its groups and calls, when all of the query is bound.
func (g *grouping) finish(node *plan.Aggregate) {
	node.Groups, node.Calls = g.groups, g.calls
	node.Names = slices.Clone(g.names)
	for i, col := range g.refs {
		node.Names = append(node.Names, col.Name)
		g.refs[i].Index += len(g.groups)
	}
	g.refs = nil
}

// same reports whether x and y are written as the same expression: the same
// operators and functions over the same columns and constants. The names of
// columns and functions in them need not have the same case, and a column may
// have its table in front. A field of a column must be written the same, and it
// may follow a dot or the column in parentheses: t.owner, (t).owner and
// stdin.t.owner are the same, and t.OWNER is another (samePlace). A field of
// the element of a lambda or of a list comprehension is another matter: x.owner
// and x.OWNER are the same in [x.owner for x in tags] (sameRef). A run of ANDs
// or of ORs is the list of its sides (sidesOf).
func (b *binder) same(x, y ast.Expr) bool {
	switch x := x.(type) {
	case *ast.ColumnRef:
		if y, ok := y.(*ast.ColumnRef); ok {
			return b.sameRef(x, y)
		}
		return b.samePath(x, y)
	case *ast.Field:
		if y, ok := y.(*ast.Field); ok {
			// The name is a text to DuckDB: struct_extract(x, 'name').
			return x.Name.Name == y.Name.Name && b.same(x.X, y.X)
		}
		return b.samePath(x, y)
	case *ast.Index:
		y, ok := y.(*ast.Index)
		return ok && b.same(x.X, y.X) && b.same(x.Index, y.Index)
	case *ast.Slice:
		y, ok := y.(*ast.Slice)
		bound := func(x, y ast.Expr) bool { return x == nil && y == nil || x != nil && y != nil && b.same(x, y) }
		return ok && b.same(x.X, y.X) && bound(x.Begin, y.Begin) && bound(x.End, y.End)
	case *ast.Literal:
		y, ok := y.(*ast.Literal)
		return ok && x.Kind == y.Kind && x.Text == y.Text
	case *ast.Unary:
		y, ok := y.(*ast.Unary)
		return ok && x.Op == y.Op && b.same(x.X, y.X)
	case *ast.Binary:
		y, ok := y.(*ast.Binary)
		if ok && x.Op == y.Op && logicOps[x.Op] != 0 {
			return slices.EqualFunc(sidesOf(x, x.Op), sidesOf(y, y.Op), b.same)
		}
		return ok && x.Op == y.Op && b.same(x.Left, y.Left) && b.same(x.Right, y.Right)
	case *ast.IsNull:
		y, ok := y.(*ast.IsNull)
		return ok && x.Not == y.Not && b.same(x.X, y.X)
	case *ast.IsBool:
		y, ok := y.(*ast.IsBool)
		return ok && x.Not == y.Not && x.Value == y.Value && b.same(x.X, y.X)
	case *ast.In:
		y, ok := y.(*ast.In)
		return ok && x.Not == y.Not && b.same(x.X, y.X) && slices.EqualFunc(x.List, y.List, b.same)
	case *ast.InText:
		y, ok := y.(*ast.InText)
		return ok && x.Not == y.Not && x.Text.Text == y.Text.Text && b.same(x.X, y.X)
	case *ast.EqualsAny:
		y, ok := y.(*ast.EqualsAny)
		return ok && b.same(x.X, y.X) && b.same(x.List, y.List)
	case *ast.InList:
		y, ok := y.(*ast.InList)
		return ok && x.Not == y.Not && b.same(x.X, y.X) && b.same(x.List, y.List)
	case *ast.Like:
		y, ok := y.(*ast.Like)
		return ok && x.Not == y.Not && x.IgnoreCase == y.IgnoreCase && b.same(x.X, y.X) && b.same(x.Pattern, y.Pattern) &&
			(x.Escape == nil) == (y.Escape == nil) && (x.Escape == nil || b.same(x.Escape, y.Escape))
	case *ast.Cast:
		y, ok := y.(*ast.Cast)
		return ok && x.Try == y.Try && typeText(b.sql, x.Type) == typeText(b.sql, y.Type) && b.same(x.X, y.X)
	case *ast.Call:
		y, ok := y.(*ast.Call)
		return ok && value.EqualName(x.Name.Name, y.Name.Name) && countsRows(x) == countsRows(y) && x.Distinct == y.Distinct &&
			slices.EqualFunc(x.Args, y.Args, b.same) &&
			slices.EqualFunc(x.OrderBy, y.OrderBy, func(o, p ast.OrderItem) bool {
				return o.Desc == p.Desc && o.Nulls == p.Nulls && b.same(o.Expr, p.Expr)
			}) &&
			(x.Filter == nil) == (y.Filter == nil) && (x.Filter == nil || b.same(x.Filter, y.Filter))
	case *ast.Lambda:
		y, ok := y.(*ast.Lambda)
		return ok && b.same(x.Body, y.Body) && sameNames(x.Params, y.Params)
	case *ast.Comprehension:
		// It is no call of list_transform to DuckDB, which writes it with another
		// name of that function.
		y, ok := y.(*ast.Comprehension)
		return ok && b.same(x.Result, y.Result) && sameNames(x.Params, y.Params) && b.same(x.List, y.List) &&
			(x.If == nil) == (y.If == nil) && (x.If == nil || b.same(x.If, y.If))
	}
	return false
}

// sameNames reports whether two lambdas, or two list comprehensions, give the
// same names to an element and to its place.
func sameNames(x, y []ast.Ident) bool {
	return slices.EqualFunc(x, y, func(p, q ast.Ident) bool { return value.EqualName(p.Name, q.Name) })
}

// samePath reports whether x and y, each a name or a field of one in
// parentheses, are the same column or field of a row of the input. DuckDB makes
// both t.owner and (t).owner struct_extract(t, 'owner').
func (b *binder) samePath(x, y ast.Expr) bool {
	if !isPath(x) || !isPath(y) {
		return false
	}
	var px, py plan.Expr
	err := b.perRow(b.within, func() (err error) {
		if px, err = b.operand(x); err != nil {
			return err
		}
		py, err = b.operand(y)
		return err
	})
	return err == nil && b.samePlace(px, py)
}

// isPath reports whether e is a name, or a field of one, as (t).owner and
// (t.x).y are.
func isPath(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.ColumnRef:
		return true
	case *ast.Field:
		return isPath(e.X)
	}
	return false
}

// sameRef reports whether two names mean the same column or field of a row of
// the input. Names that are neither are the same if they are written the same,
// in any case: an alias, and a field of the element of a lambda or of a list
// comprehension, also where a lambda around the two gives its own element the
// same name. DuckDB leaves a name that starts with a parameter as the query
// writes it, and compares its names in any case (src/planner/column_qualifier.cpp,
// and ColumnRefExpression::Equals in src/common/util/util_parsed_expression.cpp
// of DuckDB 2.0.1).
func (b *binder) sameRef(x, y *ast.ColumnRef) bool {
	var px, py plan.Expr
	err := b.perRow(b.within, func() (err error) {
		if px, err = b.ref(x); err != nil {
			return err
		}
		py, err = b.ref(y)
		return err
	})
	if err == nil && b.samePlace(px, py) {
		return true
	}
	return !b.isPlace(px) && slices.EqualFunc(x.Path, y.Path, func(a, c ast.Ident) bool { return value.EqualName(a.Name, c.Name) })
}
