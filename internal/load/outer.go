package load

import (
	"slices"

	"github.com/akira-toriyama/quern/internal/value"
)

// Outer is what an input that is one object holds, which a query over the whole
// input reads as one row: perhaps the rows that were meant, in a list inside it,
// as in {"total":2,"tasks":[…]}.
type Outer struct {
	// List is the way to the longest list of objects in the object: its key, as
	// tasks, or with the keys of the objects around it, as meta and runs. A list
	// inside another list does not count. Of two lists with as many objects, it is
	// the first. It is nil if the object holds no list of objects.
	List []string
	// Objects is how many objects that list has. Its other elements, such as null,
	// do not count.
	Objects int
}

// outer returns what is inside the one object of the input, which is the row of
// sh, and t is the table of that row. A column that t has is found in its value,
// and any other in the keys that inner.go remembers of it.
func outer(sh *sheet, t value.Table) *Outer {
	out := &Outer{}
	found := func(path []string, objects int) {
		if objects > out.Objects {
			out.List, out.Objects = slices.Clone(path), objects
		}
	}
	columns := make(map[string]int, len(t.Columns)) // a search for each key takes seconds with 50,000 keys
	for i, f := range t.Columns {
		columns[f.Name] = i
	}
	for col, name := range sh.names {
		at, used := columns[name]
		switch {
		case used && len(t.Rows) == 1:
			listsInValue(t.Rows[0][at], t.Columns[at].Type, []string{name}, found)
		case col < len(sh.inner.columns):
			sh.inner.columns[col].lists([]string{name}, found)
		}
	}
	return out
}

// lists calls found with the way to each list of objects at n, and in the
// objects at n, and how many objects the list has.
func (n *node) lists(path []string, found func(path []string, objects int)) {
	if n == nil {
		return
	}
	if n.elem != nil && n.elem.objects > 0 {
		found(path, n.elem.objects)
	}
	for _, key := range n.keys {
		key.lists(append(slices.Clip(path), key.name), found)
	}
}

// listsInValue is lists for the value v of the type typ.
func listsInValue(v value.Value, typ value.Type, path []string, found func(path []string, objects int)) {
	if v.IsNull() {
		return
	}
	switch {
	case typ.Kind == value.KindList && v.Kind() == value.KindList && typ.Elem != nil && typ.Elem.Kind == value.KindStruct:
		objects := 0
		for _, elem := range v.Elems() {
			if !elem.IsNull() {
				objects++
			}
		}
		if objects > 0 {
			found(path, objects)
		}
	case typ.Kind == value.KindStruct && v.Kind() == value.KindStruct:
		elems := v.Elems()
		for i, field := range typ.Fields {
			if i < len(elems) {
				listsInValue(elems[i], field.Type, append(slices.Clip(path), field.Name), found)
			}
		}
	}
}
