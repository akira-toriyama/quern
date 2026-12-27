package bind

import (
	"slices"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/keyword"
	"github.com/akira-toriyama/quern/internal/plan"
)

// DuplicateColumn returns the error for a result that has two columns with the
// same spelling and is to be written as JSON, or nil if it has none (D-026 in
// docs/duckdb-differences.md). bound is the plan of q. The hint is q with another
// name for each column but the first.
func DuplicateColumn(q *ast.Query, bound *plan.Query) error {
	items := itemsOf(bound.Root)
	const twice = "--json cannot write two columns named %s: a JSON object keeps one value for each name, and most readers keep only the last"
	// Two columns of one name in one star are columns of the query that q reads,
	// in FROM or in WITH. A name of q means the first of them, so no other select
	// list has both, and the names have to change there.
	seen := map[string]diag.Span{}
	for _, item := range items {
		if entry, ok := seen[item.Name]; ok && entry == item.Span {
			if _, isStar := selected(q, item).Expr.(*ast.Star); isStar {
				return diag.Errorf(diag.DuplicateColumn, twice+". The query that this one reads selects both: give one of them another name there", keyword.Shown(item.Name)).
					At(selected(q, item).Expr.Pos())
			}
		}
		seen[item.Name] = item.Span
	}
	clear(seen)
	for _, item := range items {
		if _, ok := seen[item.Name]; ok {
			return diag.Errorf(diag.DuplicateColumn, twice, keyword.Shown(item.Name)).
				At(selected(q, item).Expr.Pos()).
				WithHint(renamed(q, items))
		}
		seen[item.Name] = item.Span
	}
	return nil
}

// itemsOf returns the columns of the result, which a plan has below the LIMIT if
// there is an ORDER BY.
func itemsOf(root plan.Node) []plan.Item {
	for {
		switch n := root.(type) {
		case *plan.Limit:
			root = n.Input
		case *plan.Project:
			return n.Items
		default:
			return nil
		}
	}
}

// selected returns the entry of the select list that a column comes from.
func selected(q *ast.Query, item plan.Item) ast.SelectItem {
	at := slices.IndexFunc(q.Select, func(s ast.SelectItem) bool { return s.Span == item.Span })
	return q.Select[at]
}

// renamed returns the text of q with an alias for each column whose name another
// one has. The rows and their order stay the same, so of several columns with an
// alias the last one keeps it: that is the one that WHERE and ORDER BY mean. After
// those, a column of a `*` keeps its name where it can, because a new one takes it
// out of the `*`.
func renamed(q *ast.Query, items []plan.Item) string {
	count := map[string]int{}
	// The names of q count too: a new alias would change what one of them means.
	// A name is taken in any case, as value.EqualName compares.
	taken := map[string]bool{}
	for _, name := range newReads(q, q.From.Name.Name).names {
		taken[lower(name)] = true
	}
	for _, item := range items {
		count[item.Name]++
		taken[lower(item.Name)] = true
	}
	// free returns name, or the first of name_2, name_3 that is not taken. next is
	// where to go on for a name: a result can have a thousand columns of one name.
	next := map[string]int{}
	free := func(name string) string {
		base := name
		for n := max(next[base], 2); taken[lower(name)]; n++ {
			name, next[base] = base+"_"+strconv.Itoa(n), n+1
		}
		taken[lower(name)] = true
		return name
	}
	// keeps has the names that a column of the result keeps, and last the entry
	// that keeps an alias.
	keeps, last := map[string]bool{}, map[string]int{}
	for i, s := range q.Select {
		if s.Alias != nil {
			keeps[s.Alias.Name], last[s.Alias.Name] = true, i
		}
	}
	numbered := slices.ContainsFunc(q.OrderBy, func(o ast.OrderItem) bool {
		n, _ := number(o.Expr)
		return n != nil
	})
	entries := make([]string, len(q.Select))
	for _, stars := range [...]bool{true, false} {
		for i, s := range q.Select {
			star, isStar := s.Expr.(*ast.Star)
			if isStar != stars {
				continue
			}
			var own []plan.Item
			for _, item := range items {
				if item.Span == s.Span {
					own = append(own, item)
				}
			}
			entries[i] = textOf(q.Text, s.Span)
			if isStar {
				entries[i] = renamedStar(q.Text, star, own, numbered, keeps, free)
				continue
			}
			name := own[0].Name
			if at, ok := last[name]; count[name] == 1 || ok && at == i {
				continue
			}
			alias := longName(s, name)
			if alias == name && !keeps[name] {
				keeps[name] = true
				continue
			}
			entries[i] = textOf(q.Text, s.Expr.Pos()) + " as " + keyword.Quote(free(alias))
		}
	}
	list := q.Select[0].Span.Cover(q.Select[len(q.Select)-1].Span)
	return rewrite(q.Text, list, strings.Join(entries, ", "))
}

// renamedStar returns the text of a star whose columns are own, without those
// whose name is in keeps, and these after it with an alias. That moves them, so if
// the query has the number of a column (numbered) it returns all of own instead,
// one by one.
func renamedStar(sql string, star *ast.Star, own []plan.Item, numbered bool, keeps map[string]bool, free func(string) string) string {
	table := ""
	if star.Table != nil {
		table = textOf(sql, star.Table.Span)
	}
	var left, moved, each []string
	for _, ref := range star.Exclude {
		left = append(left, textOf(sql, ref.Span))
	}
	for _, item := range own {
		name := keyword.Quote(item.Name)
		alias, path := item.Name, name
		if table != "" {
			alias, path = star.Table.Name+"_"+item.Name, table+"."+name
		}
		if !keeps[item.Name] {
			keeps[item.Name] = true
			each = append(each, path)
			continue
		}
		left = append(left, name)
		moved = append(moved, path+" as "+keyword.Quote(free(alias)))
		each = append(each, moved[len(moved)-1])
	}
	switch {
	case len(moved) == 0:
		return textOf(sql, star.Span)
	case len(moved) == len(own) || numbered:
		return strings.Join(each, ", ")
	}
	all := "*"
	if table != "" {
		all = table + ".*"
	}
	return all + " exclude (" + strings.Join(left, ", ") + "), " + strings.Join(moved, ", ")
}

// longName is the name to try first for a column that needs one: all names of a
// path, as before_value for before.value, or else the name that it has.
func longName(s ast.SelectItem, name string) string {
	ref, ok := s.Expr.(*ast.ColumnRef)
	if !ok || s.Alias != nil {
		return name
	}
	names := make([]string, len(ref.Path))
	for i, part := range ref.Path {
		names[i] = part.Name
	}
	return strings.Join(names, "_")
}
