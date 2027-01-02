package gen

import (
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// This file makes the SQL of stage 3 of docs/design.md that puts a query in
// another one: a query in FROM, `from (select …) as t(a, b)`, the queries of
// WITH, and a query inside an expression over a list of the row,
// `exists (select 1 from unnest(tags) as e where e = 'web')`.

// fromQuery is a query that another query reads in the place of the input: one in
// parentheses in FROM, or a query of WITH that FROM names.
type fromQuery struct {
	// query is the query in parentheses, and with the query of WITH. One of them
	// is nil.
	query *query
	with  *withQuery
	// alias is the name after the parentheses or after the name of the query of
	// WITH, or "", and bare writes it without AS. columns are new names for the
	// first columns: t(a, b).
	alias   string
	bare    bool
	columns []string
	// hidden is a column of the query with a conversion that fails (unreadColumn),
	// which the query that reads it does not name, or "". watch is one that fails
	// in the rows that the WHERE of that query drops (droppedRow), or "".
	hidden, watch string
}

// withQuery is a query of WITH: a(x, y) as (select …).
type withQuery struct {
	name            string
	columns         []string
	query           *query
	notMaterialized bool
}

// read is the query that the table has the rows of.
func (t *fromQuery) read() *query {
	if t.with != nil {
		return t.with.query
	}
	return t.query
}

// readOrNil is the query that the table has the rows of, or nil if there is no
// such table.
func (t *fromQuery) readOrNil() *query {
	if t == nil {
		return nil
	}
	return t.read()
}

// inner returns the queries of WITH in front of q and the query in its FROM.
func (q *query) inner() []*query {
	var out []*query
	for _, w := range q.with {
		out = append(out, w.query)
	}
	if s := q.source; s != nil && s.query != nil {
		out = append(out, s.query)
	}
	return out
}

// computed is q without the queries of WITH that no query reads, which neither
// program computes (unreadWith): no listed stop is in them.
func (q *query) computed() *query {
	read := *q
	read.with = slices.DeleteFunc(slices.Clone(q.with), func(w *withQuery) bool { return !q.readsWith(w) })
	return &read
}

// allInner returns the queries in q, at every depth.
func (q *query) allInner() []*query {
	var out []*query
	for _, inner := range q.inner() {
		out = append(out, inner)
		out = append(out, inner.allInner()...)
	}
	return out
}

// The forms of a conversion that fails where the result does not need its
// value. DuckDB 2.0.1 computes none of them, and quern has to compute none
// either (planted).
const (
	unreadColumn = "a column that the outer query does not read"
	droppedRow   = "a row that the outer WHERE drops"
	unreadWith   = "a query of WITH that no query reads"
	existsList   = "the select list of exists"
)

// unneeded are the forms of a conversion that fails where neither program has to
// compute it.
var unneeded = []string{unreadColumn, droppedRow, unreadWith, existsList}

// planted returns the form of the conversion that fails in the query where
// neither DuckDB nor quern computes it, or "". It is "" if the query holds
// another conversion that fails, or if the query reads the value after all.
//
//   - unreadColumn: a column of a query in FROM or of WITH that the outer query
//     does not read, where DuckDB does not compute it (computesInner).
//   - droppedRow: a column of a query in FROM or of WITH whose value fails in the
//     rows that the outer WHERE drops (guard), where DuckDB computes it for the
//     rows that the guard keeps alone (computesInner). The inner query only
//     selects and filters the input.
//   - unreadWith: the select list of a query of WITH that no query reads.
//   - existsList: the select list of EXISTS.
func (c *Case) planted() string {
	forms := c.failures()
	if len(forms) != 1 {
		return ""
	}
	q := c.query
	switch form := forms[0]; {
	case form == unreadWith || form == existsList:
		return form
	case c.input.shape == nested:
		// DuckDB is given a query in FROM with unnest in the place of
		// stdin.tasks, and computes more of the query over it (D-023).
		return ""
	case form == unreadColumn:
		if s := q.source; s == nil || s.hidden == "" || q.computesInner() {
			return ""
		}
		return form
	case form == droppedRow:
		s := q.source
		if s == nil || s.watch == "" || q.computesInner() {
			return ""
		}
		inner := s.read()
		if inner.source != nil || inner.ordered() || inner.limit+inner.offset != "" {
			return ""
		}
		return form
	}
	return ""
}

// computesInner reports that DuckDB may compute the select list of the query in
// FROM or of WITH that q reads for rows or columns that q does not need (D-049).
// It computes it for every row beside an unnest of FROM, beside `= any(…)` or a
// query inside an expression in the WHERE of q, and below DISTINCT. It computes
// a column that a star of q reads where it cannot take the WHERE into the query
// in FROM, as for `date_trunc('quarter', x) = …`. It may compute a side of an AND
// of the WHERE that reads the column that the guard is for before the guard
// (D-029). And one of the two may compute the first column alone beside an
// aggregate with DISTINCT (distinctApart).
func (q *query) computesInner() bool {
	s := q.source
	if s == nil {
		return false
	}
	return q.distinctApart() || len(q.from) > 0 || q.where.asks() || s.read().distinct ||
		s.hidden != "" && q.readsColumn(s.hidden) ||
		s.watch != "" && !q.where.all(func(n *node) bool { return n.reads != s.watch })
}

// distinctApart reports that DuckDB and quern may not compute the same columns
// of the table of q below its aggregates. Both compute the first column of that
// table for every row where q has an aggregate with a DISTINCT that stays
// (keepsDistinct) beside another aggregate, and no key of GROUP BY and no
// aggregate reads a column as DuckDB has them: they stop at the same
// conversions there, and neither computes the column elsewhere. That is not so
// in two forms (D-049):
//
//   - Two aggregates with a DISTINCT that stays and no other aggregate. DuckDB
//     computes them as one kind where it has the same arguments and FILTER for
//     both, and quern as two, so quern alone may compute the column.
//   - A key, an aggregate, HAVING or ORDER BY in another form for DuckDB
//     (node.duck). Such a form can be a constant where quern reads a column, as
//     the word null of D-009 and D-010, so DuckDB alone may compute the column.
func (q *query) distinctApart() bool {
	var stays []string
	other, differs := false, false
	see := func(n *node) bool {
		differs = differs || n.duck != ""
		switch a := n.call; {
		case a == nil:
		case a.distinct && keepsDistinct(a.name):
			if text := n.sql(anyLevel, false); !slices.Contains(stays, text) {
				stays = append(stays, text)
			}
		default:
			other = true
		}
		return true
	}
	for _, it := range q.items {
		it.expr.all(see)
	}
	for _, k := range q.group {
		k.expr.all(see)
	}
	q.having.all(see)
	for _, o := range q.order {
		o.value.all(see)
	}
	return len(stays) > 0 && (differs || len(stays) > 1 && !other)
}

// keepsDistinct reports that DuckDB 2.0.1 plans the DISTINCT of the aggregate
// name. It takes the DISTINCT of the others away: their result is the same
// without it.
func keepsDistinct(name string) bool {
	switch name {
	case "min", "max", "first", "last", "any_value", "bool_and", "bool_or":
		return false
	}
	return true
}

// inside says where the one conversion that fails in the query is, if it is in a
// query in a query, or "".
func (c *Case) inside() string {
	forms := c.failures()
	switch {
	case len(forms) != 1:
		return ""
	case forms[0] == unreadColumn || forms[0] == droppedRow:
		return "the select list of a query in FROM or of WITH"
	case forms[0] == unreadWith || forms[0] == existsList:
		return forms[0]
	}
	return ""
}

// emptyAsked returns the listed difference by which DuckDB is given the unnest of
// a query inside an expression as unnest([]), D-009 or D-010, if a conversion
// fails in the WHERE of that query, or "". DuckDB computes the WHERE there
// although there is no element, and quern computes it for each element. Over a
// list that is empty in some rows alone, DuckDB computes it for no such row.
func (q *query) emptyAsked() string {
	diff := ""
	q.computed().each(func(n *node) bool {
		lq := n.subquery
		if lq != nil && strings.HasSuffix(lq.unnest.duck, "([])") && !lq.where.all(func(m *node) bool { return m.fails == "" }) {
			diff = lq.unnest.diff
		}
		return diff == ""
	})
	return diff
}

// inBesideTheEmpty returns the listed difference by which DuckDB is given the
// unnest of a query inside an expression as unnest([]), D-009 or D-010, if the
// query that holds it holds a list after IN with a conversion that fails whose
// value is null in every row, and that query inside an expression reads no column
// of the row, or "". Such a query is the same for every row in DuckDB, which then
// computes the list, as of `o.p in (x::date::varchar, 'a')`. quern computes none
// of it: the IN is NULL whatever the list is. DuckDB computes no element beside a
// query that reads the row, as the SQL of quern does in DuckDB, and none without
// such a query (measured with DuckDB 2.0.1, beside a query in the select list, in
// ORDER BY and in a side of an AND of WHERE). A field of the column of an unnest
// of FROM that DuckDB is given as unnest([]) is no column of the row there
// (readsTheRowBut).
func (q *query) inBesideTheEmpty() string {
	for _, r := range append([]*query{q.computed()}, q.computed().allInner()...) {
		in, diff := false, ""
		r.own(func(n *node) bool {
			in = in || (n.fails == besideNulls || n.fails == besidePlaceOfNulls) && strings.Contains(n.form, " in (")
			if lq := n.subquery; lq != nil && diff == "" && strings.HasSuffix(lq.unnest.duck, "([])") && !r.readsTheRowBut(lq) {
				diff = lq.unnest.diff
			}
			return true
		})
		if in && diff != "" {
			return diff
		}
	}
	return ""
}

// whereBesideTheEmpty returns the listed difference by which DuckDB is given the
// unnest of a query inside an expression as unnest([]), D-009 or D-010, if a side
// of an AND at the top of a WHERE holds such a query that reads no column of the
// row, and a conversion that fails outside it, and reads no column in the form
// for DuckDB (besideTheEmpty); or "". DuckDB computes such a side once, beside
// the one row of that query, also where no row reaches the WHERE: beside an
// unnest of FROM that makes none, or over a query in FROM whose WHERE keeps
// none. quern computes it for each row that reaches it. Measured with DuckDB
// 2.0.1, with `cast('zz' as date) is null or exists (select 1 from unnest([]) as
// e)`: the conversion alone, an AND of the two, a query whose WHERE reads the
// row, and the same OR in the select list do not stop DuckDB there. A query over
// a list of constants, as unnest(['x']), stops it as unnest([]) does: what counts
// is that the query reads no column, which only the listed difference makes.
func (q *query) whereBesideTheEmpty() string {
	for _, r := range append([]*query{q.computed()}, q.computed().allInner()...) {
		for _, side := range sides(r.where) {
			if diff := r.besideTheEmpty(side); diff != "" {
				return diff
			}
		}
	}
	return ""
}

// besideTheEmpty returns the listed difference of a query inside an expression in
// side that DuckDB is given over unnest([]) and that reads no column of the row,
// if side reads no other column in the form for DuckDB, which writes a place of
// a listed difference as null, and holds a conversion that fails outside such a
// query; or "".
func (q *query) besideTheEmpty(side *node) string {
	diff, fails, reads := "", false, false
	var walk func(n *node)
	walk = func(n *node) {
		switch {
		case n.subquery != nil:
			if !strings.HasSuffix(n.subquery.unnest.duck, "([])") || n.subquery.readsTheRow() {
				reads = true
			} else if diff == "" {
				diff = n.subquery.unnest.diff
			}
			return
		case n.duck != "" && !placeholder.MatchString(n.duck):
			return
		case n.reads != "" || n.folds:
			reads = true
		case n.alias:
			if expr := q.aliasedBy(n); expr != nil {
				walk(expr)
			}
		}
		fails = fails || n.fails != ""
		for _, kid := range n.kids {
			walk(kid)
		}
	}
	walk(side)
	if !fails || reads {
		return ""
	}
	return diff
}

// askedBesideTheSettled reports that a query inside an expression whose WHERE
// holds a conversion that fails is in a side of an OR or an AND whose other side
// may have its value without a row (settles), in any clause of the query or of a
// query in it. quern takes such an OR or AND out before it computes the query
// (D-038), and DuckDB computes the query for every row first (D-049, measured
// with DuckDB 2.0.1 in WHERE, in the select list and in ORDER BY, beside `1 = 1
// or …`, `(id = 2 or 1 = 1) or …` and, in the select list, `1 = 2 and …`).
// Beside a side that reads a column, quern computes the query too.
func (q *query) askedBesideTheSettled() bool {
	found := false
	q.computed().each(func(n *node) bool {
		if n.form == "{0} or {1}" || n.form == "{0} and {1}" {
			found = found || settles(n.kids[0]) && failsInAsked(n.kids[1]) || settles(n.kids[1]) && failsInAsked(n.kids[0])
		}
		return !found
	})
	return found
}

// settles reports that n may have the same value in every row, which quern finds
// before it computes the rest: n reads no column, alias or aggregate, and holds no
// query, or it is an OR or an AND of which a side settles. Without the value,
// which only a TRUE side of an OR and a FALSE side of an AND decide, this is
// wider than quern, and counts only where DuckDB alone stops.
func settles(n *node) bool {
	if n.form == "{0} or {1}" || n.form == "{0} and {1}" {
		return settles(n.kids[0]) || settles(n.kids[1])
	}
	return n.all(func(m *node) bool { return m.reads == "" && !m.alias && !m.folds && !m.opens && m.subquery == nil })
}

// failsInAsked reports that n holds a query inside an expression whose WHERE holds
// a conversion that fails.
func failsInAsked(n *node) bool {
	return !n.all(func(m *node) bool {
		return m.subquery == nil || m.subquery.where.all(func(w *node) bool { return w.fails == "" })
	})
}

// readsTheRow reports that the WHERE of a query inside an expression reads a
// column of the row around it, and not only the elements of its unnest.
func (lq *listQuery) readsTheRow() bool {
	return !lq.where.all(func(m *node) bool { return !readsARow(m) })
}

// readsARow reports that n is a column of the row around a query inside an
// expression, and not the column of its unnest, nor the element or the place
// that a lambda or a list comprehension names, as x in `list_filter(unnest.owner,
// lambda x: x.owner[1] = 'done')`. DuckDB computes a query that reads only those
// once, as one that reads no column (measured with DuckDB 2.0.1, beside a list
// after IN with a conversion that fails whose value is null in every row: of x
// and of i in `[x for x, i in unnest.owner if i = 1]`, it computes the list, and
// of `lambda x: x.owner[1] = id::varchar` it does not).
func readsARow(n *node) bool {
	return n.place && len(n.kids) == 0 && n.reads != "" && !slices.Contains(askedColumns, n.reads) && n.reads != "unnest" &&
		!slices.Contains(elementNames, n.reads) && !slices.Contains(placeNames, n.reads)
}

// readsTheRowBut is readsTheRow of a query inside an expression in q, where a
// field of the column of an unnest of FROM of q that DuckDB is given as
// unnest([]), or of a column of nulls, also one below another, as
// elem.owner.owner, and a place below such a field, as nc.owner[1], reads no
// column (readsOnlyTheEmpty). DuckDB knows that it is NULL, and computes the
// query once, as for one that reads no column. It does not so for the column
// itself or an element of it, as elem[1] (measured with DuckDB 2.0.1, beside a
// list after IN with a conversion that fails whose value is null in every row,
// of both columns; seed 5 made such a case of a column of nulls, 10859 of
// 100,000, which was to fix).
func (q *query) readsTheRowBut(lq *listQuery) bool {
	var reads func(n *node) bool
	reads = func(n *node) bool {
		switch {
		case n == nil || q.readsOnlyTheEmpty(n):
			return false
		case readsARow(n):
			return true
		}
		return slices.ContainsFunc(n.kids, reads)
	}
	return reads(lq.where)
}

// readsOnlyTheEmpty reports that n is a field of the column of an unnest of FROM
// of q that DuckDB is given as unnest([]), or of a column of nulls of the row, or
// a field of one.
func (q *query) readsOnlyTheEmpty(n *node) bool {
	if !n.place || len(n.kids) != 1 || !strings.HasPrefix(n.form, "{0}.") {
		return false
	}
	base := n.kids[0]
	if len(base.kids) > 0 {
		return q.readsOnlyTheEmpty(base)
	}
	unnested := slices.ContainsFunc(q.from, func(u *opened) bool { return base.reads == u.column })
	return !unnested && readsARow(base) && base.typ.kind == kNull ||
		slices.ContainsFunc(q.from, func(u *opened) bool { return u.emptyInDuckDB() && base.reads == u.column })
}

// innerAskedBefore reports that a query in FROM or of WITH has a query inside an
// item of its select list whose WHERE holds a conversion that fails, before a
// later item that holds a query inside too. DuckDB computes the FROM and the
// WHERE of each such query but the last for every row of the query in FROM,
// before the WHERE around it, as of n in `(select v, (select e from
// unnest(marks) as s(e) where e::int > 0) as n, (select e from unnest(marks) as
// s(e)) as m from stdin)` (D-049, measured with DuckDB 2.0.1 with two and three
// of them). quern computes each for the rows that the WHERE around keeps.
func (q *query) innerAskedBefore() bool {
	return slices.ContainsFunc(q.computed().allInner(), func(inner *query) bool {
		later := false
		for _, it := range slices.Backward(inner.items) {
			switch {
			case it.star:
			case later && failsInAsked(it.expr):
				return true
			default:
				later = later || !it.expr.all(func(n *node) bool { return n.subquery == nil })
			}
		}
		return false
	})
}

// innerFails reports that the select list of a query in FROM or of WITH holds a
// conversion that fails.
func (q *query) innerFails() bool {
	return slices.ContainsFunc(q.computed().allInner(), func(inner *query) bool {
		return slices.ContainsFunc(inner.items, func(it item) bool {
			return !it.star && !it.expr.all(func(n *node) bool { return n.fails == "" })
		})
	})
}

// readsColumn reports that the select list, a clause or a star of q reads the
// column of its table.
func (q *query) readsColumn(column string) bool {
	if slices.ContainsFunc(q.items, func(it item) bool { return it.star && !slices.Contains(it.exclude, column) }) {
		return true
	}
	found := false
	q.each(func(n *node) bool {
		found = found || n.reads == column && len(n.kids) == 0
		return !found
	})
	return found
}

// view is what a query sees of the table that it reads, where that is a query:
// its columns, in the order of its select list, and their values in each row of
// the table below it. Some of those rows may be left out: what is made of the
// values holds for a part of them, too.
type view struct {
	cols   []column
	values [][]value
	key    string
	// hidden is the name of a column that the query that reads the view does not
	// name, or "".
	hidden string
	// watch is a column whose value fails in some rows, and drop and keep are the
	// values of the key in those rows and in the others (droppedRow).
	watch      string
	drop, keep []value
}

// taken reports that a column of the view has the name, in any case.
func (v *view) taken(s string) bool {
	return slices.ContainsFunc(v.cols, func(c column) bool { return strings.EqualFold(c.name, s) })
}

func (v *view) add(c column, values []value) {
	v.cols = append(v.cols, c)
	v.values = append(v.values, values)
}

// The names that a query in FROM or of WITH gives to its columns and to itself.
// No key of keyNames, alias of aliases, field of objectOf or name of an unnest
// has them, and the generator writes none of them as a text: `'a' = 'a'` stops
// quern where a column is named a (D-046). A query in FROM without an alias is
// named nameless, in quern and in DuckDB 2.0.1.
var (
	viewNames  = []string{"p", "val", "kind", "num", "amt"}
	tableNames = []string{"t", "src", "sub", "stdin"}
	withNames  = []string{"base", "src", "ready", "stdin"}
)

const nameless = "unnamed_subquery"

// fresh returns a name of viewNames that no column of the view has, or "".
func (v *view) fresh(r *rand.Rand, also ...string) string {
	for _, i := range r.Perm(len(viewNames)) {
		if s := viewNames[i]; !v.taken(s) && !slices.ContainsFunc(also, func(a string) bool { return strings.EqualFold(a, s) }) {
			return s
		}
	}
	return ""
}

// rename gives the first columns new names, as t(a, b) does, and returns them.
func (v *view) rename(r *rand.Rand) []string {
	var names []string
	for i := range 1 + r.IntN(min(3, len(v.cols))) {
		rest := &view{cols: v.cols[i+1:]}
		s := rest.fresh(r, names...)
		if s == "" {
			break
		}
		old := v.cols[i].name
		names = append(names, s)
		v.cols[i].name, v.cols[i].duck = s, s
		switch old {
		case v.key:
			v.key = s
		case v.hidden:
			v.hidden = s
		case v.watch:
			v.watch = s
		}
	}
	return names
}

// over makes g read the columns of a query, in a table of the name table.
func (g *maker) over(v *view, table string) {
	var rows []value
	for i := range len(g.in.rows) {
		row := object()
		for j, c := range v.cols {
			x := null
			if v.values[j] != nil {
				x = v.values[j][i]
			}
			row.members = append(row.members, member{c.name, x})
		}
		rows = append(rows, row)
	}
	g.in = &input{rows: rows, derived: true}
	g.cols = slices.DeleteFunc(slices.Clone(v.cols), func(c column) bool { return c.name == v.hidden })
	g.key, g.table = v.key, table
	g.from = nil
}

// child is a maker for a query inside the one that g makes, over the table that
// g reads.
func (g *maker) child() *maker {
	return &maker{r: g.r, in: g.in, cols: g.cols, stage: g.stage, table: g.table, key: g.key, levels: g.levels + 1, beyond: g.beyond}
}

// source makes the table of q a query in FROM or of WITH, sometimes, and g then
// reads its columns. Sometimes it puts a query of WITH that no query reads in
// front of q instead, or beside one that q reads. Two keys that differ only in
// case make * a list of columns for DuckDB, which has no room for them.
func (g *maker) source(q *query) {
	if g.stage < 3 || twins(g.cols) || !chance(g.r, 0.16) {
		return
	}
	if chance(g.r, 0.4) {
		g.withQueries(q)
		return
	}
	v, t := g.derived()
	q.source = t
	g.over(v, cmpOr(t.alias, nameless))
	g.guarded(v)
}

// derived makes a query in parentheses in FROM over the table of g, and what a
// query that reads it sees.
func (g *maker) derived() (*view, *fromQuery) {
	m := g.child()
	v, inner := m.innerQuery(nil)
	t := &fromQuery{query: inner}
	if chance(g.r, 0.85) {
		t.alias, t.bare = oneOf(g.r, tableNames), chance(g.r, 0.2)
		if chance(g.r, 0.15) {
			t.columns = v.rename(g.r)
		}
	}
	t.hidden, t.watch = v.hidden, v.watch
	return v, t
}

// withQueries puts queries of WITH in front of q: one that q reads, sometimes
// over another one, and sometimes one that no query reads, which holds a
// conversion that fails (unreadWith). That one reads the input, and comes first:
// a query of WITH named stdin is the table of those after it.
func (g *maker) withQueries(q *query) {
	pool := slices.Clone(withNames)
	g.r.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
	// next takes a name of the pool. No query reads a query of WITH named stdin
	// that comes first and that no query reads: the input is the table of the
	// queries after it, which would read that one.
	next := func(unread bool) string {
		at := slices.IndexFunc(pool, func(s string) bool { return !unread || s != "stdin" })
		s := pool[at]
		pool = slices.Delete(pool, at, at+1)
		return s
	}
	if chance(g.r, 0.35) {
		m := g.child()
		m.scope = m.places()
		m.rows = m.scope
		m.queries = m.stage >= 3
		unread := &query{upper: chance(g.r, 0.2)}
		n := m.unconverted(unreadWith, nil)
		unread.items = []item{{expr: n, alias: oneOf(g.r, viewNames)}}
		if chance(g.r, 0.4) {
			unread.items = append(unread.items, item{star: true})
		}
		if chance(g.r, 0.3) {
			unread.where, _ = m.condition()
		}
		q.with = append(q.with, &withQuery{name: next(true), query: unread})
		if chance(g.r, 0.3) {
			return
		}
	}
	chain := chance(g.r, 0.25)
	m := g.child()
	if chain {
		// Only the query that q reads holds a column that q leaves out or
		// guards: the second one would read it.
		m.levels = 2
	}
	v, inner := m.innerQuery(nil)
	w := &withQuery{name: next(false), query: inner, notMaterialized: chance(g.r, 0.05)}
	if chance(g.r, 0.15) {
		w.columns = v.rename(g.r)
	}
	q.with = append(q.with, w)
	if chain {
		m := g.child()
		t := &fromQuery{with: w}
		if chance(g.r, 0.2) {
			t.alias = oneOf(g.r, tableNames)
		}
		m.over(v, cmpOr(t.alias, w.name))
		v, inner = m.innerQuery(t)
		w = &withQuery{name: next(false), query: inner}
		q.with = append(q.with, w)
	}
	t := &fromQuery{with: w, hidden: v.hidden, watch: v.watch}
	if chance(g.r, 0.15) {
		t.alias, t.bare = oneOf(g.r, tableNames), chance(g.r, 0.2)
	}
	q.source = t
	g.over(v, cmpOr(t.alias, w.name))
	g.guarded(v)
}

// innerQuery makes a query over the table that g reads, which from names: the
// input if it is nil, and else a query of WITH. It returns what a query that
// reads it sees.
func (g *maker) innerQuery(from *fromQuery) (*view, *query) {
	q := &query{upper: chance(g.r, 0.2), fromFirst: chance(g.r, 0.05), comma: chance(g.r, 0.03), source: from}
	if from == nil && g.levels < 2 && chance(g.r, 0.12) {
		v, t := g.derived()
		q.source = t
		g.over(v, cmpOr(t.alias, nameless))
	}
	if q.source == nil && chance(g.r, 0.2) {
		// Sometimes the alias that the query around it has, too.
		q.table = oneOf(g.r, []string{"t", "src"})
		g.table = q.table
	}
	g.queries = g.stage >= 3
	g.scope = g.places()
	g.rows = g.scope
	v := g.viewItems(q)
	if chance(g.r, 0.45) {
		q.where, _ = g.condition()
	}
	if v.watch == "" {
		switch {
		case chance(g.r, 0.06):
			q.distinct = true
		case chance(g.r, 0.2):
			g.innerOrder(q)
		}
	}
	g.queries = false
	return v, q
}

// innerOrder sorts the rows of a query in FROM or of WITH and keeps some of them:
// ORDER BY ends with the key, and LIMIT without it keeps rows in the order of the
// input only without a join, which `= any(…)` and a query inside an expression
// are, and over the input.
func (g *maker) innerOrder(q *query) {
	plain := q.source == nil && !q.where.asks() && !slices.ContainsFunc(q.items, func(it item) bool { return !it.star && it.expr.asks() })
	if !plain || chance(g.r, 0.7) {
		key := operandNamed(g.rows, g.key)
		q.order, q.settle = []order{{expr: key, value: key, tail: oneOf(g.r, []string{"", "", "desc"})}}, 1
	}
	if chance(g.r, 0.8) {
		q.limit = oneOf(g.r, []string{"0", "1", "2", "3", "5", "100"})
	}
	if chance(g.r, 0.25) {
		q.offset = oneOf(g.r, []string{"1", "2"})
	}
}

// viewItems makes the select list of a query that another query reads: a star,
// or the key and some columns, places and values under their names or others.
// Sometimes it adds a column with a conversion that fails, which the other query
// does not name (unreadColumn), or one that fails in some rows, which it reads
// where its WHERE has dropped them (droppedRow).
func (g *maker) viewItems(q *query) *view {
	v := &view{key: g.key}
	valuesOf := func(c column) []value {
		if c.unknown {
			return nil
		}
		var values []value
		for _, row := range g.in.rows {
			values = append(values, row.get(c.name))
		}
		return values
	}
	switch n := g.r.IntN(10); {
	case n < 2:
		q.items = []item{{star: true}}
		for _, c := range g.cols {
			v.add(c, valuesOf(c))
		}
	case n < 3:
		it := item{star: true}
		for _, i := range g.r.Perm(len(g.cols))[:g.r.IntN(len(g.cols))] {
			if g.cols[i].name != g.key {
				it.exclude = append(it.exclude, g.cols[i].name)
			}
		}
		q.items = []item{it}
		for _, c := range g.cols {
			if !slices.Contains(it.exclude, c.name) {
				v.add(c, valuesOf(c))
			}
		}
	default:
		count := 1 + g.r.IntN(4)
		at := g.r.IntN(count + 1)
		for i := range count + 1 {
			if i != at {
				g.viewItem(q, v)
				continue
			}
			key := operandNamed(g.rows, g.key)
			it := item{expr: key}
			c := g.cols[slices.IndexFunc(g.cols, func(c column) bool { return c.name == g.key })]
			c.duck = c.name
			if s := v.fresh(g.r); s != "" && chance(g.r, 0.1) {
				it.alias, c.name, c.duck, v.key = s, s, s, s
			}
			q.items = append(q.items, it)
			v.add(c, operandValues(g.rows, key))
		}
	}
	if g.levels != 1 {
		return v
	}
	switch {
	case chance(g.r, 0.3):
		if s := v.fresh(g.r); s != "" {
			n := g.unconverted(unreadColumn, nil)
			it := item{expr: n, alias: s}
			c := column{name: s, duck: s, typ: n.typ, made: true, unknown: true}
			if chance(g.r, 0.5) {
				q.items = append(q.items, it)
				v.add(c, nil)
			} else {
				q.items = append([]item{it}, q.items...)
				v.cols, v.values = append([]column{c}, v.cols...), append([][]value{nil}, v.values...)
			}
			v.hidden = s
		}
	case q.source == nil && chance(g.r, 0.35):
		g.watched(q, v)
	}
	return v
}

// operandValues are the values of a place in each row of the table, or nil if
// they are not known.
func operandValues(scope []operand, n *node) []value {
	at := slices.IndexFunc(scope, func(o operand) bool { return o.node == n })
	if at < 0 || !n.place {
		return nil
	}
	return scope[at].values
}

// viewItem adds an item and its column: a column as it is, a column or a place
// inside one under another name, or a value that the query calculates.
func (g *maker) viewItem(q *query, v *view) {
	top := func(o operand) bool { return len(o.node.kids) == 0 && o.node.reads != "" && !o.node.alias }
	// An element of a column of nulls is a VARCHAR to DuckDB and a NULL to quern
	// (nullElement), and the query around a column of it would not know which.
	plain := func(n *node) bool { return n.all(func(m *node) bool { return !nullElement(m) }) }
	pick := func(fits func(operand) bool) (operand, bool) {
		return g.find(func(o operand) bool { return fits(o) && o.node.reads != g.key && plain(o.node) })
	}
	add := func(it item, o operand, name string) {
		q.items = append(q.items, it)
		c := column{name: name, duck: name, typ: o.node.typ, made: !o.node.place, unknown: !o.node.place || o.values == nil, old: o.node.holdsOld()}
		if at := slices.IndexFunc(g.cols, func(c column) bool { return c.name == o.node.reads }); top(o) && at >= 0 {
			c.made, c.unknown = g.cols[at].made, g.cols[at].unknown
		}
		values := operandValues(g.scope, o.node)
		if c.unknown {
			values = nil
		}
		v.add(c, values)
	}
	switch n := g.r.IntN(10); {
	case n < 4:
		if o, ok := pick(func(o operand) bool { return top(o) && !v.taken(o.column) }); ok {
			add(item{expr: o.node}, o, o.column)
		}
	case n < 6:
		o, ok := pick(top)
		if !ok {
			return
		}
		s := v.fresh(g.r, g.key)
		if other := oneOf(g.r, g.cols); chance(g.r, 0.3) && other.name != g.key && !v.taken(other.name) {
			// The name of another column of the table: the same name inside and
			// outside.
			s = other.name
		}
		if s != "" {
			add(item{expr: o.node, alias: s, bare: chance(g.r, 0.1)}, o, s)
		}
	case n < 8:
		// A place of nulls inside a column has another type in quern than a
		// column of nulls, which the query around it would take it for:
		// median(w) is a DOUBLE.
		o, ok := pick(func(o operand) bool { return o.node.place && len(o.node.kids) > 0 && o.kind() != kNull })
		if s := v.fresh(g.r, g.key); ok && s != "" {
			add(item{expr: o.node, alias: s}, o, s)
		}
	default:
		depth := g.depth
		g.depth = 1
		var n *node
		if chance(g.r, 0.2) {
			n, _ = g.condition()
		} else if o, ok := choose(g, operands); ok {
			n = o.node
		}
		g.depth = depth
		// DuckDB would give another type to a value of a listed difference. A
		// conversion that fails would stop DuckDB where quern does not compute it:
		// only those of unconverted and watched are in such a select list.
		if n == nil || n.place || n.differs() || !isScalar(n.typ.kind) || n.typ.kind == kNull || !n.typ.plain() || !plain(n) ||
			!n.all(func(m *node) bool { return m.fails == "" }) {
			return
		}
		if s := v.fresh(g.r, g.key); s != "" {
			add(item{expr: n, alias: s}, operand{node: n}, s)
		}
	}
}

// unconverted is a conversion that fails in every row, or in the rows whose text
// is no number, of the form form. In a query over lq, if lq is not nil, it reads
// no text that the query does not see.
func (g *maker) unconverted(form string, lq *listQuery) *node {
	c := oneOf(g.r, []struct {
		value, to string
		kind      kind
	}{
		{"'web'", "int", kInt}, {"'zz'", "date", kDate}, {"'1.5.2'", "double", kDouble}, {"'2026-02-30'", "date", kDate},
		{"'x'", "bigint", kInt},
	})
	fails := leaf(scalar(c.kind), oneOf(g.r, []string{c.value + "::" + c.to, "cast(" + c.value + " as " + c.to + ")"}))
	// DuckDB reads `user` in the select list of EXISTS as the user of the session.
	if o, ok := g.find(func(o operand) bool {
		return o.kind() == kText && o.node.place && o.column != "user" && (lq == nil || lq.sees(o)) && len(contents(o.values)) > 0
	}); ok && chance(g.r, 0.4) {
		fails = op(primaryLevel, scalar(kInt), "{0}::bigint", []int{primaryLevel}, o.node)
	}
	fails.fails = form
	return fails
}

// watched adds a column that converts a text of the table, which fails in some
// rows: those that the outer WHERE drops (droppedRow, guarded).
func (g *maker) watched(q *query, v *view) {
	key := operandValues(g.rows, operandNamed(g.rows, g.key))
	o, ok := g.find(func(o operand) bool {
		return o.kind() == kText && o.node.place && o.values != nil && slices.ContainsFunc(o.values, func(x value) bool { return !x.isNull() })
	})
	s := v.fresh(g.r)
	if !ok || key == nil || s == "" {
		return
	}
	day := chance(g.r, 0.4)
	var values, drop, keep []value
	for i, x := range o.values {
		var to value
		switch {
		case x.isNull():
			to = null
		case day && dayForm.MatchString(x.text) && onCalendar(x.text):
			to = text(x.text)
		case !day && digits.MatchString(x.text) && len(x.text) <= 18:
			n, _ := strconv.ParseInt(x.text, 10, 64)
			to = number(strconv.FormatInt(n, 10))
		default:
			drop = append(drop, key[i])
			values = append(values, null)
			continue
		}
		keep = append(keep, key[i])
		values = append(values, to)
	}
	if len(drop) == 0 {
		return
	}
	n := op(primaryLevel, scalar(kInt), "{0}::bigint", []int{primaryLevel}, o.node)
	if day {
		n = call(scalar(kDate), "cast({0} as date)", o.node)
	}
	n.fails = droppedRow
	q.items = append(q.items, item{expr: n, alias: s})
	v.add(column{name: s, duck: s, typ: n.typ, made: true}, values)
	v.watch, v.drop, v.keep = s, drop, keep
}

var dayForm = regexp.MustCompile(`^\d{4}-\d\d-\d\d$`)

// guarded makes the WHERE of the query that reads the view drop the rows in
// which its watched column fails: by the values of the key.
func (g *maker) guarded(v *view) {
	if v.watch == "" {
		return
	}
	at := slices.IndexFunc(v.cols, func(c column) bool { return c.name == v.key })
	key := leaf(v.cols[at].typ, name(v.key))
	key.reads, key.place = v.key, true
	literal := func(x value) *node {
		if x.kind == stringValue {
			return leaf(key.typ, literalText(x.text))
		}
		return leaf(key.typ, x.text)
	}
	truth := scalar(kBool)
	switch {
	case len(v.drop) == 1 && chance(g.r, 0.5):
		g.guard = op(comparisonLevel, truth, "{0} "+oneOf(g.r, []string{"<>", "!="})+" {1}", []int{memberLevel}, key, literal(v.drop[0]))
	case len(v.keep) == 0 || chance(g.r, 0.5):
		kids := []*node{key}
		for _, x := range v.drop {
			kids = append(kids, literal(x))
		}
		g.guard = op(memberLevel, truth, "{0} not in ({1+})", []int{anyOfLevel, anyLevel}, kids...)
	default:
		kids := []*node{key}
		for _, i := range g.r.Perm(len(v.keep))[:1+g.r.IntN(len(v.keep))] {
			kids = append(kids, literal(v.keep[i]))
		}
		g.guard = op(memberLevel, truth, "{0} in ({1+})", []int{anyOfLevel, anyLevel}, kids...)
	}
	g.watch = v.watch
}

// finish puts the guard into the WHERE of q, and reads the column that it guards
// where q reads it nowhere. A star of q leaves out the column that q does not
// name, sometimes. Where DuckDB may compute the conversion of either column
// after all (computesInner), the case is not planted, and a stop of DuckDB alone
// is D-049 (listedStop).
func (g *maker) finish(q *query) {
	g.queries = false
	s := q.source
	if s == nil {
		return
	}
	if s.hidden != "" {
		for i, it := range q.items {
			if it.star && chance(g.r, 0.5) {
				q.items[i].exclude = append(slices.Clone(it.exclude), s.hidden)
			}
		}
	}
	if g.guard != nil {
		truth := scalar(kBool)
		switch {
		case q.where == nil:
			q.where = g.guard
		case chance(g.r, 0.5):
			q.where = op(andLevel, truth, "{0} and {1}", []int{andLevel, notLevel}, g.guard, q.where)
		default:
			q.where = op(andLevel, truth, "{0} and {1}", []int{andLevel, notLevel}, q.where, g.guard)
		}
		if !q.grouped && !q.orderAll && !q.readsColumn(g.watch) {
			n := leaf(operandNamed(g.rows, g.watch).typ, name(g.watch))
			n.reads = g.watch
			q.items = append(q.items, item{expr: n})
		}
	}
}

// The names of the column and the table of the unnest of a query inside an
// expression, at each depth. No key of keyNames, alias of aliases, name of
// viewNames, tableNames or withNames, or name of an unnest of FROM has them.
var (
	askedColumns = []string{"e", "f"}
	askedTables  = []string{"s", "r"}
)

// listQuery is the FROM and the WHERE of a query inside an expression: an unnest
// of a list of the row around it.
type listQuery struct {
	unnest *node
	// alias is what follows the unnest: " as e", " as s(e)", or "". column is the
	// name of the column of the elements, and elem the column.
	alias  string
	column string
	elem   operand
	where  *node
}

// overList makes the FROM of a query inside an expression, and sometimes a WHERE
// that reads the elements, the places of the row around it, or both. A name of the
// query hides a place of that row. quern runs such a query in no aggregate and no
// key of GROUP BY, beside no unnest of the select list, and in a query that groups
// only in its WHERE (queries).
func (g *maker) overList() (*listQuery, bool) {
	if g.stage < 3 || !g.queries || g.folding || g.opened || g.nest >= len(askedColumns) {
		return nil, false
	}
	o, ok := g.find(opens)
	if !ok {
		return nil, false
	}
	col, tbl := askedColumns[g.nest], askedTables[g.nest]
	lq := &listQuery{unnest: g.unnestCall(o.node, true, false)}
	switch n := g.r.IntN(10); {
	case n < 5:
		lq.alias, tbl = " as "+col, col
	case n < 8:
		lq.alias = " as " + tbl + "(" + col + ")"
	case n < 9:
		lq.alias = " " + tbl + "(" + col + ")"
	default:
		col, tbl = "unnest", "unnest"
	}
	lq.column = col
	form := col
	if chance(g.r, 0.15) {
		form = tbl + "." + col
	}
	elem := leaf(elemType(o.node.typ), form)
	elem.reads, elem.place = col, true
	var scope []operand
	g.expand(operand{node: elem, values: elements(o.values, false), column: col}, 2, &scope)
	lq.elem = scope[0]
	if chance(g.r, 0.6) {
		for _, p := range g.scope {
			if lq.sees(p) {
				scope = append(scope, p)
			}
		}
	}
	if chance(g.r, 0.65) {
		saved, depth := g.scope, g.depth
		g.scope, g.depth = scope, 2
		g.nest++
		if n, ok := g.condition(); ok {
			lq.where = n
		}
		g.nest--
		g.scope, g.depth = saved, depth
	}
	g.asked = true
	return lq, true
}

// sees reports that the query reads a place of the row around it by its name. A
// name of the query hides the place, and DuckDB reads `user` there as the user of
// the session, although the row has such a column (D-021). A table of unnest
// without a name has a column unnest, and so has one of `as e`. There quern reads
// unnest.unnest.text of an unnest of FROM without a name as the field unnest of
// that column, and so does DuckDB 2.0.1 in the select list, but not in WHERE.
func (lq *listQuery) sees(p operand) bool {
	return !p.node.alias && p.column != lq.column && p.column != "user" && p.column != "unnest"
}

// write writes the query with the select list, and sometimes with FROM first,
// which SELECT follows before WHERE. tail follows WHERE. The nodes are the
// operands of the form.
func (lq *listQuery) write(list string, fromFirst bool, tail string, kids *[]*node) string {
	at := func(n *node) string {
		*kids = append(*kids, n)
		return "{" + itoa(len(*kids)-1) + "}"
	}
	from := "from " + at(lq.unnest) + lq.alias
	where := ""
	if lq.where != nil {
		where = " where " + at(lq.where)
	}
	if fromFirst {
		return "(" + from + " select " + list + where + tail + ")"
	}
	return "(select " + list + " " + from + where + tail + ")"
}

// exists is EXISTS of a query over a list of the row. Its select list is not
// computed, and holds a conversion that fails, sometimes (existsList).
func (g *maker) exists() (*node, bool) {
	lq, ok := g.overList()
	if !ok {
		return nil, false
	}
	var kids []*node
	list := oneOf(g.r, []string{"1", "1", "1", "*", lq.elem.node.form})
	if chance(g.r, 0.15) {
		n := g.unconverted(existsList, lq)
		kids = append(kids, n)
		list = "{0}"
	}
	n := call(scalar(kBool), "exists "+lq.write(list, chance(g.r, 0.1), "", &kids), kids...)
	n.subquery = lq
	return n, true
}

// valueQuery is a query in the place of a value over a list of the row, which
// gives one row: an aggregate of the elements, or the first of them in an order.
func (g *maker) valueQuery() (operand, bool) {
	lq, ok := g.overList()
	if !ok {
		return operand{}, false
	}
	e, t := lq.elem.node.form, lq.elem.node.typ
	values := lq.elem.values
	sorts := isScalar(t.kind) && t.kind != kNull && t.plain()
	var kids []*node
	var n *node
	switch k := g.r.IntN(10); {
	case k < 3 || !sorts:
		n = call(scalar(kInt), lq.write("count(*)", chance(g.r, 0.2), "", &kids), kids...)
		values = g.counts()
	case k < 6:
		f := oneOf(g.r, []string{"max", "min"})
		n = call(t, lq.write(f+"("+e+")", false, "", &kids), kids...)
	case k < 8 || t.kind != kText:
		tail := " order by " + e + oneOf(g.r, []string{"", " desc"}) + " limit 1"
		n = call(t, lq.write(e, false, tail, &kids), kids...)
	default:
		n = call(scalar(kText), lq.write("string_agg("+e+", ', ' order by "+e+")", false, "", &kids), kids...)
		values = nil
	}
	n.subquery = lq
	return operand{node: n, values: values}, true
}
