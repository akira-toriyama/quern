package hint

import (
	"cmp"
	_ "embed" // for letters.txt
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const (
	maxValues = 5
	// minLikeness leaves out a value that only shares a few letters. A column has
	// many more values than an input has names, and the caller says which ones there
	// are, so no suggestion is better than a wrong one.
	minLikeness = 0.7
)

// Values returns the values of a column that written was probably meant to be, the
// best first. Values that are equally close keep their order. There are none if no
// value is close, and written itself is never among them.
//
// A value that looks the same as written (Difference) is the closest there is.
func Values(values []string, written string) []string {
	type scored struct {
		value string
		score float64
	}
	want := []rune(looks(written))
	var likely []scored
	for _, v := range values {
		if v == written {
			continue
		}
		if score := similarity([]rune(looks(v)), want); score >= minLikeness {
			likely = append(likely, scored{v, score})
		}
	}
	slices.SortStableFunc(likely, func(a, b scored) int { return cmp.Compare(b.score, a.score) })
	var best []string
	for _, s := range likely[:min(len(likely), maxValues)] {
		best = append(best, s.value)
	}
	return best
}

// disguises are the ways in which two texts differ and still look the same, or
// nearly so. without takes the difference away, and says names it, for two texts
// that have it.
var disguises = []struct {
	without func(string) string
	says    func(a, b string) string
}{
	{withoutHidden, func(a, b string) string { return nameOf(first(a, b, isHidden)) + ", which does not show" }},
	{withPlainSpaces, func(a, b string) string { return nameOf(first(a, b, isOddSpace)) + " in place of a space" }},
	{strings.TrimSpace, func(a, b string) string {
		for _, s := range []string{b, a} {
			if r, _ := utf8.DecodeLastRuneInString(s); unicode.IsSpace(r) {
				return nameOf(r) + " at the end"
			}
		}
		r, _ := utf8.DecodeRuneInString(b)
		if !unicode.IsSpace(r) {
			r, _ = utf8.DecodeRuneInString(a)
		}
		return nameOf(r) + " at the start"
	}},
	{decomposed, func(_, _ string) string { return "its Unicode form (NFC or NFD)" }},
	{strings.ToLower, func(_, _ string) string { return "upper and lower case" }},
}

// looks returns s without any of the disguises.
func looks(s string) string {
	for _, d := range disguises {
		s = d.without(s)
	}
	return s
}

// Difference says in what alone value differs from written if the two look the
// same: "upper and lower case", "a space at the end", "U+200B, which does not
// show". It is "" for two texts that are equal or that differ in more.
func Difference(written, value string) string {
	if written == value || looks(written) != looks(value) {
		return ""
	}
	// What is left are the disguises that are needed together.
	left := disguises
	for i := 0; i < len(left); {
		a, b := written, value
		for j, d := range left {
			if j != i {
				a, b = d.without(a), d.without(b)
			}
		}
		if a == b {
			left = slices.Concat(left[:i], left[i+1:])
		} else {
			i++
		}
	}
	var in []string
	for _, d := range left {
		in = append(in, d.says(written, value))
	}
	return strings.Join(in, ", and in ")
}

// Pattern returns a pattern of LIKE for a value with characters that are easily
// lost when somebody copies it: each of them is a _ in the pattern. ok is false if
// the value has none, and can be written as it is.
func Pattern(value string) (pattern string, ok bool) {
	pattern = strings.Map(func(r rune) rune {
		if isHidden(r) || isOddSpace(r) || unicode.Is(unicode.Mn, r) {
			return '_'
		}
		return r
	}, value)
	// A \ in front of a _ would look like an escape.
	return pattern, pattern != value && !strings.Contains(value, `\`)
}

// isHidden reports whether a character does not show: the zero width space
// U+200B, the soft hyphen, the byte order mark, a variation selector.
func isHidden(r rune) bool {
	return unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Variation_Selector, r)
}

func isOddSpace(r rune) bool { return r != ' ' && unicode.IsSpace(r) }

func withoutHidden(s string) string {
	return strings.Map(func(r rune) rune {
		if isHidden(r) {
			return -1
		}
		return r
	}, s)
}

func withPlainSpaces(s string) string {
	return strings.Map(func(r rune) rune {
		if isOddSpace(r) {
			return ' '
		}
		return r
	}, s)
}

// first returns the first character of b, or else of a, that is one of a kind.
func first(a, b string, kind func(rune) bool) rune {
	i := strings.IndexFunc(b+a, kind)
	r, _ := utf8.DecodeRuneInString((b + a)[max(i, 0):])
	return r
}

// nameOf is what a character that is hard to see is called.
func nameOf(r rune) string {
	switch r {
	case ' ':
		return "a space"
	case '\t':
		return "a tab"
	case '\n', '\r':
		return "a line break"
	}
	return fmt.Sprintf("U+%04X", r)
}

// letters.txt has the letters that Unicode also writes as two characters: é is e
// and U+0301. A line has the second character as a number, and then the first one
// and the letter, for each letter. The syllables of Hangul are not there, because
// split computes them. This writes it again, for another version of Unicode:
//
//	import sys, unicodedata as u
//	marks = {}
//	for c in map(chr, range(sys.maxunicode + 1)):
//	    parts = u.decomposition(c).split()
//	    if len(parts) == 2 and parts[0][0] != "<" and u.normalize("NFC", c) == c:
//	        first, mark = (chr(int(p, 16)) for p in parts)
//	        marks.setdefault(mark, []).append(first + c)
//	for mark in sorted(marks):
//	    print("%04X" % ord(mark), *marks[mark])
//
//go:embed letters.txt
var letterList string

// letters has the two characters of each letter.
var letters = sync.OnceValue(func() map[rune][2]rune {
	all := map[rune][2]rune{}
	for line := range strings.Lines(letterList) {
		fields := strings.Fields(line)
		mark, err := strconv.ParseUint(fields[0], 16, 21)
		if err != nil {
			panic("hint: letters.txt: " + err.Error())
		}
		for _, pair := range fields[1:] {
			two := []rune(pair)
			all[two[1]] = [2]rune{two[0], rune(mark)}
		}
	}
	return all
})

// decomposed returns s in the form NFD of Unicode, if s is in that form or in NFC.
// Programs write NFC, and the names of files on macOS are often in NFD.
func decomposed(s string) string {
	if strings.IndexFunc(s, func(r rune) bool { return r >= utf8.RuneSelf }) < 0 {
		return s
	}
	var out []rune
	for _, r := range s {
		out = split(out, r)
	}
	return string(out)
}

// split appends the characters of r in NFD to dst.
func split(dst []rune, r rune) []rune {
	const syllables, vowels, tails = 11172, 21, 28
	if n := r - '가'; n >= 0 && n < syllables {
		dst = append(dst, 0x1100+n/(vowels*tails), 0x1161+n/tails%vowels)
		if tail := n % tails; tail > 0 {
			dst = append(dst, 0x11A7+tail)
		}
		return dst
	}
	if two, ok := letters()[r]; ok {
		return append(split(dst, two[0]), two[1])
	}
	return append(dst, r)
}
