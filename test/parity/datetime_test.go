//go:build parity

package parity

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/test/clocks"
	"github.com/akira-toriyama/quern/test/oracle"
)

// dateTimeZones are the zones of TestDateTime. The clocks of the last four change
// in ways that the first three do not: at midnight, by half an hour, and by a
// whole day.
var dateTimeZones = []string{
	"UTC", "Asia/Tokyo", "America/New_York",
	"America/Sao_Paulo", "Africa/Cairo", "Australia/Lord_Howe", "Pacific/Apia",
}

// dateTimeUnits are the units that date_part has for a date and for a TIMESTAMP.
var dateTimeUnits = strings.Fields(`year quarter month week day hour minute second millisecond microsecond dow isodow doy
	isoyear yearweek decade century millennium era epoch julian timezone timezone_hour timezone_minute`)

// moments returns instants, as texts that every cast reads: the edges of the
// calendar, times around each change of the clocks in the zone that DuckDB has
// too, and random ones.
func moments(t *testing.T, db *oracle.DuckDB, zone string) []string {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	const layout = "2006-01-02 15:04:05.999999+00"
	out := []string{
		"infinity", "-infinity",
		"4713-11-24 (BC) 12:00:00+00", "1001-01-01 (BC) 00:00:00+00", "0101-06-15 (BC) 12:00:00+00", "0044-03-15 (BC) 06:00:00+00",
		"0010-12-31 (BC) 23:59:59+00", "0001-01-01 (BC) 00:00:00+00", "0001-12-31 (BC) 23:59:59.999999+00",
		"0001-01-01 00:00:00+00", "0009-12-31 23:00:00+00", "0099-12-31 23:59:59+00", "0100-01-01 12:00:00+00", "0101-01-01 12:00:00+00",
		"0999-12-31 12:00:00+00", "1000-07-01 12:00:00+00", "1582-10-10 00:00:00+00", "1900-12-31 12:00:00+00", "1901-01-01 12:00:00+00",
		"1969-12-31 23:59:59.9995+00", "1970-01-01 00:00:00+00", "2000-12-31 12:00:00+00", "2001-01-01 12:00:00+00", "2024-02-29 12:00:00+00",
		"2026-01-01 12:00:00+00", "2027-01-03 12:00:00+00", "9999-12-31 23:59:59.999999+00", "10000-01-01 12:00:00+00", "123456-07-08 09:10:11.12+00",
	}
	random := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- the same times in every run
	between := func(from, to int64) time.Time { return time.UnixMicro(from + random.Int64N(to-from)).UTC() }
	day := func(year int) int64 { return time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro() }
	for range 150 {
		out = append(out, between(day(1), day(1800)).Format(layout), between(day(1800), day(1970)).Format(layout), between(day(1970), day(2050)).Format(layout))
	}
	var changes []time.Time
	for at := time.Date(1850, 1, 1, 0, 0, 0, 0, loc); at.Year() < 2020; {
		_, next := at.ZoneBounds()
		if next.IsZero() {
			break
		}
		if next.Year() < 1970 || next.Year() > 2005 || next.Year()%7 == 0 {
			changes = append(changes, next)
		}
		at = next
	}
	for _, next := range sharedChanges(t, db, zone, changes) {
		for _, off := range [...]time.Duration{-25 * time.Hour, -time.Hour, -30 * time.Minute, -time.Microsecond, 0, 29 * time.Minute, 59 * time.Minute, 61 * time.Minute, 26 * time.Hour} {
			out = append(out, next.Add(off).UTC().Format(layout))
		}
	}
	return out
}

