package value

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// This file reads and prints dates and times as DuckDB 2.0.1's casts do. The
// readers follow Date::TryConvertDate, Time::TryConvertInternal and
// Timestamp::TryConvertTimestampTZ; they are looser than the forms the JSON
// reader infers a column from (docs/duckdb-2.0.1.md), which belong to the
// loader.

const (
	microsPerSecond = 1_000_000
	microsPerMinute = 60 * microsPerSecond
	microsPerHour   = 60 * microsPerMinute
	microsPerDay    = 24 * microsPerHour

	// DuckDB keeps infinity and -infinity at the ends of the range, for a DATE
	// in days and for a TIMESTAMP in microseconds.
	dateInfinity      = math.MaxInt32
	timestampInfinity = math.MaxInt64
)

// Zone is the time zone of one query, for the conversions that read or print a
// time without an offset. Loc is Table.Zone, and nil is UTC. A conversion that
// depended on the zone sets Used, so that the caller can say which zone it was.
// A nil *Zone is UTC, and records nothing.
type Zone struct {
	Loc  *time.Location
	Used bool
}

// offsetAt returns the zone's offset from UTC, in microseconds, at the instant
// utc, and marks the zone as used.
func (z *Zone) offsetAt(utc int64) int64 {
	if z == nil {
		return 0
	}
	z.Used = true
	if z.Loc == nil {
		return 0
	}
	_, off := time.Unix(floorDiv(utc, microsPerSecond), 0).In(z.Loc).Zone()
	return int64(off) * microsPerSecond
}

// toUTC returns the instant of the wall-clock time local in the zone, and
// false when it is past the range of a timestamp. Where the clocks of the zone
// change, it follows DuckDB: a wall time that they skip is read with the
// offset from before the change, which moves it ahead by the gap, and one that
// they show twice is the later of the two instants.
func (z *Zone) toUTC(local int64) (int64, bool) {
	before := z.offsetAt(saturate(local, -microsPerDay))
	after := z.offsetAt(saturate(local, microsPerDay))
	early, ok := minusOffset(local, before)
	if before == after {
		return early, ok
	}
	late, lateOK := minusOffset(local, after)
	holds, lateHolds := ok && z.offsetAt(early) == before, lateOK && z.offsetAt(late) == after
	switch {
	case lateHolds && (!holds || late > early):
		return late, true
	case holds || ok:
		return early, true
	}
	return late, lateOK
}

// DayStart returns the first instant at which the clocks of the zone show the day,
// a count of days from 1970-01-01, or a later one: its midnight, the earlier one
// where they show it twice, or the change of the clocks that skips it. That is
// where the day starts (D-054 in docs/duckdb-differences.md), and a date that
// becomes a TIMESTAMPTZ is that instant. It reports false where the instant is
// past the range of a timestamp, and marks the zone as used.
func (z *Zone) DayStart(days int64) (int64, bool) {
	local, ok := stampOf(days, 0)
	if !ok {
		return 0, false
	}
	if z == nil {
		return local, true
	}
	z.Used = true
	if z.Loc == nil {
		return local, true
	}
	// No time zone is a day from UTC, so the clocks show an earlier day at every
	// instant before this one.
	for at := time.UnixMicro(max(local, -timestampInfinity+microsPerDay) - microsPerDay).In(z.Loc); ; {
		_, seconds := at.Zone()
		start, ok := minusOffset(local, int64(seconds)*microsPerSecond)
		if !ok {
			return 0, false
		}
		since, until := at.ZoneBounds()
		if !since.IsZero() {
			start = max(start, since.UnixMicro())
		}
		if until.IsZero() || start < until.UnixMicro() {
			return start, true
		}
		at = until
	}
}

// minusOffset returns the instant of a wall-clock time at an offset, and
// false when it leaves the range of a timestamp or lands on an infinity.
func minusOffset(local, offset int64) (int64, bool) {
	if offset > 0 && local < math.MinInt64+offset || offset < 0 && local > math.MaxInt64+offset {
		return 0, false
	}
	utc := local - offset
	return utc, utc != timestampInfinity && utc != -timestampInfinity
}

