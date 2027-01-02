package bind

import (
	"slices"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// star binds `*` or `x.*`: one item for each column of the tables of FROM, or of
// the table x, or for each field of the column x, without those that EXCLUDE
// names. The columns of the input go first, and then that of each UNNEST.
func (b *binder) star(item ast.SelectItem, s *ast.Star) ([]plan.Item, error) {
	var parent *plan.Column
	members, lists := b.scan.Cols, b.lists
	if b.outer != nil {
		// The columns of the scan of a query inside an expression are what it reads
		// of the row around it, and no table of its own.
		members = nil
	}
	switch {
	case s.Table == nil:
	case b.isTable(*s.Table):
		lists = nil
	case b.listTable(s.Table.Name) != nil:
		members, lists = nil, []*listTable{b.listTable(s.Table.Name)}
	default:
		var err error
		if parent, err = b.starColumn(*s.Table); err != nil {
			return nil, err
		}
		members, lists = parent.Typ.Fields, nil
	}
	names := fieldNames(members)
	if ofInput := s.Table == nil || b.isTable(*s.Table); ofInput && !b.src.Open {
		names = b.names()
	}
	left, leftLists, err := b.exclude(s, names, lists, parent)
	if err != nil {
		return nil, err
	}
	var items []plan.Item
	for i, m := range members {
		if left[m.Name] {
			continue
		}
		var x plan.Expr = &plan.Column{Span: s.Span, Index: i, Name: m.Name, Typ: m.Type}
		if parent != nil {
			x = &plan.Field{Span: s.Span, X: parent, Name: m.Name, Index: i, Typ: m.Type}
		} else {
			b.outputs = append(b.outputs, output{name: m.Name, expr: x})
		}
		items = append(items, plan.Item{Span: item.Span, Name: m.Name, Expr: x})
	}
	for _, list := range lists {
		for i, c := range list.columns {
			if leftLists[listPlace{list, i}] {
				continue
			}
			x := b.addedColumn(list.ord+i, s.Span, c.name, c.typ)
			b.outputs = append(b.outputs, output{name: c.name, expr: x})
			items = append(items, plan.Item{Span: item.Span, Name: c.name, Expr: x})
		}
	}
	return items, nil
}

// starColumn returns the column in front of `.*`, which has to be an object.
// Over an open source it may be anything, and has no fields.
func (b *binder) starColumn(name ast.Ident) (*plan.Column, error) {
	col, err := b.named(name, name.Span)
	if col == nil && err == nil && b.src.Open {
		col = b.trust(name, name.Span)
	}
	switch {
	case err != nil:
		return nil, err
	case col == nil:
		return nil, b.unknownParent([]ast.Ident{name})
	case col.Typ.Kind == value.KindJSON:
		return nil, cannot(name.Span, "list the keys of "+written(col.Name)+" with .*, because it is not an object in every row,", "write the keys one by one, as in "+written(col.Name)+".id")
	case col.Typ.Kind != value.KindStruct && !b.src.Open:
		return nil, diag.Errorf(diag.TypeMismatch, "%s is %s, and only an object has fields that .* can list: write %s by itself", written(col.Name), a(col.Typ), written(col.Name)).At(name.Span)
	case col.Typ.NoKeys() && !b.src.Open:
		// DuckDB stops too: it has the column as a JSON (D-009).
		text := written(col.Name)
		return nil, diag.Errorf(diag.TypeMismatch, "%s.* is a column for each key of %s, and %s: write %s by itself", text, text, noKeys(text), text).At(name.Span)
	}
	return col, nil
}

// listPlace is a column of an UNNEST or a json_each of FROM: the table and the
// place of the column among those of the table.
type listPlace struct {
	table *listTable
	at    int
}

// exclude returns which of names, the columns or fields of a star, EXCLUDE
// leaves out, and which columns of lists, the UNNESTs of FROM whose columns the
// star has too. The names are those of the input, because a column that is left
// out may not be loaded (Unread). parent is the column in front of the star, or
// nil for the tables. A name alone leaves out every column of the star that has
// it.
func (b *binder) exclude(s *ast.Star, names []string, lists []*listTable, parent *plan.Column) (map[string]bool, map[listPlace]bool, error) {
	left, leftLists := map[string]bool{}, map[listPlace]bool{}
	all := slices.Clone(names)
	for _, list := range lists {
		all = append(all, list.names()...)
	}
	for _, ref := range s.Exclude {
		path := ref.Path
		name := path[len(path)-1]
		inInput, inLists := names, lists
		switch n := b.schema(path); {
		case len(path) == 1:
		case parent != nil:
			// DuckDB drops the names in front of a field without a look at them.
			return nil, nil, cannot(ref.Span, "read a dotted name in the EXCLUDE of "+written(parent.Name)+".*", "write the last name alone").
				WithHint(rewrite(b.sql, ref.Span, textOf(b.sql, name.Span)))
		case n > 0 && len(path) == n+2:
			return nil, nil, schemaInFront(b.sql, path[0].Span, path[n])
		case b.isTable(path[:len(path)-1]...):
			inLists = nil
		case len(path) == 2 && slices.Contains(lists, b.listTable(path[0].Name)):
			inInput, inLists = nil, []*listTable{b.listTable(path[0].Name)}
		default:
			return nil, nil, b.notInStar(ref, all)
		}
		found, twice := false, false
		for _, list := range inLists {
			for i, c := range list.columns {
				if value.EqualName(c.name, name.Name) {
					twice = twice || leftLists[listPlace{list, i}]
					leftLists[listPlace{list, i}], found = true, true
				}
			}
		}
		at, several := find(inInput, name.Name)
		switch {
		case twice:
			return nil, nil, diag.Errorf(diag.SQLSyntax, "EXCLUDE names the column %s twice: name it once", name.Name).At(ref.Span)
		case len(several) > 0:
			return nil, nil, ambiguous(name, "columns", several)
		case at < 0 && (b.src.Open || found):
		case at < 0:
			return nil, nil, b.notInStar(ref, all)
		case left[inInput[at]]:
			return nil, nil, diag.Errorf(diag.SQLSyntax, "EXCLUDE names the column %s twice: name it once", inInput[at]).At(ref.Span)
		default:
			left[inInput[at]] = true
		}
	}
	return left, leftLists, nil
}

func (b *binder) notInStar(ref *ast.ColumnRef, names []string) error {
	text, unique := columnsText(names)
	return diag.Errorf(diag.ColumnNotFound, "EXCLUDE names %s, which is not in the *%s", textOf(b.sql, ref.Span), text).
		At(ref.Span).
		WithCandidates(similar(unique, lower(ref.Path[len(ref.Path)-1].Name))...)
}
