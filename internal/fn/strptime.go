package fn

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file reads the format of strptime and strftime, and a text by it, as
// StrTimeFormat::ParseFormatSpecifier and StrpTimeFormat::Parse in DuckDB
// 2.0.1's src/function/scalar/strftime_format.cpp do, and icu-strptime.cpp for
// %Z. The rules are looser and odder than those of C or Python: a number may
// have fewer digits than its directive, the name of a weekday is read and
// ignored, and which of the directives for a day count depends on their order.
// test/parity/strptime_test.go holds this file to DuckDB.

// Format is a format of strptime or strftime, read once for any number of rows.
type Format struct {
	text string
	// function is the one that the format is for, for the errors.
	function string
	// literals[i] stands before directives[i], and one more after the last.
	literals   []string
	directives []directive
	// offset and zone say that the format has %z and %Z. The result is then an
	// instant.
	offset, zone bool
}

// directive is one % of a format. The letter is the one without the `-`, and %h
// is b.
type directive struct {
	letter byte
	// bare says that there is a `-`: %-d writes no zero before the number, and
	// reads what %d does.
	bare bool
	// at is the place of the letter in the format, or -1 for a part of a
	// shorthand.
	at int
	// digits is the most digits that a number has, and 0 for a directive that
	// reads something else.
	digits int
}

var numberDigits = map[byte]int{
	'w': 1, 'u': 1,
	'd': 2, 'm': 2, 'y': 2, 'H': 2, 'I': 2, 'M': 2, 'S': 2, 'U': 2, 'W': 2, 'V': 2,
	'g': 3, 'j': 3,
	'Y': 4, 'G': 4,
	'f': 6,
}

// shorthands stand for other directives.
var shorthands = map[byte]string{'c': "%Y-%m-%d %H:%M:%S", 'x': "%Y-%m-%d", 'X': "%H:%M:%S", 'T': "%H:%M:%S"}

// foreign are directives that date, git or Python have and DuckDB does not, with
// what to write in their place.
var foreign = map[string]string{
	"%F": "%Y-%m-%d", "%D": "%m/%d/%y", "%R": "%H:%M", "%r": "%I:%M:%S %p", "%e": "%-d", "%k": "%-H", "%l": "%-I", "%L": "%g",
}

// ParseFormat reads a format of strptime. The error is a *diag.Error with no
// Span.
func ParseFormat(text string) (*Format, error) { return parseFormat("strptime", text) }

// parseFormat is ParseFormat for the function, strptime or strftime. The two have
// the same directives.
func parseFormat(function, text string) (*Format, error) {
	if text == "" {
		return nil, diag.Errorf(diag.SQLSyntax, "the format is empty: %s needs one such as '%%Y-%%m-%%d'", function)
	}
	f := &Format{text: text, function: function}
	literal := ""
	if err := f.read(text, &literal, false); err != nil {
		return nil, err
	}
	f.literals = append(f.literals, literal)
	return f, nil
}

// read adds the directives of text: the format, or what a shorthand in it stands
// for. literal holds the characters since the last directive.
func (f *Format) read(text string, literal *string, shorthand bool) error {
	for i := 0; i < len(text); i++ {
		if text[i] != '%' {
			*literal += text[i : i+1]
			continue
		}
		i++
		if i == len(text) {
			return diag.Errorf(diag.SQLSyntax, "the format '%s' ends with a %%: write %%%% for the character itself", text)
		}
		letter, name := text[i], text[i-1:i+1]
		if letter == '%' {
			*literal += "%"
			continue
		}
		known := strings.IndexByte("aAwudhbBmyYGHIpMSnfgzZjUWVcxXT", letter) >= 0
		bare := letter == '-' && i+1 < len(text)
		if bare {
			i++
			letter, name = text[i], text[i-2:i+1]
			known = strings.IndexByte("dmyHIMSj", letter) >= 0
		}
		switch sub := shorthands[letter]; {
		case !known:
			_, size := utf8.DecodeRuneInString(text[i:])
			err := diag.Errorf(diag.SQLSyntax, "%s does not know %s in the format '%s'", f.function, name[:len(name)-1]+text[i:i+size], f.text)
			if instead, ok := foreign[name]; ok {
				err.Message += ": write " + instead
			} else {
				err.Message += ": '%Y-%m-%d %H:%M:%S' has the parts of most dates"
			}
			return err
		case letter == 'n' && f.function == "strptime":
			return diag.Errorf(diag.UnsupportedSyntax, "quern does not read nanoseconds, the %%n in the format '%s': it keeps a time to the microsecond, which is %%f", f.text)
		case sub != "":
			if err := f.read(sub, literal, true); err != nil {
				return err
			}
			continue
		}
		switch letter {
		case 'h':
			letter = 'b'
		case 'z':
			f.offset = true
		case 'Z':
			f.zone = true
		}
		at := i
		if shorthand {
			at = -1
		}
		f.literals = append(f.literals, *literal)
		f.directives = append(f.directives, directive{letter: letter, bare: bare, at: at, digits: numberDigits[letter]})
		*literal = ""
	}
	return nil
}

