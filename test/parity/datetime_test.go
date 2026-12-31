//go:build parity

package parity

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/fn"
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

var clocks = []string{"00:00:00", "00:00:00.0005", "00:00:59.999999", "01:02:03.123456", "11:59:59.5", "12:00:00", "23:59:59.999499", "23:59:59.9995", "23:59:59.999999", "24:00:00"}

// comparer runs expressions in quern and in DuckDB, in one time zone.
type comparer struct {
	db   *oracle.DuckDB
	zone string
}

// laterStart is the listed difference by which date_trunc of a TIMESTAMPTZ to the
// hour is never after the time, where DuckDB's start is.
const laterStart = "D-054"

// compare runs each expression as a text for every row, which is an object of
// JSON. It returns how many texts it compared. An error in one row stops them all.
func (c comparer) compare(t *testing.T, rows, exprs []string) int {
	t.Helper()
	return c.compareLater(t, rows, exprs, nil)
}

// compareLater is compare, in which the expression i of later may differ from
// DuckDB in a row where the expression later[i], which says whether DuckDB's start
// is after the time, is true in DuckDB and false in quern (laterStart). So may
// later[i] itself there.
func (c comparer) compareLater(t *testing.T, rows, exprs []string, later map[int]int) int {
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
	check := map[int]int{}
	for i, k := range later {
		check[i], check[k] = k, k
	}
	// startsAfter reports whether DuckDB's start in the row is after the time, and
	// quern's is not.
	startsAfter := func(row int, k int) bool {
		var duckSays *string
		if err := json.Unmarshal(duck.Rows[row][k], &duckSays); err != nil {
			t.Fatalf("%s: %v", duck.Rows[row][k], err)
		}
		return shown(duckSays) == "true" && shown(got[row][fmt.Sprintf("c%d", k)]) == "false"
	}
	wrong, listed := make([]int, len(exprs)), 0
	for i, row := range duck.Rows {
		for j, cell := range row {
			var want *string
			if err := json.Unmarshal(cell, &want); err != nil {
				t.Fatalf("%s: %v", cell, err)
			}
			if have := got[i][fmt.Sprintf("c%d", j)]; shown(have) != shown(want) {
				if k, ok := check[j]; ok && startsAfter(i, k) {
					listed++
					continue
				}
				// The first few of each expression say enough.
				if wrong[j]++; wrong[j] <= 3 {
					t.Errorf("%s of %s: quern %s, DuckDB %s", exprs[j], rows[i], shown(have), shown(want))
				}
			}
		}
	}
	if listed > 0 {
		t.Logf("%s: %d texts differ from DuckDB, whose start is after the time (%s)", c.zone, listed, laterStart)
	}
	return len(rows) * len(exprs)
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
		for i, a := range clocks {
			for _, b := range clocks {
				rows = append(rows, fmt.Sprintf(`{"t":%q,"u":%q}`, a, b))
			}
			rows = append(rows, fmt.Sprintf(`{"t":%q,"u":%q}`, a, clocks[(i+1)%len(clocks)]))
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

		var exprs []string
		later := map[int]int{}
		for _, unit := range dateTimeUnits {
			for _, x := range [...]string{at, local, day} {
				zone := strings.HasPrefix(unit, "timezone")
				if !zone || x != day {
					exprs = append(exprs, fmt.Sprintf("date_part('%s', %s)", unit, x))
				}
				if !zone && (unit != "era" || x == at) {
					exprs = append(exprs, fmt.Sprintf("date_trunc('%s', %s)", unit, x))
				}
				if unit == "hour" && x == at {
					later[len(exprs)-1] = len(exprs)
					exprs = append(exprs, fmt.Sprintf("date_trunc('%s', %s) > %s", unit, x, x))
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
		t.Run(zone+"/one", func(t *testing.T) { ran += c.compareLater(t, rows, exprs, later) })

		exprs = nil
		second := strings.NewReplacer("(t", "(u")
		for _, unit := range dateTimeUnits {
			for _, x := range [...]string{at, local, day} {
				if strings.HasPrefix(unit, "timezone") || unit == "era" && x != at {
					continue
				}
				exprs = append(exprs, fmt.Sprintf("date_diff('%s', %s, %s)", unit, x, second.Replace(x)))
			}
		}
		exprs = append(exprs, "date_diff('hour', "+day+", "+second.Replace(at)+")", "date_diff('day', "+local+", "+second.Replace(at)+")", "date_diff('day', "+local+", "+second.Replace(day)+")")
		t.Run(zone+"/two", func(t *testing.T) { ran += c.compare(t, pairs, exprs) })
	}
	t.Logf("parity: ran %d calculations with times", ran)
}
