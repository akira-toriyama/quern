package bind

import (
	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// star binds `*` or `x.*`: one item for each column of the table, or for each
// field of the column x, without those that EXCLUDE names.
func (b *binder) star(item ast.SelectItem, s *ast.Star) ([]plan.Item, error) {
	var parent *plan.Column
	members := b.scan.Cols
	if s.Table != nil && !b.isTable(*s.Table) {
		var err error
		if parent, err = b.starColumn(*s.Table); err != nil {
			return nil, err
		}
		members = parent.Typ.Fields
	}
	names := fieldNames(members)
	if parent == nil && !b.src.Open {
		names = b.names()
	}
	left, err := b.exclude(s, names, parent)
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
	return items, nil
}

// starColumn returns the column in front of `.*`, which has to be an object.
// Over an open source it may be anything, and has no fields.
func (b *binder) starColumn(name ast.Ident) (*plan.Column, error) {
	col, err := b.column(name, name.Span)
	switch {
	case err != nil:
		return nil, err
	case col == nil:
		return nil, b.unknownParent([]ast.Ident{name})
	case col.Typ.Kind == value.KindJSON:
		return nil, cannot(name.Span, "list the keys of "+col.Name+" with .*, because it is not an object in every row,", "write the keys one by one, as in "+written(col.Name)+".id")
	case col.Typ.Kind != value.KindStruct && !b.src.Open:
		return nil, diag.Errorf(diag.TypeMismatch, "%s is %s, and only an object has fields that .* can list: write %s by itself", col.Name, a(col.Typ), written(col.Name)).At(name.Span)
	}
	return col, nil
}

// exclude returns which of names, the columns or fields of a star, EXCLUDE
// leaves out. They are those of the input, because a column that is left out may
// not be loaded (Unread). parent is the column in front of the star, or nil for
// the table.
func (b *binder) exclude(s *ast.Star, names []string, parent *plan.Column) (map[string]bool, error) {
	left := map[string]bool{}
	for _, ref := range s.Exclude {
		path := ref.Path
		name := path[len(path)-1]
		switch n := b.schema(path); {
		case len(path) == 1:
		case parent != nil:
			// DuckDB drops the names in front of a field without a look at them.
			return nil, cannot(ref.Span, "read a dotted name in the EXCLUDE of "+parent.Name+".*", "write the last name alone").
				WithHint(rewrite(b.sql, ref.Span, textOf(b.sql, name.Span)))
		case n > 0 && len(path) == n+2:
			return nil, schemaInFront(b.sql, path[0].Span, path[n])
		case !b.isTable(path[:len(path)-1]...):
			return nil, b.notInStar(ref, names)
		}
		at, several := find(names, name.Name)
		switch {
		case len(several) > 0:
			return nil, ambiguous(name, "columns", several)
		case at < 0 && b.src.Open:
		case at < 0:
			return nil, b.notInStar(ref, names)
		case left[names[at]]:
			return nil, diag.Errorf(diag.SQLSyntax, "EXCLUDE names the column %s twice: name it once", names[at]).At(ref.Span)
		default:
			left[names[at]] = true
		}
	}
	return left, nil
}

func (b *binder) notInStar(ref *ast.ColumnRef, names []string) error {
	return diag.Errorf(diag.ColumnNotFound, "EXCLUDE names %s, which is not in the *%s", textOf(b.sql, ref.Span), keysText("Its columns are", "Its only column is", names)).
		At(ref.Span).
		WithCandidates(similar(names, lower(ref.Path[len(ref.Path)-1].Name))...)
}