// monthForMinute stops at a format of the query in which %M, the minute, stands
// for the month, or %m for the minute (D-034 in docs/duckdb-differences.md): one
// with a year and minutes but no month, and one with an hour and two months but no
// minutes. strptime reads January from the first, and a wrong month from the
// second, and strftime writes the minute for the month and the month for the
// minute. arg is the number of the argument.
func (f *Format) monthForMinute(arg int) error {
	count := map[rune]int{}
	for _, d := range f.directives {
		count[rune(d.letter)]++
	}
	has := func(letters string) bool {
		return strings.ContainsFunc(letters, func(r rune) bool { return count[r] > 0 })
	}
	switch {
	case has("YyG") && has("M") && !has("mbBjUWV"):
		return f.confused(arg, 'M', 'm', "%%M in the format %s is the minute, and the format has no month: %%m is the month")
	case has("HI") && !has("M") && count['m'] > 1:
		return f.confused(arg, 'm', 'M', "%%m in the format %s is the month, and the format has it twice and no minute: %%M is the minute")
	}
	return nil
}

// confused is the error for a format that has the directive is in the place of
// the directive meant. After an hour that is a minute, and anywhere else a month.
func (f *Format) confused(arg int, is, meant byte, message string) error {
	m := &Mistake{Arg: arg, Err: diag.Errorf(diag.SQLSyntax, message, quoted(f.text))}
	for i, d := range f.directives {
		afterHour := i > 0 && strings.IndexByte("HI", f.directives[i-1].letter) >= 0
		if d.letter == is && d.at >= 0 && afterHour == (meant == 'M') {
			m.Instead = map[int]string{arg: quoted(f.text[:d.at] + string(rune(meant)) + f.text[d.at+1:])}
			break
		}
	}
	return m
}

// String returns the format as it was written.
func (f *Format) String() string { return f.text }

// Type is the type of what the format reads: TIMESTAMP, or TIMESTAMPTZ if it
// has an offset or a time zone.
func (f *Format) Type() value.Type {
	if f.offset || f.zone {
		return value.TimestampTZType
	}
	return value.TimestampType
}

// Parse reads text, which gives a value of the type Type. The error is a
// *diag.Error with no Span.
func (f *Format) Parse(text string) (value.Value, error) {
	v, miss := f.parse(text)
	if miss.why == "" {
		return v, nil
	}
	where := ""
	switch {
	case miss.at >= 0 && miss.at < len(text):
		where = "at '" + text[miss.at:] + "', "
	case miss.at >= 0:
		where = "at its end, "
	}
	why := where + miss.why
	if !strings.Contains(f.text, "%") {
		why = "the format names no part of a date. A part is % and a letter, as in '%d/%m/%Y'"
	}
	return value.Null, diag.Errorf(diag.Conversion, "the string %s does not fit the format '%s': %s", value.Shown(text), f.text, why)
}

// TryParse is Parse for a caller that needs no reason, such as one that tries
// several formats.
func (f *Format) TryParse(text string) (value.Value, bool) {
	v, miss := f.parse(text)
	return v, miss.why == ""
}

