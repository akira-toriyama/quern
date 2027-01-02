package gen

import (
	"math/rand/v2"
	"slices"
	"strings"
)

// Case is an input and a query over it.
type Case struct {
	Seed  uint64
	Index int
	// Error is the kind of the error that quern has to stop with, or "".
	Error string

	// zone is the time zone of the query, or "" for oracle.Zone.
	zone  string
	input *input
	query *query
	// bad is what quern has to stop at if there is an Error, and stops is the
	// difference that lets DuckDB run it, or "".
	bad   *node
	stops string
}

// perInput is how many cases follow one another with the same input. DuckDB takes
// longer to read an input than to answer a query.
const perInput = 20

// stage is the last stage of docs/design.md whose SQL is made.
const stage = 3

// New makes the case with this number. The same seed and the same number always
// make the same case.
func New(seed uint64, index int) *Case {
	in := newInput(rand.New(rand.NewPCG(seed, uint64(index/perInput)*2+1)))
	c := &Case{Seed: seed, Index: index, input: in}
	g := &maker{r: rand.New(rand.NewPCG(seed, uint64(index)*2)), in: in, cols: in.columns(), stage: stage, table: "stdin", key: uniqueKey}
	g.beyond = slices.ContainsFunc(in.rows, beyondDouble)
	c.query = g.query()
	if chance(g.r, spoiled) {
		g.spoil(c)
	}
	g.shown(c)
	return c
}

// shown puts a date of the input beside a text into the select list of some
// queries: `coalesce(day, '-')`, which quern has as the string of the input or
// the text, and which a query only prints and passes on (D-022). So it goes in
// after every other choice, where nothing reads it: no alias, no key, and no
// query around it. A query with DISTINCT, ORDER BY ALL or groups would read it,
// and has none. For the dates of a list, the item is a list of them.
func (g *maker) shown(c *Case) {
	q := c.query
	if c.Error != "" || q.grouped || q.distinct || q.orderAll {
		return
	}
	g.scope = g.rows
	var n *node
	// Few inputs have a list of dates, so it goes first where one has.
	if l, ok := g.find(func(o operand) bool { return o.node.place && o.kind() == kList && o.node.typ.elem.kind == kDate }); ok && chance(g.r, 0.4) {
		text := oneOf(g.r, defaults)
		n = call(&typ{kind: kList, elem: scalar(kText)}, "list_transform({0}, lambda x: coalesce(x, "+text+"))", l.node).
			inDuckDB("D-022", "list_transform({0}, lambda x: coalesce(x::varchar, "+text+"))")
	} else if d, ok := g.find(func(o operand) bool { return o.node.place && o.kind() == kDate }); ok && chance(g.r, 0.04) {
		n = dateOrDefault(g.r, d.node)
	} else {
		return
	}
	q.items = append(slices.Clone(q.items), item{expr: n, alias: "shown"})
}

// spoiled is the share of the cases that spoil puts a mistake into. It grows with
// the mistakes: it was 0.02 with 11 of them, and with 27, each came into about 6
// of 8,000 cases on the average, and some into one or none.
const spoiled = 0.06

// Input is the JSON.
func (c *Case) Input() string { return c.input.json() }

// SQL is the query.
func (c *Case) SQL() string { return c.sql(false) }

// DuckDB is the query whose result in DuckDB is the right one for SQL. It is the
// same query unless a listed difference applies.
func (c *Case) DuckDB() string { return c.sql(true) }

// Ordered says that the query settles the order of the rows.
func (c *Case) Ordered() bool { return c.query.ordered() }

func (q *query) ordered() bool { return len(q.order) > 0 || q.orderAll }

// Failing is the form of the first conversion in the query that fails, or "".
// With one, each of the two programs stops or not by the rows that it computes
// the conversion for. A conversion where neither has to compute it, as in a
// column that the outer query does not read, comes after the others, and one in
// a query of WITH that no query reads comes last, whatever its form: the report
// names the form where the program more likely stopped.
func (c *Case) Failing() string {
	for _, forms := range [][]string{c.query.computed().failures(), c.failures()} {
		for _, form := range forms {
			if !slices.Contains(unneeded, form) {
				return form
			}
		}
		if len(forms) > 0 {
			return forms[0]
		}
	}
	return ""
}

// listedStop returns the difference of docs/duckdb-differences.md by which only
// one of the two stops at a conversion that fails, or "", and the rule that found
// it: the name in parentheses below, which -rules of the program prints. A query
// of WITH that no query reads counts for none: neither computes it.
//
//   - D-038, only quern: the value of an IN is a constant, and so is an element
//     after the conversion (inTheListWithItsValue). DuckDB takes the rest of the
//     list out.
//   - D-009, only quern: the query reads a place that no row has, which DuckDB
//     is given as the word null, as unnest([]) or as NULLs (readsTheEmpty).
//     DuckDB decides a condition on it before it reads a row, and computes less
//     than quern, which reads the place in each row. With the SQL of quern,
//     DuckDB stops too.
//   - D-049, only DuckDB: the conversion is in a list after IN whose value is
//     null in every row, in an aggregate or a key (inAFold). quern computes no
//     element there. It comes before the rules of D-029, which look for an AND
//     and not for the conversion: after them, andInHaving listed two cases of
//     seeds 31 and 33 (of 100,000 each) as D-029, whose one conversion was such a
//     list, in a key and in FILTER, beside a HAVING that reads keys and a WHERE.
//   - D-029, only DuckDB: the conversion is in one side of an AND of the WHERE
//     (andText). quern drops a row that the other side does not keep. An AND of
//     the select list counts if the WHERE names its alias, so any AND in the query
//     does here. So does an AND of HAVING, and HAVING beside a WHERE
//     (andInHaving), and an AND in a query in FROM or of WITH that has a WHERE,
//     also in a query in the FROM of such a query (innerAnd). So does a WHERE of
//     such a query with the conversion, beside a side of the WHERE or of the
//     HAVING of a query around it that DuckDB tests in that query, as one more
//     side of the AND of its WHERE (sideIntoInner).
//   - D-009 or D-010, only DuckDB: the conversion is in a side of WHERE that reads
//     no column, beside a query inside an expression that DuckDB is given as
//     unnest([]) and that reads no column of the row (whereBesideTheEmpty).
//     DuckDB computes the side once, also where no row reaches the WHERE.
//   - D-049, only DuckDB: the conversion is in a side of WHERE that DuckDB
//     computes before the last unnest of FROM (beforeTheUnnest). quern computes
//     it for the rows that the unnest makes.
//   - D-049, only DuckDB: the query groups by an unnest of the select list, and
//     the conversion is in a side of HAVING that reads other keys alone
//     (havingBeforeTheOpened). DuckDB computes the side before that unnest, and
//     quern for the groups.
//   - D-009 or D-010, only DuckDB: the conversion is in the WHERE of a query
//     inside an expression whose unnest DuckDB is given as unnest([])
//     (emptyAsked). DuckDB computes it, and quern computes it for no element.
//   - D-009 or D-010, only DuckDB: the conversion is in a list after IN whose
//     value is null in every row, beside a query inside an expression that
//     DuckDB is given as unnest([]) and that reads no column of the row
//     (inBesideTheEmpty). DuckDB computes the list there, and quern computes
//     none of it.
//   - D-009 or D-010, only DuckDB: the conversion is in a side of HAVING that
//     DuckDB computes before an unnest that it is given as unnest([])
//     (havingBeforeTheEmpty). It refuses the query that quern runs.
//   - D-009 or D-010, only DuckDB: the conversion is beside a place in a column
//     of nulls, outside WHERE of a query with groups, DISTINCT, ORDER BY or
//     LIMIT, and FROM ends in outer joins of unnests that DuckDB is given as
//     unnest([]) (besideNullsAfterTheEmpty). DuckDB computes the conversion
//     there, and quern computes no other side of such a place.
//   - D-023, only DuckDB: the input is nested, and the conversion is in the
//     select list of a query in FROM or of WITH. DuckDB is given a query with
//     unnest in the place of `stdin.tasks`, and computes the list of the query
//     over it before the WHERE of the query around that (innerFails).
//   - D-049, only DuckDB: the conversion is in the select list of the query in
//     FROM or of WITH that the query reads, where DuckDB may compute it for rows
//     or columns that the query does not need (computesInner). quern computes a
//     column only where the query reads it, for the rows that its WHERE keeps.
//   - D-049, only DuckDB: the conversion is in the WHERE of a query inside an
//     item of the select list of a query in FROM or of WITH, and a later item of
//     that select list holds a query inside too (innerAskedBefore). DuckDB
//     computes every such query but the last for every row of the query in FROM,
//     before the WHERE around it, and quern for the rows that the WHERE keeps.
//   - D-049, only DuckDB: the conversion is in the WHERE of a query inside an
//     expression beside a side of an OR or an AND that may have its value without
//     a row (askedBesideTheSettled). quern takes the OR or AND out, and DuckDB
//     computes the query for every row first.
//   - D-049, only DuckDB: the select list and ORDER BY hold the conversion twice,
//     also by the alias of an item (twice). DuckDB computes it once for every row,
//     before the rest.
func (c *Case) listedStop(quern bool) (diff, rule string) {
	forms := c.query.computed().failures()
	switch q := c.query; {
	case quern && slices.Contains(forms, inTheListWithItsValue):
		return "D-038", "inTheListWithItsValue"
	case quern && c.query.computed().readsTheEmpty():
		return "D-009", "readsTheEmpty"
	case !quern && slices.Contains(forms, inAFold):
		return "D-049", "inAFold"
	case !quern && q.where != nil && strings.Contains(strings.ToLower(c.andText()), " and "):
		return "D-029", "andText"
	case !quern && c.innerAnd():
		return "D-029", "innerAnd"
	case !quern && q.sideIntoInner():
		return "D-029", "sideIntoInner"
	case !quern && q.andInHaving():
		return "D-029", "andInHaving"
	case !quern && q.whereBesideTheEmpty() != "":
		return q.whereBesideTheEmpty(), "whereBesideTheEmpty"
	case !quern && q.beforeTheUnnest():
		return "D-049", "beforeTheUnnest"
	case !quern && q.havingBeforeTheOpened():
		return "D-049", "havingBeforeTheOpened"
	case !quern && q.emptyAsked() != "":
		return q.emptyAsked(), "emptyAsked"
	case !quern && q.inBesideTheEmpty() != "":
		return q.inBesideTheEmpty(), "inBesideTheEmpty"
	case !quern && c.input.shape == nested && q.innerFails():
		return "D-023", "innerFails"
	case !quern && q.computesInner() && q.innerFails():
		return "D-049", "computesInner"
	case !quern && q.innerAskedBefore():
		return "D-049", "innerAskedBefore"
	case !quern && q.askedBesideTheSettled():
		return "D-049", "askedBesideTheSettled"
	case !quern && q.twice():
		return "D-049", "twice"
	case !quern && q.besideNullsAfterTheEmpty() != nil:
		return q.besideNullsAfterTheEmpty().call.diff, "besideNullsAfterTheEmpty"
	case !quern:
		if empty := q.havingBeforeTheEmpty(); empty != nil {
			return empty.call.diff, "havingBeforeTheEmpty"
		}
	}
	return "", ""
}

