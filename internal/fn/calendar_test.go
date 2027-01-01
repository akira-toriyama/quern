package fn

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/akira-toriyama/quern/internal/value"
	"github.com/akira-toriyama/quern/test/clocks"
)

// The tests of this file hold date_trunc and date_diff of a TIMESTAMPTZ to the
// rule of D-054 in docs/duckdb-differences.md. DuckDB is no reference for it, so
// they read the clocks with the package clocks, which does not share code with
// calendar.go.

// startUnits are the units of a minute or longer that date_trunc and date_diff
// have for a TIMESTAMPTZ.
var startUnits = []unit{
	unitMinute, unitHour, unitDay, unitWeek, unitYearWeek, unitISOYear, unitMonth, unitQuarter, unitYear, unitDecade, unitCentury,
	unitMillennium, unitEra,
}

// partOfUnits has the longer units that a unit is a part of. A week and a
// 'yearweek' are the same unit. A millennium is in no era: the first one starts
// with the year 1 BC.
var partOfUnits = map[unit][]unit{
	unitMinute: {unitHour}, unitHour: {unitDay}, unitDay: {unitWeek, unitMonth}, unitWeek: {unitYearWeek, unitISOYear}, unitYearWeek: {unitWeek},
	unitMonth: {unitQuarter}, unitQuarter: {unitYear}, unitYear: {unitDecade}, unitDecade: {unitCentury}, unitCentury: {unitMillennium},
}

// oddChanges are changes of the clocks that few zones have, by the years in which
// to look for them.
var oddChanges = []struct {
	zone     string
	from, to int
	what     string
}{
	{"America/New_York", 2025, 2027, "back and forward by an hour, at 02:00"},
	{"Atlantic/Azores", 2025, 2027, "back from 01:00 to midnight"},
	{"America/Havana", 2014, 2016, "back from 01:00 to midnight, on the first day of a month"},
	{"America/Sao_Paulo", 2017, 2018, "forward from midnight"},
	{"Africa/Cairo", 2026, 2026, "forward from midnight"},
	{"America/Goose_Bay", 2006, 2007, "a minute after midnight, back into the day before"},
	{"America/St_Johns", 2006, 2007, "a minute after midnight, with an offset of half an hour"},
	{"Australia/Lord_Howe", 2026, 2026, "by half an hour"},
	{"Antarctica/Troll", 2026, 2026, "by two hours"},
	{"America/Argentina/Jujuy", 1990, 1991, "back by two hours, from midnight"},
	{"America/Montreal", 1919, 1919, "forward from 23:30 to 00:30, on a Monday"},
	{"America/Lima", 1990, 1994, "forward from midnight, on the first day of a year"},
	{"America/Managua", 2006, 2006, "back from 01:00 to midnight, on the first day of a quarter"},
	{"Asia/Jerusalem", 2001, 2001, "back from 01:00 to midnight, on a Monday"},
	{"Pacific/Apia", 2011, 2011, "forward by a day"},
	{"Pacific/Kiritimati", 1994, 1995, "forward by a day, past the last day of a year"},
	{"America/Juneau", 1867, 1867, "back by a day"},
	{"Asia/Tokyo", 1887, 1888, "by minutes and seconds, back over the first midnight of a year"},
	{"Africa/Monrovia", 1972, 1972, "by 44 minutes and 30 seconds"},
	{"Europe/Amsterdam", 1937, 1937, "by 28 seconds"},
}

// scan is a zone, the name by which it was found, and the changes of its clocks
// to look at.
type scan struct {
	loc     *time.Location
	name    string
	changes []int64
}

// fewScans returns oddChanges.
func fewScans(t *testing.T) []scan {
	t.Helper()
	var scans []scan
	for _, odd := range oddChanges {
		loc, ok := Zone(odd.zone)
		if !ok {
			t.Fatalf("no zone %s", odd.zone)
		}
		year := func(y int) int64 { return time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro() }
		changes := clocks.Changes(loc, year(odd.from), year(odd.to+1))
		if len(changes) == 0 {
			t.Fatalf("the clocks of %s do not change from %d to %d (%s)", odd.zone, odd.from, odd.to, odd.what)
		}
		scans = append(scans, scan{loc, odd.zone, changes})
	}
	return scans
}

