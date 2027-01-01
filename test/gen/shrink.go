package gen

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"slices"

	"github.com/akira-toriyama/quern/test/compare"
	"github.com/akira-toriyama/quern/test/oracle"
)

// Shrink returns the smallest case it finds that has the same problem as c.
func Shrink(ctx context.Context, db *oracle.DuckDB, engine Engine, c *Case, v Verdict) (*Case, Verdict, error) {
	c, err := shrink(c, func(cases []*Case) (int, error) {
		verdicts, err := Check(ctx, db, engine, cases)
		if err != nil {
			return -1, err
		}
		i := slices.IndexFunc(verdicts, func(w Verdict) bool { return sameProblem(w, v) })
		if i >= 0 {
			v = verdicts[i]
		}
		return i, nil
	})
	return c, v, err
}

// shrink replaces c with a smaller case as long as failed finds one that still
// fails. failed returns its index in the cases, or -1.
func shrink(c *Case, failed func([]*Case) (int, error)) (*Case, error) {
	const perRun = 40
	rest := smaller(c)
	for tried := 0; tried < len(rest); {
		next := rest[tried:min(tried+perRun, len(rest))]
		i, err := failed(next)
		if err != nil {
			return nil, err
		}
		if i < 0 {
			tried += len(next)
			continue
		}
		c = next[i]
		// What did not help before seldom helps now, so it goes to the end.
		done := tried + i
		rest = smaller(c)
		done = min(done, len(rest))
		rest = slices.Concat(rest[done:], rest[:done])
		tried = 0
	}
	return c, nil
}

func sameProblem(a, b Verdict) bool {
	return a.Class == b.Class && a.Kind == b.Kind && a.Stop == b.Stop && a.summary() == b.summary()
}

// smaller returns the cases that are one step smaller than c, those with the
// largest step first. Each is a case that New could have made.
func smaller(c *Case) []*Case {
	return slices.DeleteFunc(candidates(c), func(d *Case) bool {
		return c.bad != nil && !d.query.has(c.bad) || d.query.unsettled() || d.query.foldsUnordered() || !d.query.eachFits(d.input.rows)
	})
}

// foldsUnordered reports that q has an unnest in FROM and a call that takes the
// rows in an order that shows (showsOrder), as list, without DISTINCT and without
// ORDER BY, which New does not make (modify): DuckDB can make the rows of FROM in
// another order than quern, and such a case only shows that order (D-007). A
// query inside an expression, over a list of the row, is not asked.
func (q *query) foldsUnordered() bool {
	if len(q.from) == 0 {
		return false
	}
	var unordered func(n *node) bool
	unordered = func(n *node) bool {
		switch {
		case n == nil || n.subquery != nil:
			return false
		case n.folds && n.call != nil && showsOrder(n.call.name):
			return !n.call.distinct && len(n.call.order) == 0
		}
		return slices.ContainsFunc(n.kids, unordered)
	}
	found := false
	q.own(func(n *node) bool {
		found = found || unordered(n)
		return false
	})
	return found
}

// standsFor reports that the key o names the item by its alias or its number.
func (it item) standsFor(o order) bool {
	return !it.star && o.expr != o.value && o.value == it.expr
}

func (q *query) has(part *node) bool {
	found := false
	q.each(func(n *node) bool {
		found = found || n == part
		return !found
	})
	return found
}

func candidates(c *Case) []*Case {
	var out []*Case
	rows := c.input.rows
	for size := len(rows) / 2; size > 0; size /= 2 {
		for from := 0; from+size <= len(rows); from += size {
			out = c.addInput(out, slices.Concat(rows[:from], rows[from+size:]))
		}
	}
	out = append(out, changes(c)...)

	for _, col := range c.input.columns() {
		if !c.uses(col.name) {
			out = c.addInput(out, mapRows(rows, func(row value) value { return without(row, col.name) }))
		}
	}
	if c.input.shape == lines {
		out = append(out, c.withInput(&input{rows: rows}))
	}
	for i, row := range rows {
		for j, m := range row.members {
			for _, less := range smallerValues(m.value) {
				changed := object(slices.Clone(row.members)...)
				changed.members[j].value = less
				next := slices.Clone(rows)
				next[i] = changed
				out = c.addInput(out, next)
			}
		}
	}
	return out
}

