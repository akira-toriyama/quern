package load

import "slices"

// What is remembered of the keys inside the unused columns is limited, because
// a key can be data: a date, a path or the name of a package. With these limits
// it takes 15 MB at most (measured on 2026-12-23), so size.go does not count it.
// If it did, a query could stop with input-too-large because of a column that it
// does not use.
const (
	// maxInner is how many places are remembered.
	maxInner = 10_000
	// maxInnerKeys is how many keys one place can have, so that one object whose
	// keys are data does not leave the rest of the input without room.
	maxInnerKeys = 500
	// maxInnerDepth is how many arrays and objects can be around a key, the row
	// included. A syntax tree nests without end, and each level of it is a place
	// of its own. The limit leaves room for the deepest keys of a list of
	// Kubernetes objects, such as items[].spec.jobTemplate.spec.template.spec.
	// volumes[].projected.sources[].downwardAPI.items[].fieldRef.fieldPath with 17
	// around it.
	maxInnerDepth = 20
	// maxInnerName is the length in bytes of the longest key.
	maxInnerName = 256
)

// InnerKey is a key inside the values of a column that Input.Table leaves out.
type InnerKey struct {
	// Path leads from a row to the key: the column is the first step, and the key
	// the last.
	Path []Step
	// Has is how many objects have the key, of the Objects that are there.
	Has, Objects int
}

// Step is one key of a path.
type Step struct {
	Key string
	// Arrays is how many arrays, one inside the other, lie between this key and
	// the next step: 1 for items in items[].lane, 2 for grid in grid[][].x, and 0
	// for status in status.phase and for the last step.
	Arrays int
}

// node is a place inside a column that the query does not use, with what is
// remembered of the values there.
type node struct {
	// name is the key that leads here, and has how many objects have it. A column
	// and the elements of an array have neither.
	name string
	has  int
	// objects is how many of the values are objects, and keys what is at their
	// keys, in the order in which these first appear.
	objects int
	keys    []*node
	index   map[string]int
	// next is the number of the key that probably comes next in an object.
	next int
	// elem is there if an array has an array or an object in it.
	elem *node
}

// innerKeys are the nodes of a sheet.
type innerKeys struct {
	// columns has the nodes of the first maxInnerKeys columns, or nil for one that
	// has no array and no object in it.
	columns []*node
	// rows is the place of the rows themselves, as the values of the column json.
	// Its keys are the columns, so it has no nodes for them.
	rows node
	// count is how many nodes there are.
	count int
	// cut says that a key is missing because of a limit, and passed that a column
	// that the query uses has arrays or objects, whose keys are not remembered.
	cut, passed bool
}

// add returns a new node, or nil if there are too many.
func (in *innerKeys) add(name string) *node {
	if in.count == maxInner {
		in.cut = true
		return nil
	}
	in.count++
	return &node{name: name}
}

// column returns the node of a column, or nil if there is no room for it.
func (in *innerKeys) column(col int) *node {
	if col >= maxInnerKeys {
		in.cut = true
		return nil
	}
	for len(in.columns) <= col {
		in.columns = append(in.columns, nil)
	}
	if in.columns[col] == nil {
		in.columns[col] = in.add("")
	}
	return in.columns[col]
}

// key returns the node at a key of the objects at n, or nil if there is no room
// for it. depth is how many arrays and objects are around the key.
func (in *innerKeys) key(n *node, name []byte, depth int) *node {
	i := n.next
	if i >= len(n.keys) || n.keys[i].name != string(name) {
		var ok bool
		if i, ok = n.index[string(name)]; !ok {
			if len(n.keys) == maxInnerKeys || depth > maxInnerDepth || len(name) > maxInnerName {
				in.cut = true
				return nil
			}
			key := in.add(string(name))
			if key == nil {
				return nil
			}
			if n.index == nil {
				n.index = map[string]int{}
			}
			i = len(n.keys)
			n.index[key.name] = i
			n.keys = append(n.keys, key)
		}
	}
	n.next = i + 1
	n.keys[i].has++
	return n.keys[i]
}

// remember reads a value like scanner.value, and remembers the keys inside it at
// n, unless that is nil.
func (rd *reader) remember(n *node, level int) error {
	rd.node, rd.nested = n, rd.onInner
	err := rd.value(level)
	rd.node, rd.nested = nil, rd.onNested
	if n != nil && rd.last == '{' {
		n.objects++
	}
	return err
}

// inner reads a member or an element of a value at rd.node.
func (rd *reader) inner(level int) error {
	around := rd.node
	if around == nil {
		return rd.value(level + 1)
	}
	inner := &rd.sheet.inner
	var n *node
	if f := rd.frames[level]; f.object {
		if len(f.keys.ends) == 1 {
			around.next = 0
		}
		n = inner.key(around, rd.key, level-rd.origin)
	} else if rd.atNested() {
		if around.elem == nil {
			around.elem = inner.add("")
		}
		n = around.elem
	}
	rd.node = n
	err := rd.value(level + 1)
	rd.node = around
	if n != nil && rd.last == '{' {
		n.objects++
	}
	return err
}

// atNested reports whether an array or an object is next.
func (rd *reader) atNested() bool {
	c := rd.peek()
	return c == '{' || c == '['
}

// innerOfColumns returns the keys inside the columns of a table of objects, and
// whether some are missing.
func (sh *sheet) innerOfColumns() ([]InnerKey, bool) {
	var keys []InnerKey
	for col, n := range sh.inner.columns {
		keys = n.appendTo(keys, []Step{{Key: sh.names[col]}})
	}
	return keys, sh.inner.cut
}

// innerOfRows returns the keys inside the rows of a table that has them in the
// one column json, and whether some are missing.
func (sh *sheet) innerOfRows() ([]InnerKey, bool) {
	var keys []InnerKey
	path := []Step{{Key: valuesColumn}}
	cut := sh.inner.cut || sh.inner.passed
	for col, name := range sh.names {
		if col == maxInnerKeys {
			cut = true
			break
		}
		if len(name) > maxInnerName {
			cut = true
			continue
		}
		at := append(slices.Clip(path), Step{Key: name})
		keys = append(keys, InnerKey{Path: at, Has: sh.has[col], Objects: sh.inner.rows.objects})
		if col < len(sh.inner.columns) {
			keys = sh.inner.columns[col].appendTo(keys, at)
		}
	}
	return sh.inner.rows.appendTo(keys, path), cut
}

// appendTo adds the keys inside the values at n, to which path leads.
func (n *node) appendTo(keys []InnerKey, path []Step) []InnerKey {
	if n == nil {
		return keys
	}
	for _, key := range n.keys {
		at := append(slices.Clip(path), Step{Key: key.name})
		keys = append(keys, InnerKey{Path: at, Has: key.has, Objects: n.objects})
		keys = key.appendTo(keys, at)
	}
	path = slices.Clone(path)
	path[len(path)-1].Arrays++
	return n.elem.appendTo(keys, path)
}