// scans returns what the tests go around: oddChanges, and with the build tag
// parity every change of the clocks from the year 1850 to 2040 in every zone that
// DuckDB knows, once for the zones whose clocks change alike. That takes half a
// minute, and -short leaves it out.
func scans(t *testing.T) []scan {
	t.Helper()
	if !everyZone || testing.Short() {
		return fewScans(t)
	}
	year := func(y int) int64 { return time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro() }
	var names []string
	for _, zone := range knownZones() {
		names = append(names, zone.name)
	}
	slices.Sort(names)
	var scans []scan
	seen := map[string]bool{}
	for _, name := range names {
		loc, ok := Zone(name)
		if !ok {
			t.Fatalf("no zone %s", name)
		}
		changes := clocks.Changes(loc, year(1850), year(2041))
		offsets := make([]int, len(changes))
		for i, change := range changes {
			_, offsets[i] = time.UnixMicro(change).In(loc).Zone()
		}
		if key := fmt.Sprint(changes, offsets); len(changes) > 0 && !seen[key] {
			seen[key] = true
			scans = append(scans, scan{loc, name, changes})
		}
	}
	return scans
}

// timesAround returns instants around a change of the clocks, in order: every
// quarter of an hour from 26 hours before it to 26 hours after it, and the last
// instant before it.
func timesAround(change int64) []int64 {
	var times []int64
	for quarters := int64(-104); quarters <= 104; quarters++ {
		if quarters == 0 {
			times = append(times, change-1)
		}
		times = append(times, change+quarters*15*microsPerMinute)
	}
	return times
}

// startsBetween counts how many units start after the one that starts at from, up
// to the one that starts at to, by going back from the later one, a unit at a
// time. It reports false if it does not come to the other start.
func startsBetween(from, to int64, u unit, zone *value.Zone) (int64, bool) {
	if from > to {
		n, ok := startsBetween(to, from, u, zone)
		return -n, ok
	}
	n := int64(0)
	for at := to; at > from; n++ {
		before, err := truncate(value.TimestampTZ(at-1), u, zone)
		if err != nil || n > 100 {
			return n, false
		}
		at = before.Int64()
		if at < from {
			return n, false
		}
	}
	return n, true
}

// failures reports the first few failures of a test with many cases, and how many
// more there are.
type failures struct {
	t *testing.T
	n int
}

func (f *failures) add(format string, args ...any) {
	f.t.Helper()
	if f.n++; f.n <= 20 {
		f.t.Errorf(format, args...)
	}
}

func (f *failures) done() {
	f.t.Helper()
	if f.n > 20 {
		f.t.Errorf("and %d more", f.n-20)
	}
}