// misfit is why a text does not fit a format, with no why if it does fit. at is
// the byte of the text where that shows, or -1.
type misfit struct {
	at  int
	why string
}

func noFit(at int, why string) misfit { return misfit{at: at, why: why} }

// reading is what the directives have read so far.
type reading struct {
	year, month, day, hour, minute, second int
	micros                                 int
	// offset is that of %z in microseconds, and zone the name of %Z.
	offset int64
	zone   string
	// meridiem is 'a' or 'p' after a %p.
	meridiem byte

	// More than one set of directives can name the day: month and day (m, d),
	// the day of the year (j), a week and a weekday (U or W, w) and the same of
	// ISO 8601 (G, V, u). dayBy is the letter that decides which one counts, or
	// 0 while the text has named none. The name of a month is not among them.
	dayBy byte
	// week is that of U or W, and weekday that of w.
	week, weekday       int
	hasWeekday          bool
	yearDay             int
	isoYear, isoWeek    int
	isoWeekday          int
	hasISOYear, hasWeek bool
}

func (f *Format) parse(text string) (value.Value, misfit) {
	pos := skipSpaces(text, 0)
	if micros, miss, ok := special(text, pos); ok {
		if miss.why != "" {
			return value.Null, miss
		}
		return f.instant(micros), miss
	}
	r := reading{year: 1900, month: 1, day: 1, isoYear: 1900, isoWeek: 1}
	for i, literal := range f.literals {
		var miss misfit
		if pos, miss = matchLiteral(text, pos, literal); miss.why != "" {
			return value.Null, miss
		}
		if i == len(f.directives) {
			break
		}
		if d := f.directives[i]; d.digits > 0 {
			start, number := pos, 0
			for ; pos < len(text) && pos < start+d.digits && isDigit(text[pos]); pos++ {
				number = number*10 + int(text[pos]-'0')
			}
			if pos == start {
				return value.Null, noFit(pos, "there is no number for %"+string(d.letter))
			}
			if why := r.number(d, number, pos-start); why != "" {
				return value.Null, noFit(start, why)
			}
		} else if pos, miss = r.word(d.letter, text, pos); miss.why != "" {
			return value.Null, miss
		}
	}
	if pos = skipSpaces(text, pos); pos != len(text) {
		return value.Null, noFit(pos, "the format has already ended")
	}
	if r.meridiem != 0 {
		if r.hour > 12 {
			return value.Null, noFit(-1, "an hour with AM or PM is at most 12")
		}
		r.hour %= 12
		if r.meridiem == 'p' {
			r.hour += 12
		}
	}
	return f.result(r)
}

func (f *Format) instant(micros int64) value.Value {
	if f.offset || f.zone {
		return value.TimestampTZ(micros)
	}
	return value.Timestamp(micros)
}

// special reads infinity, -infinity and epoch, which stand for a whole time
// whatever the format is. ok is true for a text that starts with one.
func special(text string, pos int) (micros int64, miss misfit, ok bool) {
	for _, word := range [...]struct {
		name   string
		micros int64
	}{{"infinity", timestampInfinity}, {"epoch", 0}, {"-infinity", -timestampInfinity}} {
		if end := pos + len(word.name); end <= len(text) && value.EqualName(text[pos:end], word.name) {
			if end = skipSpaces(text, end); end != len(text) {
				miss = noFit(end, word.name+" stands alone")
			}
			return word.micros, miss, true
		}
	}
	return 0, misfit{}, false
}

// matchLiteral reads the characters between two directives. A run of spaces fits
// any run of spaces.
func matchLiteral(text string, pos int, literal string) (int, misfit) {
	for l := 0; l < len(literal); {
		if isSpace(literal[l]) {
			if pos >= len(text) || !isSpace(text[pos]) {
				return pos, noFit(pos, "the format has a space")
			}
			pos, l = skipSpaces(text, pos), skipSpaces(literal, l)
			continue
		}
		if pos >= len(text) || text[pos] != literal[l] {
			// Back to the start of the character: 月 and 時 share their first byte.
			for l > 0 && !utf8.RuneStart(literal[l]) {
				pos, l = pos-1, l-1
			}
			return pos, noFit(pos, "the format has '"+literal[l:]+"'")
		}
		pos, l = pos+1, l+1
	}
	return pos, misfit{}
}