// saturate adds without leaving the range of an int64.
func saturate(a, b int64) int64 {
	switch {
	case b > 0 && a > math.MaxInt64-b:
		return math.MaxInt64
	case b < 0 && a < math.MinInt64-b:
		return math.MinInt64
	}
	return a + b
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

// daysFromCivil and civilFromDays convert between a day count from 1970-01-01
// and a date of the proleptic Gregorian calendar, where the year 0 is 1 BC.
func daysFromCivil(y, m, d int64) int64 {
	if m <= 2 {
		y--
	}
	era := floorDiv(y, 400)
	yoe := y - era*400
	doy := (153*((m+9)%12)+2)/5 + d - 1
	return era*146097 + yoe*365 + yoe/4 - yoe/100 + doy - 719468
}

func civilFromDays(days int64) (y, m, d int64) {
	z := days + 719468
	era := floorDiv(z, 146097)
	doe := z - era*146097
	yoe := (doe - doe/1460 + doe/36524 - doe/146096) / 365
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	d = doy - (153*mp+2)/5 + 1
	m = mp + 3
	if m > 12 {
		m -= 12
	}
	y = yoe + era*400
	if m <= 2 {
		y++
	}
	return y, m, d
}

func daysInMonth(y, m int64) int64 {
	switch m {
	case 2:
		if y%4 == 0 && (y%100 != 0 || y%400 == 0) {
			return 29
		}
		return 28
	case 4, 6, 9, 11:
		return 30
	}
	return 31
}

func isSpace(c byte) bool { return c == ' ' || c >= '\t' && c <= '\r' }
func isDigit(c byte) bool { return c >= '0' && c <= '9' }
func lower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

func skipSpaces(s string, pos int) int {
	for pos < len(s) && isSpace(s[pos]) {
		pos++
	}
	return pos
}

// twoDigits reads one or two digits at pos.
func twoDigits(s string, pos int) (n int64, end int, ok bool) {
	if pos >= len(s) || !isDigit(s[pos]) {
		return 0, pos, false
	}
	n, pos = int64(s[pos]-'0'), pos+1
	if pos < len(s) && isDigit(s[pos]) {
		n, pos = n*10+int64(s[pos]-'0'), pos+1
	}
	return n, pos, true
}

// special matches word at pos without regard to case. Input that ends early
// matches only when exactly abbr characters of the word were read: inf for
// infinity.
func special(s string, pos int, word string, abbr int) (end int, ok bool) {
	i := 0
	for ; pos+i < len(s) && i < len(word); i++ {
		if lower(s[pos+i]) != word[i] {
			return pos, false
		}
	}
	if i < len(word) && i != abbr {
		return pos, false
	}
	return pos + i, true
}

// parseDate reads a date at the start of s: year, month and day separated by
// one of `-`, `/`, `\` or a space, an optional ` (BC)`, or one of the words
// epoch, infinity and -infinity. It returns the day count and where it
// stopped. named reports one of the words, which must end the string.
func parseDate(s string) (days int64, pos int, named, ok bool) {
	pos = skipSpaces(s, 0)
	if pos >= len(s) {
		return 0, pos, false, false
	}
	negative := s[pos] == '-'
	if negative {
		pos++
	}
	if pos >= len(s) {
		return 0, pos, false, false
	}
	if !isDigit(s[pos]) {
		if end, ok := special(s, pos, "infinity", 3); ok {
			days, pos = dateInfinity, end
			if negative {
				days = -dateInfinity
			}
		} else if end, ok := special(s, pos, "epoch", 5); ok {
			pos = end
		} else {
			return 0, pos, false, false
		}
		pos = skipSpaces(s, pos)
		return days, pos, true, pos == len(s)
	}
	var year int64
	for ; pos < len(s) && isDigit(s[pos]); pos++ {
		if year >= 100000000 {
			return 0, pos, false, false
		}
		year = year*10 + int64(s[pos]-'0')
	}
	if negative {
		year = -year
	}
	if pos >= len(s) {
		return 0, pos, false, false
	}
	sep := s[pos]
	if sep != ' ' && sep != '-' && sep != '/' && sep != '\\' {
		return 0, pos, false, false
	}
	month, pos, ok := twoDigits(s, pos+1)
	if !ok || pos >= len(s) || s[pos] != sep {
		return 0, pos, false, false
	}
	day, pos, ok := twoDigits(s, pos+1)
	if !ok {
		return 0, pos, false, false
	}
	if len(s)-pos >= 5 && isSpace(s[pos]) && s[pos+1] == '(' && lower(s[pos+2]) == 'b' && lower(s[pos+3]) == 'c' && s[pos+4] == ')' {
		if negative || year == 0 {
			return 0, pos, false, false
		}
		year, pos = 1-year, pos+5
	}
	if pos < len(s) && isDigit(s[pos]) {
		return 0, pos, false, false
	}
	if month < 1 || month > 12 || day < 1 || day > daysInMonth(year, month) {
		return 0, pos, false, false
	}
	days = daysFromCivil(year, month, day)
	if days <= -dateInfinity || days >= dateInfinity {
		return 0, pos, false, false
	}
	return days, pos, false, true
}

// parseClock reads a time of day at the start of s: hours, then optional
// minutes, seconds and a fraction, of which the digits past microseconds are
// dropped. `17:` is 17:00:00. The hours are not limited here, because the
// caller's limit depends on what it reads.
func parseClock(s string) (micros int64, pos int, ok bool) {
	pos = skipSpaces(s, 0)
	if pos >= len(s) || !isDigit(s[pos]) {
		return 0, pos, false
	}
	var hour int64
	for start := pos; pos < len(s) && isDigit(s[pos]); pos++ {
		if pos-start >= 10 {
			return 0, pos, false
		}
		hour = hour*10 + int64(s[pos]-'0')
	}
	// Ten digits of hours are more microseconds than 64 bits hold.
	if pos >= len(s) || s[pos] != ':' || hour >= math.MaxInt64/microsPerHour {
		return 0, pos, false
	}
	pos++
	var minute, second int64
	if pos < len(s) {
		if minute, pos, ok = twoDigits(s, pos); !ok || minute >= 60 {
			return 0, pos, false
		}
		if pos < len(s) {
			if s[pos] != ':' {
				return 0, pos, false
			}
			if pos++; pos < len(s) {
				if second, pos, ok = twoDigits(s, pos); !ok || second >= 60 {
					return 0, pos, false
				}
			}
		}
	}
	var fraction int64
	if pos < len(s) && s[pos] == '.' {
		pos++
		for unit := int64(100000); pos < len(s) && isDigit(s[pos]); pos, unit = pos+1, unit/10 {
			fraction += int64(s[pos]-'0') * unit
		}
	}
	return hour*microsPerHour + minute*microsPerMinute + second*microsPerSecond + fraction, pos, true
}

// ParseOffset reads a UTC offset at pos: a sign, two digits of hours, and
// optionally two of minutes and two of seconds, with or without colons. It
// returns the offset in microseconds. strptime reads its %z with it.
func ParseOffset(s string, pos int) (offset int64, end int, ok bool) {
	if pos+3 > len(s) || s[pos] != '+' && s[pos] != '-' {
		return 0, pos, false
	}
	sign := int64(1)
	if s[pos] == '-' {
		sign = -1
	}
	pair := func(at int) (int64, bool) {
		if at+2 > len(s) || !isDigit(s[at]) || !isDigit(s[at+1]) {
			return 0, false
		}
		return int64(s[at]-'0')*10 + int64(s[at+1]-'0'), true
	}
	hh, ok := pair(pos + 1)
	if !ok {
		return 0, pos, false
	}
	offset, pos = hh*microsPerHour, pos+3
	if pos >= len(s) {
		return sign * offset, pos, true
	}
	colons := s[pos] == ':'
	if colons {
		pos++
	}
	mm, ok := pair(pos)
	if !ok {
		// A colon promises minutes, and so does a digit that is not the last
		// character. Without them the offset ends here.
		return sign * offset, pos, !colons && (pos+2 > len(s) || !isDigit(s[pos]))
	}
	offset, pos = offset+mm*microsPerMinute, pos+2
	if pos >= len(s) || !colons || s[pos] != ':' {
		return sign * offset, pos, true
	}
	ss, ok := pair(pos + 1)
	if !ok {
		return 0, pos, false
	}
	return sign * (offset + ss*microsPerSecond), pos + 3, true
}

// stamp is a timestamp as text gave it: the wall-clock time, and the offset or
// the zone name written after it, if any.
type stamp struct {
	// local is the date and the time as written, in microseconds from the
	// epoch, or ±timestampInfinity.
	local int64
	// offset is what to take from local to get the instant, when hasOffset.
	// Z, epoch and the infinities are their own instant: offset 0.
	offset    int64
	hasOffset bool
	// written is the offset as the text has it: Z or +09:00.
	written string
	// zone is a time zone name after the time: `UTC`, `Asia/Tokyo`.
	zone string
	// day reports a date alone, without a time, an offset or a word such as
	// epoch. days is that date, as a count of days from 1970-01-01.
	day  bool
	days int64
}

// parseStamp reads a date, then optionally a time and what follows it.
func parseStamp(s string) (st stamp, ok bool) {
	days, pos, named, ok := parseDate(s)
	if !ok {
		return st, false
	}
	var clock int64
	if pos < len(s) {
		if clock, st, ok = parseAfterDate(s, pos); !ok {
			return st, false
		}
	}
	st.hasOffset = st.hasOffset || named
	st.day, st.days = pos == len(s) && !named, days
	switch days {
	case dateInfinity:
		st.local = timestampInfinity
	case -dateInfinity:
		st.local = -timestampInfinity
	default:
		st.local, ok = stampOf(days, clock)
	}
	return st, ok
}

// TimestampOffset returns the offset that is written at the end of a timestamp,
// such as Z or +09:00, or "" if there is none. ok reports whether s is a
// timestamp that a cast reads.
func TimestampOffset(s string) (offset string, ok bool) {
	st, ok := parseStamp(s)
	return st.written, ok
}

// parseAfterDate reads what follows the date of a timestamp, from pos to the
// end of s: a time after a space or a T, then optionally Z, an offset, or a
// space and a zone name. It returns the time of day, and a stamp that lacks
// only local.
func parseAfterDate(s string, pos int) (clock int64, st stamp, ok bool) {
	if s[pos] == ' ' || s[pos] == 'T' {
		pos++
	}
	// The time runs up to the first character that can start what follows it.
	end := skipSpaces(s, pos)
	for end < len(s) && s[end] != 'Z' && s[end] != '+' && s[end] != '-' && !isSpace(s[end]) {
		end++
	}
	clock, read, ok := parseClock(s[pos:end])
	if !ok || pos+read != end || clock > microsPerDay {
		return 0, st, false
	}
	if pos = end; pos == len(s) {
		return clock, st, true
	}
	if s[pos] == 'Z' {
		st.hasOffset, st.written, pos = true, "Z", pos+1
	} else if offset, next, ok := ParseOffset(s, pos); ok {
		st.offset, st.hasOffset, st.written, pos = offset, true, s[pos:next], next
	} else {
		if s[pos] != ' ' {
			return 0, st, false
		}
		start := pos + 1
		pos = start
		for pos < len(s) && isZoneChar(s[pos]) {
			pos++
		}
		st.zone = s[start:pos]
	}
	return clock, st, skipSpaces(s, pos) == len(s)
}

func isZoneChar(c byte) bool {
	return isDigit(c) || lower(c) >= 'a' && lower(c) <= 'z' || c == '_' || c == '/' || c == '+' || c == '-' || c == ':'
}

// stampOf joins a day count and a time of day, and reports false past the
// range of a TIMESTAMP: the sum has to fit 64 bits and not be an infinity.
func stampOf(days, clock int64) (int64, bool) {
	// The first day of the range is cut short, so its product alone does not
	// fit while its sum with the time of day may. Count it from the next day.
	if days < 0 {
		days, clock = days+1, clock-microsPerDay
	}
	if days > math.MaxInt64/microsPerDay || days < -math.MaxInt64/microsPerDay {
		return 0, false
	}
	micros := days * microsPerDay
	if clock > 0 && micros > math.MaxInt64-clock || clock < 0 && micros < math.MinInt64-clock {
		return 0, false
	}
	micros += clock
	return micros, micros != timestampInfinity && micros != -timestampInfinity
}

// The texts below are what DuckDB's CAST(x AS VARCHAR) prints.

func dateText(days int64) string {
	switch days {
	case dateInfinity:
		return "infinity"
	case -dateInfinity:
		return "-infinity"
	}
	y, m, d := civilFromDays(days)
	suffix := ""
	if y <= 0 {
		y, suffix = 1-y, " (BC)"
	}
	year := strconv.FormatInt(y, 10)
	if len(year) < 4 {
		year = strings.Repeat("0", 4-len(year)) + year
	}
	return year + "-" + pad2(m) + "-" + pad2(d) + suffix
}

func pad2(n int64) string {
	const digits = "0123456789"
	return string([]byte{digits[n/10%10], digits[n%10]})
}

// clockText prints a time of day, with the fraction only as long as it needs
// to be. 24:00:00 is a TIME of its own.
func clockText(micros int64) string {
	var b strings.Builder
	b.WriteString(pad2(micros / microsPerHour))
	b.WriteByte(':')
	b.WriteString(pad2(micros / microsPerMinute % 60))
	b.WriteByte(':')
	b.WriteString(pad2(micros / microsPerSecond % 60))
	if fraction := micros % microsPerSecond; fraction != 0 {
		digits := strconv.FormatInt(microsPerSecond+fraction, 10)[1:]
		b.WriteByte('.')
		b.WriteString(strings.TrimRight(digits, "0"))
	}
	return b.String()
}

// timestampText prints a wall-clock time. The (BC) of the date goes between
// the date and the time.
func timestampText(local int64) string {
	switch local {
	case timestampInfinity:
		return "infinity"
	case -timestampInfinity:
		return "-infinity"
	}
	days := floorDiv(local, microsPerDay)
	return dateText(days) + " " + clockText(local-days*microsPerDay)
}

// timestampTZText prints an instant in the zone, with the zone's offset after
// it: +09, -03:30, +05:45:30.
func timestampTZText(utc int64, z *Zone) string {
	if utc == timestampInfinity || utc == -timestampInfinity {
		return timestampText(utc)
	}
	offset := z.offsetAt(utc)
	sign := byte('+')
	rest := offset / microsPerSecond
	if rest < 0 {
		sign, rest = '-', -rest
	}
	text := timestampText(utc+offset) + string(sign) + pad2(rest/3600)
	if rest%3600 != 0 {
		text += ":" + pad2(rest/60%60)
	}
	if rest%60 != 0 {
		text += ":" + pad2(rest%60)
	}
	return text
}