// The start of a unit of a TIMESTAMPTZ is its first instant, around every change
// of the clocks: it is not after the time, the clocks show a time of the same
// unit at it and another unit just before it, every time of a unit has the same
// start, and no unit starts before a longer one that it is a part of. date_diff
// counts the starts of date_trunc between its two times.
func TestDateTrunc_AroundEveryChangeOfTheClocks(t *testing.T) {
	all := scans(t)
	times, fails := 0, &failures{t: t}
	type starts [unitEra + 1]int64
	for _, scan := range all {
		loc, zone := scan.loc, &value.Zone{Loc: scan.loc}
		show := func(micros int64) string {
			return time.UnixMicro(micros).In(loc).Format("2006-01-02T15:04:05.999999Z07:00:00")
		}
		count := func(u unit, from, to int64) int64 {
			n, err := distance(value.TimestampTZ(from), value.TimestampTZ(to), u, zone)
			if err != nil {
				t.Fatalf("%s: the %ss from %s to %s: %v", loc, u, show(from), show(to), err)
			}
			return n.Int64()
		}
		var known [unitEra + 1]map[[5]int]int64
		for _, u := range startUnits {
			known[u] = map[[5]int]int64{}
		}
		for _, change := range scan.changes {
			var last, sums starts
			var firstAt, lastAt int64
			for i, at := range timesAround(change) {
				times++
				var now starts
				for _, u := range startUnits {
					got, err := truncate(value.TimestampTZ(at), u, zone)
					if err != nil {
						t.Fatalf("%s: the %s of %s: %v", loc, u, show(at), err)
					}
					start, in := got.Int64(), clocks.Unit(u.String(), at, loc)
					now[u] = start
					other, ok := known[u][in]
					switch {
					case ok && other == start: // the start of this unit is checked
					case ok:
						fails.add("%s: the %s of %s starts at %s, and that of another time of it at %s", loc, u, show(at), show(start), show(other))
					case start > at:
						fails.add("%s: the %s of %s starts at %s, which is after it", loc, u, show(at), show(start))
					case clocks.Unit(u.String(), start, loc) != in:
						fails.add("%s: the %s of %s starts at %s, which is in another one", loc, u, show(at), show(start))
					case clocks.Unit(u.String(), start-1, loc) == in:
						fails.add("%s: the %s of %s starts at %s, and the instant before it is in it too", loc, u, show(at), show(start))
					}
					known[u][in] = start
				}
				if second := floorDiv(at, microsPerSecond) * microsPerSecond; second < now[unitMinute] {
					fails.add("%s: the second of %s starts before its minute, at %s", loc, show(at), show(now[unitMinute]))
				}
				for u, longer := range partOfUnits {
					for _, l := range longer {
						if now[u] < now[l] {
							fails.add("%s: the %s of %s starts at %s, before its %s, at %s", loc, u, show(at), show(now[u]), l, show(now[l]))
						}
					}
				}
				if i == 0 {
					firstAt, last, lastAt = at, now, at
					continue
				}
				// The three hours before the change and the three after it get every check.
				// Farther from it, a minute at a time is slow, and so are the counts that
				// pass no start.
				near := at-change <= 3*microsPerHour && change-lastAt <= 3*microsPerHour
				end := i == 2*104+1
				for _, u := range startUnits {
					if !near && !end && u != unitMinute && u != unitHour && last[u] == now[u] {
						continue
					}
					n := count(u, lastAt, at)
					sums[u] += n
					if near || u == unitMinute {
						if want := clocks.Diff(u.String(), lastAt, at, loc); n != want {
							fails.add("%s: %d %ss from %s to %s, want %d", loc, n, u, show(lastAt), show(at), want)
						}
					}
					if near {
						if back := count(u, at, lastAt); back != -n {
							fails.add("%s: %d %ss from %s to %s, and %d back", loc, n, u, show(lastAt), show(at), back)
						}
					}
					// A week of date_diff is 7 days: the weeks of two counts do not add up,
					// and none starts.
					if u == unitWeek {
						continue
					}
					if near || end {
						if all := count(u, firstAt, at); all != sums[u] {
							fails.add("%s: %d %ss from %s to %s, and %d by way of the times between", loc, all, u, show(firstAt), show(at), sums[u])
						}
					}
					if u == unitMinute && !near {
						continue
					}
					if want, ok := startsBetween(last[u], now[u], u, zone); !ok || n != want {
						fails.add("%s: %d %ss from %s to %s, between which %d start (%v)", loc, n, u, show(lastAt), show(at), want, ok)
					}
				}
				last, lastAt = now, at
			}
		}
	}
	fails.done()
	t.Logf("%d times in %d zones", times, len(all))
}

// A date that becomes a TIMESTAMPTZ, as a DATE and as a text of the date alone, is
// the first instant of its day around every change of the clocks: the first at
// which they show the day or a later one, which for a day that they show is the
// start that date_trunc gives it (D-054).
func TestDateToTimestampTZ_AroundEveryChangeOfTheClocks(t *testing.T) {
	all := scans(t)
	days, fails := 0, &failures{t: t}
	for _, scan := range all {
		loc, zone := scan.loc, &value.Zone{Loc: scan.loc}
		show := func(micros int64) string {
			return time.UnixMicro(micros).In(loc).Format("2006-01-02T15:04:05.999999Z07:00:00")
		}
		shownDay := func(at int64) int64 {
			year, month, day := time.UnixMicro(at).In(loc).Date()
			return dayOf(year, month, day)
		}
		seen := map[int64]bool{}
		for _, change := range scan.changes {
			for day := shownDay(change - microsPerDay); day <= shownDay(change+microsPerDay); day++ {
				if seen[day] {
					continue
				}
				seen[day], days = true, days+1
				text := time.Unix(day*secondsPerDay, 0).UTC().Format(time.DateOnly)
				want := clocks.FirstShown(day*microsPerDay, loc)
				for _, from := range [...]struct {
					v   value.Value
					typ value.Type
				}{{value.Date(int32(day)), value.DateType}, {value.Varchar(text), value.VarcharType}} { // #nosec G115 -- a day from 1850 to 2040
					got, err := value.Cast(from.v, from.typ, value.TimestampTZType, zone)
					if err != nil || got.Int64() != want {
						fails.add("%s: %s as a TIMESTAMPTZ from a %s is %s (%v), and the day starts at %s", loc, text, from.typ, show(got.Int64()), err, show(want))
					}
				}
				if shownDay(want) != day {
					continue // the clocks skip the day
				}
				if start, err := truncate(value.TimestampTZ(want), unitDay, zone); err != nil || start.Int64() != want {
					fails.add("%s: %s starts at %s, and date_trunc gives it %s (%v)", loc, text, show(want), show(start.Int64()), err)
				}
			}
		}
	}
	fails.done()
	t.Logf("%d days in %d zones", days, len(all))
}

