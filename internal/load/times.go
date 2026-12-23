package load

import (
	"strings"

	"github.com/akira-toriyama/quern/internal/value"
)

// form is a way to write a date, a time or a UUID in a string. A column of
// strings gets the type of the first form that reads every one of them.
type form uint8

// The forms in the order in which they are tried.
const (
	formTime form = iota
	formDate
	formZoned // a time with Z or an offset, on any day
	formSpace // the forms of a TIMESTAMP
	formFraction
	formT
	formUUID
	formCount
)

// forms has the type that each form gives, and its format if there is just one.
var forms = [formCount]struct {
	typ    value.Type
	format string
}{
	formTime:     {value.TimeType, ""},
	formDate:     {value.DateType, "%Y-%m-%d"},
	formZoned:    {value.TimestampTZType, ""},
	formSpace:    {value.TimestampType, "%Y-%m-%d %H:%M:%S"},
	formFraction: {value.TimestampType, "%Y-%m-%d %H:%M:%S.%f"},
	formT:        {value.TimestampType, "%Y-%m-%dT%H:%M:%S"},
	formUUID:     {value.UUIDType, ""},
}

// formSet has the bit 1<<f for each form f in it.
type formSet uint8

func (s formSet) has(f form) bool { return s&(1<<f) != 0 }

const (
	// anyInstant are the forms that read epoch, infinity and -infinity.
	anyInstant formSet = 1<<formDate | 1<<formZoned | 1<<formSpace | 1<<formFraction | 1<<formT
	allForms   formSet = 1<<formCount - 1
)

// written is what one string is, if it is a date, a time or a UUID.
type written struct {
	forms formSet
	// offset is the offset as it is written, Z or +09:00, or "" if DuckDB sees
	// none.
	offset string
	// fraction is the number of digits after the point of a second.
	fraction int
}

// readForms finds the forms that read s, as the JSON reader of DuckDB 2.0.1
// does (docs/duckdb-2.0.1.md), but for a date whose year is not first or does
// not have four digits: that is a string (D-014).
//
// It follows EliminateCandidateTypes in extension/json/json_schema_inference.cpp:
// a time without an offset does not have the form formZoned, although a cast to
// TIMESTAMPTZ reads it.
func readForms(s string) written {
	t := strings.TrimLeft(s, spaces)
	if t == "" {
		return written{}
	}
	if len(s) == 36 && s[8] == '-' && s[13] == '-' && s[18] == '-' && s[23] == '-' {
		if casts(s, value.UUIDType) {
			return written{forms: 1 << formUUID}
		}
		return written{}
	}
	if word := strings.TrimRight(t, spaces); len(word) <= len("-infinity") {
		switch strings.ToLower(word) {
		case "epoch", "infinity", "-infinity":
			return written{forms: anyInstant}
		case "inf", "-inf":
			// No format of a DATE or a TIMESTAMP reads the short word, and no cast
			// reads it with a space behind it.
			if word == t {
				return written{forms: 1 << formZoned}
			}
		}
	}
	if isClock(t) && casts(s, value.TimeType) {
		return written{forms: 1 << formTime, fraction: fraction(t)}
	}
	if !yearOfFour(t) {
		return written{}
	}
	for f, known := range forms {
		if known.format == "" || !fits(t, known.format) {
			continue
		}
		if !casts(trim(s), known.typ) {
			break // no such day
		}
		return written{forms: 1 << f, fraction: fraction(t)}
	}
	if offset, ok := value.TimestampOffset(s); ok && offset != "" {
		if !strings.ContainsAny(strings.TrimRight(s, spaces), "T ") {
			// The cast also reads a time after a tab or right after the date, but
			// DuckDB looks for the offset behind a T or a space. Like the word
			// infinity, such a value needs another one to show that the column has
			// offsets.
			offset = ""
		}
		return written{forms: 1 << formZoned, offset: offset, fraction: fraction(t)}
	}
	return written{}
}

// spaces are the characters that DuckDB skips around a value.
const spaces = " \t\n\v\f\r"

// trim returns s without the spaces around it. A format reads any of them after
// a time, and the cast to TIMESTAMP only " ".
func trim(s string) string { return strings.Trim(s, spaces) }

func casts(s string, typ value.Type) bool {
	_, err := value.Cast(value.Varchar(s), value.VarcharType, typ, nil)
	return err == nil
}

// yearOfFour reports whether t begins with a year of four digits, which can
// have a minus sign.
func yearOfFour(t string) bool {
	return digits(strings.TrimPrefix(t, "-")) == 4
}

// digits returns how many digits t begins with.
func digits(t string) int {
	n := 0
	for n < len(t) && isDigit(int(t[n])) {
		n++
	}
	return n
}

// fraction returns the number of digits after the point of a time.
func fraction(t string) int {
	_, after, _ := strings.Cut(t, ".")
	return digits(after)
}

// isClock reports whether t is a time of day as a strict cast of DuckDB reads
// it: hours, two digits of minutes, and perhaps seconds and a fraction. Only
// with seconds can the minutes have one digit, and can spaces follow.
func isClock(t string) bool {
	hour := digits(t)
	if hour == 0 || hour == len(t) || t[hour] != ':' {
		return false
	}
	t = t[hour+1:]
	minute := digits(t)
	if minute == len(t) {
		return minute == 2
	}
	if minute < 1 || minute > 2 || t[minute] != ':' {
		return false
	}
	t = t[minute+1:]
	second := digits(t)
	if second < 1 || second > 2 {
		return false
	}
	if t = t[second:]; strings.HasPrefix(t, ".") {
		t = t[1+digits(t[1:]):]
	}
	return strings.TrimLeft(t, spaces) == ""
}

// fits reports whether t has a format, as strptime of DuckDB reads it: a number
// can have fewer digits than its width, a space in the format is any number of
// spaces, and spaces can follow. t begins with a year of four digits. Whether
// the date exists is for the cast to say.
func fits(t, format string) bool {
	for i := 0; i < len(format); i++ {
		switch format[i] {
		case '%':
			i++
			n, width := digits(t), 2
			switch format[i] {
			case 'Y':
				width = 4
			case 'f':
				width = 6
			case 'H':
				// The cast reads 24:00:00, and a format does not.
				if strings.HasPrefix(t, "24") {
					return false
				}
			}
			if n < 1 || n > width {
				return false
			}
			t = t[n:]
		case ' ':
			after := strings.TrimLeft(t, spaces)
			if len(after) == len(t) {
				return false
			}
			t = after
		default:
			if t == "" || t[0] != format[i] {
				return false
			}
			t = t[1:]
		}
	}
	return strings.TrimLeft(t, spaces) == ""
}