// refusal is a listed difference by which DuckDB refuses a query that quern
// runs: DuckDB has no answer to compare that of quern with.
type refusal struct {
	// diff is the id of the difference, and rule the name of the check that found
	// its form in the query, which -rules of the program prints as it prints a
	// rule of listedStop.
	diff, rule string
	// says is a part of the error of DuckDB.
	says string
}

// listedRefusal returns the difference of docs/duckdb-differences.md by which
// DuckDB refuses the query and quern runs it, or nil. A query of WITH that no
// query reads counts for none: neither computes it.
//
//   - D-056: the body of a lambda or a list comprehension holds an aggregate
//     with another one in it (foldOfAPickInAPick). DuckDB 2.0.1 stops with an
//     internal error, and quern computes the aggregate over the rows of the
//     group, as outside the body.
func (c *Case) listedRefusal() *refusal {
	if c.query.computed().foldsAPickInAPick() {
		return &refusal{diff: "D-056", rule: "foldOfAPickInAPick", says: refusals["D-056"]}
	}
	return nil
}

// refusals has, for each listed difference by which DuckDB 2.0.1 refuses a query
// that quern runs, a part of the error of DuckDB. An expect of a list names one
// of them where DuckDB refuses the query so.
//
// D-056 is "INTERNAL Error: BoundReferenceExpression should not be used here
// yet!".
var refusals = map[string]string{"D-056": "BoundReferenceExpression should not be used here yet"}

// andInHaving reports that HAVING is an AND at its top, which quern splits into
// sides, or that a side of HAVING reads keys of GROUP BY beside a WHERE. quern
// tests such a side on the rows, as one side of an AND with the WHERE, and the
// sides of HAVING one after another, and stops at the first that is false (D-029).
// DuckDB puts such a side into the AND of the WHERE as well, and also one that it
// makes of `not (a or b)` (havingSides). quern computes that one for the groups,
// after the whole WHERE, so it counts only if it holds a conversion that fails
// (failsOnKeys): DuckDB computes that also for a row that the WHERE drops. An AND
// that HAVING reads by the alias of an item counts too (unaliasedSides). So does
// an AND inside a side that reads keys alone, also below an OR and without a
// WHERE: quern tests that side on the rows, where the AND is one of WHERE
// (andText). DuckDB computes the sides of such an AND from the left, and stops
// at `k = 0.25 or ('zz'::date is null and k = 2.5)` for a row with the key -2,
// and not at `k = 0.25 or (k = 2.5 and 'zz'::date is null)` (measured with
// DuckDB 2.0.1).
func (q *query) andInHaving() bool {
	if q.having == nil {
		return false
	}
	and := len(q.unaliasedSides(q.having)) > 1
	return and || q.where != nil && (slices.ContainsFunc(sides(q.having), q.readsKeysAlone) ||
		slices.ContainsFunc(q.havingSides(), q.failsOnKeys)) ||
		slices.ContainsFunc(sides(q.having), func(side *node) bool { return q.readsKeysAlone(side) && q.holdsAnd(side) })
}

// holdsAnd reports that n holds an AND, also in an item whose alias it reads.
func (q *query) holdsAnd(n *node) bool {
	return !q.through(n, func(n *node) bool { return n.form != "{0} and {1}" })
}

// beforeTheUnnest reports that a conversion fails in a side of an AND at the top
// of WHERE that reads no column of the last unnest of FROM. DuckDB computes such a
// side before that unnest, also for a row that the unnest leaves out, and quern
// for the rows that the unnest makes (D-049). A column of an unnest that DuckDB is
// given as unnest([]) is NULL in every row there, and DuckDB can take out what
// reads it, so reading it counts as reading none (readsTheColumn).
func (q *query) beforeTheUnnest() bool {
	if !slices.ContainsFunc(q.from, func(u *opened) bool { return !u.join.outer() }) {
		return false
	}
	last := q.from[len(q.from)-1]
	return slices.ContainsFunc(sides(q.where), func(side *node) bool {
		return !q.through(side, func(n *node) bool { return n.fails == "" }) && !q.readsTheColumn(side, last)
	})
}

// readsTheColumn reports that n reads the column of the unnest u in the form for
// DuckDB, also in the items whose aliases it reads. Of an unnest that DuckDB is
// given as unnest([]), it reads none. Of one whose elements DuckDB is given as
// NULLs (nullsInDuckDB), a field or an element of the column, as part.owner or
// part[1], reads none either: DuckDB knows that it is NULL, and takes out what
// reads it. It does not take out what reads the column itself (measured with
// DuckDB 2.0.1: of `where user::timestamp is null or part.owner = 'web'` beside
// `inner join unnest(list_transform(size, lambda e: null)) as w(part) on true`,
// it computes the cast for a row whose list is empty, and of `part = 'web'` it
// does not).
func (q *query) readsTheColumn(n *node, u *opened) bool {
	switch {
	case u.emptyInDuckDB():
		return false
	case u.nullsInDuckDB() && n.place && len(n.kids) == 1 && len(n.kids[0].kids) == 0 && n.kids[0].reads == u.column:
		return false
	case u.has(n.reads):
		return true
	case n.alias:
		if expr := q.aliasedBy(n); expr != nil && q.readsTheColumn(expr, u) {
			return true
		}
	}
	return slices.ContainsFunc(n.kids, func(kid *node) bool { return q.readsTheColumn(kid, u) })
}