// A time without an offset that becomes a TIMESTAMPTZ, as a TIMESTAMP, as a text,
// and as a text with the name of the time zone that strptime reads with %Z, is the
// first instant at which the clocks show it or a later time, around every change
// of the clocks: at the times that they show last before the change and first
// after it, between the two, and near them (D-054).
func TestTimeToTimestampTZ_AroundEveryChangeOfTheClocks(t *testing.T) {
	all := scans(t)
	named, err := ParseFormat("%Y-%m-%d %H:%M:%S.%f %Z")
	if err != nil {
		t.Fatal(err)
	}
	times, fails := 0, &failures{t: t}
	for _, scan := range all {
		loc, zone := scan.loc, &value.Zone{Loc: scan.loc}
		show := func(micros int64) string {
			return time.UnixMicro(micros).In(loc).Format("2006-01-02T15:04:05.999999Z07:00:00")
		}
		offset := func(at int64) int64 {
			_, seconds := time.UnixMicro(at).In(loc).Zone()
			return int64(seconds) * microsPerSecond
		}
		for _, change := range scan.changes {
			before, after := change+offset(change-1), change+offset(change)
			walls := []int64{before + (after-before)/2}
			for _, edge := range [...]int64{before, after} {
				for _, by := range [...]int64{-microsPerHour, -microsPerSecond, -1, 0, 1, microsPerSecond, 30 * microsPerMinute, microsPerHour} {
					walls = append(walls, edge+by)
				}
			}
			for _, local := range walls {
				times++
				text := time.UnixMicro(local).UTC().Format("2006-01-02 15:04:05.999999")
				want := clocks.FirstShown(local, loc)
				for _, from := range [...]struct {
					v   value.Value
					typ value.Type
				}{{value.Timestamp(local), value.TimestampType}, {value.Varchar(text), value.VarcharType}} {
					got, err := value.Cast(from.v, from.typ, value.TimestampTZType, zone)
					if err != nil || got.Int64() != want {
						fails.add("%s: %s as a TIMESTAMPTZ from a %s is %s (%v), and the clocks first show it or a later time at %s", loc, text, from.typ, show(got.Int64()), err, show(want))
					}
				}
				withName := time.UnixMicro(local).UTC().Format("2006-01-02 15:04:05.000000") + " " + scan.name
				if got, err := named.Parse(withName); err != nil || got.Int64() != want {
					fails.add("%s: strptime of %q is %s (%v), and the clocks first show it or a later time at %s", loc, withName, show(got.Int64()), err, show(want))
				}
			}
		}
	}
	fails.done()
	t.Logf("%d times in %d zones", times, len(all))
}

// date_diff counts the starts over any number of changes of the clocks, and over
// the years for which a zone has a rule and no list of changes.
func TestDateDiff_OverManyChangesOfTheClocks(t *testing.T) {
	year := func(y int) int64 { return time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro() }
	random := rand.New(rand.NewPCG(5, 6)) // #nosec G404 -- the same times in every run
	between := func(from, to int) int64 { return year(from) + random.Int64N(year(to)-year(from)) }
	pairs, fails := 0, &failures{t: t}
	for _, scan := range scans(t) {
		loc, zone := scan.loc, &value.Zone{Loc: scan.loc}
		show := func(micros int64) string {
			return time.UnixMicro(micros).In(loc).Format("2006-01-02T15:04:05.999999Z07:00:00")
		}
		times := [][2]int64{
			{between(1800, 1900), between(1900, 2000)}, {between(2030, 2040), between(1850, 1950)}, {between(1970, 2040), between(1970, 2040)},
			{between(1990, 2030), between(2090, 2110)}, {between(2101, 2200), between(2300, 2400)}, {between(1, 1800), between(2000, 2600)},
		}
		for _, pair := range times {
			pairs++
			for _, u := range startUnits {
				got, err := distance(value.TimestampTZ(pair[0]), value.TimestampTZ(pair[1]), u, zone)
				if err != nil {
					t.Fatalf("%s: the %ss from %s to %s: %v", loc, u, show(pair[0]), show(pair[1]), err)
				}
				if want := clocks.Diff(u.String(), pair[0], pair[1], loc); got.Int64() != want {
					fails.add("%s: %d %ss from %s to %s, want %d", loc, got.Int64(), u, show(pair[0]), show(pair[1]), want)
				}
			}
		}
	}
	fails.done()
	t.Logf("%d pairs of times", pairs)
}

