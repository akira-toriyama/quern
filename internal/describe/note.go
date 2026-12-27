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
//
// Under the mark {}, the keys have types of their own, and only those that are
// VARCHAR are text. The value that the note names as the reason is from one of
// them: a key of DATE has values that a TIMESTAMP does not read, and they are
// no reason for a text.
func (p *place) reading() string {
	strs, text := 0, false
	var readings []value.Reading
	var textMissed []*value.Example
	var offsets []string
	for _, s := range p.sources {
		if s.seen.Strings == 0 || s.typ.Kind == value.KindJSON {
			continue // a column that mixes types has no dates
		}
		strs += s.seen.Strings
		isText := s.typ.Kind == value.KindVarchar
		text = text || isText
		if readings == nil {
			readings = make([]value.Reading, len(s.seen.Readings))
			textMissed = make([]*value.Example, len(s.seen.Readings))
		}
		for i, r := range s.seen.Readings {
			sum := &readings[i]
			sum.Kind, sum.Format = r.Kind, r.Format
			sum.Count += r.Count
			sum.Missed = earlier(sum.Missed, r.Missed)
			if isText {
				textMissed[i] = earlier(textMissed[i], r.Missed)
			}
		}
		for _, offset := range s.seen.Offsets {
			if !slices.Contains(offsets, offset) {
				offsets = append(offsets, offset)
			}
		}
	}
	var best value.Reading
	for i, r := range readings {
		if r.Count > best.Count {
			best = r
			if textMissed[i] != nil {
				best.Missed = textMissed[i]
			}
		}
	}
	switch {
	case !text && (strs == 0 || best.Count < strs):
		// Under the mark {}, the keys have types of their own: DATE or TIMESTAMP,
		// JSON or BIGINT.
	case best.Count == 0 || best.Count*2 < strs-p.blank:
		return p.lookAlike()
	case best.Count < strs:
		if best.Missed == nil {
			return "" // no text that the format does not read; a bug, but it costs only the note
		}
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

// lookAlike says that the texts look like dates or times in a form that is not
// read as one, and how a query reads them. It does not say which format, because
// 01/02/2026 does not say which part is the month.
func (p *place) lookAlike() string {
	strptime := "strptime"
	if !strings.ContainsAny(p.name, "[{") {
		strptime = "strptime(" + p.name + ", '…')"
	}
	switch p.values.looks() {
	case looksLikeDates:
		return "these look like dates, but quern compares them as text: only YYYY-MM-DD is read as a date, and " + strptime + " reads others"
	case looksLikeTimes:
		return "these look like times, but quern compares them as text: a time is read in forms such as 2026-12-16 10:00:00, and " + strptime + " reads others"
	}
	return ""
}

// What most of the different texts of a place look like.
const (
	looksLikeText = iota
	looksLikeDates
	looksLikeTimes
)

// looks returns what at least half of the different texts are: dates in a form
// that is not read as one, such as 22/12/2026 or 26-12-16, or a date in the form
// YYYY-MM-DD with a time that is not read, such as 2026-12-14 10:00.
func (t *tally) looks() int {
	dates, times, others := 0, 0, 0
	for _, c := range t.values {
		switch s := c.value.Str(); {
		case c.value.Kind() != value.KindVarchar || s == "":
		case !likeDate(s):
			others++
		case isoWithTime(s):
			times++
		default:
			dates++
		}
	}
	switch {
	case dates+times == 0 || dates+times < others:
		return looksLikeText
	case times > dates:
		return looksLikeTimes
	}
	return looksLikeDates
}

// isoWithTime reports whether a text that likeDate takes for a date begins with
// one in the form YYYY-MM-DD, and a time follows it after a T or a space.
func isoWithTime(s string) bool {
	return len(s) > len("2026-12-16T0") && s[4] == '-' && s[7] == '-' && (s[10] == 'T' || s[10] == ' ') &&
		'0' <= s[11] && s[11] <= '9'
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
