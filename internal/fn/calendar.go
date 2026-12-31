package fn

import (
	"math"
	"strings"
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
// of a day or longer.
func (c civil) startDay(u unit) int64 {
	date := c.date()
	switch u {
	case unitYear, unitDecade, unitCentury, unitMillennium:
		// This cuts the year of the era, so for a TIMESTAMPTZ before the year 1 the
		// start comes after the time.
		year := c.yearOfEra() / int(u.years()) * int(u.years())
		if c.zoned && date.Year() <= 0 {
			year = 1 - year
		}
		return dayOf(year, time.January, 1)
	case unitEra:
		if date.Year() > 0 {
			return dayOf(0, time.January, 1)
		}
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
		// Every offset of a time zone is a whole number of seconds, so no zone
		// changes where a second starts.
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
	if u == unitMinute {
		// The offset stays, so that a minute of an hour that the clocks show twice
		// stays in the same one of the two.
		return value.TimestampTZ(c.days*microsPerDay + c.clock/microsPerMinute*microsPerMinute - c.offset), nil
	}
	if u == unitHour {
		// The offset does not stay: a time in the first of two such hours is cut to
		// the start of the second.
		return instantOf(c.days, c.clock/microsPerHour*microsPerHour, zone)
	}
	if !zoned {
		return stampOf(c.startDay(u), 0)
	}
	first := unitYear
	switch u {
	case unitQuarter:
		first = unitMonth
	case unitDecade, unitCentury, unitMillennium, unitEra:
	default:
		return instantOf(c.startDay(u), 0, zone)
	}
	// DuckDB cuts these in two steps, and goes on with the time of day that the
	// first one gives: 01:00 where the clocks skip midnight.
	start, err := instantOf(c.startDay(first), 0, zone)
	if err != nil {
		return value.Null, err
	}
	if c, err = civilOf(start, zone); err != nil {
		return value.Null, err
	}
	return instantOf(c.startDay(u), c.clock, zone)
}

// hourNotAfter returns start, the start of the hour that truncate gives for v, a
// TIMESTAMPTZ, or the start of the hour that v is in if start is after v (D-054 in
// docs/duckdb-differences.md). Where the clocks go back, they show the start of an
// hour twice, and DuckDB gives the later instant, which is after a time in the
// first of the two hours. That hour starts where the clocks show its start with
// the offset of v. Where they skip the start, DuckDB reads it with the offset from
// before the change, which can be after v too: the hour then starts at the change.
func hourNotAfter(start, v value.Value, zone *value.Zone) (value.Value, error) {
	if !finite(v) || start.Int64() <= v.Int64() || zone == nil || zone.Loc == nil {
		return start, nil
	}
	c, err := civilOf(v, zone)
	if err != nil {
		return value.Null, err
	}
	at := c.days*microsPerDay + c.clock/microsPerHour*microsPerHour - c.offset
	if since, _ := time.UnixMicro(v.Int64()).In(zone.Loc).ZoneBounds(); !since.IsZero() {
		at = max(at, since.UnixMicro())
	}
	return value.TimestampTZ(at), nil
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
// timestamps of one kind. It is negative if to is before from, and NULL if one of
// the two is an infinity. It does not know a week by its Monday: that is 7 days.
func distance(from, to value.Value, u unit, zone *value.Zone) (value.Value, error) {
	if !finite(from) || !finite(to) {
		return value.Null, nil
	}
	a, b := from.Int64(), to.Int64()
	kind := from.Kind()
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
	if length := u.length(); length != 0 && (kind != value.KindTimestampTZ || length <= microsPerSecond) {
		if u == unitMicrosecond && (b-a > 0) != (b > a) && a != b {
			return value.Null, tooFar(u)
		}
		return value.BigInt(floorDiv(b, length) - floorDiv(a, length)), nil
	}
	if kind == value.KindTimestampTZ {
		return zonedDistance(from, to, u, zone)
	}
	start, err := civilOf(from, nil)
	if err != nil {
		return value.Null, err
	}
	end, err := civilOf(to, nil)
	if err != nil {
		return value.Null, err
	}
	switch u {
	case unitWeek, unitYearWeek:
		return value.BigInt((end.days - start.days) / 7), nil
	case unitQuarter:
		return value.BigInt(end.months()/3 - start.months()/3), nil
	case unitMonth:
		return value.BigInt(end.months() - start.months()), nil
	case unitYear, unitDecade, unitISOYear:
		return value.BigInt(end.part(u) - start.part(u)), nil
	case unitCentury, unitMillennium:
		// Not by the numbers that date_part gives: 2000 and 2001 are in the same
		// one here.
		return value.BigInt(end.part(unitYear)/u.years() - start.part(unitYear)/u.years()), nil
	}
	return value.BigInt(end.days - start.days), nil
}

func tooFar(u unit) error {
	return diag.Errorf(diag.Conversion, "the two times are too far apart to count the %ss between them", u)
}

// months counts the months from the year 0.
func (c civil) months() int64 {
	date := c.date()
	return int64(date.Year())*12 + int64(date.Month()) - 1
}

// zonedDistance is distance for two TIMESTAMPTZ and a unit of a minute or longer.
// DuckDB cuts both to the unit. It then counts how many units it can add to the
// first without passing the second, where a day later is the same time of day: so
// it counts one less from a day whose midnight the clocks skip.
func zonedDistance(from, to value.Value, u unit, zone *value.Zone) (value.Value, error) {
	if u == unitEra {
		start, err := civilOf(from, zone)
		if err != nil {
			return value.Null, err
		}
		end, err := civilOf(to, zone)
		if err != nil {
			return value.Null, err
		}
		return value.BigInt(end.part(u) - start.part(u)), nil
	}
	cut := u
	if u == unitWeek {
		cut = unitDay
	}
	var at [2]civil
	var err error
	for i, v := range [...]*value.Value{&from, &to} {
		if *v, err = truncate(*v, cut, zone); err != nil {
			return value.Null, err
		}
		if at[i], err = civilOf(*v, zone); err != nil {
			return value.Null, err
		}
	}
	start, end := at[0], at[1]
	// Both are whole seconds now, and a difference of seconds cannot overflow.
	seconds := to.Int64()/microsPerSecond - from.Int64()/microsPerSecond
	var n, size int64
	add := func(n int64) (value.Value, error) { return addMonths(start, n, zone) }
	switch u {
	case unitMinute:
		return value.BigInt(seconds / 60), nil
	case unitHour:
		if n = seconds / 3600; n > math.MaxInt32 || n < math.MinInt32 {
			return value.Null, tooFar(u)
		}
		return value.BigInt(n), nil
	case unitMonth, unitQuarter:
		n, size = end.months()-start.months(), 1
		if u == unitQuarter {
			size = 3
		}
	case unitYear, unitDecade, unitCentury, unitMillennium:
		n = int64(end.date().Year() - start.date().Year())
		size = u.years()
		add = func(n int64) (value.Value, error) { return addMonths(start, n*12, zone) }
	case unitISOYear:
		n, size = end.part(u)-start.part(u), 1
		add = func(n int64) (value.Value, error) {
			// The week 1 is the one with January 4.
			week1 := civil{days: dayOf(int(start.part(u)+n), time.January, 4)}
			return instantOf(week1.monday(), start.clock, zone)
		}
	case unitWeek, unitYearWeek:
		n, size = (end.days-start.days)/7, 1
		add = func(n int64) (value.Value, error) { return addDays(from, start, n*7, zone) }
	default:
		n, size = end.days-start.days, 1
		add = func(n int64) (value.Value, error) { return addDays(from, start, n, zone) }
	}
	step := int64(1)
	if to.Int64() < from.Int64() {
		step = -1
	}
	passes := func(n int64) (bool, error) {
		reached, err := add(n)
		return err == nil && (reached.Int64()-to.Int64())*step > 0, err
	}
	// The dates alone can be wrong by one or two: a zone that moves over the date
	// line has a day twice, or not at all.
	for {
		past, err := passes(n)
		if err != nil {
			return value.Null, err
		}
		if !past {
			break
		}
		n -= step
	}
	for {
		past, err := passes(n + step)
		if err != nil || past {
			break // the next one can be out of the range, which is past to as well
		}
		n += step
	}
	return value.BigInt(n / size), nil
}

// addMonths returns the first day of a month n months after that of c, at the same
// time of day.
func addMonths(c civil, n int64, zone *value.Zone) (value.Value, error) {
	months := c.months() + n
	year := floorDiv(months, 12)
	return instantOf(dayOf(int(year), time.Month(months-year*12+1), 1), c.clock, zone)
}

// addDays returns the instant n days after t, at which the clocks show the same
// time as at t, which is c. FieldCalendar::AddChecked in DuckDB's
// extension/icu/datetime/calendar.cpp corrects for a change of the offset between
// the two, and gives up where the clocks skip that time.
func addDays(t value.Value, c civil, n int64, zone *value.Zone) (value.Value, error) {
	later := value.TimestampTZ(t.Int64() + n*microsPerDay)
	then, err := civilOf(later, zone)
	if err != nil || then.clock == c.clock || then.offset == c.offset {
		return later, err
	}
	shift := (c.offset - then.offset) % microsPerDay
	if shift == 0 {
		return later, nil
	}
	shifted := value.TimestampTZ(later.Int64() + shift)
	if then, err = civilOf(shifted, zone); err != nil || then.clock != c.clock && shift < 0 {
		return later, err
	}
	return shifted, nil
}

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