// sharedChanges returns the changes of the clocks in the zone at which DuckDB has
// the offsets that Go has, just before and at the change. The time zone database
// of Go comes from the machine, or else from Go itself, and that of DuckDB from
// its build, so the two can be of different versions. The tzdata 2026d of macOS
// and the database of Go 1.27.5 end the summer time of America/Sao_Paulo a day
// earlier in 1965 and an hour earlier in 1966 than DuckDB 2.0.1 does (measured
// on 2026-12-27). A calculation near such a change would compare the two
// databases, and not quern with DuckDB.
func sharedChanges(t *testing.T, db *oracle.DuckDB, zone string, changes []time.Time) []time.Time {
	t.Helper()
	if len(changes) == 0 { // DuckDB finds no columns in []
		return nil
	}
	const layout = "2006-01-02 15:04:05.999999+00"
	rows := make([]string, len(changes))
	for i, next := range changes {
		// The first character keeps the columns texts in DuckDB, which reads a time
		// after a minus as a time before the year 1.
		rows[i] = fmt.Sprintf(`{"b":"x%s","a":"x%s"}`, next.Add(-time.Microsecond).UTC().Format(layout), next.UTC().Format(layout))
	}
	q := oracle.Query{
		JSON: "[" + strings.Join(rows, ",\n") + "]",
		SQL:  "select date_part('timezone', substr(b, 2)::timestamptz) as ob, date_part('timezone', substr(a, 2)::timestamptz) as oa from stdin",
		Zone: zone,
	}
	duck, err := db.Run(t.Context(), q)
	if err != nil || duck.Err != "" {
		t.Fatalf("DuckDB: %v %s", err, duck.Err)
	}
	if len(duck.Rows) != len(changes) {
		t.Fatalf("DuckDB gives %d rows, want %d", len(duck.Rows), len(changes))
	}
	var out []time.Time
	for i, next := range changes {
		_, before := next.Add(-time.Microsecond).Zone()
		_, after := next.Zone()
		if string(duck.Rows[i][0]) == strconv.Itoa(before) && string(duck.Rows[i][1]) == strconv.Itoa(after) {
			out = append(out, next)
		} else {
			t.Logf("%s: DuckDB has the offsets %s and %s around %s, and Go %d and %d", zone, duck.Rows[i][0], duck.Rows[i][1], next.UTC().Format(layout), before, after)
		}
	}
	// Two versions of the database differ in a few changes only. If DuckDB and Go
	// differ in most changes of the zone, the comparison above is broken, and the
	// times around every change would be left out without a word.
	if 2*len(out) < len(changes) {
		t.Fatalf("%s: DuckDB has other offsets than Go around %d of the %d changes of the clocks", zone, len(changes)-len(out), len(changes))
	}
	return out
}

var timesOfDay = []string{"00:00:00", "00:00:00.0005", "00:00:59.999999", "01:02:03.123456", "11:59:59.5", "12:00:00", "23:59:59.999499", "23:59:59.9995", "23:59:59.999999", "24:00:00"}

// comparer runs expressions in quern and in DuckDB, in one time zone.
type comparer struct {
	db   *oracle.DuckDB
	zone string
}

// ownStarts is the listed difference by which quern gives the start of a unit and
// counts the starts in its own way.
const ownStarts = "D-054"

// rule holds a call of date_trunc or of date_diff, or a cast of a DATE or a
// TIMESTAMP to a TIMESTAMPTZ, to ownStarts: date_trunc gives the first instant of
// the unit, date_diff counts those, and a date or a time without an offset is the
// first instant at which the clocks show it or a later time, so a date is the
// first instant of its day. DuckDB is no reference for that, so the package
// clocks is: in every row whose times are finite, quern gives what the rule says,
// and where it does, the call may differ from DuckDB.
type rule struct {
	// unit is the unit, as the package clocks names it.
	unit string
	// naive: the times are a DATE or a TIMESTAMP, which no zone reads.
	naive bool
	// times are the expressions that give the times of the call in microseconds:
	// one for date_trunc, and two for date_diff.
	times []int
	// start is the expression that gives the result of date_trunc in microseconds.
	// It may differ from DuckDB as the call does.
	start int
	// cast: the call is the instant, in microseconds, of the date or the time
	// that times has in microseconds as if it were in UTC, a value of the type
	// from. start is the call itself.
	cast bool
	from string
}

// call names the call of the expression expr, which has the rule, in the log.
func (r rule) call(expr string) string {
	if r.cast {
		return "a " + r.from + " as a TIMESTAMPTZ"
	}
	return expr[:strings.Index(expr, ",")] + ")"
}

// ruledUnits are the units of ownStarts, as the package clocks names them. Four of
// them are a day to date_trunc and to date_diff.
var ruledUnits = map[string]string{
	"minute": "minute", "hour": "hour", "day": "day", "dow": "day", "isodow": "day", "doy": "day", "julian": "day", "week": "week",
	"yearweek": "yearweek", "isoyear": "isoyear", "month": "month", "quarter": "quarter", "year": "year", "decade": "decade",
	"century": "century", "millennium": "millennium", "era": "era",
}

// ruleOf returns the unit of ownStarts for a call with a unit and times of a
// type. Without a zone, the rule gives what DuckDB gives, but for the units that
// DuckDB cuts towards the year 1 before it: date_diff also counts the quarters so.
func ruleOf(unit string, naive, diff bool) (string, bool) {
	switch {
	case !naive:
		name, ok := ruledUnits[unit]
		return name, ok
	case unit == "decade", unit == "century", unit == "millennium", unit == "quarter" && diff:
		return unit, true
	}
	return "", false
}

