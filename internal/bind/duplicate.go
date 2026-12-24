package bind

import (
	"slices"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/keyword"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// DuplicateColumn returns the error for a result that has two columns with the
// same spelling and is to be written as JSON, or nil if it has none (D-026 in
// docs/duckdb-differences.md). bound is the plan of q. The hint is q with another
// name for each column but the first.
func DuplicateColumn(q *ast.Query, bound *plan.Query) error {
	items := itemsOf(bound.Root)
	seen := map[string]bool{}
	for _, item := range items {
		if seen[item.Name] {
			return diag.Errorf(diag.DuplicateColumn, "--json cannot write two columns named %s: a JSON object keeps one value for each name, and most readers keep only the last", keyword.Shown(item.Name)).
				At(selected(q, item).Expr.Pos()).
				WithHint(renamed(q, items))
		}
		seen[item.Name] = true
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
// one has. A column of a `*` keeps its name where it can, because a new one
// takes it out of the `*`.
func renamed(q *ast.Query, items []plan.Item) string {
	count := map[string]int{}
	var taken []string
	for _, item := range items {
		if count[item.Name]++; count[item.Name] == 1 {
			taken = append(taken, item.Name)
		}
	}
	// free returns name, or the first of name_2, name_3 that no column has.
	free := func(name string) string {
		is := func(other string) bool { return value.EqualName(other, name) }
		for base, n := name, 2; slices.ContainsFunc(taken, is); n++ {
			name = base + "_" + strconv.Itoa(n)
		}
		taken = append(taken, name)
		return name
	}
	// keeps has the names that a column of the result keeps.
	keeps := map[string]bool{}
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
				entries[i] = renamedStar(q.Text, star, own, keeps, free)
				continue
			}
			name := own[0].Name
			if count[name] == 1 {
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
	first, last := q.Select[0].Span, q.Select[len(q.Select)-1].Span
	return q.Text[:first.Offset] + strings.Join(entries, ", ") + q.Text[last.End():]
}

// renamedStar returns the text of a star whose columns are own, without those
// whose name an earlier star has, and these after it with an alias.
func renamedStar(sql string, star *ast.Star, own []plan.Item, keeps map[string]bool, free func(string) string) string {
	table := ""
	if star.Table != nil {
		table = textOf(sql, star.Table.Span)
	}
	var left, moved []string
	for _, ref := range star.Exclude {
		left = append(left, textOf(sql, ref.Span))
	}
	for _, item := range own {
		if !keeps[item.Name] {
			keeps[item.Name] = true
			continue
		}
		name := keyword.Quote(item.Name)
		left = append(left, name)
		alias, path := item.Name, name
		if table != "" {
			alias, path = star.Table.Name+"_"+item.Name, table+"."+name
		}
		moved = append(moved, path+" as "+keyword.Quote(free(alias)))
	}
	switch len(moved) {
	case 0:
		return textOf(sql, star.Span)
	case len(own):
		return strings.Join(moved, ", ")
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