// readsTheEmpty reports that the query, or a query in it, reads a place that no
// row has: a key of an object without keys in any row, or an element of a list
// without elements in any row, which DuckDB is given as the word null, or a
// field or an element of the column of an unnest of such a place or such a
// list, which DuckDB is given as unnest([]) or as NULLs (D-009). quern reads
// such a place in each row, as DuckDB does with the SQL of quern: there the
// value is a JSON, whose places DuckDB looks up in each row. The word null,
// unnest([]) and the NULLs are values that DuckDB knows before it reads a row,
// so it decides a condition on them without a row, and does not compute what
// that condition leaves out: a query in FROM below it, or the other side of an
// OR. DuckDB stops with the SQL of quern instead: no function, lambda or unnest
// takes a JSON, and a comparison converts the JSON in each row. Measured with
// DuckDB 2.0.1 on the 45 cases of seeds 1 and 2 (100,000 each) at which quern
// alone stopped and that read such a place: DuckDB refused 35 of them, and
// stopped at the conversion at which quern stopped in the other 10. So a stop of
// quern alone is D-009 there. The rule does not ask where the place is, so it
// also counts a stop that another form lets DuckDB leave out: of its 118 cases
// of seeds 1 to 5, DuckDB stopped at 117 with the forms of D-009 alone taken
// away, and ran 53646 of seed 4, whose place is in the select list alone, as
// `date_part('era', c) is null` of a column of nulls in an OR of WHERE was `null
// is null` for it (D-010). It refuses the SQL of quern there too.
func (q *query) readsTheEmpty() bool {
	for _, at := range append(q.allInner(), q) {
		var empty []string
		for _, u := range at.from {
			if u.call.diff == "D-009" {
				empty = append(empty, u.column)
			}
		}
		found := false
		at.own(func(n *node) bool {
			found = found || inTheEmpty(n, empty)
			return false
		})
		if found {
			return true
		}
	}
	return false
}

// inTheEmpty reports that n, or a node below it, is a place that no row has
// (readsTheEmpty). empty are the columns of the unnests around n that DuckDB is
// given as unnest([]) or as NULLs (D-009). A query inside an expression hides a
// column of the row by its own name.
func inTheEmpty(n *node, empty []string) bool {
	switch {
	case n == nil:
		return false
	case n.place && n.diff == "D-009" && n.duck == "null":
		return true
	case n.place && len(n.kids) == 1 && len(n.kids[0].kids) == 0 && n.kids[0].reads != "" && slices.Contains(empty, n.kids[0].reads):
		return true
	}
	inner := empty
	if lq := n.subquery; lq != nil {
		inner = slices.DeleteFunc(slices.Clone(empty), func(c string) bool { return c == lq.column })
		if lq.unnest.diff == "D-009" {
			inner = append(inner, lq.column)
		}
	}
	return slices.ContainsFunc(n.kids, func(kid *node) bool {
		if n.subquery != nil && kid != n.subquery.unnest {
			return inTheEmpty(kid, inner)
		}
		return inTheEmpty(kid, empty)
	})
}

// twice reports that the select list and ORDER BY hold a conversion that fails
// twice, also in the items whose aliases they read, as `'a' in (cast('zz' as
// date)::varchar, 'a') or …` in `… as is_late, is_late as x1, is_late or x1 not in
// (false)`. DuckDB computes such an expression once for every row, before the
// rest, and quern where the query needs it (D-049). An item or a key of ORDER
// BY that is an alias alone, as `r as q` or `order by r`, reads what DuckDB
// computed for the item, and does not count (measured with DuckDB 2.0.1). This
// is still wider than DuckDB: why it computes the conversion of `is_late or x1
// not in (false)` and not that of `is_late or is_late` is not known. It counts
// only where DuckDB alone stops.
func (q *query) twice() bool {
	seen := map[string]bool{}
	again := false
	note := func(n *node) bool {
		if n.fails != "" {
			again = again || seen[plainSQL(n)]
			seen[plainSQL(n)] = true
		}
		return !again
	}
	for _, it := range q.items {
		if !it.star && !it.expr.alias && !again {
			q.through(it.expr, note)
		}
	}
	for _, o := range q.order {
		if !o.expr.alias && !again {
			q.through(o.expr, note)
		}
	}
	return again
}

// havingBeforeTheEmpty returns the unnest of FROM before which DuckDB computes a
// side of HAVING with a conversion that fails, or nil. The side reads keys of
// GROUP BY alone (failsOnKeys), or keys and min or max of a value that DuckDB
// knows to be NULL (nullInDuckDB), which it computes as the constant NULL, as
// `min(piece[1])` in `k = 1 or (min(piece[1]) is null and 'zz'::date is null)`.
// The unnest is one that DuckDB is given as unnest([]) in a join that is not
// outer (emptyAfterTheLists). quern makes no row there, so no group to test the
// side for. DuckDB computes the side for each row that it makes before that
// unnest: those that the last unnest of a list makes, or the rows of the input
// if there is no such unnest (measured with DuckDB 2.0.1, with up to three
// unnests in each order and join, and of min and max with DISTINCT, FILTER and
// ORDER BY. Of `min(piece)`, of `min(coalesce(piece[1], 'a'))`, and of count and
// string_agg of `piece[1]`, it does not).
func (q *query) havingBeforeTheEmpty() *opened {
	empty := q.emptyAfterTheLists()
	if empty == nil || len(q.group) == 0 {
		return nil
	}
	null := func(n *node) bool {
		return n.folds && n.duck == "" && n.call != nil && (n.call.name == "min" || n.call.name == "max") &&
			slices.ContainsFunc(n.kids[:len(n.call.args)], q.nullInDuckDB)
	}
	if !slices.ContainsFunc(q.havingSides(), func(side *node) bool { return q.failsOnKeysBut(side, null) }) {
		return nil
	}
	return empty
}

// nullInDuckDB reports that DuckDB knows n to be NULL in every row: n is a field
// or an element of the column of an unnest of FROM that DuckDB is given as
// unnest([]), also one below another, as piece.owner[1], or a value of one and
// constants that is not a condition, as `try_strptime(piece[1], '%Y-%m-%d')` or
// `piece[1]::date`. DuckDB binds such a call as the constant NULL. coalesce
// gives a value of NULL, and so can a condition, as `piece[1] is null`.
func (q *query) nullInDuckDB(n *node) bool {
	switch {
	case n.place && len(n.kids) == 1 && len(n.kids[0].kids) == 0:
		return slices.ContainsFunc(q.from, func(u *opened) bool { return u.emptyInDuckDB() && n.kids[0].reads == u.column })
	case n.duck != "" || n.folds || n.alias || n.reads != "" || n.subquery != nil || n.typ.kind == kBool ||
		strings.Contains(n.form, "coalesce("):
		return false
	}
	null := false
	for _, kid := range n.kids {
		switch {
		case !null && q.nullInDuckDB(kid):
			null = true
		case !kid.fixed():
			return false
		}
	}
	return null
}

// besideNullsAfterTheEmpty returns the first of the unnests that end FROM, if a
// conversion that fails beside a place in a column of nulls (besidePlaceOfNulls)
// is outside WHERE of a query with groups, DISTINCT, ORDER BY or LIMIT, or nil.
// The unnests are outer joins that DuckDB is given as unnest([]), after an
// unnest that it is given as it is (outerEmptyAtTheEnd). DuckDB computes the
// conversion there for each row, as of `o.done = cast('2026-02-30' as
// date)::varchar` in `group by` beside `join unnest(tags) as u(elem) on true left
// join unnest([]) as w(part) on true`, where `o.done` is null in every row.
// quern computes no other side of such a place. Measured with DuckDB 2.0.1, in a
// key, an aggregate, its FILTER, HAVING, ORDER BY, below DISTINCT and below
// LIMIT: in WHERE and in the select list of a query without them, DuckDB does not
// compute the conversion, and neither does it beside a column of nulls, beside a
// comma, or where an unnest of a list follows. Why it computes the conversion is
// not known. This is wider than DuckDB: beside an element of a list of nulls, as
// `l[1]` of `[null]`, it does not compute the conversion either. It counts only
// where DuckDB alone stops.
func (q *query) besideNullsAfterTheEmpty() *opened {
	empty := q.outerEmptyAtTheEnd()
	if empty == nil || !q.folds() && len(q.order) == 0 && !q.orderAll && q.limit == "" {
		return nil
	}
	found := false
	note := func(n *node) bool {
		found = found || n.fails == besidePlaceOfNulls
		return !found
	}
	for _, it := range q.items {
		if !it.star {
			it.expr.all(note)
		}
	}
	for _, k := range q.group {
		k.expr.all(note)
	}
	q.having.all(note)
	for _, o := range q.order {
		o.expr.all(note)
	}
	if !found {
		return nil
	}
	return empty
}

// outerEmptyAtTheEnd returns the first of the unnests of FROM that DuckDB is
// given as unnest([]) in an outer join and that end FROM, if an unnest that DuckDB
// is given as it is comes before them, and no unnest follows a comma, or nil. Of
// `join unnest(tags) on true left join unnest([]) on true` it is the second. A
// comma joins after the other joins, so of `, unnest(tags) left join unnest([])
// on true` the left join is one of unnest(tags) alone.
func (q *query) outerEmptyAtTheEnd() *opened {
	end := len(q.from)
	for end > 0 && q.from[end-1].emptyInDuckDB() && q.from[end-1].join.outer() {
		end--
	}
	if end == len(q.from) || end == 0 || q.from[end-1].emptyInDuckDB() ||
		slices.ContainsFunc(q.from, func(u *opened) bool { return u.join == comma }) {
		return nil
	}
	return q.from[end]
}