// Queries in several goroutines count the hours of one zone, which they learn
// the changes of as they go.
func TestDateDiff_InSeveralGoroutines(t *testing.T) {
	loc, ok := Zone("Australia/Lord_Howe")
	if !ok {
		t.Fatal("no zone Australia/Lord_Howe")
	}
	year := func(y int) int64 { return time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro() }
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			zone := &value.Zone{Loc: loc}
			for j := range 40 {
				from, to := year(1960+i+j), year(2000+3*i+j)+int64(i)*microsPerHour
				got, err := distance(value.TimestampTZ(from), value.TimestampTZ(to), unitHour, zone)
				if want := clocks.Diff("hour", from, to, loc); err != nil || got.Int64() != want {
					t.Errorf("%d hours from the year %d to %d (%v), want %d", got.Int64(), 1960+i+j, 2000+3*i+j, err, want)
				}
			}
		})
	}
	wg.Wait()
}

// startCase is a call of date_trunc. The time and the start are texts that the
// cast to their type reads.
type startCase struct {
	zone, unit string
	// typ is the type of the time: timestamptz, timestamp or date.
	typ      string
	of, want string
	// duckdb is the start that DuckDB 2.0.1 gives, where that is another one.
	duckdb string
}

// startCases are the starts of D-054 that DuckDB does not give, and some beside
// them that it gives too. TestStartCases_DuckDB asks DuckDB for each.
var startCases = []startCase{
	// The clocks go back from 02:00 to 01:00, and show the hour from 01:00 twice.
	{"America/New_York", "hour", "timestamptz", "2026-11-01 05:30:00+00", "2026-11-01 05:00:00+00", "2026-11-01 06:00:00+00"},
	{"America/New_York", "hour", "timestamptz", "2026-11-01 05:00:00+00", "2026-11-01 05:00:00+00", "2026-11-01 06:00:00+00"},
	{"America/New_York", "hour", "timestamptz", "2026-11-01 06:30:00+00", "2026-11-01 06:00:00+00", ""},
	{"America/New_York", "hour", "timestamptz", "2026-11-01 04:59:59+00", "2026-11-01 04:00:00+00", ""},
	{"America/New_York", "day", "timestamptz", "2026-11-01 05:30:00+00", "2026-11-01 04:00:00+00", ""},
	// Back by two hours, from midnight to 22:00.
	{"America/Argentina/Jujuy", "hour", "timestamptz", "1990-03-04 01:30:00+00", "1990-03-04 01:00:00+00", "1990-03-04 03:00:00+00"},
	// Forward from 23:30 to 00:30, on a Monday: the hour, the day and the week start
	// at the change.
	{"America/Montreal", "hour", "timestamptz", "1919-03-31 04:45:00+00", "1919-03-31 04:30:00+00", "1919-03-31 05:00:00+00"},
	{"America/Montreal", "hour", "timestamptz", "1919-03-31 05:15:00+00", "1919-03-31 05:00:00+00", ""},
	{"America/Montreal", "day", "timestamptz", "1919-03-31 12:00:00+00", "1919-03-31 04:30:00+00", "1919-03-31 05:00:00+00"},
	{"America/Montreal", "week", "timestamptz", "1919-04-02 12:00:00+00", "1919-03-31 04:30:00+00", "1919-03-31 05:00:00+00"},
	// Back from 01:00 to midnight: the day starts at the first of the two.
	{"Atlantic/Azores", "hour", "timestamptz", "2026-10-25 00:30:00+00", "2026-10-25 00:00:00+00", "2026-10-25 01:00:00+00"},
	{"Atlantic/Azores", "day", "timestamptz", "2026-10-25 00:30:00+00", "2026-10-25 00:00:00+00", "2026-10-25 01:00:00+00"},
	{"Atlantic/Azores", "day", "timestamptz", "2026-10-25 12:00:00+00", "2026-10-25 00:00:00+00", "2026-10-25 01:00:00+00"},
	{"Atlantic/Azores", "doy", "timestamptz", "2026-10-25 12:00:00+00", "2026-10-25 00:00:00+00", "2026-10-25 01:00:00+00"},
	// The same on the first day of a month.
	{"America/Havana", "day", "timestamptz", "2015-11-01 04:30:00+00", "2015-11-01 04:00:00+00", "2015-11-01 05:00:00+00"},
	{"America/Havana", "month", "timestamptz", "2015-11-15 12:00:00+00", "2015-11-01 04:00:00+00", "2015-11-01 05:00:00+00"},
	{"America/Havana", "quarter", "timestamptz", "2015-11-15 12:00:00+00", "2015-10-01 04:00:00+00", ""},
	// Back by half an hour, from 02:00 to 01:30: the second half of the hour from
	// 01:00 comes twice, and the second one is an hour that starts at the change.
	{"Australia/Lord_Howe", "hour", "timestamptz", "2026-04-04 14:45:00+00", "2026-04-04 14:00:00+00", ""},
	{"Australia/Lord_Howe", "hour", "timestamptz", "2026-04-04 15:15:00+00", "2026-04-04 15:00:00+00", "2026-04-04 14:00:00+00"},
	// Forward by half an hour, from 02:00 to 02:30.
	{"Australia/Lord_Howe", "hour", "timestamptz", "2026-10-03 15:45:00+00", "2026-10-03 15:30:00+00", ""},
	// Back from 00:01 to 23:01 of the day before: the day has its first minute
	// before the change, and the hour from 23:00 comes twice.
	{"America/Goose_Bay", "hour", "timestamptz", "2006-10-29 03:00:30+00", "2006-10-29 03:00:00+00", "2006-10-29 04:00:00+00"},
	{"America/Goose_Bay", "day", "timestamptz", "2006-10-29 03:00:30+00", "2006-10-29 03:00:00+00", "2006-10-29 04:00:00+00"},
	{"America/Goose_Bay", "day", "timestamptz", "2006-10-29 04:30:00+00", "2006-10-29 03:00:00+00", "2006-10-29 04:00:00+00"},
	{"America/Goose_Bay", "hour", "timestamptz", "2006-10-29 03:30:00+00", "2006-10-29 03:01:00+00", "2006-10-29 02:00:00+00"},
	{"America/Goose_Bay", "day", "timestamptz", "2006-10-29 03:30:00+00", "2006-10-28 03:00:00+00", ""},
	// Forward from midnight to 01:00, on the first day of a year: the year starts
	// at the change, and the century at its own midnight.
	{"America/Lima", "year", "timestamptz", "1990-06-15 12:00:00+00", "1990-01-01 05:00:00+00", ""},
	{"America/Lima", "decade", "timestamptz", "1994-06-15 12:00:00+00", "1990-01-01 05:00:00+00", ""},
	{"America/Lima", "century", "timestamptz", "1990-06-15 12:00:00+00", "1900-01-01 05:08:36+00", "1900-01-01 06:08:36+00"},
	{"Africa/Cairo", "day", "timestamptz", "2026-04-23 22:30:00+00", "2026-04-23 22:00:00+00", ""},
	// Back by 18 minutes and 59 seconds, 18 minutes and 59 seconds after the first
	// midnight of the year.
	{"Asia/Tokyo", "year", "timestamptz", "1887-12-31 14:50:00+00", "1887-12-31 14:41:01+00", "1887-12-31 15:00:00+00"},
	{"Asia/Tokyo", "hour", "timestamptz", "1887-12-31 15:10:00+00", "1887-12-31 15:00:00+00", ""},
	// Forward by 16 minutes and 48 seconds, from midnight: the minute and the hour
	// start at the change, and not at a second 0 that the clocks did not show.
	{"America/Argentina/Buenos_Aires", "minute", "timestamptz", "1920-05-01 04:16:50+00", "1920-05-01 04:16:48+00", "1920-05-01 04:16:00+00"},
	{"America/Argentina/Buenos_Aires", "hour", "timestamptz", "1920-05-01 04:16:50+00", "1920-05-01 04:16:48+00", ""},
	// Before the year 1, a decade, a century and a millennium start with a year that
	// 10, 100 or 1000 divides, 1 BC being the year 0.
	{"UTC", "decade", "timestamptz", "0044-03-15 (BC) 06:00:00+00", "0051-01-01 (BC) 00:00:00+00", "0040-01-01 (BC) 00:00:00+00"},
	{"UTC", "century", "timestamptz", "0101-06-15 (BC) 12:00:00+00", "0101-01-01 (BC) 00:00:00+00", "0100-01-01 (BC) 00:00:00+00"},
	{"UTC", "millennium", "timestamptz", "1001-01-01 (BC) 00:00:00+00", "1001-01-01 (BC) 00:00:00+00", "1000-01-01 (BC) 00:00:00+00"},
	{"UTC", "decade", "timestamptz", "0005-06-01 00:00:00+00", "0001-01-01 (BC) 00:00:00+00", ""},
	{"UTC", "decade", "timestamp", "0044-03-15 (BC) 06:00:00", "0051-01-01 (BC) 00:00:00", "0041-01-01 (BC) 00:00:00"},
	{"UTC", "decade", "date", "0010-12-31 (BC)", "0011-01-01 (BC) 00:00:00", "0001-01-01 (BC) 00:00:00"},
	{"UTC", "millennium", "timestamp", "0101-06-15 (BC) 12:00:00", "1001-01-01 (BC) 00:00:00", "0001-01-01 (BC) 00:00:00"},
	{"UTC", "century", "date", "2026-03-04", "2000-01-01 00:00:00", ""},
	// An era of a TIMESTAMPTZ starts with the year 1, and the one before it never.
	{"UTC", "era", "timestamptz", "2026-03-04 05:06:07+00", "0001-01-01 00:00:00+00", "0001-01-01 (BC) 00:00:00+00"},
	{"UTC", "era", "timestamptz", "0044-03-15 (BC) 06:00:00+00", "-infinity", "0001-01-01 00:00:00+00"},
}

