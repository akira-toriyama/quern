package describe

import (
	"fmt"
	"math/bits"
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/internal/value"
)

// note is the cell of the column note.
func (p *place) note() string {
	var notes []string
	for _, n := range append(p.about, p.mixes(), p.reading(), p.rounding()) {
		if n != "" {
			notes = append(notes, n)
		}
	}
	return strings.Join(notes, "; ")
}

// mixes says how many values of each type of JSON there are if they are of
// several, and where that began.
func (p *place) mixes() string {
	of := shapeOf(p.sources)
	if bits.OnesCount8(uint8(of)) < 2 {
		return ""
	}
	var counts [5]ofKind
	var first *value.Example
	for _, s := range p.sources {
		for i, k := range s.kinds() {
			counts[i].name = k.name
			counts[i].count += k.count
		}
		first = earlier(first, s.seen.Mixed)
	}
	var parts []string
	for _, k := range counts {
		if k.count > 0 {
			parts = append(parts, plural(k.count, k.name))
		}
	}
	note := "mixes " + strings.Join(parts, ", ")
	if first != nil {
		note += "; the first of another type is " + where(first)
	}
	return note
}

// reading says in which format dates are read, or why a place where most of the
// texts are dates, times or UUIDs is text all the same.
func (p *place) reading() string {
	strs, text := 0, false
	var readings []value.Reading
	var offsets []string
	for _, s := range p.sources {
		if s.seen.Strings == 0 || s.typ.Kind == value.KindJSON {
			continue // a column that mixes types has no dates
		}
		strs += s.seen.Strings
		text = text || s.typ.Kind == value.KindVarchar
		if readings == nil {
			readings = make([]value.Reading, len(s.seen.Readings))
		}
		for i, r := range s.seen.Readings {
			sum := &readings[i]
			sum.Kind, sum.Format = r.Kind, r.Format
			sum.Count += r.Count
			sum.Missed = earlier(sum.Missed, r.Missed)
		}
		for _, offset := range s.seen.Offsets {
			if !slices.Contains(offsets, offset) {
				offsets = append(offsets, offset)
			}
		}
	}
	var best value.Reading
	for _, r := range readings {
		if r.Count > best.Count {
			best = r
		}
	}
	switch {
	case !text && (strs == 0 || best.Count < strs):
		// Under the mark {}, the keys have types of their own: DATE or TIMESTAMP,
		// JSON or BIGINT.
	case best.Count == 0 || best.Count*2 < strs-p.blank:
		if p.values.likeDates() {
			return "these look like dates, but quern compares them as text: only YYYY-MM-DD is read as a date"
		}
	case best.Count < strs:
		form := best.Format
		if form == "" {
			form = value.Type{Kind: best.Kind}.String()
		}
		return fmt.Sprintf("text because of %s: %d of %d fit %s", where(best.Missed), best.Count, strs, form)
	case best.Format != "":
		return "read as " + best.Format
	case len(offsets) > 1:
		return "has the offsets " + strings.Join(offsets, ", ")
	}
	return ""
}

// likeDates reports whether at least half of the different texts are dates in a
// form that is not read as one, such as 22/12/2026 or 26-12-16.
func (t *tally) likeDates() bool {
	like, others := 0, 0
	for _, c := range t.values {
		switch {
		case c.value.Kind() != value.KindVarchar || c.value.Str() == "":
		case likeDate(c.value.Str()):
			like++
		default:
			others++
		}
	}
	return like > 0 && like >= others
}

// likeDate reports whether a text begins with three numbers that can be a day, a
// month and a year. With dots, the year needs four digits, because 1.2.3 is a
// version.
func likeDate(s string) bool {
	var sizes [3]int
	var sep byte
	for i := range sizes {
		for sizes[i] < len(s) && s[sizes[i]] >= '0' && s[sizes[i]] <= '9' {
			sizes[i]++
		}
		s = s[sizes[i]:]
		if i == 2 {
			break
		}
		if s == "" || i == 1 && s[0] != sep || strings.IndexByte("-/.", s[0]) < 0 {
			return false
		}
		sep, s = s[0], s[1:]
	}
	short := func(n int) bool { return n == 1 || n == 2 }
	year := sizes[0] == 4 && short(sizes[2]) || short(sizes[0]) && sizes[2] == 4
	return short(sizes[1]) && (year || sep != '.' && short(sizes[0]) && short(sizes[2])) &&
		(s == "" || strings.IndexByte(" T,", s[0]) >= 0)
}

// rounding says that a DOUBLE does not hold some whole numbers.
func (p *place) rounding() string {
	n := 0
	var first *value.Example
	for _, s := range p.sources {
		n += s.seen.Rounded
		first = earlier(first, s.seen.FirstRounded)
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("a DOUBLE rounds %s, such as %s", plural(n, "whole number"), where(first))
}

// where names a value and its row. The first row is row 1.
func where(e *value.Example) string {
	return fmt.Sprintf("%s in row %d", literal(value.JSON(e.Text)), e.Row+1)
}

// earlier returns the example whose row comes first. Either can be nil.
func earlier(a, b *value.Example) *value.Example {
	if a == nil || b != nil && b.Row < a.Row {
		return b
	}
	return a
}

func plural(n int, name string) string {
	if n == 1 {
		return "1 " + name
	}
	return fmt.Sprintf("%d %ss", n, name)
}
