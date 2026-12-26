package exec

import (
	"iter"
	"strings"

	"github.com/akira-toriyama/quern/internal/fn"
)

// exampleFormat is the format that a message shows when the texts give none.
const exampleFormat = "%d/%m/%Y"

// formatLike returns a format of strptime in the form of the first text that has a
// digit: 26-12-16 gives %y-%m-%d, and 22/12/2026 10:30 gives %d/%m/%Y %H:%M. Of the
// formats with that form, it is the one that reads the most of the texts, so that
// 05/01/2027 and 31/12/1999 give %d/%m/%Y and not %m/%d/%Y. ok is false if no such
// format reads the first text.
//
// It is an example still, and the messages say "such as": 01/02/2026 does not say
// which part is the month, and 26-12-16 does not say which part is the year.
func formatLike(texts iter.Seq[string]) (format string, ok bool) {
	var formats []*fn.Format
	var read []int
	seen := 0
	for text := range texts {
		if !hasDigit(text) {
			continue
		}
		if formats == nil {
			for _, f := range formatsOf(text) {
				if parsed, err := fn.ParseFormat(f); err == nil {
					if _, fits := parsed.TryParse(text); fits {
						formats = append(formats, parsed)
					}
				}
			}
			if len(formats) == 0 {
				return "", false
			}
			read = make([]int, len(formats))
		}
		for i, f := range formats {
			if _, fits := f.TryParse(text); fits {
				read[i]++
			}
		}
		// The rest of a long column changes the choice seldom, and the message
		// waits for it.
		if seen++; seen == maxTextsOfFormat {
			break
		}
	}
	if formats == nil {
		return "", false
	}
	best := 0
	for i := range formats {
		if read[i] > read[best] {
			best = i
		}
	}
	return formats[best].String(), true
}

// maxTextsOfFormat is how many texts formatLike reads at most.
const maxTextsOfFormat = 1000

// formatsOf returns the formats that have the form of a date in text, the most
// likely first. A date is three numbers with one of - / . between them, the year
// first or last, and it can have a time behind it. There are none for any other
// text.
func formatsOf(text string) []string {
	rest := strings.TrimLeft(text, " \t")
	var parts [3]string
	var sep byte
	for i := range parts {
		n := digitsAhead(rest)
		if n == 0 || n > 4 {
			return nil
		}
		parts[i], rest = rest[:n], rest[n:]
		if i == 2 {
			break
		}
		if rest == "" || !strings.ContainsRune("-/.", rune(rest[0])) || i == 1 && rest[0] != sep {
			return nil
		}
		sep, rest = rest[0], rest[1:]
	}
	clock, ok := timeOf(rest)
	if !ok {
		return nil
	}
	s := string(sep)
	var orders [][3]string
	switch first, last := len(parts[0]), len(parts[2]); {
	case first == 4 && len(parts[1]) <= 2 && last <= 2:
		orders = [][3]string{{"Y", "m", "d"}, {"Y", "d", "m"}}
	case last == 4 && first <= 2 && len(parts[1]) <= 2:
		orders = [][3]string{{"d", "m", "Y"}, {"m", "d", "Y"}}
	case first <= 2 && len(parts[1]) <= 2 && last <= 2 && sep == '-':
		// The order of YYYY-MM-DD.
		orders = [][3]string{{"y", "m", "d"}, {"d", "m", "y"}, {"m", "d", "y"}}
	case first <= 2 && len(parts[1]) <= 2 && last <= 2:
		orders = [][3]string{{"d", "m", "y"}, {"m", "d", "y"}, {"y", "m", "d"}}
	}
	formats := make([]string, len(orders))
	for i, o := range orders {
		formats[i] = "%" + o[0] + s + "%" + o[1] + s + "%" + o[2] + clock
	}
	return formats
}

// timeOf returns the format of the time behind a date: nothing, or T, a space or a
// comma and a space, then hours and minutes, perhaps seconds and their fraction,
// and perhaps AM or PM. ok is false for anything else.
func timeOf(rest string) (format string, ok bool) {
	if rest == "" {
		return "", true
	}
	var lead string
	for _, l := range [...]string{", ", "T", " "} {
		if strings.HasPrefix(rest, l) {
			lead = l
			break
		}
	}
	if lead == "" {
		return "", false
	}
	rest = rest[len(lead):]
	hours := "%H"
	if n := digitsAhead(rest); n < 1 || n > 2 {
		return "", false
	}
	format, rest = "", rest[digitsAhead(rest):]
	for _, part := range [...]string{":%M", ":%S"} {
		if !strings.HasPrefix(rest, ":") || digitsAhead(rest[1:]) != 2 {
			break
		}
		format, rest = format+part, rest[3:]
	}
	if format == "" {
		return "", false
	}
	if strings.HasPrefix(rest, ".") && strings.HasSuffix(format, "%S") {
		if n := digitsAhead(rest[1:]); n > 0 {
			format, rest = format+".%f", rest[1+n:]
		}
	}
	if marker := strings.ToUpper(strings.TrimLeft(rest, " ")); marker == "AM" || marker == "PM" {
		hours, format, rest = "%I", format+rest[:len(rest)-2]+"%p", ""
	}
	if rest != "" {
		return "", false
	}
	return lead + hours + format, true
}

// digitsAhead is how many digits text starts with.
func digitsAhead(text string) int {
	n := 0
	for n < len(text) && text[n] >= '0' && text[n] <= '9' {
		n++
	}
	return n
}