// diffCase is a call of date_diff with two times of one type.
type diffCase struct {
	zone, unit string
	typ        string
	from, to   string
	want       int64
	// duckdb is the number that DuckDB 2.0.1 gives, where that is another one.
	duckdb string
}

// diffCases are the counts of D-054 that DuckDB does not give, and some beside
// them that it gives too.
var diffCases = []diffCase{
	// One hour starts between the two hours from 01:00.
	{"America/New_York", "hour", "timestamptz", "2026-11-01 05:30:00+00", "2026-11-01 06:30:00+00", 1, "0"},
	{"America/New_York", "hour", "timestamptz", "2026-11-01 04:30:00+00", "2026-11-01 05:30:00+00", 1, "2"},
	{"America/New_York", "hour", "timestamptz", "2026-11-01 04:00:00+00", "2026-11-02 05:00:00+00", 25, ""},
	{"America/New_York", "minute", "timestamptz", "2026-11-01 05:30:00+00", "2026-11-01 06:30:00+00", 60, ""},
	{"Atlantic/Azores", "hour", "timestamptz", "2026-10-25 00:30:00+00", "2026-10-25 01:30:00+00", 1, "0"},
	{"Atlantic/Azores", "day", "timestamptz", "2026-10-25 00:30:00+00", "2026-10-25 01:30:00+00", 0, ""},
	{"Atlantic/Azores", "day", "timestamptz", "2026-10-24 23:30:00+00", "2026-10-25 00:30:00+00", 1, ""},
	// The day that starts at 01:00 has 23 hours, and the next one starts after it.
	{"Africa/Cairo", "day", "timestamptz", "2026-04-24 12:00:00+00", "2026-04-25 12:00:00+00", 1, "0"},
	{"Africa/Cairo", "day", "timestamptz", "2026-04-23 12:00:00+00", "2026-04-25 12:00:00+00", 2, ""},
	{"Africa/Cairo", "week", "timestamptz", "2026-04-24 12:00:00+00", "2026-05-01 12:00:00+00", 1, "0"},
	// The clocks never show 2011-12-30.
	{"Pacific/Apia", "day", "timestamptz", "2011-12-30 09:00:00+00", "2011-12-30 11:00:00+00", 1, ""},
	{"Pacific/Apia", "day", "timestamptz", "2011-12-28 12:00:00+00", "2012-01-02 12:00:00+00", 5, ""},
	// An hour starts at each change by half an hour, and two of the hours of a year
	// are half as long, so the year has one more.
	{"Australia/Lord_Howe", "hour", "timestamptz", "2026-04-04 14:45:00+00", "2026-04-04 15:15:00+00", 1, "0"},
	{"Australia/Lord_Howe", "hour", "timestamptz", "2026-01-01 00:00:00+00", "2027-01-01 00:00:00+00", 8761, "8760"},
	// The clocks go back into the day before.
	{"America/Goose_Bay", "day", "timestamptz", "2006-10-29 03:00:30+00", "2006-10-29 03:30:00+00", -1, ""},
	{"Asia/Tokyo", "hour", "timestamptz", "1887-12-31 14:30:00+00", "1887-12-31 15:30:00+00", 2, "1"},
	// Before the year 1.
	{"UTC", "decade", "timestamptz", "0044-03-15 (BC) 06:00:00+00", "0005-06-01 00:00:00+00", 5, "3"},
	{"UTC", "decade", "date", "0044-03-15 (BC)", "0005-06-01", 5, "4"},
	{"UTC", "century", "date", "0102-06-15 (BC)", "0100-01-01", 3, "2"},
	{"UTC", "quarter", "timestamp", "0002-02-01 (BC) 00:00:00", "0001-01-01 00:00:00", 8, "7"},
	{"UTC", "millennium", "date", "0001-01-01 (BC)", "2026-03-04", 2, ""},
	{"UTC", "era", "timestamptz", "0044-03-15 (BC) 06:00:00+00", "2026-03-04 05:06:07+00", 1, ""},
	{"UTC", "yearweek", "timestamptz", "2026-12-27 12:00:00+00", "2026-12-28 12:00:00+00", 1, ""},
	{"UTC", "week", "timestamptz", "2026-12-27 12:00:00+00", "2026-12-28 12:00:00+00", 0, ""},
}