// compare runs each expression as a text for every row, which is an object of
// JSON. It returns how many texts it compared. An error in one row stops them all.
func (c comparer) compare(t *testing.T, rows, exprs []string) int {
	t.Helper()
	return c.compareRuled(t, rows, exprs, nil)
}

// compareRuled is compare, in which the expression i has the rule rules[i].
func (c comparer) compareRuled(t *testing.T, rows, exprs []string, rules map[int]rule) int {
	t.Helper()
	cols := make([]string, len(exprs))
	for i, e := range exprs {
		cols[i] = fmt.Sprintf("(%s)::varchar as c%d", e, i)
	}
	q := oracle.Query{JSON: "[" + strings.Join(rows, ",\n") + "]", SQL: "select " + strings.Join(cols, ", ") + " from stdin", Zone: c.zone}
	duck, err := c.db.Run(t.Context(), q)
	if err != nil || duck.Err != "" {
		t.Fatalf("DuckDB: %v %s", err, duck.Err)
	}
	loc, ok := fn.Zone(c.zone)
	if !ok {
		t.Fatalf("quern has no time zone %s", c.zone)
	}
	result, err := quern.Run(strings.NewReader(q.JSON), q.SQL, quern.Options{Zone: loc})
	if err != nil {
		t.Fatalf("quern: %v", err)
	}
	out, err := result.Render(quern.Format{JSON: true})
	if err != nil {
		t.Fatal(err)
	}
	var text bytes.Buffer
	if err := out.Write(&text); err != nil {
		t.Fatal(err)
	}
	var got []map[string]*string
	if err := json.Unmarshal(text.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(rows) || len(duck.Rows) != len(rows) {
		t.Fatalf("quern gives %d rows and DuckDB %d, want %d", len(got), len(duck.Rows), len(rows))
	}

	// owner has the call that an expression may differ with: itself, or the call
	// whose start it gives.
	owner := map[int]int{}
	for i, r := range rules {
		owner[i] = i
		if len(r.times) == 1 {
			owner[r.start] = i
		}
	}
	wrong, listed := make([]int, len(exprs)), map[string]int{}
	fail := func(j int, format string, args ...any) {
		t.Helper()
		// The first few of each expression say enough.
		if wrong[j]++; wrong[j] <= 3 {
			t.Errorf(format, args...)
		}
	}
	known := map[int]map[[5]int]int64{}
	for i, row := range duck.Rows {
		cell := func(j int) *string { return got[i][fmt.Sprintf("c%d", j)] }
		// follows has the calls of the row in which quern gives what the rule says.
		follows := map[int]bool{}
		for j, r := range rules {
			in := loc
			if r.naive {
				in = time.UTC
			}
			times := make([]int64, len(r.times))
			finite := true
			for k, e := range r.times {
				n, err := strconv.ParseInt(shown(cell(e)), 10, 64)
				times[k], finite = n, finite && err == nil
			}
			if !finite {
				continue
			}
			if known[j] == nil {
				known[j] = map[[5]int]int64{}
			}
			if problem := r.broken(shown(cell(j)), shown(cell(r.start)), times, in, known[j]); problem != "" {
				fail(j, "%s of %s: quern %s, which %s (%s)", exprs[j], rows[i], shown(cell(j)), problem, ownStarts)
				continue
			}
			follows[j] = true
		}
		for j, cell := range row {
			var want *string
			if err := json.Unmarshal(cell, &want); err != nil {
				t.Fatalf("%s: %v", cell, err)
			}
			if have := got[i][fmt.Sprintf("c%d", j)]; shown(have) != shown(want) {
				if k, ok := owner[j]; ok && follows[k] {
					listed[rules[k].call(exprs[k])]++
					continue
				}
				fail(j, "%s of %s: quern %s, DuckDB %s", exprs[j], rows[i], shown(have), shown(want))
			}
		}
	}
	if len(listed) > 0 {
		var calls []string
		for call, n := range listed {
			calls = append(calls, fmt.Sprintf("%s %d", call, n))
		}
		slices.Sort(calls)
		t.Logf("%s: texts that differ from DuckDB, where quern gives the first instant of the unit, or of a date or a time without an offset, or counts those (%s): %s", c.zone, ownStarts, strings.Join(calls, ", "))
	}
	return len(rows) * len(exprs)
}

// broken says how a result of quern breaks the rule, and "" if it does not. The
// result is the text of the call, and for date_trunc also the start in
// microseconds. known has the start of each unit that the rows before had.
func (r rule) broken(result, micros string, times []int64, loc *time.Location, known map[[5]int]int64) string {
	if r.cast {
		if want := strconv.FormatInt(clocks.FirstShown(times[0], loc), 10); result != want {
			return "is not the first instant at which the clocks show it, " + want
		}
		return ""
	}
	if len(times) == 2 {
		if want := strconv.FormatInt(clocks.Diff(r.unit, times[0], times[1], loc), 10); result != want {
			return "is not the " + want + " starts between the two"
		}
		return ""
	}
	in := clocks.Unit(r.unit, times[0], loc)
	if r.unit == "era" && in == clocks.Unit("era", -1<<62, loc) {
		// The era before the year 1 has no first instant.
		if result != "-infinity" {
			return "is not -infinity"
		}
		return ""
	}
	start, err := strconv.ParseInt(micros, 10, 64)
	switch other, ok := known[in]; {
	case err != nil:
		return "is no instant"
	case start > times[0]:
		return "is after the time"
	case clocks.Unit(r.unit, start, loc) != in:
		return "is in another " + r.unit
	case clocks.Unit(r.unit, start-1, loc) == in:
		return "is not the first instant of the " + r.unit
	case ok && other != start:
		return "is not the start that another time of the " + r.unit + " has"
	}
	known[in] = start
	return ""
}

func shown(s *string) string {
	if s == nil {
		return "NULL"
	}
	return *s
}

// TestDateTime calculates with every unit and every type of time, in quern and in
// DuckDB, and compares the results as texts.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestDateTime(t *testing.T) {
	db := oracle.Open(t)
	// The first character keeps the columns texts in both.
	const at, local, day = "substr(t, 2)::timestamptz", "substr(t, 2)::timestamp", "substr(t, 2)::date"
	ran := 0
	t.Run("time", func(t *testing.T) {
		var rows, exprs []string
		for i, a := range timesOfDay {
			for _, b := range timesOfDay {
				rows = append(rows, fmt.Sprintf(`{"t":%q,"u":%q}`, a, b))
			}
			rows = append(rows, fmt.Sprintf(`{"t":%q,"u":%q}`, a, timesOfDay[(i+1)%len(timesOfDay)]))
		}
		for _, unit := range [...]string{"hour", "minute", "second", "millisecond", "microsecond", "epoch"} {
			exprs = append(exprs, "date_part('"+unit+"', t::time)", unit+"(t::time)", "date_diff('"+unit+"', t::time, u::time)")
		}
		for _, f := range [...]string{"nanosecond", "epoch_ms", "epoch_us", "epoch_ns", "timezone", "timezone_hour", "timezone_minute"} {
			exprs = append(exprs, f+"(t::time)")
		}
		ran += comparer{db, "Asia/Tokyo"}.compare(t, rows, exprs)
	})
	// A unit or a format of a column, which nothing reads for some times.
	t.Run("column", func(t *testing.T) {
		var rows, exprs []string
		for _, c := range [...][3]string{
			{"day", "2026-01-02", "2026-02-03"}, {"month", "infinity", "2026-02-03"}, {"month", "2026-02-03", "-infinity"}, {"epoch", "2026-01-02", "2025-01-02"},
		} {
			rows = append(rows, fmt.Sprintf(`{"unit":%q,"t":"-%s","u":"-%s"}`, c[0], c[1], c[2]))
		}
		for _, x := range [...]string{at, local, day} {
			exprs = append(exprs, "date_trunc(unit, "+x+")", "date_part(unit, "+x+")", "date_diff(unit, "+x+", "+strings.NewReplacer("(t", "(u").Replace(x)+")")
		}
		exprs = append(exprs, "strftime("+at+", unit)")
		ran += comparer{db, "Asia/Tokyo"}.compare(t, rows, exprs)
		exprs = []string{"date_trunc(unit, " + at + ")", "strftime(" + at + ", unit)"}
		for _, x := range [...]string{at, local, day} {
			exprs = append(exprs, "date_part(unit, "+x+")", "date_diff(unit, "+x+", "+x+")")
		}
		ran += comparer{db, "Asia/Tokyo"}.compare(t, []string{`{"unit":"%Q","t":"-infinity"}`, `{"unit":"%Q","t":"--infinity"}`}, exprs)
	})
	for _, zone := range dateTimeZones {
		c := comparer{db, zone}
		times := moments(t, db, zone)
		var rows, pairs []string
		random := rand.New(rand.NewPCG(3, 4)) // #nosec G404 -- the same pairs in every run
		for i, text := range times {
			rows = append(rows, fmt.Sprintf(`{"t":%q}`, "-"+text))
			for _, other := range [...]string{times[(i+1)%len(times)], times[random.IntN(len(times))]} {
				pairs = append(pairs, fmt.Sprintf(`{"t":%q,"u":%q}`, "-"+text, "-"+other))
			}
		}

		// The times in microseconds, for the rules.
		exprs := []string{"epoch_us(" + at + ")", "epoch_us(" + local + ")", "epoch_us(" + day + ")"}
		micros := map[string]int{at: 0, local: 1, day: 2}
		rules := map[int]rule{}
		for _, unit := range dateTimeUnits {
			for _, x := range [...]string{at, local, day} {
				zone := strings.HasPrefix(unit, "timezone")
				if !zone || x != day {
					exprs = append(exprs, fmt.Sprintf("date_part('%s', %s)", unit, x))
				}
				if !zone && (unit != "era" || x == at) {
					exprs = append(exprs, fmt.Sprintf("date_trunc('%s', %s)", unit, x))
					if name, ok := ruleOf(unit, x != at, false); ok {
						rules[len(exprs)-1] = rule{unit: name, naive: x != at, times: []int{micros[x]}, start: len(exprs)}
						exprs = append(exprs, fmt.Sprintf("epoch_us(date_trunc('%s', %s))", unit, x))
					}
				}
			}
		}
		for _, x := range [...]string{at, local, day} {
			for _, f := range [...]string{"dayname", "monthname", "last_day", "nanosecond", "epoch_ms", "epoch_us"} {
				exprs = append(exprs, fmt.Sprintf("%s(%s)", f, x))
			}
			exprs = append(exprs,
				fmt.Sprintf("strftime(%s, '%%a %%A %%b %%B %%h %%d %%-d %%m %%-m %%y %%-y %%Y %%G %%j %%-j %%U %%W %%V %%u %%w %%%%')", x),
				fmt.Sprintf("strftime(%s, '%%H %%-H %%I %%-I %%M %%-M %%S %%-S %%p %%f %%g %%n %%z [%%Z] %%c %%x %%X %%T')", x))
			if x != at {
				// Of a TIMESTAMPTZ, quern stops at this order (D-053).
				exprs = append(exprs, fmt.Sprintf("strftime('%%c.%%f %%z [%%Z]', %s)", x))
			}
		}
		t.Run(zone+"/one", func(t *testing.T) { ran += c.compareRuled(t, rows, exprs, rules) })

		// The two times in microseconds, for the rules: as they are, and as the
		// TIMESTAMPTZ that date_diff makes of each beside a TIMESTAMPTZ.
		second := strings.NewReplacer("(t", "(u")
		exprs, micros, rules = nil, map[string]int{}, map[int]rule{}
		for _, x := range [...]string{at, local, day} {
			for _, e := range [...]string{x, second.Replace(x), "(" + x + ")::timestamptz", "(" + second.Replace(x) + ")::timestamptz"} {
				micros[e] = len(exprs)
				exprs = append(exprs, "epoch_us("+e+")")
			}
		}
		// A date or a time as a TIMESTAMPTZ is the first instant at which the clocks
		// show it or a later time.
		for _, x := range [...]string{day, second.Replace(day), local, second.Replace(local)} {
			cast, from := micros["("+x+")::timestamptz"], "DATE"
			if strings.HasSuffix(x, "::timestamp") {
				from = "TIMESTAMP"
			}
			rules[cast] = rule{times: []int{micros[x]}, start: cast, cast: true, from: from}
		}
		diff := func(unit, from, to string) {
			exprs = append(exprs, fmt.Sprintf("date_diff('%s', %s, %s)", unit, from, to))
			naive := from != at && to != second.Replace(at)
			if name, ok := ruleOf(unit, naive, true); ok {
				if !naive {
					from, to = "("+from+")::timestamptz", "("+to+")::timestamptz"
				}
				rules[len(exprs)-1] = rule{unit: name, naive: naive, times: []int{micros[from], micros[to]}}
			}
		}
		for _, unit := range dateTimeUnits {
			for _, x := range [...]string{at, local, day} {
				if strings.HasPrefix(unit, "timezone") || unit == "era" && x != at {
					continue
				}
				diff(unit, x, second.Replace(x))
			}
		}
		diff("hour", day, second.Replace(at))
		diff("day", local, second.Replace(at))
		diff("day", local, second.Replace(day))
		t.Run(zone+"/two", func(t *testing.T) { ran += c.compareRuled(t, pairs, exprs, rules) })
	}
	t.Logf("parity: ran %d calculations with times", ran)
}