// changes returns the cases with the query of c one step smaller, and the same
// input.
func changes(c *Case) []*Case {
	var out []*Case
	try := func(change func(*query)) { out = append(out, c.with(change)) }
	q := c.query

	// A query of WITH that no query reads, and each query inside q one step
	// smaller.
	for i, w := range q.with {
		if !q.readsWith(w) {
			try(func(q *query) { q.with = slices.Delete(slices.Clone(q.with), i, i+1) })
		}
		inner := *c
		inner.query = w.query
		for _, d := range changes(&inner) {
			try(func(q *query) {
				changed := *w
				changed.query = d.query
				q.with = slices.Clone(q.with)
				q.with[i] = &changed
				q.relink(w, &changed)
			})
		}
	}
	if s := q.source; s != nil && s.query != nil {
		inner := *c
		inner.query = s.query
		for _, d := range changes(&inner) {
			try(func(q *query) {
				changed := *s
				changed.query = d.query
				q.source = &changed
			})
		}
	}
	if q.where != nil {
		try(func(q *query) { q.where = nil })
	}
	// An unnest of FROM whose column nothing reads.
	for i, u := range q.from {
		read := false
		q.each(func(n *node) bool {
			read = read || u.has(n.reads)
			return !read
		})
		if !read {
			try(func(q *query) { q.from = slices.Delete(slices.Clone(q.from), i, i+1) })
		}
	}
	if q.limit != "" {
		try(func(q *query) { q.limit = "" })
	}
	if q.offset != "" {
		try(func(q *query) { q.offset = "" })
	}
	if len(q.order) > 0 || q.orderAll {
		try(func(q *query) { q.order, q.settle, q.orderAll = nil, 0, false })
	}
	// The last keys settle the order.
	for i := range max(0, len(q.order)-q.settle) {
		try(func(q *query) { q.order = slices.Delete(slices.Clone(q.order), i, i+1) })
	}
	if q.having != nil {
		try(func(q *query) { q.having = nil })
	}
	for _, less := range q.having.smaller() {
		try(func(q *query) { q.having = less })
	}
	if q.distinct {
		try(func(q *query) { q.distinct = false })
	}
	if q.groupAll {
		try(func(q *query) { q.groupAll = false })
	}
	for i, k := range q.group {
		try(func(q *query) { q.group = slices.Delete(slices.Clone(q.group), i, i+1) })
		if k.item >= 0 {
			try(func(q *query) {
				q.group = slices.Clone(q.group)
				q.group[i].item = -1
			})
		}
	}
	for i, it := range q.items {
		// A key of ORDER BY that names the item by its alias or its number stands
		// for its expression, which makes the form for DuckDB (D-013). Without
		// the item, or with another alias, the key names something else: the
		// column of the name, where the alias hid one, whose form DuckDB would
		// not be given.
		named := slices.ContainsFunc(q.order, func(o order) bool { return it.standsFor(o) })
		byAlias := slices.ContainsFunc(q.order, func(o order) bool { return it.standsFor(o) && o.expr.form != itoa(i+1) })
		if len(q.items) > 1 && !c.numbered() && !named {
			try(func(q *query) {
				q.items = slices.Delete(slices.Clone(q.items), i, i+1)
				q.group = renumber(q.group, i)
			})
		}
		replace := func(changed item) {
			if named && (changed.star || !sortable(changed.expr)) || byAlias && changed.alias != it.alias {
				return
			}
			try(func(q *query) {
				q.items = slices.Clone(q.items)
				q.items[i] = changed
				q.order = slices.Clone(q.order)
				for j, o := range q.order {
					if it.standsFor(o) {
						q.order[j].value = changed.expr
					}
				}
			})
		}
		if it.star && len(it.exclude) > 0 {
			replace(item{star: true})
		}
		// An item that is no key of GROUP BY can be a constant, as a star can.
		if it.star || it.expr.form != "1" && !slices.ContainsFunc(q.group, func(k groupKey) bool { return k.item == i }) {
			replace(item{expr: leaf(scalar(kInt), "1"), alias: "one"})
		}
		for _, less := range it.expr.smaller() {
			changed := it
			changed.expr = less
			if less.differs() && changed.alias == "" && less.reads == "" {
				continue
			}
			replace(changed)
		}
	}
	for _, less := range q.where.smaller() {
		try(func(q *query) { q.where = less })
	}
	for i, o := range q.order {
		change := func(o order) {
			try(func(q *query) {
				q.order = slices.Clone(q.order)
				q.order[i] = o
			})
		}
		if o.tail != "" {
			change(order{expr: o.expr, value: o.value})
		}
		if o.expr != o.value {
			continue
		}
		for _, less := range o.expr.smaller() {
			if sortable(less) {
				change(order{expr: less, value: less, tail: o.tail})
			}
		}
	}
	if q.fromFirst || q.upper || q.comma {
		try(func(q *query) { q.fromFirst, q.upper, q.comma = false, false, false })
	}
	return out
}

// readsWith reports that q or a query of its WITH reads the query of WITH.
func (q *query) readsWith(w *withQuery) bool {
	reads := func(inner *query) bool { return inner.source != nil && inner.source.with == w }
	return reads(q) || slices.ContainsFunc(q.with, func(other *withQuery) bool { return reads(other.query) })
}

// relink makes q and the queries of its WITH that read the query of WITH old read
// changed. q owns its slice of WITH.
func (q *query) relink(old, changed *withQuery) {
	for j, other := range q.with {
		if s := other.query.source; s != nil && s.with == old {
			source := *s
			source.with = changed
			reader := *other.query
			reader.source = &source
			next := *other
			next.query = &reader
			q.with[j] = &next
			q.relink(other, &next)
		}
	}
	if s := q.source; s != nil && s.with == old {
		source := *s
		source.with = changed
		q.source = &source
	}
}