// timeOf reads a text as a time of a type, in a zone.
func timeOf(t *testing.T, typ, text string, zone *value.Zone) (value.Value, value.Type) {
	t.Helper()
	to := map[string]value.Type{"timestamptz": value.TimestampTZType, "timestamp": value.TimestampType, "date": value.DateType}[typ]
	v, err := value.Cast(value.Varchar(text), value.VarcharType, to, zone)
	if err != nil {
		t.Fatalf("%s as a %s: %v", text, to, err)
	}
	return v, to
}

func zoneOf(t *testing.T, name string) *value.Zone {
	t.Helper()
	loc, ok := Zone(name)
	if !ok {
		t.Fatalf("no zone %s", name)
	}
	return &value.Zone{Loc: loc}
}

// date_trunc gives the first instant of the unit (D-054).
func TestDateTrunc_FirstInstant(t *testing.T) {
	for _, c := range startCases {
		zone := zoneOf(t, c.zone)
		of, typ := timeOf(t, c.typ, c.of, zone)
		f, _ := Builtins().Lookup("date_trunc")
		impl, err := f.Bind(operands(value.VarcharType, typ))
		if err != nil {
			t.Fatal(err)
		}
		got, err := impl.Scalar(inZone{Values{value.Varchar(c.unit), of}, zone})
		if err != nil {
			t.Errorf("%s: date_trunc('%s', %s): %v", c.zone, c.unit, c.of, err)
			continue
		}
		want, _ := value.Cast(value.Varchar(c.want), value.VarcharType, impl.Result, zone)
		if textIn(nil, got) != textIn(nil, want) {
			t.Errorf("%s: date_trunc('%s', %s) = %s, want %s", c.zone, c.unit, c.of, textIn(nil, got), textIn(nil, want))
		}
	}
}

// date_diff counts the starts of date_trunc (D-054).
func TestDateDiff_CountsTheStarts(t *testing.T) {
	for _, c := range diffCases {
		zone := zoneOf(t, c.zone)
		from, typ := timeOf(t, c.typ, c.from, zone)
		to, _ := timeOf(t, c.typ, c.to, zone)
		f, _ := Builtins().Lookup("date_diff")
		impl, err := f.Bind(operands(value.VarcharType, typ, typ))
		if err != nil {
			t.Fatal(err)
		}
		for _, turn := range [...]struct {
			from, to value.Value
			want     int64
		}{{from, to, c.want}, {to, from, -c.want}} {
			got, err := impl.Scalar(inZone{Values{value.Varchar(c.unit), turn.from, turn.to}, zone})
			if err != nil || got.Int64() != turn.want {
				t.Errorf("%s: date_diff('%s', %s, %s) = %d (%v), want %d", c.zone, c.unit, textIn(nil, turn.from), textIn(nil, turn.to), got.Int64(), err, turn.want)
			}
		}
	}
}
