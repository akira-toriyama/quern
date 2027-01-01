// Package clocks reads the clocks of a time zone with the package time alone: the
// unit of time that they show at an instant, the instants at which they change,
// the first at which they show a time, and how many units start between two
// instants. It knows nothing of quern.
//
// quern gives the start of a unit, counts the starts, and reads a date or a time
// without an offset by a rule of its own (D-054 in docs/duckdb-differences.md), so
// DuckDB is no reference for them. The tests of date_trunc, of date_diff and of a
// cast to a TIMESTAMPTZ hold quern to what this package says: a result that
// differs from DuckDB passes only if it is what the rule gives.
//
// An instant is a number of microseconds from 1970-01-01 00:00:00 UTC. A unit has
// the name that date_trunc gives it, from the minute to the era.
package clocks

import (
	"sync"
	"time"
)

const (
	second = int64(time.Second / time.Microsecond)
	day    = 24 * 60 * 60 * second
)

// Unit names the unit in which the clocks of a zone show an instant: a part of
// the calendar, and for a minute and an hour also the offset. Where the clocks go
// back and show an hour again, they show it with another offset, and that is
// another hour.
//
// A decade, a century and a millennium start with a year that 10, 100 or 1000
// divides, also before the year 1: 1 BC is the year 0.
func Unit(unit string, at int64, loc *time.Location) [5]int {
	t := time.UnixMicro(at).In(loc)
	year, month, dayOfMonth := t.Date()
	isoYear, isoWeek := t.ISOWeek()
	_, offset := t.Zone()
	switch unit {
	case "minute":
		return [5]int{year, int(month), dayOfMonth, t.Hour()*60 + t.Minute(), offset}
	case "hour":
		return [5]int{year, int(month), dayOfMonth, t.Hour(), offset}
	case "day":
		return [5]int{year, int(month), dayOfMonth}
	case "week", "yearweek":
		return [5]int{isoYear, isoWeek}
	case "isoyear":
		return [5]int{isoYear}
	case "month":
		return [5]int{year, int(month)}
	case "quarter":
		return [5]int{year, (int(month) - 1) / 3}
	case "year":
		return [5]int{year}
	case "decade":
		return [5]int{int(floorDiv(int64(year), 10))}
	case "century":
		return [5]int{int(floorDiv(int64(year), 100))}
	case "millennium":
		return [5]int{int(floorDiv(int64(year), 1000))}
	case "era":
		if year > 0 {
			return [5]int{1}
		}
		return [5]int{0}
	}
	panic("clocks: no unit " + unit)
}

// FirstShown returns the first instant at which the clocks of a zone show a
// wall-clock time, in microseconds from 1970-01-01 00:00, or a later one. That is
// the instant that a time without an offset is as a TIMESTAMPTZ: the earlier of
// two where the clocks show it twice, and the change that skips it where they
// skip it. A date is its midnight, so its instant is where the day starts, and a
// day that the clocks never show gets the first instant of the next one that they
// do.
//
// The clocks come to a time either at a change or where they reach it with the
// offset that they have then. So that instant is the earliest of those at which
// they show the time or a later one.
func FirstShown(local int64, loc *time.Location) int64 {
	offset := func(at int64) int64 {
		_, seconds := time.UnixMicro(at).In(loc).Zone()
		return int64(seconds) * second
	}
	// No offset is as far as two days from UTC.
	from, to := local-2*day, local+2*day
	changes := Changes(loc, from, to)
	var candidates []int64
	for _, at := range append([]int64{from}, changes...) {
		if reached := local - offset(at); offset(reached) == offset(at) {
			candidates = append(candidates, reached)
		}
	}
	candidates = append(candidates, changes...)
	first := to
	for _, at := range candidates {
		if at+offset(at) >= local {
			first = min(first, at)
		}
	}
	return first
}

// Changes returns the instants after from, up to to, at which the clocks of a
// zone change their offset, in order. The caller does not write to them.
func Changes(loc *time.Location, from, to int64) []int64 {
	last.Lock()
	defer last.Unlock()
	if found, ok := last.in[loc]; ok && found.from == from && found.to == to {
		return found.changes
	}
	var changes []int64
	for t := time.UnixMicro(from).In(loc); ; {
		_, next := t.ZoneBounds()
		if next.IsZero() || next.UnixMicro() > to {
			break
		}
		// The name of the offset can change alone, which is no change of the clocks.
		_, before := t.Zone()
		if _, after := next.Zone(); before != after {
			changes = append(changes, next.UnixMicro())
		}
		t = next
	}
	last.in[loc] = span{from, to, changes}
	return changes
}

