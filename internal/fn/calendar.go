package fn

import (
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file takes dates and times apart, cuts them to a unit and counts the units
// between two, as DuckDB 2.0.1 does. DuckDB has the rules twice, and the two are
// not the same. A DATE, a TIME and a TIMESTAMP follow date_part.cpp, date_trunc.cpp
// and date_diff.cpp in its extension/core_functions/scalar/date/. A TIMESTAMPTZ
// follows icu-datepart.cpp, icu-datetrunc.cpp and icu-datesub.cpp in its
// extension/icu/, which calculate in the time zone of the query, and count the
// years before 1 as 1 BC, 2 BC and so on, where the others have 0 and -1.
// calendar_duckdb_test.go holds this file to DuckDB.

const (
	microsPerMilli  = 1_000
	microsPerMinute = 60 * microsPerSecond
	microsPerHour   = 60 * microsPerMinute
	microsPerDay    = 24 * microsPerHour
	secondsPerDay   = 24 * 60 * 60

	// dateInfinity is what DuckDB keeps infinity as in a DATE.
	dateInfinity = math.MaxInt32
	// julianEpoch is the Julian day of 1970-01-01.
	julianEpoch = 2440588
)

// unit is a part of a date or a time, as the first argument of date_trunc,
// date_part and date_diff names it.
type unit uint8

const (
	unitYear unit = iota
	unitQuarter
	unitMonth
	unitWeek
	unitDay
	unitHour
	unitMinute
	unitSecond
	unitMillisecond
	unitMicrosecond
	unitDayOfWeek
	unitISODayOfWeek
	unitDayOfYear
	unitISOYear
	unitYearWeek
	unitDecade
	unitCentury
	unitMillennium
	unitEra
	unitEpoch
	unitJulian
	unitTimeZone
	unitTimeZoneHour
	unitTimeZoneMinute
)

// unitWords has the names of each unit, the usual one first
// (TryGetDatePartSpecifier in src/common/enums/date_part_specifier.cpp).
var unitWords = [...]string{
	unitYear:           "year years yr yrs y",
	unitQuarter:        "quarter quarters",
	unitMonth:          "month months mon mons",
	unitWeek:           "week weeks w weekofyear",
	unitDay:            "day days d dayofmonth",
	unitHour:           "hour hours hr hrs h",
	unitMinute:         "minute minutes min mins m",
	unitSecond:         "second seconds sec secs s",
	unitMillisecond:    "millisecond milliseconds ms msec msecs msecond mseconds",
	unitMicrosecond:    "microsecond microseconds us usec usecs usecond useconds",
	unitDayOfWeek:      "dayofweek dow weekday",
	unitISODayOfWeek:   "isodow",
	unitDayOfYear:      "dayofyear doy",
	unitISOYear:        "isoyear",
	unitYearWeek:       "yearweek",
	unitDecade:         "decade decades dec decs",
	unitCentury:        "century centuries cent c",
	unitMillennium:     "millennium millenniums millennia millenium mil mils", //nolint:misspell // DuckDB takes this spelling too
	unitEra:            "era",
	unitEpoch:          "epoch",
	unitJulian:         "julian jd",
	unitTimeZone:       "timezone",
	unitTimeZoneHour:   "timezone_hour",
	unitTimeZoneMinute: "timezone_minute",
}

var units = func() map[string]unit {
	named := map[string]unit{}
	for u, words := range unitWords {
		for word := range strings.FieldsSeq(words) {
			named[word] = unit(u) // #nosec G115 -- an index of unitWords
		}
	}
	return named
}()

// foreignUnits are names that other dialects have for a unit, and DuckDB does not.
var foreignUnits = map[string]string{
	"yyyy": "year", "yy": "year", "q": "quarter", "qq": "quarter", "qtr": "quarter", "mm": "month", "mth": "month",
	"wk": "week", "ww": "week", "isoweek": "week", "iso_week": "week", "iso_year": "isoyear", "dd": "day",
	"dw": "dayofweek", "dayofweekiso": "isodow", "day_of_week": "dayofweek", "day_of_year": "dayofyear", "dy": "dayofyear",
	"hh": "hour", "hour24": "hour", "mi": "minute", "n": "minute", "ss": "second", "epoch_second": "epoch",
}

func (u unit) String() string {
	name, _, _ := strings.Cut(unitWords[u], " ")
	return name
}

// parseUnit returns the unit called name, without regard to case.
func parseUnit(name string) (unit, bool) {
	u, ok := units[strings.ToLower(name)]
	return u, ok
}

// usualUnits names the units that a query is likely to mean, for the errors.
const usualUnits = "'year', 'quarter', 'month', 'week', 'day', 'hour', 'minute' and 'second'"

// noUnit is the error for a text that names no unit.
func noUnit(name string) error {
	word := strings.ToLower(strings.TrimSpace(name))
	if _, ok := units[word]; !ok {
		word = foreignUnits[word]
	}
	if word != "" {
		return diag.Errorf(diag.SQLSyntax, "there is no unit of time %s: write %s", quoted(name), quoted(word))
	}
	return diag.Errorf(diag.SQLSyntax, "there is no unit of time %s: the usual ones are %s", quoted(name), usualUnits)
}

// isPartOf reports whether date_part has the unit for a kind of value.
func (u unit) isPartOf(kind value.Kind) bool {
	switch u {
	case unitTimeZone, unitTimeZoneHour, unitTimeZoneMinute:
		return kind != value.KindDate
	}
	return kind != value.KindTime || u.length() != 0
}

// fraction reports whether the unit is a DOUBLE and not a whole number.
func (u unit) fraction() bool { return u == unitEpoch || u == unitJulian }

// finite reports whether a date or a time is not infinity or -infinity. A part of
// those is NULL, and so is their distance.
func finite(v value.Value) bool {
	switch v.Kind() {
	case value.KindDate:
		return v.Int64() != dateInfinity && v.Int64() != -dateInfinity
	case value.KindTimestamp, value.KindTimestampTZ:
		return v.Int64() != timestampInfinity && v.Int64() != -timestampInfinity
	}
	return true
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

// civil is a finite date or time as a calendar and a clock show it.
type civil struct {
	// days is the count from 1970-01-01, and clock the microseconds from midnight.
	days, clock int64
	// offset is that of the time zone, in microseconds. zoned says that the value
	// is a TIMESTAMPTZ, which alone has one.
	offset int64
	zoned  bool
}

// civilOf returns v as the clocks in the zone show it, if it is a TIMESTAMPTZ. No
// other type depends on the zone.
func civilOf(v value.Value, zone *value.Zone) (civil, error) {
	n := v.Int64()
	switch v.Kind() {
	case value.KindDate:
		return civil{days: n}, nil
	case value.KindTime:
		return civil{clock: n}, nil
	case value.KindTimestampTZ:
		local, err := value.Cast(v, value.TimestampTZType, value.TimestampType, zone)
		if err != nil {
			return civil{}, err
		}
		c := wall(local.Int64())
		c.offset, c.zoned = local.Int64()-n, true
		return c, nil
	}
	return wall(n), nil
}

// wall takes a TIMESTAMP apart.
func wall(micros int64) civil {
	days := floorDiv(micros, microsPerDay)
	return civil{days: days, clock: micros - days*microsPerDay}
}

func (c civil) date() time.Time { return time.Unix(c.days*secondsPerDay, 0).UTC() }

// dayOf returns the count of days of a date, whose month can be past December.
func dayOf(year int, month time.Month, day int) int64 {
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Unix() / secondsPerDay
}

// monday returns the last Monday up to the day.
func (c civil) monday() int64 { return c.days - (int64(c.date().Weekday())+6)%7 }

// isoYearStart returns the Monday that the ISO year of the day starts with.
func (c civil) isoYearStart() int64 {
	_, week := c.date().ISOWeek()
	return c.monday() - int64(week-1)*7
}

// yearOfEra returns the year as DuckDB counts it for the type: before the year 1,
// a TIMESTAMPTZ has the year of the era, which is 1 for 1 BC.
func (c civil) yearOfEra() int {
	if y := c.date().Year(); y > 0 || !c.zoned {
		return y
	}
	return 1 - c.date().Year()
}

// part returns a unit that is a whole number.
func (c civil) part(u unit) int64 {
	date := c.date()
	switch u {
	case unitYear:
		return int64(c.yearOfEra())
	case unitDecade:
		return int64(c.yearOfEra() / 10)
	case unitCentury:
		return ageOf(date.Year(), 100)
	case unitMillennium:
		return ageOf(date.Year(), 1000)
	case unitEra:
		if date.Year() > 0 {
			return 1
		}
		return 0
	case unitQuarter:
		return int64(date.Month()-1)/3 + 1
	case unitMonth:
		return int64(date.Month())
	case unitWeek:
		_, week := date.ISOWeek()
		return int64(week)
	case unitISOYear:
		year, _ := date.ISOWeek()
		return int64(year)
	case unitYearWeek:
		year, week := date.ISOWeek()
		if year <= 0 {
			week = -week
		}
		return int64(year*100 + week)
	case unitDay:
		return int64(date.Day())
	case unitDayOfWeek:
		return int64(date.Weekday())
	case unitISODayOfWeek:
		return int64(date.Weekday()+6)%7 + 1
	case unitDayOfYear:
		return int64(date.YearDay())
	case unitHour:
		return c.clock / microsPerHour
	case unitMinute:
		return c.clock / microsPerMinute % 60
	case unitSecond:
		return c.clock / microsPerSecond % 60
	case unitMillisecond:
		return c.clock % microsPerMinute / microsPerMilli
	case unitMicrosecond:
		return c.clock % microsPerMinute
	case unitTimeZone:
		return c.offset / microsPerSecond
	case unitTimeZoneHour:
		return c.offset / microsPerHour
	}
	return c.offset % microsPerHour / microsPerMinute // unitTimeZoneMinute
}

// ageOf returns the century or the millennium of a year. There is none with the
// number 0.
func ageOf(year, length int) int64 {
	if year > 0 {
		return int64((year-1)/length + 1)
	}
	return int64(year/length - 1)
}

// julian returns the Julian day, with the time of day as its fraction.
func (c civil) julian() float64 {
	return float64(c.clock)/microsPerDay + float64(c.days+julianEpoch)
}

// epoch returns the seconds from 1970-01-01 00:00 UTC to v, or from midnight for a
// TIME.
func epoch(v value.Value) float64 {
	n := v.Int64()
	switch v.Kind() {
	case value.KindDate:
		return float64(n * secondsPerDay)
	case value.KindTimestampTZ:
		// In two steps, as in DuckDB: the sum can differ from n / 1e6 in its last bit.
		millis := floorDiv(n, microsPerMilli)
		return float64(millis)/1e3 + float64(n-millis*microsPerMilli)/1e6
	}
	return float64(n) / 1e6
}

// partOf returns a unit of a date or a time, and NULL for an infinity.
func partOf(v value.Value, u unit, zone *value.Zone) (value.Value, error) {
	switch {
	case !finite(v):
		return value.Null, nil
	case u == unitEpoch:
		return value.Double(epoch(v)), nil
	}
	c, err := civilOf(v, zone)
	if err != nil {
		return value.Null, err
	}
	if u == unitJulian {
		return value.Double(c.julian()), nil
	}
	return value.BigInt(c.part(u)), nil
}

// divides reports whether date_trunc and date_diff have the unit for a kind of
// value. A time zone is no unit of time, and only a TIMESTAMPTZ has an era there.
func (u unit) divides(kind value.Kind) bool {
	switch u {
	case unitTimeZone, unitTimeZoneHour, unitTimeZoneMinute:
		return false
	case unitEra:
		return kind == value.KindTimestampTZ
	}
	return kind != value.KindTime || u.length() != 0
}

// length returns the length of a unit that is the same everywhere, in
// microseconds, and 0 for a longer unit.
func (u unit) length() int64 {
	switch u {
	case unitHour:
		return microsPerHour
	case unitMinute:
		return microsPerMinute
	case unitSecond, unitEpoch:
		return microsPerSecond
	case unitMillisecond:
		return microsPerMilli
	case unitMicrosecond:
		return 1
	}
	return 0
}

// years returns the length in years of a unit of a year or longer.
func (u unit) years() int64 {
	switch u {
	case unitDecade:
		return 10
	case unitCentury:
		return 100
	case unitMillennium:
		return 1000
	}
	return 1
}

// startDay returns the day that the unit starts with in which c is, for the units
// of a day or longer. A decade, a century and a millennium start with a year that
// their length divides, also before the year 1: the year 0 is 1 BC, so the decade
// of 44 BC, the year -43, starts with 51 BC. DuckDB cuts the number of the year
// towards 0 there, which is after the time (D-054 in docs/duckdb-differences.md).
func (c civil) startDay(u unit) int64 {
	date := c.date()
	switch u {
	case unitYear, unitDecade, unitCentury, unitMillennium:
		return dayOf(int(floorDiv(int64(date.Year()), u.years())*u.years()), time.January, 1)
	case unitEra:
		// Of a time from the year 1 on. The era before it has no start.
		return dayOf(1, time.January, 1)
	case unitQuarter:
		return dayOf(date.Year(), (date.Month()-1)/3*3+1, 1)
	case unitMonth:
		return dayOf(date.Year(), date.Month(), 1)
	case unitWeek, unitYearWeek:
		return c.monday()
	case unitISOYear:
		return c.isoYearStart()
	}
	return c.days
}

// truncate returns the start of the unit that v is in: a TIMESTAMPTZ for one, and
// a TIMESTAMP for a DATE or a TIMESTAMP. An infinity stays what it is.
//
// The start of a unit of a TIMESTAMPTZ is its first instant, which is never after
// v, and every time of the unit has the same one (D-054 in
// docs/duckdb-differences.md). A day and a longer unit are a part of the calendar:
// they start at the first instant at which the clocks in the zone show a day of
// theirs. A minute and an hour are what the clocks show with one offset: where
// they go back and show an hour again, that is another hour.
func truncate(v value.Value, u unit, zone *value.Zone) (value.Value, error) {
	zoned := v.Kind() == value.KindTimestampTZ
	switch {
	case !finite(v) && v.Kind() != value.KindDate:
		return v, nil
	case v.Kind() == value.KindDate:
		switch days := v.Int64(); {
		case !finite(v):
			return value.Cast(v, value.DateType, value.TimestampType, nil)
		case u.length() == 0:
			return stampOf(civil{days: days}.startDay(u), 0)
		default:
			return stampOf(days, 0)
		}
	}
	n, length := v.Int64(), u.length()
	if length != 0 && (!zoned || length <= microsPerSecond) {
		// Every offset of a time zone is a whole number of seconds, and so is every
		// change of the clocks, so no zone changes where a second starts.
		start := floorDiv(n, length) * length
		if start > n {
			return value.Null, outOfRange()
		}
		if zoned {
			return value.TimestampTZ(start), nil
		}
		return value.Timestamp(start), nil
	}
	c, err := civilOf(v, zone)
	if err != nil {
		return value.Null, err
	}
	switch {
	case !zoned:
		return stampOf(c.startDay(u), 0)
	case length != 0:
		return clockStart(n, c, length, zone)
	case u == unitEra && c.date().Year() <= 0:
		return value.TimestampTZ(-timestampInfinity), nil
	}
	return firstShown(c.startDay(u), zone)
}

// clockStart returns the start of the minute or the hour, of the given length,
// in which v is, a TIMESTAMPTZ that the clocks show as c: the instant at which
// they show its first second with the offset of v, or the last change of the
// clocks before v, if that is later. So it starts at the change where the clocks
// skip its first second, and where they come back into it with another offset.
func clockStart(v int64, c civil, length int64, zone *value.Zone) (value.Value, error) {
	if v < -timestampInfinity+length {
		return value.Null, outOfRange()
	}
	start := v - c.clock%length
	if zone == nil || zone.Loc == nil {
		return value.TimestampTZ(start), nil
	}
	for at := time.UnixMicro(v).In(zone.Loc); ; {
		since, _ := at.ZoneBounds()
		if since.IsZero() || since.UnixMicro() <= start {
			return value.TimestampTZ(start), nil
		}
		// The name of the offset can change alone, which is no change of the clocks.
		at = since.Add(-time.Nanosecond)
		if _, before := at.Zone(); int64(before)*microsPerSecond != c.offset {
			return value.TimestampTZ(since.UnixMicro()), nil
		}
	}
}

// firstShown returns the first instant at which the clocks in the zone show the
// day or a later one: its midnight, the earlier one of two, or the change of the
// clocks that skips its midnight. The clocks show a time of the unit that starts
// with the day at some instant, as the caller knows.
func firstShown(day int64, zone *value.Zone) (value.Value, error) {
	midnight, err := stampOf(day, 0)
	if err != nil {
		return value.Null, err
	}
	local := midnight.Int64()
	if zone == nil || zone.Loc == nil {
		return value.TimestampTZ(local), nil
	}
	// No time zone is a day from UTC, so the clocks show an earlier day at every
	// instant before this one.
	for at := time.UnixMicro(max(local, -timestampInfinity+microsPerDay) - microsPerDay).In(zone.Loc); ; {
		_, seconds := at.Zone()
		offset := int64(seconds) * microsPerSecond
		if offset > 0 && local <= -timestampInfinity+offset || offset < 0 && local >= timestampInfinity+offset {
			return value.Null, outOfRange()
		}
		start := local - offset
		since, until := at.ZoneBounds()
		if !since.IsZero() {
			start = max(start, since.UnixMicro())
		}
		if until.IsZero() || start < until.UnixMicro() {
			return value.TimestampTZ(start), nil
		}
		at = until
	}
}

func outOfRange() error {
	return diag.Errorf(diag.Conversion, "the result is a time out of the range of a TIMESTAMP, which ends in the years 290309 BC and 294247")
}

// stampOf joins a day and a time of day to a TIMESTAMP.
func stampOf(days, clock int64) (value.Value, error) {
	if days < 0 {
		// The first day of the range is cut short, so its midnight is outside.
		days, clock = days+1, clock-microsPerDay
	}
	if limit := int64(math.MaxInt64 / microsPerDay); days < -limit || days > limit {
		return value.Null, outOfRange()
	}
	micros := days * microsPerDay
	if clock > 0 && micros >= math.MaxInt64-clock || clock < 0 && micros <= -math.MaxInt64-clock {
		return value.Null, outOfRange()
	}
	return value.Timestamp(micros + clock), nil
}

// instantOf returns the instant at which the clocks in the zone show a time of
// day: the later one of two, and the one after the gap if they skip it.
func instantOf(days, clock int64, zone *value.Zone) (value.Value, error) {
	local, err := stampOf(days, clock)
	if err != nil {
		return value.Null, err
	}
	return value.Cast(local, value.TimestampType, value.TimestampTZType, zone)
}

// distance returns how many times a unit starts between two dates, times or
// timestamps of one kind: the number of the unit that to is in, less that of the
// unit that from is in, where the units have the starts that truncate gives them
// (D-054 in docs/duckdb-differences.md). It is negative if to is before from, and
// NULL if one of the two is an infinity. It does not know a week by its Monday,
// as DuckDB does not: that is 7 days. Only a 'yearweek' of a TIMESTAMPTZ is one.
func distance(from, to value.Value, u unit, zone *value.Zone) (value.Value, error) {
	if !finite(from) || !finite(to) {
		return value.Null, nil
	}
	a, b := from.Int64(), to.Int64()
	kind := from.Kind()
	zoned := kind == value.KindTimestampTZ
	if kind == value.KindDate {
		if length := u.length(); length != 0 {
			// A unit below a second is counted from 1970, and the count of
			// microseconds has to fit 64 bits.
			const limit = math.MaxInt64 / microsPerDay
			if length < microsPerSecond && max(a, b, -a, -b) > limit || length == 1 && max(b-a, a-b) > limit {
				return value.Null, tooFar(u)
			}
			return value.BigInt((b - a) * (microsPerDay / length)), nil
		}
	}
	if length := u.length(); length != 0 && (!zoned || length <= microsPerSecond) {
		if u == unitMicrosecond && (b-a > 0) != (b > a) && a != b {
			return value.Null, tooFar(u)
		}
		return value.BigInt(floorDiv(b, length) - floorDiv(a, length)), nil
	}
	start, err := civilOf(from, zone)
	if err != nil {
		return value.Null, err
	}
	end, err := civilOf(to, zone)
	if err != nil {
		return value.Null, err
	}
	var seen *turns
	if zoned && zone != nil && zone.Loc != nil {
		seen = turnsOf(zone.Loc)
	}
	days := func() int64 { return seen.shown(end.days, b) - seen.shown(start.days, a) }
	switch u {
	case unitMinute, unitHour:
		n := seen.clockUnits(b, end.offset, u.length()) - seen.clockUnits(a, start.offset, u.length())
		// DuckDB counts the hours in 32 bits.
		if u == unitHour && (n > math.MaxInt32 || n < math.MinInt32) {
			return value.Null, tooFar(u)
		}
		return value.BigInt(n), nil
	case unitYearWeek:
		if zoned {
			return value.BigInt((end.monday() - start.monday()) / 7), nil
		}
		return value.BigInt(days() / 7), nil
	case unitWeek:
		return value.BigInt(days() / 7), nil
	case unitQuarter:
		return value.BigInt(floorDiv(end.months(), 3) - floorDiv(start.months(), 3)), nil
	case unitMonth:
		return value.BigInt(end.months() - start.months()), nil
	case unitYear, unitDecade, unitCentury, unitMillennium:
		// By the years that truncate cuts to, and not by the numbers that date_part
		// gives: 2000 and 2001 are in the same century here.
		return value.BigInt(floorDiv(int64(end.date().Year()), u.years()) - floorDiv(int64(start.date().Year()), u.years())), nil
	case unitISOYear, unitEra:
		return value.BigInt(end.part(u) - start.part(u)), nil
	}
	return value.BigInt(days()), nil
}

func tooFar(u unit) error {
	return diag.Errorf(diag.Conversion, "the two times are too far apart to count the %ss between them", u)
}

// months counts the months from the year 0.
func (c civil) months() int64 {
	date := c.date()
	return int64(date.Year())*12 + int64(date.Month()) - 1
}

// turns are the changes of the clocks of one zone that a count of minutes, hours
// or days cannot do without. Most changes are not among them: the clocks go
// forward or back by whole hours at a full hour, and skip no day. The lists grow
// as far as a query asks, and a zone that never changes its clocks has none.
type turns struct {
	loc *time.Location
	mu  sync.Mutex
	// seen is the instant up to which the changes are in the lists, and quiet
	// counts the last changes after the year 2100 that are in none.
	seen  int64
	quiet int
	// odd holds, for the minute and for the hour, the changes at which one starts
	// that the full minutes or hours of the clocks do not count, or that they
	// count twice. more is the sum of what to add for the changes up to each.
	odd, more [2][]int64
	// skipped holds the days that the clocks never show, as where a zone moves
	// over the date line.
	skipped []int64
}

// ruled is 2100-01-01 00:00 UTC. No time zone database lists a change of the
// clocks after 2037 one by one: from there on, a rule gives the same two for
// every year.
const ruled = 4102444800 * microsPerSecond

var knownTurns sync.Map // *time.Location → *turns

func turnsOf(loc *time.Location) *turns {
	if t, ok := knownTurns.Load(loc); ok {
		return t.(*turns)
	}
	t, _ := knownTurns.LoadOrStore(loc, &turns{loc: loc, seen: -timestampInfinity})
	return t.(*turns)
}

// through reads the changes of the clocks up to the instant at.
func (t *turns) through(at int64) {
	for t.seen < at {
		now := time.UnixMicro(t.seen).In(t.loc)
		_, next := now.ZoneBounds()
		if next.IsZero() {
			t.seen = math.MaxInt64
			return
		}
		_, before := now.Zone()
		_, after := next.Zone()
		t.seen = next.UnixMicro()
		switch {
		case t.note(t.seen, int64(before)*microsPerSecond, int64(after)*microsPerSecond):
			t.quiet = 0
		case t.seen > ruled:
			// The rule gives these changes to every later year too.
			if t.quiet++; t.quiet == 4 {
				t.seen = math.MaxInt64
			}
		}
	}
}

// note puts a change of the clocks at an instant, from one offset to another,
// into the lists where it belongs, and reports whether it is in one.
func (t *turns) note(at, before, after int64) bool {
	noted := false
	if before == after {
		return false
	}
	for i, length := range [...]int64{microsPerMinute, microsPerHour} {
		// A minute and an hour start at every change. The count of the full ones
		// goes up by one there if the change is at a full one before and after it.
		was := floorDiv(at-1+floorMod(before, length), length)
		is := floorDiv(at+floorMod(after, length), length)
		if add := 1 - (is - was); add != 0 {
			sum := add
			if n := len(t.more[i]); n > 0 {
				sum += t.more[i][n-1]
			}
			t.odd[i], t.more[i], noted = append(t.odd[i], at), append(t.more[i], sum), true
		}
	}
	// The clocks show no time from at+before up to at+after.
	for day := -floorDiv(-(at + before), microsPerDay); (day+1)*microsPerDay <= at+after; day++ {
		t.skipped, noted = append(t.skipped, day), true
	}
	return noted
}

// clockUnits returns the number of the minute or the hour, of the given length,
// in which the instant at is, where the clocks have the offset: one more than
// the number of the unit before it.
func (t *turns) clockUnits(at, offset, length int64) int64 {
	whole := floorDiv(at, length)
	n := whole + (at-whole*length+floorMod(offset, length))/length
	if t == nil {
		return n
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.through(at)
	i := 0
	if length == microsPerHour {
		i = 1
	}
	if k := sort.Search(len(t.odd[i]), func(k int) bool { return t.odd[i][k] > at }); k > 0 {
		n += t.more[i][k-1]
	}
	return n
}

// shown returns the number of the day among the days that the clocks show, for
// the instant at, at which they show it.
func (t *turns) shown(day, at int64) int64 {
	if t == nil {
		return day
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.through(at)
	return day - int64(sort.Search(len(t.skipped), func(k int) bool { return t.skipped[k] > day }))
}

func floorMod(a, b int64) int64 { return a - floorDiv(a, b)*b }

// lastDay returns the last day of the month that v is in.
func lastDay(v value.Value, zone *value.Zone) (value.Value, error) {
	if !finite(v) {
		return value.Null, nil
	}
	c, err := civilOf(v, zone)
	if err != nil {
		return value.Null, err
	}
	date := c.date()
	last := dayOf(date.Year(), date.Month()+1, 1) - 1
	if c.zoned {
		// DuckDB rounds the midnight of that day to a day, towards 1970. Before 1970,
		// that is the next day if the clocks skip the midnight.
		midnight, err := instantOf(last, 0, zone)
		if err != nil {
			return value.Null, err
		}
		if c, err = civilOf(midnight, zone); err != nil {
			return value.Null, err
		}
		last = (c.days*microsPerDay + c.clock) / microsPerDay
	}
	if last >= dateInfinity {
		return value.Null, diag.Errorf(diag.Conversion, "the last day of that month is past the last DATE, which is in the year 5881580")
	}
	return value.Date(int32(last)), nil // #nosec G115 -- last is in the range
}
