package bind

import (
	"slices"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file has the error for a key that no row has, where the key is in the
// object under each key of one object. Those keys are data, as the dates are in
// {"2026-12-16": {"open": 3}, "2026-12-17": {"open": 5}}, and no query reads the
// key by one name. json_each makes a row of each of them.

// keysAsData adds to err, the error for name, that json_each has a row for each
// of the keys of one object that hold name, if all of its places are such keys,
// as "2026-12-16".open and "2026-12-17".open. It adds the query with the
// json_each in FROM, where the query reads nothing else.
func (b *binder) keysAsData(err *diag.Error, name ast.Ident, places []InnerKey) {
	at, ok := dataKeys(places)
	if !ok || b.query.From == nil || b.query.From.Query != nil {
		return
	}
	// The object that holds the keys: the row itself, or a place in it.
	object, whole := "", at == 0
	if whole {
		object, ok = b.rowName()
	} else {
		object = pathText(places[0].Path[:at], false)
	}
	if !ok {
		return
	}
	b.entries(err, name, places[0].Path, at, object)
}

// keyedField adds to err, the error for x.name where no object in x has the key
// name, that json_each has a row for each key of x, if x is a place of the row
// and the key is in the objects under several of its keys: deps.version, where
// deps is {"lodash": {"version": "4"}, "react": {"version": "19"}}.
func (b *binder) keyedField(err *diag.Error, x plan.Expr, name ast.Ident) {
	path, ok := b.inputPath(x)
	if !ok || b.query.From == nil || b.query.From.Query != nil {
		return
	}
	var keys []Step
	for _, f := range x.Type().Fields {
		if f.Type.Kind != value.KindStruct {
			continue
		}
		if i, _ := find(fieldNames(f.Type.Fields), name.Name); i >= 0 {
			keys = append(keys, Step{Key: f.Name}, Step{Key: f.Type.Fields[i].Name})
		}
	}
	if len(keys) < 4 {
		return
	}
	b.entries(err, name, append(slices.Clone(path), keys[:2]...), len(path), pathText(path, false))
}

// inputPath returns the way from a row of the input to x, a column of it or a
// key inside one that no list is on, and reports false for any other x.
func (b *binder) inputPath(x plan.Expr) ([]Step, bool) {
	switch x := x.(type) {
	case *plan.Column:
		if x.Index < len(b.scan.Cols) && b.scan.Cols[x.Index].Name == x.Name {
			return []Step{{Key: x.Name}}, true
		}
	case *plan.Field:
		if path, ok := b.inputPath(x.X); ok && x.X.Type().Kind == value.KindStruct {
			return append(path, Step{Key: x.Name}), true
		}
	}
	return nil, false
}

// entries adds to err that json_each(object) has a row for each key of the
// object, and the query with it as the hint. path is the way to the key called
// name in the value under one key of the object, and that key is its step at.
func (b *binder) entries(err *diag.Error, name ast.Ident, path []Step, at int, object string) {
	of := object
	if at == 0 {
		of = "the row"
	}
	err.Message += ". from " + textOf(b.sql, b.query.From.Span) + ", json_each(" + object + ") has a row for each key of " + of + ", with the key in key and what it holds in value"
	if hint := b.entriesQuery(name, path, at, object); hint != "" {
		err.Hint = hint
	}
}

// dataKeys returns the step of the paths of places that differs between them,
// if it is the only one, and no path goes through a list: each path is then the
// same object, one of its keys, and the same way on to the key sought.
func dataKeys(places []InnerKey) (at int, ok bool) {
	first := places[0].Path
	at = -1
	for i := range first {
		for _, place := range places {
			if len(place.Path) != len(first) || place.Path[i].Arrays > 0 {
				return 0, false
			}
			if place.Path[i].Key != first[i].Key && at != i {
				if at >= 0 {
					return 0, false
				}
				at = i
			}
		}
	}
	return at, at >= 0 && at < len(first)-1
}

// rowName returns the name of the row of the input as one value, which is the
// name of its table: the alias, or stdin. It reports false for a place in the
// input.
func (b *binder) rowName() (string, bool) {
	from := b.query.From
	switch {
	case from.Alias != nil:
		return textOf(b.sql, from.Alias.Span), true
	case len(from.Place) == 0:
		return textOf(b.sql, from.Name.Span), true
	}
	return "", false
}

// entriesQuery returns the query with json_each(object) after its table, and
// value.open in the place of open, the key called name, or "" where the query
// reads another column that the rows and the objects lack, a name that a lambda
// or a query inside the query can give, or an alias that a column of json_each
// would hide. path is the way to name in one of the keys, whose step at is that
// key. Where name is in the select list, the column key goes in front of it, so
// that each row says which key it is for, unless the query makes one row of
// several or ORDER BY counts its columns.
func (b *binder) entriesQuery(name ast.Ident, path []Step, at int, object string) string {
	if len(b.lists) > 0 || b.derived {
		return ""
	}
	for _, column := range fn.EachColumns {
		if i, _ := find(b.src.Names, column); i >= 0 {
			return "" // the name would mean two columns
		}
	}
	r := newReads(b.query, b.src.Name)
	if r.row || r.all {
		return ""
	}
	// The keys of the objects that the keys hold, which are keys of value.
	var inner []string
	for _, key := range b.inner() {
		if len(key.Path) == at+2 && slices.EqualFunc(key.Path[:at], path[:at], func(x, y Step) bool { return x.Key == y.Key }) {
			inner = append(inner, key.Path[at+1].Key)
		}
	}
	type edit struct {
		at   diag.Span
		text string
	}
	from := b.query.From.Span
	edits := []edit{{from, textOf(b.sql, from) + ", json_each(" + object + ")"}}
	fault := "value"
	for _, step := range path[at+1:] {
		fault += "." + afterDot(step.Key)
	}
	given, inside := givenNames(b.query)
	found := false
	for _, ref := range r.refs {
		if i := slices.IndexFunc(ref.Path, func(n ast.Ident) bool { return n.Span == name.Span }); i >= 0 {
			// The name at fault, with the table and the object in front of it.
			edits = append(edits, edit{ref.Path[0].Span.Cover(name.Span), fault})
			found = true
			continue
		}
		first := ref.Path[0]
		for _, t := range r.tables {
			if t.starts(ref.Path) && len(t) < len(ref.Path) {
				first = ref.Path[len(t)]
				break
			}
		}
		// A table in front of the name goes, as the key is in value now.
		span := ref.Path[0].Span.Cover(first.Span)
		isAlias := len(ref.Path) == 1 && slices.ContainsFunc(b.query.Select, func(item ast.SelectItem) bool {
			return item.Alias != nil && value.EqualName(item.Alias.Name, first.Name)
		})
		outer, _ := find(b.src.Names, first.Name)
		key, _ := find(inner, first.Name)
		switch {
		case isAlias && slices.ContainsFunc(fn.EachColumns[:], func(c string) bool { return value.EqualName(c, first.Name) }):
			// The column of json_each would take the name of the alias, as key in
			// `where key = 'a'` after `name as key`.
			return ""
		case isAlias || outer >= 0:
		case slices.ContainsFunc(given, func(g string) bool {
			return value.EqualName(g, first.Name) || value.EqualName(g, ref.Path[0].Name)
		}) || slices.ContainsFunc(inside, func(s diag.Span) bool { return s.Offset <= first.Span.Offset && first.Span.End() <= s.End() }):
			// The name can be a parameter or a column of the query inside, and
			// value.open in its place would read another value. So can a name
			// behind a parameter that has the name of the table: s.closed in
			// `lambda s: s.closed` after `from stdin as s`.
			return ""
		case first.Name == name.Name && len(ref.Path) == 1:
			edits = append(edits, edit{span, fault})
		case key >= 0:
			edits = append(edits, edit{span, "value." + textOf(b.sql, first.Span)})
		default:
			return ""
		}
	}
	if !found {
		return ""
	}
	if item := b.selectItemOf(name.Span); item != nil && !b.makesOneRowOfSeveral() && !b.sortsByNumber() {
		edits = append(edits, edit{diag.Span{Offset: item.Span.Offset}, "key, "})
	}
	// The last one first, so that the places of the others stay right. Of two at
	// one place, the one with a length goes first, as it is behind the other.
	slices.SortStableFunc(edits, func(x, y edit) int {
		if x.at.Offset == y.at.Offset {
			return y.at.Length - x.at.Length
		}
		return y.at.Offset - x.at.Offset
	})
	sql := b.sql
	for i, e := range edits {
		if i > 0 && e.at == edits[i-1].at {
			continue
		}
		sql = rewrite(sql, e.at, e.text)
	}
	return sql
}

// selectItemOf returns the item of the select list that has the part of the
// query at span, or nil.
func (b *binder) selectItemOf(span diag.Span) *ast.SelectItem {
	for i, item := range b.query.Select {
		if item.Span.Offset <= span.Offset && span.End() <= item.Span.End() {
			return &b.query.Select[i]
		}
	}
	return nil
}

// makesOneRowOfSeveral reports whether the query groups its rows, aggregates
// them, or leaves out the rows that repeat, or has a column called key already:
// the column key does not go in front of an item there.
func (b *binder) makesOneRowOfSeveral() bool {
	q := b.query
	if q.Distinct || len(q.GroupBy) > 0 || q.GroupByAll || q.Having != nil {
		return true
	}
	return slices.ContainsFunc(q.Select, func(item ast.SelectItem) bool {
		return aggregates(item.Expr, b.funcs) || item.Alias != nil && value.EqualName(item.Alias.Name, fn.EachColumns[0])
	})
}

// sortsByNumber reports whether ORDER BY names a column of the result by its
// number, as order by 1, or sorts by every column, as ORDER BY ALL does: a column
// key in front of the others would change what it sorts by.
func (b *binder) sortsByNumber() bool {
	return slices.ContainsFunc(b.query.OrderBy, func(o ast.OrderItem) bool {
		if _, all := o.Expr.(*ast.Star); all {
			return true
		}
		_, ok := constant(o.Expr)
		return ok
	})
}

// givenNames returns the names that the lambdas and the list comprehensions of
// q give to their parameters, and the places of its queries inside an
// expression, whose tables give names too.
func givenNames(q *ast.Query) (names []string, inside []diag.Span) {
	var walk func(e ast.Expr)
	walk = func(e ast.Expr) {
		switch e := e.(type) {
		case nil:
			return
		case *ast.Subquery:
			inside = append(inside, e.Span)
			return
		case *ast.Lambda:
			for _, p := range e.Params {
				names = append(names, p.Name)
			}
		case *ast.Comprehension:
			for _, p := range e.Params {
				names = append(names, p.Name)
			}
		}
		for _, child := range children(e) {
			walk(child)
		}
	}
	for _, u := range q.Unnests {
		walk(u.List)
	}
	for _, item := range q.Select {
		walk(item.Expr)
	}
	for _, o := range q.OrderBy {
		walk(o.Expr)
	}
	for _, e := range append(slices.Clone(q.GroupBy), q.Where, q.Having, q.Limit, q.Offset) {
		walk(e)
	}
	return names, inside
}