// renumber returns the keys of GROUP BY after the item i is deleted. A key that
// named the item by its number or its alias becomes its expression.
func renumber(keys []groupKey, i int) []groupKey {
	keys = slices.Clone(keys)
	for j, k := range keys {
		switch {
		case k.item == i:
			keys[j].item, keys[j].byAlias = -1, false
		case k.item > i:
			keys[j].item--
		}
	}
	return keys
}

// numbered reports that a key of ORDER BY is the number of an item.
func (c *Case) numbered() bool {
	return slices.ContainsFunc(c.query.order, func(o order) bool { return digits.MatchString(o.expr.form) })
}

// uses reports that the query names the column.
func (c *Case) uses(key string) bool {
	named := false
	look := func(n *node) bool {
		named = named || n.reads == key
		return !named
	}
	c.query.each(look)
	for _, it := range c.query.items {
		named = named || slices.Contains(it.exclude, key)
	}
	return named
}

func (c *Case) withInput(in *input) *Case {
	other := *c
	other.input = in
	return &other
}

// addInput adds c with other rows to cases. It leaves c out if a column that is
// left has another type or another name in DuckDB then, because the query was made
// for that type. The values of the unique key have to stay unique, too.
func (c *Case) addInput(cases []*Case, rows []value) []*Case {
	if len(rows) == 0 {
		return cases
	}
	in := *c.input
	in.rows = rows
	before := c.input.columns()
	seen := map[string]bool{}
	for _, row := range rows {
		id := row.get(uniqueKey).text
		if seen[id] {
			return cases
		}
		seen[id] = true
	}
	after := in.columns()
	if len(after) == 0 {
		return cases
	}
	for _, col := range after {
		same := func(old column) bool {
			return old.name == col.name && old.duck == col.duck && old.typ.equal(col.typ)
		}
		if !slices.ContainsFunc(before, same) {
			return cases
		}
	}
	for _, col := range before {
		if c.uses(col.name) && !slices.ContainsFunc(after, func(d column) bool { return d.name == col.name }) {
			return cases
		}
	}
	return append(cases, c.withInput(&in))
}

func mapRows(rows []value, change func(value) value) []value {
	out := make([]value, len(rows))
	for i, row := range rows {
		out[i] = change(row)
	}
	return out
}

func without(o value, key string) value {
	return object(slices.DeleteFunc(slices.Clone(o.members), func(m member) bool { return m.key == key })...)
}

// smallerValues are the values to try in the place of v.
func smallerValues(v value) []value {
	switch v.kind {
	case nullValue:
		return nil
	case listValue:
		out := []value{null}
		for i := range v.list {
			out = append(out, list(slices.Delete(slices.Clone(v.list), i, i+1)...))
		}
		for i, e := range v.list {
			for _, less := range smallerValues(e) {
				changed := list(slices.Clone(v.list)...)
				changed.list[i] = less
				out = append(out, changed)
			}
		}
		return out
	case objectValue:
		out := []value{null}
		for _, m := range v.members {
			out = append(out, without(v, m.key))
		}
		for i, m := range v.members {
			for _, less := range smallerValues(m.value) {
				changed := object(slices.Clone(v.members)...)
				changed.members[i].value = less
				out = append(out, changed)
			}
		}
		return out
	}
	return []value{null}
}

// Export writes c as a case of testdata/parity, with expect as it has to be once
// quern is right.
func Export(ctx context.Context, db *oracle.DuckDB, c *Case) (string, error) {
	out := struct {
		Name   string         `json:"name"`
		Input  jsontext.Value `json:"input"`
		SQL    string         `json:"sql"`
		Expect string         `json:"expect"`
		DuckDB string         `json:"duckdb,omitempty"`
		Error  string         `json:"error,omitempty"`
		Zone   string         `json:"zone,omitempty"`
	}{
		Name:   fmt.Sprintf("generated-%d-%d", c.Seed, c.Index),
		SQL:    c.SQL(),
		Expect: "same",
		Error:  c.Error,
	}
	if c.zone != oracle.Zone {
		out.Zone = c.zone
	}
	in := *c.input
	if in.shape == lines {
		in.shape = array
	}
	out.Input = jsontext.Value(in.json())

	plain, err := db.Run(ctx, oracle.Query{JSON: in.json(), SQL: c.SQL(), Zone: c.zone})
	if err != nil {
		return "", err
	}
	if ids := c.Differences(); len(ids) > 0 {
		differs := plain.Err == ""
		if c.Error == "" {
			// A listed difference may not show with this input.
			right, err := db.Run(ctx, oracle.Query{JSON: in.json(), SQL: c.DuckDB(), Zone: c.zone})
			if err != nil {
				return "", err
			}
			differs = compare.ResultText(plain) != compare.ResultText(right)
			if differs {
				out.DuckDB = c.DuckDB()
			}
		}
		if differs {
			// A case names one difference. After Shrink there is rarely another.
			out.Expect = "differs: " + ids[0]
		}
	}
	text, err := json.Marshal(out)
	return string(text), err
}