// number takes n, which directive d read from the given count of digits. It
// returns why n does not fit, or "".
func (r *reading) number(d directive, n, digits int) string {
	switch d.letter {
	case 'd':
		if n < 1 || n > 31 {
			return "a day is from 1 to 31"
		}
		r.day, r.dayBy = n, 'd'
	case 'm':
		if n < 1 || n > 12 {
			return "a month is from 1 to 12"
		}
		r.month, r.dayBy = n, 'd'
	case 'y', 'Y':
		switch r.dayBy {
		case 0, 'G', 'V':
			r.dayBy = 'Y'
		}
		if r.year = n; d.letter == 'y' {
			// 69 is 1969 and 68 is 2068, as in Python.
			if r.year += 1900; n < 69 {
				r.year += 100
			}
		}
	case 'H':
		if n > 23 {
			return "an hour is from 0 to 23"
		}
		r.hour = n
	case 'I':
		if n < 1 || n > 12 {
			return "an hour of %I is from 1 to 12"
		}
		r.hour = n
	case 'M':
		if n > 59 {
			return "a minute is from 0 to 59"
		}
		r.minute = n
	case 'S':
		if n > 59 {
			return "a second is from 0 to 59"
		}
		r.second = n
	case 'f', 'g':
		for ; digits < 6; digits++ {
			n *= 10
		}
		r.micros = n
	default:
		return r.numberOfDay(d.letter, n)
	}
	return ""
}

// numberOfDay is number for the directives that name a day in another way than by
// a month and its day.
func (r *reading) numberOfDay(letter byte, n int) string {
	switch letter {
	case 'j', 'U', 'W':
		switch r.dayBy {
		case 0, 'Y':
			r.dayBy = letter
		case 'd':
		default:
			return "the format names the week or the day of the year twice"
		}
		if letter == 'j' {
			if n < 1 || n > 366 {
				return "a day of the year is from 1 to 366"
			}
			r.yearDay = n
			break
		}
		if n > 53 {
			return "a week is from 0 to 53"
		}
		r.week = n
	case 'w':
		if n > 6 {
			return "a weekday of %w is from 0 to 6"
		}
		r.weekday, r.hasWeekday = n, true
	case 'G':
		switch r.dayBy {
		case 0:
			r.dayBy = 'G'
		case 'G', 'V':
			if r.hasISOYear {
				return "the format has %G twice"
			}
		case 'd', 'Y':
		default:
			return "%G does not go with %U, %W and %j"
		}
		r.isoYear, r.hasISOYear = n, true
	case 'V':
		switch r.dayBy {
		case 0:
			r.dayBy = 'V'
		case 'G', 'V':
			if r.hasWeek {
				return "the format has %V twice"
			}
		case 'd':
		case 'Y':
			return "%V goes with the year %G, not with %Y"
		default:
			return "%V does not go with %U, %W and %j"
		}
		if n < 1 || n > 53 {
			return "a week of %V is from 1 to 53"
		}
		r.isoWeek, r.hasWeek = n, true
	case 'u':
		if r.isoWeekday != 0 {
			return "the format has %u twice"
		}
		if n < 1 || n > 7 {
			return "a weekday of %u is from 1 to 7"
		}
		r.isoWeekday = n
	}
	return ""
}

