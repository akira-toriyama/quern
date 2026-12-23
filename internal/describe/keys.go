package describe

import (
	"fmt"
	"strings"

	"github.com/akira-toriyama/quern/internal/keyword"
)

const (
	// fewKeys is how many keys always get a row each if they look like names: a
	// record can have some objects of one shape, such as before and after, or the
	// 8 links of a pull request in the API of GitHub.
	fewKeys = 10
	// manyKeys is how many keys of one type can get a row each. Rows for 200 keys
	// are 6,000 characters or more, and Claude Code shows about 30,000.
	manyKeys = 200
)

// keysAreData reports whether the keys of some objects are data and not names, so
// that one row can stand for all of them. objects is how many objects there are.
//
// The values then have one shape (alike). That is not enough, because a record can
// have many keys whose values happen to be all texts: one row for them would hide
// the names that a query needs. So the keys have to show it as well:
//
//   - Most of them do not look like names: 2026-12-16, node_modules/yaml.
//   - Or there are more than fewKeys, and their values are lists or objects. A
//     record rarely has that many of one shape.
//   - Or there are more than fewKeys, and an object has less than a quarter of them
//     on average. The objects of a record share most of their keys.
//   - Or there are more than manyKeys.
//
// If it is wrong about a record, the note still has as many of the names as fit.
func keysAreData(keys []key, objects int) bool {
	if len(keys) < 2 {
		return false
	}
	places := make([][]source, len(keys))
	entries, odd := 0, 0
	for i, k := range keys {
		places[i] = k.sources
		entries += total(k.sources)
		if !likeName(k.name) {
			odd++
		}
	}
	of, same := alike(places)
	switch {
	case !same:
		return false
	case odd*2 > len(keys):
		return true
	case len(keys) <= fewKeys:
		return false
	}
	return of&(isList|isObject) != 0 || entries*4 < objects*len(keys) || len(keys) > manyKeys
}

// likeName reports whether a key looks like the name of a field. It may have a
// space, a hyphen or a dot, as the headers of a spreadsheet and http.method do,
// and begin with @ or +@, as the attributes of XML do in JSON.
func likeName(key string) bool {
	return key != "" && (key[0] < '0' || key[0] > '9') && !strings.ContainsAny(strings.TrimLeft(key, "+@"), "/:@")
}

// shape is the types of JSON that a place has, one bit for each.
type shape uint8

const (
	isText shape = 1 << iota
	isNumber
	isBoolean
	isList
	isObject
)

// shapeOf returns the types of the values at sources. null is none of them.
func shapeOf(sources []source) shape {
	var found shape
	for _, s := range sources {
		for _, of := range s.kinds() {
			if of.count > 0 {
				found |= of.shape
			}
		}
	}
	return found
}

// alike reports whether the values at all places have one shape, which it returns
// for the places as they are. A place without a value that is not null fits any.
//
//   - They have one type of JSON, so a date and a text are alike.
//   - The elements of lists are alike.
//   - Objects share their keys: most of the keys of an average one are in more than
//     half of the places. The entries of a lock file share version and integrity,
//     and each may have some keys of its own.
func alike(places [][]source) (of shape, same bool) {
	for _, sources := range places {
		found := shapeOf(sources)
		if found&(found-1) != 0 || of != 0 && found != 0 && found != of {
			return 0, false
		}
		of |= found
	}
	switch of {
	case isList:
		elems := make([][]source, len(places))
		for i, sources := range places {
			elems[i] = elemsOf(sources)
		}
		_, same = alike(elems)
		return of, same
	case isObject:
		return of, shareKeys(places)
	}
	return of, true
}

func shareKeys(places [][]source) bool {
	held := map[string]int{} // in how many places a key is
	filled, all, shared := 0, 0, 0
	for _, sources := range places {
		here := map[string]bool{}
		for _, s := range sources {
			for _, f := range s.typ.Fields {
				here[f.Name] = true
			}
		}
		for name := range here {
			held[name]++
		}
		if len(here) > 0 {
			filled++
		}
	}
	for _, n := range held {
		all += n
		if n*2 > filled {
			shared += n
		}
	}
	return shared*2 >= all
}

// sqlName returns a key as a query writes it. Every keyword can follow a dot, but
// not every one can be a column.
func sqlName(name string, column, quotes bool) string {
	quoted := keyword.Quote(name)
	if quotes && quoted == name {
		return `"` + name + `"`
	}
	if !quotes && keyword.Lookup(name) != 0 && (!column || keyword.IsColumn(name)) {
		return name
	}
	return quoted
}

// keysNote is the note on a row that stands for keys.
func keysNote(keys []key, column bool) string {
	names := make([]string, len(keys))
	for i, k := range keys {
		names[i] = sqlName(cut(k.name), column, false)
	}
	text, _ := fit(names)
	return fmt.Sprintf("stands for %d keys: %s", len(keys), text)
}

// caseNotes returns for each key the note on the other keys that differ from it
// only in case, or "".
func caseNotes(keys []key, column bool) []string {
	same := map[string][]int{}
	for i, k := range keys {
		folded := fold(k.name)
		same[folded] = append(same[folded], i)
	}
	notes := make([]string, len(keys))
	for _, group := range same {
		for _, i := range group {
			var others []string
			for _, j := range group {
				if j != i {
					others = append(others, sqlName(keys[j].name, column, true))
				}
			}
			if others != nil {
				text, _ := fit(others)
				notes[i] = "differs only in case from " + text
			}
		}
	}
	return notes
}

// fold returns the same text for all names that value.EqualName takes for one.
func fold(name string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, name)
}

// ofKind is how many values of one type of JSON a place has.
type ofKind struct {
	shape shape
	name  string
	count int
}

func (s source) kinds() [5]ofKind {
	return [...]ofKind{
		{isText, "text", s.seen.Strings},
		{isNumber, "number", s.seen.Numbers},
		{isBoolean, "boolean", s.seen.Booleans},
		{isList, "list", s.seen.Lists},
		{isObject, "object", s.seen.Objects},
	}
}