// havingBeforeTheOpened reports that the query groups by an unnest of the select
// list, and that a side of HAVING with a conversion that fails reads other keys
// alone (failsOnKeys). DuckDB computes such a side before that unnest, also for a
// row whose list the unnest leaves out, as a list that is null or empty, and
// quern for the groups, which hold no such row (D-049, measured with DuckDB 2.0.1,
// with the unnest by its alias, by its number and as itself, and with unlist).
func (q *query) havingBeforeTheOpened() bool {
	if !slices.ContainsFunc(q.group, func(k groupKey) bool { return k.expr.opened() }) {
		return false
	}
	return slices.ContainsFunc(q.havingSides(), q.failsOnKeys)
}

// failsOnKeys reports that a side of HAVING reads keys of GROUP BY alone
// (readsKeysAlone), and holds a conversion that fails, also in the items whose
// aliases it reads.
func (q *query) failsOnKeys(side *node) bool { return q.failsOnKeysBut(side, nil) }

// failsOnKeysBut is failsOnKeys of the side without the nodes for which skip is
// true, if it is not nil: the side reads nothing and holds nothing in them.
func (q *query) failsOnKeysBut(side *node, skip func(*node) bool) bool {
	reads, alone, fails := false, true, false
	var walk func(n *node)
	walk = func(n *node) {
		if !alone || skip != nil && skip(n) {
			return
		}
		reads = reads || n.reads != "" && !n.alias
		fails = fails || n.fails != ""
		if n.folds || n.opens {
			alone = false
			return
		}
		if n.alias {
			if expr := q.aliasedBy(n); expr != nil {
				walk(expr)
			}
		}
		for _, kid := range n.kids {
			walk(kid)
		}
	}
	walk(side)
	return reads && alone && fails
}

// havingSides are the sides of HAVING that DuckDB tests as filters of their own,
// and may compute below the groups: those of the run of ANDs at its top (sides),
// those that it makes of a side that is a NOT (filters), and those of the other
// side of an OR of two whose one side is a constant (folded).
func (q *query) havingSides() []*node {
	var out []*node
	var add func(side *node)
	add = func(side *node) {
		out = append(out, q.filters(side)...)
		if other := folded(side); other != nil {
			for _, s := range sides(other) {
				add(s)
			}
		}
	}
	for _, side := range sides(q.having) {
		add(side)
	}
	return out
}

// folded returns the other side of an OR of two sides whose one side is a
// constant, or nil. DuckDB computes the constant before it plans the query, and
// takes the OR for the other side if the constant is FALSE or NULL (its rule
// ConjunctionSimplification), whose sides it then tests as filters of their own:
// of `weekofyear(date '2026-12-16') = 53 or (k and count(*) > 1)` beside
// unnest([]), it computes the key k for each row of the input (measured with
// DuckDB 2.0.1). A constant that holds a conversion that fails stays where it is:
// DuckDB cannot compute it. Of an OR of more sides, as `a or b or c` and `a or (b
// or c)`, DuckDB takes out one constant without asking again, and the OR stays
// (measured, of `false or false or (k and count(*) > 1)`). Without the value of
// the constant, which only FALSE or NULL makes the other side, this is wider than
// DuckDB, and counts only where DuckDB alone stops.
func folded(side *node) *node {
	const or = "{0} or {1}"
	if side.form != or || side.kids[0].form == or || side.kids[1].form == or {
		return nil
	}
	constant := func(n *node) bool {
		return n.fixed() && n.all(func(m *node) bool { return m.fails == "" && m.subquery == nil })
	}
	switch a, b := side.kids[0], side.kids[1]; {
	case constant(a) && !constant(b):
		return b
	case constant(b) && !constant(a):
		return a
	}
	return nil
}

// filters are the filters that DuckDB makes of a side of HAVING. It writes
// `not (a or b)` as `not a and not b`, and so tests `not a` and `not b` as
// filters of their own, unless a conversion in a or b may fail where HAVING
// computes it (failsAboveTheKeys): its rule NotConjunctionSimplification leaves
// a conjunction that can throw as it is. `not (not (a and b))` becomes
// `not (not a or not b)`, and so `not not a` and `not not b`. A NOT of an AND,
// and a side that reads an item that is an AND, stay one side. Measured with
// DuckDB 2.0.1, beside an unnest of the select list that GROUP BY names and
// beside unnest([]): the conversion of a key that `not (count(*) > 5 or x <
// '2000-01-01')` reads stops DuckDB at a row that the unnest leaves out, and
// that of an item that is no key does not.
func (q *query) filters(side *node) []*node {
	if side.form != "not {0}" || q.failsAboveTheKeys(side.kids[0]) {
		return []*node{side}
	}
	switch inner := side.kids[0]; inner.form {
	case "{0} or {1}":
		not := func(n *node) *node { return op(notLevel, side.typ, "not {0}", []int{notLevel}, n) }
		return append(q.filters(not(inner.kids[0])), q.filters(not(inner.kids[1]))...)
	case "not {0}":
		var out []*node
		for _, s := range sides(inner.kids[0]) {
			out = append(out, q.filters(s)...)
		}
		return out
	}
	return []*node{side}
}

// failsAboveTheKeys reports that a conversion that fails is in n where HAVING
// computes it: outside the keys of GROUP BY, which DuckDB computes below the
// groups, and binds HAVING to where it names them as they are or by the alias of
// their item. An alias of another item stands for its expression. DuckDB leaves
// `not (a or b)` as it is also for a cast that can throw and does not fail here,
// as `max(n)::int` (measured), which filters splits: DuckDB then computes the
// side above the groups, as quern does, and a count by such a side could list a
// stop at another part of the query.
func (q *query) failsAboveTheKeys(n *node) bool {
	switch {
	case q.isKey(n):
		return false
	case n.alias:
		if expr := q.aliasedBy(n); expr != nil {
			return q.failsAboveTheKeys(expr)
		}
	case n.fails != "":
		return true
	}
	return slices.ContainsFunc(n.kids, q.failsAboveTheKeys)
}

// isKey reports that n is a key of GROUP BY, with or without parentheses.
func (q *query) isKey(n *node) bool {
	return slices.ContainsFunc(q.group, func(k groupKey) bool { return k.expr == n || plainSQL(k.expr) == plainSQL(n) })
}

// aliasedBy returns the expression of the item whose alias n is, or nil.
func (q *query) aliasedBy(n *node) *node {
	for _, it := range q.items {
		if !it.star && it.alias != "" && name(it.alias) == n.form {
			return it.expr
		}
	}
	return nil
}

// emptyAfterTheLists returns the first unnest of FROM that DuckDB is given as
// unnest([]) in a join that is not outer, if after the last unnest of a list (one
// that DuckDB is given as it is), or nil. DuckDB computes a filter on the keys of
// the input as soon as the last unnest of a list makes its rows, which may be
// below a later unnest([]). Of `, unnest(tags), unnest([])` it is the second:
// DuckDB computes the filter for each element of tags. Of
// `, unnest([]), unnest(tags)` it is none: DuckDB computes the filter after
// unnest(tags), for no row.
func (q *query) emptyAfterTheLists() *opened {
	var empty *opened
	for _, u := range q.from {
		switch {
		case !u.emptyInDuckDB():
			if empty != nil {
				return nil
			}
		case empty == nil && !u.join.outer():
			empty = u
		}
	}
	return empty
}

// emptyInDuckDB reports that DuckDB is given the unnest as unnest([]), for a
// listed difference.
func (u *opened) emptyInDuckDB() bool { return strings.HasSuffix(u.call.duck, "([])") }

// nullsInDuckDB reports that DuckDB is given the elements of the unnest as NULLs,
// with list_transform, for a list that is empty in every row (D-009).
func (u *opened) nullsInDuckDB() bool { return strings.Contains(u.call.duck, "lambda e: null") }

// readsKeysAlone reports that a side of HAVING reads a column of the input and no
// aggregate, also in the items whose aliases it reads. Such a side reads keys of
// GROUP BY alone.
func (q *query) readsKeysAlone(side *node) bool {
	reads := false
	alone := q.through(side, func(n *node) bool {
		reads = reads || n.reads != "" && !n.alias
		return !n.folds && !n.opens
	})
	return reads && alone
}

// unaliasedSides are the sides of n, and in the place of one that is the alias of
// an item, the sides of the item. DuckDB takes them for sides of HAVING, and
// tests them in its own order, as it tests those of an AND that HAVING holds.
// quern computes the item for each group as it is written, from the left, and
// stops at its first side that is false (D-029, measured with DuckDB 2.0.1: of
// `count(*) > 1 and v::date > '2025-01-01' as ok`, `having ok` stops DuckDB
// alone where v is no date).
func (q *query) unaliasedSides(n *node) []*node {
	var out []*node
	for _, side := range sides(n) {
		if expr := q.aliasedBy(side); side.alias && expr != nil {
			out = append(out, q.unaliasedSides(expr)...)
		} else {
			out = append(out, side)
		}
	}
	return out
}