// word reads what a directive that is no number stands for.
func (r *reading) word(letter byte, text string, pos int) (int, misfit) {
	rest := text[pos:]
	switch letter {
	case 'a', 'A', 'b', 'B':
		// A weekday is read and says nothing, even if the date has another.
		names, short := 7, letter == 'a' || letter == 'b'
		if letter == 'b' || letter == 'B' {
			names = 12
		}
		for i := range names {
			name := time.Weekday(i).String()
			if names == 12 {
				name = time.Month(i + 1).String()
			}
			if short {
				name = name[:3]
			}
			if len(rest) >= len(name) && value.EqualName(rest[:len(name)], name) {
				if names == 12 {
					r.month = i + 1
				}
				return pos + len(name), misfit{}
			}
		}
		return pos, noFit(pos, map[byte]string{
			'a': "%a is the short name of a day, such as Mon", 'A': "%A is the name of a day, such as Monday",
			'b': "%b is the short name of a month, such as Jan", 'B': "%B is the name of a month, such as January",
		}[letter])
	case 'p':
		if len(rest) < 2 || rest[1]|0x20 != 'm' || rest[0]|0x20 != 'a' && rest[0]|0x20 != 'p' {
			return pos, noFit(pos, "%p is AM or PM")
		}
		r.meridiem = rest[0] | 0x20
		return pos + 2, misfit{}
	case 'z':
		offset, end, ok := value.ParseOffset(text, pos)
		if !ok {
			return pos, noFit(pos, "%z is an offset such as +09:00")
		}
		r.offset = offset
		return end, misfit{}
	}
	// %Z, the last one. result looks the name up.
	pos = skipSpaces(text, pos)
	end := pos
	for end < len(text) && isZoneChar(text[end]) {
		end++
	}
	if end == pos {
		return pos, noFit(pos, "%Z is the name of a time zone")
	}
	r.zone = text[pos:end]
	return end, misfit{}
}

// result makes the value out of all the parts.
func (f *Format) result(r reading) (value.Value, misfit) {
	day, why := r.date()
	if why != "" {
		return value.Null, noFit(-1, why)
	}
	if day.Day() != r.day && r.dayBy != 'G' && r.dayBy != 'V' && r.dayBy != 'U' && r.dayBy != 'W' && r.dayBy != 'j' && !f.zone {
		// With %Z, DuckDB counts on into the next month: February 30 is March 2.
		return value.Null, noFit(-1, "that month has no day "+itoa(r.day))
	}
	local := day.Unix()*microsPerSecond +
		(int64(r.hour)*3600+int64(r.minute)*60+int64(r.second))*microsPerSecond + int64(r.micros)
	if !f.zone {
		return f.instant(local - r.offset), misfit{}
	}
	loc, ok := zoneNamed(r.zone)
	if !ok {
		return value.Null, noFit(-1, "there is no time zone "+r.zone)
	}
	if f.offset {
		return value.TimestampTZ(local - r.offset), misfit{}
	}
	v, err := value.Cast(value.Timestamp(local), value.TimestampType, value.TimestampTZType, &value.Zone{Loc: loc})
	if err != nil {
		return value.Null, noFit(-1, "the time is out of range")
	}
	return v, misfit{}
}

// date returns the day that the directives name, at midnight UTC, and why there
// is none.
func (r *reading) date() (day time.Time, why string) {
	newYear := func(year int) time.Time { return time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC) }
	// monday returns the last Monday up to a day.
	monday := func(t time.Time) time.Time { return t.AddDate(0, 0, -(int(t.Weekday())+6)%7) }
	switch r.dayBy {
	case 'G', 'V':
		// Week 1 is the one with January 4.
		return monday(newYear(r.isoYear).AddDate(0, 0, 3)).AddDate(0, 0, (r.isoWeek-1)*7+max(r.isoWeekday, 1)-1), ""
	case 'U', 'W':
		weekday, start := r.weekday, monday(newYear(r.year))
		if r.dayBy == 'U' {
			start = start.AddDate(0, 0, -1)
		} else if r.hasWeekday {
			weekday = (weekday + 6) % 7
		}
		if !start.Before(newYear(r.year)) {
			// The year starts with week 1, so week 0 is before it.
			start = start.AddDate(0, 0, -7)
		}
		return start.AddDate(0, 0, r.week*7+weekday), ""
	case 'j':
		day = newYear(r.year).AddDate(0, 0, r.yearDay-1)
		if day.Year() != r.year {
			return day, "that year has no day 366"
		}
		return day, ""
	}
	return time.Date(r.year, time.Month(r.month), r.day, 0, 0, 0, 0, time.UTC), ""
}