// last has the changes that Changes found last in each zone. A test counts unit
// after unit between the same two instants, and going through the changes of
// 100,000 years takes a second.
var last = struct {
	sync.Mutex
	in map[*time.Location]span
}{in: map[*time.Location]span{}}

type span struct {
	from, to int64
	changes  []int64
}

// Diff returns how many units start after the unit of one instant, up to the unit
// of another: the number of starts that the clocks pass from a to b, and less
// than 0 if the unit of b is the earlier one. A week is the exception, as it is
// in DuckDB: 7 days, and not a week of the calendar, which 'yearweek' counts.
func Diff(unit string, a, b int64, loc *time.Location) int64 {
	if a > b {
		return -Diff(unit, b, a, loc)
	}
	switch unit {
	case "minute":
		return clockStarts(a, b, 60*second, loc)
	case "hour":
		return clockStarts(a, b, 60*60*second, loc)
	case "day":
		return days(a, b, loc)
	case "week":
		return days(a, b, loc) / 7
	}
	return position(unit, b, loc) - position(unit, a, loc)
}

// clockStarts counts the minutes or the hours, of the given length, that start
// after a, up to b. One starts where the clocks show a first second, and at every
// change of the clocks.
func clockStarts(a, b, length int64, loc *time.Location) int64 {
	offset := func(at int64) int64 {
		_, seconds := time.UnixMicro(at).In(loc).Zone()
		return int64(seconds) * second
	}
	n, from, shift := int64(0), a, offset(a)
	for _, change := range Changes(loc, a, b) {
		n += floorDiv(change-1+shift, length) - floorDiv(from+shift, length) + 1
		from, shift = change, offset(change)
	}
	return n + floorDiv(b+shift, length) - floorDiv(from+shift, length)
}

// days counts the days that start after the day of a, up to the day of b, which
// is not before a: the days of the calendar between the two, less those that the
// clocks never show, because a change takes them past the whole day.
func days(a, b int64, loc *time.Location) int64 {
	n := civilDay(b, loc) - civilDay(a, loc)
	for _, change := range Changes(loc, a, b) {
		_, before := time.UnixMicro(change - 1).In(loc).Zone()
		_, after := time.UnixMicro(change).In(loc).Zone()
		// The days that start at or after what the clocks show before the change, and
		// end at or before what they show after it.
		first := -floorDiv(-(change + int64(before)*second), day)
		if skipped := floorDiv(change+int64(after)*second, day) - first; skipped > 0 {
			n -= skipped
		}
	}
	return n
}

// civilDay returns the day of the calendar that the clocks show, as a number of
// days from 1970-01-01.
func civilDay(at int64, loc *time.Location) int64 {
	year, month, dayOfMonth := time.UnixMicro(at).In(loc).Date()
	return time.Date(year, month, dayOfMonth, 0, 0, 0, 0, time.UTC).Unix() / (24 * 60 * 60)
}

// position numbers the units of the calendar that are longer than a day, in the
// order in which they start.
func position(unit string, at int64, loc *time.Location) int64 {
	t := time.UnixMicro(at).In(loc)
	year, month, _ := t.Date()
	switch unit {
	case "yearweek":
		// The Monday of the week, 1970-01-01 being a Thursday.
		return floorDiv(civilDay(at, loc)+3, 7)
	case "isoyear":
		isoYear, _ := t.ISOWeek()
		return int64(isoYear)
	case "month":
		return int64(year)*12 + int64(month) - 1
	case "quarter":
		return floorDiv(int64(year)*12+int64(month)-1, 3)
	case "year":
		return int64(year)
	case "decade":
		return floorDiv(int64(year), 10)
	case "century":
		return floorDiv(int64(year), 100)
	case "millennium":
		return floorDiv(int64(year), 1000)
	case "era":
		if year > 0 {
			return 1
		}
		return 0
	}
	panic("clocks: no unit " + unit)
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}