// sides are the sides of the run of ANDs at the top of n, which DuckDB tests as
// filters of their own, also where parentheses group them.
func sides(n *node) []*node {
	switch {
	case n == nil:
		return nil
	case n.form == "{0} and {1}":
		return append(sides(n.kids[0]), sides(n.kids[1])...)
	}
	return []*node{n}
}

// through calls note for n and everything below it, as all does, and for the
// expression of each item whose alias it meets.
func (q *query) through(n *node, note func(*node) bool) bool {
	return n.all(func(n *node) bool {
		if !note(n) {
			return false
		}
		if !n.alias {
			return true
		}
		if expr := q.aliasedBy(n); expr != nil {
			return q.through(expr, note)
		}
		return true
	})
}

// andText is the part of the query in which an AND counts for D-029: the WHERE of
// a query with groups, whose aliases WHERE cannot name, and else all of it but a
// query of WITH that no query reads.
func (c *Case) andText() string {
	if c.query.grouped {
		return c.query.where.sql(anyLevel, false)
	}
	return c.write(c.query.computed(), false)
}

// innerAnd reports that a query in FROM or of WITH has a WHERE and an AND, which
// counts for D-029 as one of the query does, at every depth: in a query in the
// FROM of such a query too. DuckDB 2.0.1 stops at a conversion in a side of an
// AND in such a WHERE for a row that the other side drops, as in the WHERE of the
// query, and quern drops the row (measured with two queries in FROM, one in the
// other, of `meta[1]::bigint is null and 3 = any(due)`). Only a query that has a
// WHERE counts, also where it holds an AND outside it, as in its select list. Its
// text holds the query in its FROM, as andText does.
func (c *Case) innerAnd() bool {
	return slices.ContainsFunc(c.query.computed().allInner(), func(q *query) bool {
		return q.where != nil && strings.Contains(strings.ToLower(c.write(q, false)), " and ")
	})
}

// sideIntoInner reports that a conversion fails in the WHERE of a query in FROM
// or of WITH, and that a side of the WHERE of a query around it, or a side of
// its HAVING that reads keys of GROUP BY alone, comes into that inner query.
// DuckDB 2.0.1 takes such a side into the query that the WHERE reads the rows
// of, also through the queries between the two, and there it is one more side
// of the AND of the inner WHERE, which DuckDB tests in its own order. quern
// tests first the sides that it takes into the inner query, and leaves out a
// row that they drop (D-029). So `select id from (select id, ok from stdin where
// v::date > '2025-01-01') as t where ok::double = 1` stops DuckDB alone at a row
// whose v is no date and whose ok is false, and so does `having ok::double = 1`
// after `group by ok` (measured).
//
// The rule follows what was measured, and not all of it: quern takes in the
// sides that cannot fail by their form, and stops beside any other, where
// DuckDB may run the query. The rule does not ask which of the two a side is,
// because it counts only where DuckDB alone stops. It leaves out the forms in
// which both were measured to stop, so a stop of DuckDB alone is "to fix"
// there:
//
//   - A side with `= any`, with a query inside an expression or with a lambda
//     stays where it is. So does a side of HAVING in a query that groups by an
//     unnest of the select list.
//   - No side comes into a query from above its LIMIT or OFFSET, nor from above
//     a select list or an ORDER BY with a query inside an expression.
//   - A query with an unnest in its FROM, or with a query inside an expression
//     in its WHERE, lets none into the query that it reads. One with `= any` in
//     its WHERE lets the sides of that WHERE through, and not those of the
//     queries around it.
//   - A WHERE with both `= any` and a query inside an expression is asked none.
//
// Both stop too where a query inside an expression is in another side of the
// AND of the inner WHERE than the conversion, as `v::date > '2025-01-01' and
// exists (…)` (measured). The rule does not leave that out: the AND is in the
// text of the query, so innerAnd counts a stop of DuckDB alone there before
// this rule is asked.
func (q *query) sideIntoInner() bool {
	inside := func(n *node) bool { return !n.all(func(n *node) bool { return n.subquery == nil }) }
	plain := func(side *node) bool {
		return !side.asks() && side.all(func(n *node) bool { return n.picks == nil })
	}
	// comes says that a side of a query above comes into at.
	comes := false
	for at := q; at != nil; at = at.source.readOrNil() {
		if at.limit != "" || at.offset != "" ||
			slices.ContainsFunc(at.items, func(it item) bool { return !it.star && inside(it.expr) }) ||
			slices.ContainsFunc(at.order, func(o order) bool { return inside(o.expr) }) {
			comes = false
		}
		both := inside(at.where) && !at.where.all(func(n *node) bool { return !strings.Contains(n.form, "= any(") })
		if comes && !both && !at.through(at.where, func(n *node) bool { return n.fails == "" }) {
			return true
		}
		switch {
		case len(at.from) > 0 || inside(at.where):
			comes = false
		default:
			opened := slices.ContainsFunc(at.group, func(k groupKey) bool { return k.expr.opened() })
			comes = comes && !at.where.asks() || slices.ContainsFunc(sides(at.where), plain) ||
				!opened && slices.ContainsFunc(sides(at.having), func(side *node) bool { return plain(side) && at.readsKeysAlone(side) })
		}
	}
	return false
}

// failures are the forms of all the conversions in the query that fail.
func (c *Case) failures() []string { return c.query.failures() }

// failures are the forms of all the conversions in q that fail, also in the
// queries inside it.
func (q *query) failures() []string {
	var forms []string
	note := func(n *node) bool {
		if n.fails != "" {
			forms = append(forms, n.fails)
		}
		return true
	}
	q.each(note)
	return forms
}

// each calls note for every node of the query, as all does, and of the queries
// inside it.
func (q *query) each(note func(*node) bool) {
	for _, inner := range q.inner() {
		inner.each(note)
	}
	q.own(note)
}

// own calls note for every node of the query, as all does, but not for those of
// the queries in its FROM or of WITH.
func (q *query) own(note func(*node) bool) {
	for _, u := range q.from {
		u.call.all(note)
	}
	for _, it := range q.items {
		it.expr.all(note)
	}
	q.where.all(note)
	for _, k := range q.group {
		k.expr.all(note)
	}
	q.having.all(note)
	for _, o := range q.order {
		o.expr.all(note)
	}
}

