package describe

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/akira-toriyama/quern/internal/value"
)

const (
	// maxText is how many characters of one text a cell shows.
	maxText = 40
	// maxCell is about how many characters the values or the keys in one cell have.
	maxCell = 400
	// maxDifferent is how many different values of a place are counted.
	maxDifferent = 10_000
	// allOf is how many different values are always shown, and examples how many of
	// those that hardly ever occur twice, such as ids and titles.
	allOf    = 5
	examples = 3
)

// tally counts the different values of a place that are no lists or objects. Two
// values are the same if GROUP BY puts them into one group.
type tally struct {
	// convert says that the values are of several types, because they are under
	// different keys. They are then compared as in a column that mixes types.
	convert bool
	total   int
	found   map[tallyKey]int
	// values are the different ones in the order in which they first appear. There
	// are no more than maxDifferent, and over says that others follow.
	values []counted
	over   bool
	// least and most are the smallest and the largest value, unless unordered says
	// that one is no number, date or time.
	least, most value.Value
	unordered   bool
	buf         []byte
}

type counted struct {
	value value.Value
	count int
}

type tallyKey struct {
	kind value.Kind
	text string
}

func (t *tally) add(v value.Value) {
	if t.convert {
		v = plain(v)
	}
	if !t.unordered {
		switch {
		case !hasOrder(v):
			t.unordered = true
		case t.least.IsNull():
			t.least, t.most = v, v
		case value.Compare(v, t.least) < 0:
			t.least = v
		case value.Compare(v, t.most) > 0:
			t.most = v
		}
	}
	if t.over {
		return
	}
	t.total++
	at, ok := t.find(v)
	switch {
	case ok:
		t.values[at].count++
	case len(t.values) == maxDifferent:
		t.over, t.found = true, nil
	default:
		t.values = append(t.values, counted{v, 1})
	}
}

// find returns the index that v has in values, and gives it the next one if it is
// new and there is room.
func (t *tally) find(v value.Value) (at int, ok bool) {
	key := tallyKey{kind: v.Kind()}
	if key.kind == value.KindVarchar || isJSONText(v) {
		// The text is not copied, because it may be long. The loader has one spelling
		// for a text in JSON.
		key.text = v.Str()
		at, ok = t.found[key]
	} else {
		t.buf = v.AppendKey(t.buf[:0])
		if at, ok = t.found[tallyKey{key.kind, string(t.buf)}]; !ok {
			key.text = string(t.buf)
		}
	}
	if !ok && len(t.values) < maxDifferent {
		if t.found == nil {
			t.found = map[tallyKey]int{}
		}
		t.found[key] = len(t.values)
	}
	return at, ok
}

// isJSONText reports whether v is a string in a column that mixes types.
func isJSONText(v value.Value) bool {
	return v.Kind() == value.KindJSON && v.Str()[0] == '"'
}

// hasOrder reports whether v is a number, a date or a time.
func hasOrder(v value.Value) bool {
	switch v.Kind() {
	case value.KindBigInt, value.KindHugeInt, value.KindDouble,
		value.KindDate, value.KindTime, value.KindTimestamp, value.KindTimestampTZ:
		return true
	case value.KindJSON:
		return v.Str()[0] != '"' && v.Str() != "true" && v.Str() != "false"
	}
	return false
}

// plain returns a value of any type as one of two: a text as a VARCHAR, and a
// number or a boolean as a JSON.
func plain(v value.Value) value.Value {
	switch v.Kind() {
	case value.KindJSON:
		if isJSONText(v) {
			return value.Varchar(unquote(v.Str()))
		}
		return v
	case value.KindBoolean, value.KindBigInt, value.KindHugeInt, value.KindDouble:
		return value.JSON(v.Text())
	}
	return value.Varchar(v.Text())
}

// String is the cell of the column values.
func (t *tally) String() string {
	if len(t.values) == 0 {
		return ""
	}
	different := fmt.Sprintf("%d different: ", len(t.values))
	if t.over {
		different = "over " + different
	}
	often := !t.over && t.total >= 2*len(t.values)
	if often || len(t.values) <= allOf {
		byCount := slices.Clone(t.values)
		slices.SortStableFunc(byCount, func(a, b counted) int { return b.count - a.count })
		cells := make([]string, len(byCount))
		for i, c := range byCount {
			cells[i] = fmt.Sprintf("%s (%d)", literal(c.value), c.count)
		}
		if cell, all := fit(cells); all {
			return cell
		} else if t.unordered {
			return different + cell
		}
	}
	if !t.unordered {
		return different + literal(t.least) + " to " + literal(t.most)
	}
	var some []string
	for _, c := range t.values[:examples] {
		some = append(some, literal(c.value))
	}
	return different + strings.Join(some, ", ") + ", …"
}

// fit joins as many of the parts as fit into a cell, and at least one. all says
// that no part is left out, and otherwise the text ends with "…".
func fit(parts []string) (text string, all bool) {
	var b strings.Builder
	length := 0
	for i, part := range parts {
		length += utf8.RuneCountInString(part)
		if i > 0 {
			if length > maxCell {
				return b.String() + ", …", false
			}
			b.WriteString(", ")
			length += len(", ")
		}
		b.WriteString(part)
	}
	return b.String(), true
}

// literal returns a value that is no list or object as SQL writes it, or its
// start if it is long.
func literal(v value.Value) string {
	v = plain(v)
	if v.Kind() == value.KindVarchar {
		return "'" + strings.ReplaceAll(cut(v.Str()), "'", "''") + "'"
	}
	return cut(v.Str())
}

// cut returns a text, or its first maxText characters and "…" if it has more.
func cut(text string) string {
	n := 0
	for at := range text {
		if n == maxText {
			return text[:at] + "…"
		}
		n++
	}
	return text
}