// Differences are the ids of docs/duckdb-differences.md that make DuckDB another
// query than SQL, or that make quern stop. Another form in a query of WITH that no
// query reads changes no answer: neither computes it.
func (c *Case) Differences() []string {
	found := map[string]bool{}
	note := func(n *node) bool {
		if n.duck != "" {
			found[n.diff] = true
		}
		return true
	}
	c.query.computed().each(note)
	for _, it := range c.query.items {
		if it.star && twins(c.input.columns()) {
			found["D-015"] = true
		}
	}
	for _, o := range c.query.order {
		if o.value.typ.kind == kMixed {
			found["D-013"] = true
		}
	}
	if c.input.shape == nested {
		found["D-023"] = true
	}
	if c.stops != "" {
		found[c.stops] = true
	}
	var ids []string
	for id := range found {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (g *maker) query() *query {
	q := &query{upper: chance(g.r, 0.2), fromFirst: chance(g.r, 0.05), comma: chance(g.r, 0.03)}
	g.source(q)
	if q.source == nil && chance(g.r, 0.1) {
		q.table, g.table = "t", "t"
	}
	g.queries = g.stage >= 3
	defer g.finish(q)
	g.scope = g.places()
	g.fromUnnests(q)
	g.fromEach(q)
	columns := len(g.scope)
	g.rows = g.scope[:columns:columns]
	if g.stage >= 2 && chance(g.r, 0.3) {
		g.grouped(q)
		return q
	}
	q.distinct = g.stage >= 2 && chance(g.r, 0.08)
	q.items = g.items(itemRules, true)
	if len(q.items) == 0 {
		q.items = []item{{star: true}}
	}
	if chance(g.r, 0.75) {
		q.where, _ = g.condition()
	}
	g.scope = g.scope[:columns]
	// Without keys that tell every two rows apart, the rows stay in any order.
	// DISTINCT orders a row by the first of the rows that make it, and after an
	// unnest of FROM, DuckDB can make them in another order than quern.
	last, settles := g.settlers(q)
	if !settles || q.distinct && len(q.from) > 0 {
		return q
	}
	switch {
	case g.stage >= 2 && chance(g.r, 0.04) && g.sortsAll(q):
		q.orderAll, q.orderTail = true, g.direction()
	case chance(g.r, 0.5):
		q.order, q.settle = g.order(q.items, last, false), len(last)
	}
	g.cut(q)
	if q.unsettled() {
		q.order, q.settle = nil, len(last)
		for _, n := range last {
			q.order = append(q.order, order{expr: n, value: n})
		}
	}
	return q
}

// unsettled reports that LIMIT or OFFSET may cut the rows anywhere. DuckDB warns of
// it if there is no ORDER BY and it plans a part of the query as a join, which
// `= any(…)` is. Without a join the rows keep the order of the input, but for
// groups and distinct rows, whose order DuckDB leaves open (D-007). So do the rows
// of a query in FROM or of WITH that the query reads.
func (q *query) unsettled() bool {
	if q.ordered() || q.limit+q.offset == "" {
		return false
	}
	for r := q; r != nil; r = r.source.readOrNil() {
		if r.distinct || len(r.group) > 0 || r.unnests() || r.where.asks() || slices.ContainsFunc(r.items, func(it item) bool { return !it.star && it.expr.asks() }) {
			return true
		}
	}
	return false
}

// aliases are names that no key has.
var aliases = []string{"k", "x1", "Total", "out put", "from", "flag", "条件", "is_late"}

// items makes the select list from the rules, or none if no rule made an item.
// An item can use the alias of one before it. hide lets an alias be the name of a
// column, which ORDER BY then reads as the alias.
func (g *maker) items(rules []rule[item], hide bool) []item {
	names := g.r.Perm(len(aliases))
	var items []item
	for range 1 + g.r.IntN(4) {
		it, ok := choose(g, rules)
		if !ok || g.grouping && !it.star && (asksAnAlias(it.expr, items, false) || g.asksTheUnnested(it.expr)) {
			continue
		}
		// An alias keeps DuckDB from naming the item by its key (asksAnAlias).
		named := g.grouping && !it.star && asksAnAlias(it.expr, items, true)
		if !it.star && (it.alias == "" && (chance(g.r, 0.5) || named) || it.expr.reads == "" && (it.expr.differs() || chance(g.r, 0.9))) {
			it.alias = aliases[names[len(items)]]
			if c := oneOf(g.r, g.cols); hide && chance(g.r, 0.08) && c.name != g.key && !twins(g.cols) && !slices.Contains(g.hidden, c.name) &&
				!slices.ContainsFunc(items, func(o item) bool { return !o.star && o.alias == "" && columnNamed(o.expr, c.name) }) {
				it.alias = c.name
				g.hidden = append(g.hidden, c.name)
			} else if !it.expr.asks() && !it.expr.opened() {
				// DuckDB does not let another item use an alias of a subquery, and
				// WHERE reads no alias of an unnest.
				alias := leaf(it.expr.typ, name(it.alias))
				alias.place, alias.alias, alias.old = it.expr.place, true, it.expr.holdsOld()
				g.scope = append(g.scope, operand{node: alias, column: it.alias})
			}
			it.bare = chance(g.r, 0.1)
		}
		if !it.star && it.alias == "" && slices.ContainsFunc(g.hidden, func(c string) bool { return columnNamed(it.expr, c) }) {
			continue
		}
		items = append(items, it)
	}
	return items
}

// columnNamed reports that n is the column of this name, in any case, which is
// also the name of the item that is n without an alias. An alias that has the
// name of a column and an item that is the column do not stand side by side:
// which of the two ORDER BY reads depends on their order and their spelling in
// DuckDB 2.0.1. Of `e as steps, STEPS` and of `e as steps, Steps`, it reads the
// column, and of `e as steps, steps` and of `STEPS, e as steps`, the alias
// (measured). Seed 5 made such a case (59211) of 100,000, whose ORDER BY steps
// the generator took for the alias.
func columnNamed(n *node, column string) bool {
	return len(n.kids) == 0 && !n.alias && n.reads != "" && strings.EqualFold(n.reads, column)
}

// itemRules are what a select list can hold.
var itemRules = []rule[item]{
	{1, 12, "star", func(*maker) (item, bool) { return item{star: true}, true }},
	{1, 6, "star without columns", func(g *maker) (item, bool) {
		it := item{star: true}
		for _, i := range g.r.Perm(len(g.cols))[:g.r.IntN(len(g.cols))] {
			it.exclude = append(it.exclude, g.cols[i].name)
		}
		return it, true
	}},
	{1, 40, "column", func(g *maker) (item, bool) {
		o, ok := g.find(func(o operand) bool { return o.node.reads != "" })
		return item{expr: o.node}, ok
	}},
	{3, 2, "the row as one value", (*maker).rowItem},
	{1, 40, "value", func(g *maker) (item, bool) {
		o, ok := choose(g, operands)
		return item{expr: o.node}, ok
	}},
	{1, 14, "condition", func(g *maker) (item, bool) {
		g.depth = 1
		defer func() { g.depth = 0 }()
		n, ok := g.condition()
		return item{expr: n}, ok
	}},
	{1, 3, "literal", func(g *maker) (item, bool) {
		return item{expr: oneOf(g.r, []*node{
			g.nullLiteral(), leaf(scalar(kText), "'x'"), leaf(scalar(kInt), "1"), leaf(scalar(kDouble), "2.5"), leaf(scalar(kBool), "true"),
		})}, true
	}},
	{3, 9, "unnest", (*maker).unnestItem},
}

// order makes the keys of ORDER BY. The keys last come at the end, so that there
// are no ties: DuckDB promises nothing about them. They are the unique key, or the
// keys of GROUP BY. items says that the other keys name items, by their alias or
// their number: beside GROUP BY ALL, DuckDB refuses an expression of a key.
func (g *maker) order(items []item, last []*node, itemsOnly bool) []order {
	var keys []order
	for range g.r.IntN(3) {
		o, ok := choose(g, []rule[order]{
			{1, 70, "value", func(g *maker) (order, bool) {
				if itemsOnly {
					return order{}, false
				}
				o, ok := choose(g, operands)
				return order{expr: o.node, value: o.node}, ok && !g.reads(o.node, g.hidden)
			}},
			{1, 15, "alias", func(g *maker) (order, bool) {
				it := oneOf(g.r, items)
				// DuckDB would order a column that mixes types by an unnest in
				// its form (D-013).
				if it.alias == "" || it.expr.opened() && it.expr.typ.kind == kMixed {
					return order{}, false
				}
				return order{expr: leaf(it.expr.typ, name(it.alias)), value: it.expr}, true
			}},
			{1, 10, "number", func(g *maker) (order, bool) {
				// A star before it would move the number.
				i := g.r.IntN(len(items))
				if slices.ContainsFunc(items[:i+1], func(it item) bool { return it.star }) || items[i].expr.opened() && items[i].expr.typ.kind == kMixed {
					return order{}, false
				}
				return order{expr: leaf(items[i].expr.typ, itoa(i+1)), value: items[i].expr}, true
			}},
			{1, 8, "condition", func(g *maker) (order, bool) {
				if itemsOnly {
					return order{}, false
				}
				g.depth = 2
				defer func() { g.depth = 0 }()
				n, ok := g.condition()
				// DuckDB refuses an alias inside `= any(…)` beside an aggregate.
				return order{expr: n, value: n}, ok && !g.reads(n, g.hidden) && (!g.grouping || !n.asks() || !n.aliased()) && !g.joinsAKey(n)
			}},
		})
		if ok && sortable(o.value) && (!itemsOnly || o.value.typ.kind != kMixed) && (!g.grouping || !asksAnAlias(o.expr, items, false) && !g.asksTheUnnested(o.expr)) {
			o.tail = g.direction()
			keys = append(keys, o)
		}
	}
	for _, n := range last {
		keys = append(keys, order{expr: n, value: n, tail: g.direction()})
	}
	return keys
}

func operandNamed(scope []operand, key string) *node {
	return scope[slices.IndexFunc(scope, func(o operand) bool { return o.node.reads == key })].node
}

func (g *maker) reads(n *node, keys []string) bool {
	return !n.all(func(n *node) bool { return !slices.Contains(keys, n.reads) })
}

// sortable reports that quern and DuckDB can be made to agree on the order of the
// values. A constant orders nothing, and DuckDB refuses most of them. An aggregate
// is no constant.
func sortable(n *node) bool {
	if n.all(func(n *node) bool { return n.reads == "" && !n.folds }) || n.fixed() {
		return false
	}
	return n.typ.kind == kMixed && !n.typ.deep || n.typ.plain()
}

func (g *maker) direction() string {
	return strings.TrimSpace(oneOf(g.r, []string{"", "", "", "asc", "desc", "desc"}) + " " + oneOf(g.r, []string{"", "", "", "nulls first", "nulls last"}))
}

// spoil puts one mistake into the query, which quern has to stop at. DuckDB
// either refuses it too, or there is a listed difference.
func (g *maker) spoil(c *Case) {
	type mistake struct {
		node  *node
		err   string
		stops string
	}
	q := c.query
	// A mistake of stage 1 reads the rows. In a query with groups it goes into
	// WHERE, so that no other error comes before it.
	g.scope = g.rows
	const (
		anywhere = iota
		inItems
		inWhere
		inHaving
		inFrom
	)
	place := anywhere
	// outside reports that o is a field or an element of a column that the query
	// does not group by. A place with another form for DuckDB is left out, such as
	// the field of an object without keys, which DuckDB is given as null (D-009).
	outside := func(o operand) bool {
		return o.node.place && len(o.node.kids) == 1 && !q.groupedBy(o.column) && o.node.all(func(n *node) bool { return n.duck == "" })
	}
	m, ok := choose(g, []rule[mistake]{
		{2, 8, "a column outside the groups", func(g *maker) (mistake, bool) {
			if !q.grouped || q.groupAll {
				return mistake{}, false
			}
			o, ok := g.find(func(o operand) bool { return o.node.reads != "" && !q.groupedBy(o.node.reads) })
			if !ok {
				return mistake{}, false
			}
			place = inItems
			if chance(g.r, 0.3) {
				place = inHaving
			}
			return mistake{o.node, "sql-syntax", ""}, true
		}},
		{2, 12, "a place in a column outside the groups", func(g *maker) (mistake, bool) {
			// A field or an element of a column that the query does not group by,
			// also a place in a column of nulls, which is NULL in every row: DuckDB
			// 2.0.1 stops at nc.owner there as at nc[1], and so does quern. Half of
			// them are in a column of nulls, which find would pick seldom.
			if !q.grouped || q.groupAll {
				return mistake{}, false
			}
			o, ok := operand{}, false
			if chance(g.r, 0.5) {
				o, ok = g.find(func(o operand) bool { return outside(o) && o.node.kids[0].typ.kind == kNull })
			}
			if !ok {
				o, ok = g.find(outside)
			}
			if !ok {
				return mistake{}, false
			}
			place = inItems
			if chance(g.r, 0.3) {
				place = inHaving
			}
			return mistake{o.node, "sql-syntax", ""}, true
		}},
		{2, 40, "a field of a column of nulls outside the groups", func(g *maker) (mistake, bool) {
			// nc.owner, which quern once took for a constant NULL, and let stand
			// outside the groups. Few queries with groups have a column of nulls
			// that they do not group by, so it goes first there.
			if !q.grouped || q.groupAll {
				return mistake{}, false
			}
			o, ok := g.find(func(o operand) bool {
				return outside(o) && o.node.kids[0].typ.kind == kNull && o.node.form == "{0}.owner"
			})
			if !ok {
				return mistake{}, false
			}
			place = inItems
			if chance(g.r, 0.3) {
				place = inHaving
			}
			return mistake{o.node, "sql-syntax", ""}, true
		}},
		{2, 2, "an aggregate in WHERE", func(g *maker) (mistake, bool) {
			a, ok := g.aggregate()
			if !ok {
				return mistake{}, false
			}
			place = inWhere
			return mistake{op(testLevel, scalar(kBool), "{0} is not null", []int{testLevel}, a.node), "sql-syntax", ""}, true
		}},
		{2, 2, "an aggregate inside an aggregate", func(g *maker) (mistake, bool) {
			a, ok := g.aggregate()
			if !ok || !q.grouped {
				return mistake{}, false
			}
			n := call(scalar(kNull), oneOf(g.r, []string{"count({0})", "max({0})", "list({0})", "any_value({0})"}), a.node)
			n.folds = true
			place = inItems
			return mistake{n, "sql-syntax", ""}, true
		}},
		{2, 3, "a sum of texts", func(g *maker) (mistake, bool) {
			// An element of a NULL is a text to DuckDB that no row reaches.
			o, ok := g.find(func(o operand) bool {
				return (o.kind() == kText || o.kind() == kMixed || o.kind() == kBool) && len(contents(o.values)) > 0
			})
			if !ok || !q.grouped {
				return mistake{}, false
			}
			form := oneOf(g.r, []string{"sum({0})", "avg({0})"})
			if o.kind() == kBool {
				form = "avg({0})"
			}
			n := call(scalar(kNull), form, o.node)
			n.folds = true
			place = inItems
			return mistake{n, "type-mismatch", ""}, true
		}},
		{1, 3, "column", func(g *maker) (mistake, bool) {
			return mistake{leaf(scalar(kBool), oneOf(g.r, []string{"nope", "nope = 1", g.table + ".nope is null"})), "column-not-found", ""}, true
		}},
		{1, 40, "a third spelling", func(g *maker) (mistake, bool) {
			// Only an input with two such keys has it, so it goes first there.
			for _, c := range g.cols {
				if c.name == c.duck {
					continue
				}
				third := strings.ToUpper(c.name[:1]) + strings.ToLower(c.name[1:])
				if !slices.ContainsFunc(g.cols, func(d column) bool { return d.name == third }) {
					return mistake{leaf(scalar(kNull), quoted(third)), "column-not-found", "D-015"}, true
				}
			}
			return mistake{}, false
		}},
		{1, 2, "field", func(g *maker) (mistake, bool) {
			o, ok := g.ofKind(kStruct)
			if !ok || len(o.node.typ.fields) == 0 {
				return mistake{}, false
			}
			return mistake{op(primaryLevel, scalar(kNull), "{0}.nope", []int{primaryLevel}, o.node), "column-not-found", ""}, true
		}},
		{1, 2, "function", func(g *maker) (mistake, bool) {
			o, ok := g.find(func(operand) bool { return true })
			return mistake{call(scalar(kNull), "lenn({0})", o.node), "function-not-found", ""}, ok
		}},
		{1, 3, "a text that is no number", func(g *maker) (mistake, bool) {
			o, ok := g.ofKind(kInt, kHuge, kDouble, kBool, kDate, kStamp, kStampTZ, kUUID)
			if !ok {
				return mistake{}, false
			}
			form := oneOf(g.r, []string{"{0} = 'high'", "{0} in ('high')", "{0} != 'high'", "{0} is distinct from 'high'"})
			return mistake{op(comparisonLevel, scalar(kBool), form, []int{memberLevel}, o.node), "type-mismatch", "D-020"}, true
		}},
		{1, 3, "a text that is another value", func(g *maker) (mistake, bool) {
			o, ok := g.ofKind(kInt, kHuge, kDate, kStamp, kStampTZ)
			if !ok {
				return mistake{}, false
			}
			texts := []string{"'26-12-16'", "'26-12-16 10:00:00'"}
			switch k := o.kind(); {
			case isWhole(k):
				texts = []string{"'2.5'", "'2.4'", "'-15e-1'"}
			case k == kDate:
				texts = append(texts, "'2026-12-16 10:00:00'", "'2026-12-16T00:00:00Z'")
			case k == kStamp:
				texts = append(texts, "'2026-12-16T17:10:00Z'", "'2026-12-16 17:10:00+09:00'")
			}
			form := oneOf(g.r, []string{"{0} = ", "{0} > ", "{0} <= ", "{0} is not distinct from "}) + oneOf(g.r, texts)
			return mistake{op(comparisonLevel, scalar(kBool), form, []int{memberLevel}, o.node), "type-mismatch", "D-020"}, true
		}},
		{1, 40, "a date among values that mix types", func(g *maker) (mistake, bool) {
			// Few inputs have a list that mixes types, so it goes first there. The
			// date is a place of such a type, or where the input has none, a date
			// or a time that the query makes, as date '2026-12-16'.
			mixed, found := g.find(func(o operand) bool { return o.kind() == kList && o.node.typ.elem.kind == kMixed })
			if !found {
				return mistake{}, false
			}
			day, ok := g.moment(true, false)
			if !ok {
				return mistake{}, false
			}
			if chance(g.r, 0.5) {
				return mistake{call(scalar(kBool), "list_contains({0}, {1})", mixed.node, day.node), "type-mismatch", "D-047"}, true
			}
			return mistake{op(anyOfLevel, scalar(kBool), "{0} = any({1})", []int{signLevel, anyLevel}, day.node, mixed.node), "type-mismatch", "D-047"}, true
		}},
		{1, 3, "a written NULL", func(g *maker) (mistake, bool) {
			o, ok := g.find(func(operand) bool { return true })
			form := oneOf(g.r, []string{"{0} = null", "{0} != null", "null <> {0}", "{0} not in (null)", "{0} in (null)"})
			return mistake{op(comparisonLevel, scalar(kBool), form, []int{memberLevel}, o.node), "sql-syntax", "D-044"}, ok
		}},
		{1, 2, "a backslash without ESCAPE", func(g *maker) (mistake, bool) {
			o, ok := g.words()
			form := oneOf(g.r, []string{`{0} like 'a\_b'`, `{0} not like '100\%'`, `{0} ilike '%\_%'`})
			return mistake{op(memberLevel, scalar(kBool), form, []int{anyOfLevel}, o.node), "sql-syntax", "D-045"}, ok
		}},
		{1, 2, "a column in single quotes", func(g *maker) (mistake, bool) {
			if len(g.cols) == 0 {
				return mistake{}, false
			}
			form := oneOf(g.r, []string{" = 'ready'", " != ''", " in ('m', 'ready')", " like '%a%'"})
			return mistake{leaf(scalar(kBool), literalText(oneOf(g.r, g.cols).name)+form), "sql-syntax", "D-046"}, true
		}},
		{1, 3, "a date beside a text that the query reads", func(g *maker) (mistake, bool) {
			o, ok := g.find(func(o operand) bool { return o.kind() == kDate && o.node.place })
			if !ok {
				return mistake{}, false
			}
			// What quern only prints (D-022): DuckDB compares the date, and stops at
			// the text in a row where the date is NULL.
			n := call(scalar(kText), "coalesce({0+})", o.node, leaf(scalar(kText), oneOf(g.r, defaults)))
			form := oneOf(g.r, []string{
				"{0} > '2026-01-1'", "{0} = '-'", "{0} in ('-', 'none')", "{0} like '2%'", "upper({0}) = 'NONE'", "{0}::varchar = ''", "{0} is true",
			})
			return mistake{op(comparisonLevel, scalar(kBool), form, []int{memberLevel}, n), "type-mismatch", "D-022"}, true
		}},
		{1, 2, "a list and a number", func(g *maker) (mistake, bool) {
			o, ok := g.find(func(o operand) bool { return (o.kind() == kList || o.kind() == kStruct) && o.node.typ.plain() })
			return mistake{op(comparisonLevel, scalar(kBool), "{0} = 3", []int{memberLevel}, o.node), "type-mismatch", "D-020"}, ok
		}},
		{1, 2, "a text and a number", func(g *maker) (mistake, bool) {
			// An element of a NULL is a text to DuckDB that no row reaches.
			o, ok := g.find(func(o operand) bool { return o.kind() == kText && len(contents(o.values)) > 0 })
			form := oneOf(g.r, []string{"{0} < 10", "{0} >= 2.5", "coalesce({0}, 1)"})
			return mistake{op(comparisonLevel, scalar(kBool), form, []int{memberLevel}, o.node), "type-mismatch", ""}, ok
		}},
		{1, 2, "an element of another type", func(g *maker) (mistake, bool) {
			o, ok := g.find(func(o operand) bool { return o.kind() == kList && o.node.typ.elem.kind == kText })
			form := oneOf(g.r, []string{"list_contains({0}, 1)", "1 = any({0})"})
			return mistake{call(scalar(kBool), form, o.node), "type-mismatch", ""}, ok
		}},
		{1, 2, "len of a number", func(g *maker) (mistake, bool) {
			o, ok := g.ofKind(kInt, kHuge, kDouble, kBool, kStruct)
			if !ok || o.kind() == kStruct && len(o.node.typ.fields) == 0 {
				return mistake{}, false
			}
			return mistake{call(scalar(kInt), "len({0})", o.node), "type-mismatch", ""}, true
		}},
		{1, 2, "len of mixed types", func(g *maker) (mistake, bool) {
			o, ok := g.ofKind(kMixed)
			return mistake{call(scalar(kInt), "len({0})", o.node), "type-mismatch", "D-013"}, ok
		}},
		{1, 2, "the index 0", func(g *maker) (mistake, bool) {
			o, ok := g.find(func(o operand) bool {
				return o.kind() == kText || o.kind() == kList && o.node.typ.elem.kind != kNull
			})
			return mistake{op(primaryLevel, scalar(kNull), "{0}[0]", []int{primaryLevel}, o.node), "zero-index", "D-005"}, ok
		}},
		{1, 8, "a function of a time", func(g *maker) (mistake, bool) {
			n, err, stops, ok := g.timeMistake()
			return mistake{n, err, stops}, ok
		}},
		{1, 3, "a function of a time, in a row", func(g *maker) (mistake, bool) {
			if q.grouped {
				return mistake{}, false
			}
			n, err, ok := g.rowMistake(c.query, c.Failing() != "")
			return mistake{n, err, ""}, ok
		}},
		{3, 3, "unnest of a value that is no list", func(g *maker) (mistake, bool) {
			o, ok := g.find(func(o operand) bool {
				// quern reads a value that is null in every row as a NULL.
				k := o.kind()
				return o.node.place && k != kList && k != kStruct && k != kNull && slices.ContainsFunc(o.values, func(v value) bool { return !v.isNull() })
			})
			if !ok {
				return mistake{}, false
			}
			// In the select list of a query with groups, the unnest of no key
			// is another mistake, and so is one beside a query inside an
			// expression, which quern does not run.
			place = inFrom
			if !q.grouped && !g.asked && chance(g.r, 0.4) {
				place = inItems
			}
			return mistake{call(scalar(kNull), "unnest({0})", o.node), "type-mismatch", ""}, true
		}},
		{3, 2, "unnest in WHERE", func(g *maker) (mistake, bool) {
			o, ok := g.find(func(o operand) bool { return opens(o) && o.kind() == kList })
			if !ok {
				return mistake{}, false
			}
			place = inWhere
			n := call(elemType(o.node.typ), "unnest({0})", o.node)
			return mistake{op(testLevel, scalar(kBool), "{0} is not null", []int{testLevel}, n), "sql-syntax", ""}, true
		}},
		{3, 1, "unnest in an aggregate", func(g *maker) (mistake, bool) {
			o, ok := g.find(func(o operand) bool { return opens(o) && o.kind() == kList })
			if !ok || !q.grouped {
				return mistake{}, false
			}
			place = inItems
			n := call(scalar(kInt), oneOf(g.r, []string{"count(unnest({0}))", "max(unnest({0}))", "list(unnest({0}))"}), o.node)
			n.folds = true
			return mistake{n, "sql-syntax", ""}, true
		}},
		{1, 3, "a list without parentheses", func(g *maker) (mistake, bool) {
			o, ok := g.words()
			// A text of the input, or a value of a column that mixes types, on the
			// right is a text too. In parentheses it would be a list of one, and
			// a value of or below a column of nulls fits a list (D-009, D-010).
			noNulls := ok && o.node.all(func(n *node) bool { return n.typ.kind != kNull })
			if noNulls && o.kind() != kNull && !strings.HasPrefix(o.node.sql(primaryLevel, false), "(") && chance(g.r, 0.5) {
				form := oneOf(g.r, []string{"'ready' in {0}", "'ready' not in {0}"})
				return mistake{op(memberLevel, scalar(kBool), form, []int{primaryLevel}, o.node), "sql-syntax", "D-033"}, true
			}
			form := oneOf(g.r, []string{"{0} in 'ready'", "{0} not in 'ready'"})
			return mistake{op(memberLevel, scalar(kBool), form, []int{anyOfLevel}, o.node), "sql-syntax", "D-033"}, ok
		}},
	})
	if !ok {
		return
	}
	c.Error, c.bad, c.stops = m.err, m.node, m.stops
	truth := scalar(kBool)
	condition := func() *node {
		if m.node.typ.kind == kBool {
			return m.node
		}
		return op(testLevel, truth, "{0} is null", []int{testLevel}, m.node)
	}
	switch {
	case place == inFrom:
		q.from = append(slices.Clone(q.from), &opened{call: m.node, table: "z", column: "z_elem"})
	case place == inHaving:
		n := op(testLevel, truth, "{0} is null", []int{testLevel}, m.node)
		if q.having != nil {
			n = op(andLevel, truth, "{0} and {1}", []int{andLevel, notLevel}, q.having, n)
		}
		q.having = n
	case place == inWhere || place == anywhere && q.grouped:
		n := condition()
		if q.where != nil {
			n = op(andLevel, truth, "{0} and {1}", []int{andLevel, notLevel}, q.where, n)
		}
		q.where = n
	case place == inItems || m.node.typ.kind != kBool || q.where == nil || chance(g.r, 0.5):
		q.items = append(slices.Clone(q.items), item{expr: m.node, alias: "bad"})
	default:
		q.where = op(andLevel, truth, "{0} and {1}", []int{andLevel, notLevel}, q.where, m.node)
	}
}

// groupedBy reports that a key of GROUP BY reads the column.
func (q *query) groupedBy(column string) bool {
	return slices.ContainsFunc(q.group, func(k groupKey) bool {
		return !k.expr.all(func(n *node) bool { return n.reads != column })
	})
}
