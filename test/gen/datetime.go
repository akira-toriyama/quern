package gen

import (
	"math"
	"slices"
	"strconv"
	"strings"
)

// This file makes the functions of dates and times: date_trunc, date_diff,
// date_part, a part such as year, strftime, epoch, to_timestamp and last_day.
// test/parity compares what they compute with DuckDB for many times in seven
// zones. Here they meet the columns, the NULLs, the aliases and the clauses of a
// query.

// timeUnit is a unit of date_part, date_trunc and date_diff.
type timeUnit struct {
	// words are its spellings in DuckDB 2.0.1, the name first.
	words []string
	// clock says that a TIME has it, and noDate that a DATE has it not.
	clock, noDate bool
	// whole says that date_trunc and date_diff take it, and onlyTZ that they take
	// it only of a TIMESTAMPTZ.
	whole, onlyTZ bool
	// double says that date_part gives a DOUBLE and not a BIGINT.
	double bool
	// values are some that date_part gives for the times of the input.
	values []string
}

var timeUnits = []timeUnit{
	{words: strings.Fields("year years yr yrs y"), whole: true, values: []string{"2026", "2024", "1999", "2027"}},
	{words: strings.Fields("quarter quarters"), whole: true, values: []string{"1", "4"}},
	{words: strings.Fields("month months mon mons"), whole: true, values: []string{"12", "2", "1", "7"}},
	{words: strings.Fields("week weeks w weekofyear"), whole: true, values: []string{"51", "9", "1", "53"}},
	{words: strings.Fields("day days d dayofmonth"), whole: true, values: []string{"16", "14", "29", "31", "1"}},
	{words: strings.Fields("hour hours hr hrs h"), clock: true, whole: true, values: []string{"0", "9", "17", "23"}},
	{words: strings.Fields("minute minutes min mins m"), clock: true, whole: true, values: []string{"0", "10", "59"}},
	{words: strings.Fields("second seconds sec secs s"), clock: true, whole: true, values: []string{"0", "59"}},
	{words: strings.Fields("millisecond milliseconds ms msec msecs"), clock: true, whole: true, values: []string{"0", "59000"}},
	{words: strings.Fields("microsecond microseconds us usec usecs"), clock: true, whole: true, values: []string{"0", "123456"}},
	{words: strings.Fields("dow dayofweek weekday"), whole: true, values: []string{"0", "3", "6"}},
	{words: strings.Fields("isodow"), whole: true, values: []string{"1", "3", "7"}},
	{words: strings.Fields("doy dayofyear"), whole: true, values: []string{"350", "60", "365"}},
	{words: strings.Fields("isoyear"), whole: true, values: []string{"2026", "2024"}},
	{words: strings.Fields("yearweek"), whole: true, values: []string{"202651", "202409"}},
	{words: strings.Fields("decade decades dec"), whole: true, values: []string{"202", "199"}},
	{words: strings.Fields("century centuries cent c"), whole: true, values: []string{"21", "20"}},
	{words: strings.Fields("millennium millennia mil"), whole: true, values: []string{"3", "2"}},
	{words: strings.Fields("era"), whole: true, onlyTZ: true, values: []string{"1"}},
	{words: strings.Fields("epoch"), clock: true, whole: true, double: true, values: []string{"1797379200", "0"}},
	{words: strings.Fields("julian jd"), whole: true, double: true, values: []string{"2461391"}},
	{words: strings.Fields("timezone"), clock: true, noDate: true, values: []string{"0", "32400"}},
	{words: strings.Fields("timezone_hour"), clock: true, noDate: true, values: []string{"0", "9", "-5"}},
	{words: strings.Fields("timezone_minute"), clock: true, noDate: true, values: []string{"0"}},
}

// unitNamed returns the unit with this name.
func unitNamed(name string) timeUnit {
	return timeUnits[slices.IndexFunc(timeUnits, func(u timeUnit) bool { return u.words[0] == name })]
}

// of says that date_part has the unit for a value of kind k. A column of nulls
// fits any unit.
func (u timeUnit) of(k kind) bool {
	switch k {
	case kTime:
		return u.clock
	case kDate:
		return !u.noDate
	}
	return true
}

// divides says that date_trunc and date_diff take the unit for a value of kind k.
// For a TIME, date_diff takes the units of the clock, and date_trunc none.
func (u timeUnit) divides(k kind) bool {
	return u.whole && u.of(k) && (!u.onlyTZ || k == kStampTZ)
}

// misspelled are names of units that DuckDB does not have, but for a space or a
// letter, or that other databases have.
var misspelled = []string{"yyyy", "mm", "dd", "mnth", "dayz", "minuts", " day", "day ", "", "hours2", "foo", "weekdays"}

// unit writes a unit that fits as a literal. It is mostly the name, and else
// another word for it, or in capitals.
func (g *maker) unit(fits func(timeUnit) bool) (timeUnit, *node) {
	u := oneOf(g.r, slices.DeleteFunc(slices.Clone(timeUnits), func(u timeUnit) bool { return !fits(u) }))
	word := u.words[0]
	if chance(g.r, 0.3) {
		word = oneOf(g.r, u.words)
	}
	switch g.r.IntN(10) {
	case 0:
		word = strings.ToUpper(word)
	case 1:
		word = strings.ToUpper(word[:1]) + word[1:]
	}
	return u, leaf(scalar(kText), literalText(word))
}

// typo is a unit that does not exist.
func (g *maker) typo() *node {
	return leaf(scalar(kText), literalText(oneOf(g.r, misspelled)))
}

// timeLiterals are literals of each kind that a cast reads in every zone.
var timeLiterals = map[kind][]string{
	kDate:    {"date '2026-12-16'", "'2024-02-29'::date", "cast('1999-12-31' as date)"},
	kStamp:   {"timestamp '2026-12-16 17:10:00'", "'2026-12-14T00:00:00'::timestamp", "cast('2024-02-29 23:59:59' as timestamp)"},
	kStampTZ: {"'2026-12-16T17:10:00Z'::timestamptz", "cast('2026-12-16 09:00:00+05:30' as timestamptz)", "'2026-07-01 00:00'::timestamptz"},
	kTime:    {"time '17:10'", "'09:30:00'::time", "cast('23:59:59.5' as time)"},
}

// diffTexts are the texts that date_diff brings to the type of its other time.
var diffTexts = map[kind][]string{
	kDate:    {"'2026-12-16'", "'2024-01-01'"},
	kStamp:   {"'2026-12-16 10:00:00'", "'2026-12-16'"},
	kStampTZ: {"'2026-12-16T10:00:00Z'", "'2026-12-16 10:00:00+05:30'", "'2026-12-16'"},
	kTime:    {"'10:00'", "'23:59:59'"},
}

// moment is a date or a time to give to a function: mostly a place of such a
// type, and else one that the query makes. clock admits a TIME, and null a place
// that is null in every row.
func (g *maker) moment(clock, null bool) (operand, bool) {
	kinds := []kind{kDate, kStamp, kStampTZ}
	if clock {
		kinds = append(kinds, kTime)
	}
	if null {
		kinds = append(kinds, kNull)
	}
	return choose(g, []rule[operand]{
		{1, 16, "place", func(g *maker) (operand, bool) { return g.ofKind(kinds...) }},
		{1, 3, "cast", func(g *maker) (operand, bool) {
			o, ok := g.ofKind(kDate, kStamp, kStampTZ)
			if !ok {
				return o, false
			}
			switch n := g.r.IntN(7); {
			case n == 0 && clock && o.kind() == kStamp:
				// A DATE has no time of day to cast.
				return g.cast(o, kTime, "time"), true
			case n < 3:
				return g.cast(o, kDate, "date"), true
			case n < 5:
				return g.cast(o, kStamp, "timestamp"), true
			}
			return g.cast(o, kStampTZ, "timestamptz"), true
		}},
		{1, 2, "try_cast of a text", func(g *maker) (operand, bool) {
			o, ok := g.ofKind(kText, kMixed)
			if !ok {
				return o, false
			}
			to := oneOf(g.r, slices.DeleteFunc(slices.Clone(timeTypes), func(t castType) bool { return !slices.Contains(kinds, t.kind) }))
			return tryCast(o, to), true
		}},
		{1, 2, "literal", func(g *maker) (operand, bool) {
			k := oneOf(g.r, kinds)
			if k == kNull {
				return operand{}, false
			}
			return operand{node: leaf(scalar(k), oneOf(g.r, timeLiterals[k]))}, true
		}},
		{1, 1, "a function", func(g *maker) (operand, bool) {
			if g.inTime {
				return operand{}, false
			}
			g.inTime = true
			defer func() { g.inTime = false }()
			o, ok := choose(g, []rule[operand]{
				{1, 3, "date_trunc", (*maker).dateTrunc},
				{1, 1, "last_day", func(g *maker) (operand, bool) { return g.part(partNamed("last_day")) }},
				{1, 1, "to_timestamp", (*maker).toTimestamp},
			})
			return o, ok && slices.Contains(kinds, o.kind())
		}},
	})
}

// nullable says that DuckDB gives the type "NULL" to o, which is null in every
// row: a column of nulls, a field of an object, or the word null (D-009), but not a
// field of a column of nulls.
func nullable(o operand) bool {
	return o.node.duck == "null" || len(o.node.kids) == 0 || o.node.kids[0].typ.kind != kNull
}

// nullInside says that n is null in every row because a part of it is: an element
// of a column of nulls, or a cast of one. DuckDB then gives NULL for a call of n
// before it reads the unit or the format, and quern gives NULL whatever type n
// has (D-010).
func nullInside(n *node) bool {
	return !n.all(func(n *node) bool { return n.typ.kind != kNull })
}

// ofTime is n, a call of a function of a time, with values that it may have. If
// null says that its time is null in every row, the call is NULL in quern, and
// DuckDB cannot choose among the forms of the function, or refuses a time that it
// has as a VARCHAR (D-010). The NULL has the type of n, which every form gives, so
// DuckDB gets a NULL of that type in its place. It has no values: a list after IN
// that mixes their types stops DuckDB.
func ofTime(n *node, values []value, null bool) operand {
	if !null {
		return operand{node: n, values: values}
	}
	return operand{node: n.inDuckDB("D-010", nullOf(n, nullTypes[n.typ.kind]))}
}

// nullTypes are the names in DuckDB of the types that a function of a time gives.
var nullTypes = map[kind]string{kInt: "bigint", kDouble: "double", kDate: "date", kStamp: "timestamp", kText: "varchar"}

// untyped is n, a call of a function of a time that is null in every row, whose
// forms give two types: date_trunc is a TIMESTAMPTZ of a TIMESTAMPTZ and a
// TIMESTAMP of any other. The call is a NULL of no type in quern, and DuckDB gets
// the word in its place (D-010).
func untyped(n *node) operand {
	n.typ = scalar(kNull)
	return operand{node: n.inDuckDB("D-010", nullOf(n, ""))}
}

// nullOf is the form for DuckDB of a NULL in the place of n, of the type with
// this name, or of none. Of an aggregate, it is one, without which a query that
// has no GROUP BY would have a row for each row of the input.
func nullOf(n *node, typ string) string {
	null := "null"
	if typ != "" {
		null = "cast(null as " + typ + ")"
	}
	if n.aggregated() {
		return "max(" + null + ")"
	}
	return null
}

// isNull reports that duck, the form of a node for DuckDB, is a NULL that nullOf
// writes outside an aggregate, or the word null of a place. DuckDB has both as a
// constant: it does not group by one beside GROUP BY ALL (measured with
// `select cast(null as bigint) as c from stdin group by all`, a row for each row).
func isNull(duck string) bool {
	return duck == "null" || strings.HasPrefix(duck, "cast(null as ") && strings.HasSuffix(duck, ")") && !strings.ContainsAny(duck[len("cast("):], "({")
}

func (g *maker) dateTrunc() (operand, bool) {
	o, ok := g.moment(false, true)
	if !ok {
		return o, false
	}
	k := o.kind()
	// DuckDB answers wrongly where it compares date_trunc of a DATE by a unit of
	// the clock, 'epoch' too: for date_trunc('hour', d) = timestamp '2026-12-16
	// 00:00:00', its plan is an empty result, also if d is 2026-12-16, and
	// date_trunc('epoch', d) < timestamp '2026-12-16 17:10' is false for that d.
	// quern finds the row.
	unit, u := g.unit(func(u timeUnit) bool { return u.divides(k) && (k != kDate || !u.clock) })
	t := scalar(kStamp)
	if k == kStampTZ {
		t = scalar(kStampTZ)
	}
	n := call(t, oneOf(g.r, []string{"date_trunc", "date_trunc", "date_trunc", "datetrunc"})+"({0}, {1})", u, o.node)
	// The times that the generator makes are in the years 1969 to 2038, and their
	// starts in 1900 or later, but for two: that of the era, in the year 1, and
	// that of the millennium of a time before 2000, in the year 1000. Those two are
	// before Asia/Tokyo and America/New_York had the clocks of today, from 1888 and
	// 1883 on. UTC always had them.
	n.old = unit.words[0] == "era" || unit.words[0] == "millennium"
	if unit.onlyTZ {
		// The era of a time after the year 1 starts with the year 1 (D-054), and in
		// DuckDB with the year before it. No time of the generator is before the year 1.
		n.inDuckDB("D-054", "(date_trunc({0}, {1}) + interval 1 year)")
	}
	if k == kNull {
		return untyped(n), true
	}
	return operand{node: n}, true
}

func (g *maker) datePart() (operand, bool) {
	o, ok := g.moment(true, true)
	if !ok {
		return o, false
	}
	k := o.kind()
	u, unit := g.unit(func(u timeUnit) bool { return u.of(k) })
	t := scalar(kInt)
	if u.double {
		t = scalar(kDouble)
	}
	n := call(t, oneOf(g.r, []string{"date_part", "date_part", "date_part", "datepart"})+"({0}, {1})", unit, o.node)
	return ofTime(n, numbers(u.values), k == kNull), true
}

// dateDiff counts from one time to another. Both are dates and times, or both are
// TIMEs, and one of them can be a text that date_diff brings to the type of the
// other. A column of nulls on one side is a time of the other type to DuckDB.
func (g *maker) dateDiff() (operand, bool) {
	a, ok := g.moment(true, true)
	if !ok {
		return a, false
	}
	k := a.kind()
	var b operand
	switch {
	case k == kNull && !nullable(a):
		return a, false
	case k == kNull && chance(g.r, 0.4):
		b, ok = g.ofKind(kNull)
		if !ok || !nullable(b) {
			return a, false
		}
	case k != kNull && chance(g.r, 0.2):
		b = operand{node: leaf(scalar(k), oneOf(g.r, diffTexts[k]))}
	default:
		b, ok = g.moment(k == kTime || k == kNull, false)
		if !ok || k != kNull && (k == kTime) != (b.kind() == kTime) {
			return a, false
		}
	}
	if chance(g.r, 0.5) {
		a, b = b, a
	}
	of := a.kind()
	for _, higher := range []kind{kTime, kDate, kStamp, kStampTZ} {
		if a.kind() == higher || b.kind() == higher {
			of = higher
		}
	}
	// Before the clocks of today, a place had the time of its sun. From there to a
	// time of the input, the clocks of Asia/Tokyo and America/New_York have changed
	// by minutes and seconds, and quern counts the hour and the minute that start
	// at such a change, which DuckDB does not (D-054). No form for DuckDB counts
	// them. A DATE and a TIMESTAMP are in no time zone.
	old := of == kStampTZ && (a.node.holdsOld() || b.node.holdsOld())
	_, u := g.unit(func(u timeUnit) bool {
		return u.divides(of) && (!old || u.words[0] != "hour" && u.words[0] != "minute")
	})
	n := call(scalar(kInt), oneOf(g.r, []string{"date_diff", "date_diff", "date_diff", "datediff"})+"({0}, {1}, {2})", u, a.node, b.node)
	return ofTime(n, numbers([]string{"0", "1", "2", "-1", "365", "1021"}), a.kind() == kNull && b.kind() == kNull), true
}

// timePart is a function of one time that is date_part with the unit in its name,
// or another such function.
type timePart struct {
	name string
	// unit is the unit that says which times have it.
	unit string
	kind kind
}

var timeParts = []timePart{
	{"year", "year", kInt}, {"quarter", "quarter", kInt}, {"month", "month", kInt}, {"day", "day", kInt},
	{"dayofmonth", "day", kInt}, {"hour", "hour", kInt}, {"minute", "minute", kInt}, {"second", "second", kInt},
	{"millisecond", "millisecond", kInt}, {"microsecond", "microsecond", kInt}, {"nanosecond", "microsecond", kInt},
	{"week", "week", kInt}, {"weekofyear", "week", kInt}, {"isoyear", "isoyear", kInt}, {"yearweek", "yearweek", kInt},
	{"dayofweek", "dow", kInt}, {"weekday", "dow", kInt}, {"isodow", "isodow", kInt}, {"dayofyear", "doy", kInt},
	{"decade", "decade", kInt}, {"century", "century", kInt}, {"millennium", "millennium", kInt}, {"era", "era", kInt},
	{"julian", "julian", kDouble}, {"timezone", "timezone", kInt}, {"timezone_hour", "timezone_hour", kInt},
	{"timezone_minute", "timezone_minute", kInt}, {"epoch", "epoch", kDouble}, {"epoch_ms", "epoch", kInt},
	{"epoch_us", "epoch", kInt}, {"epoch_ns", "epoch", kInt},
	// These have no unit of their own: a TIME has neither a day nor a month.
	{"last_day", "month", kDate}, {"dayname", "dow", kText}, {"monthname", "month", kText},
}

func partNamed(name string) timePart {
	return timeParts[slices.IndexFunc(timeParts, func(p timePart) bool { return p.name == name })]
}

// part calls a function of timeParts, or another one if p is unset.
func (g *maker) part(p timePart) (operand, bool) {
	o, ok := g.moment(true, true)
	if !ok {
		return o, false
	}
	k := o.kind()
	// A time that the query calculates can be outside the years of epoch_ns, as
	// date_trunc('millennium', date '1999-12-31') is.
	// epoch_ms of a NULL is a TIMESTAMP where DuckDB has the NULL as a "NULL", and
	// a BIGINT of any other (D-010). The form for DuckDB of a place in an empty
	// object is the word null (D-009), which would make it the first. So the
	// generator makes it of a column of the input alone: an alias, an element of
	// a lambda or a column of an unnest can be either NULL.
	column := o.node.place && !o.node.alias && len(o.node.kids) == 0 && o.node.duck == "" &&
		slices.ContainsFunc(g.cols, func(c column) bool { return c.name == o.node.reads && !c.made })
	fits := slices.DeleteFunc(slices.Clone(timeParts), func(p timePart) bool {
		return !unitNamed(p.unit).of(k) || p.name == "epoch_ns" && !o.node.place || p.name == "epoch_ms" && k == kNull && !column
	})
	if p.name == "" {
		p = oneOf(g.r, fits)
	} else if !slices.Contains(fits, p) {
		return o, false
	}
	var values []value
	if p.kind == kInt {
		values = numbers(unitNamed(p.unit).values)
	}
	t := scalar(p.kind)
	if p.name == "epoch_ms" && k == kNull {
		t = scalar(kStamp)
	}
	return ofTime(call(t, p.name+"({0})", o.node), values, k == kNull), true
}

// formats are those of strftime: the parts of a date first, then those of the
// clock, then both.
var formats = []string{
	"%Y-%m-%d", "%d/%m/%Y", "%A, %B %-d", "%a %b %d %y", "%j", "%G-W%V-%u", "week %U/%W, day %w", "%-m/%-d", "plain",
	"%H:%M:%S", "%I:%M %p", "%-H.%f", "%T",
	"%Y-%m-%d %H:%M:%S", "%Y-%m-%dT%H:%M:%S%z", "%c", "%x %X", "[%Z] %z", "100%% at %H", "%Y%m%d%H%M",
}

// wrongFormats are formats that DuckDB does not read.
var wrongFormats = []string{"%Q", "%K", "%Y-%m-%", "%", ""}

func (g *maker) strftime() (operand, bool) {
	o, ok := g.moment(false, true)
	if !ok || o.kind() == kNull && !nullable(o) {
		return o, false
	}
	format := leaf(scalar(kText), literalText(oneOf(g.r, formats)))
	// quern stops at a TIMESTAMPTZ after the format (D-053): timeMistake.
	if o.kind() != kStampTZ && chance(g.r, 0.3) {
		return operand{node: call(scalar(kText), "strftime({0}, {1})", format, o.node)}, true
	}
	return operand{node: call(scalar(kText), "strftime({0}, {1})", o.node, format)}, true
}

// seconds is a number to give to to_timestamp, and whether it is a time for every
// row.
func (g *maker) seconds() (*node, bool, bool) {
	o, ok := g.find(func(o operand) bool {
		return (o.kind() == kInt || o.kind() == kHuge || o.kind() == kDouble) && o.values != nil
	})
	if !ok || chance(g.r, 0.2) {
		return leaf(scalar(kDouble), oneOf(g.r, []string{"0", "1797379200", "-1.5", "1e9", "1797408600.123456", "86400"})), true, true
	}
	return o.node, !slices.ContainsFunc(o.values, func(v value) bool {
		n, err := strconv.ParseFloat(v.text, 64)
		return err == nil && math.Abs(n) >= 1e12
	}), true
}

// toTimestamp makes the time that is so many seconds after 1970. A number of 10^12
// or more is out of the range of a time, and the conversion fails for that row.
func (g *maker) toTimestamp() (operand, bool) {
	n, fits, ok := g.seconds()
	if !ok {
		return operand{}, false
	}
	t := call(scalar(kStampTZ), "to_timestamp({0})", n)
	if !fits {
		t.fails = "to_timestamp of a column"
	}
	return operand{node: t}, true
}

// timeFunction is a function of a time.
func (g *maker) timeFunction() (operand, bool) {
	return choose(g, []rule[operand]{
		{1, 4, "date_trunc", (*maker).dateTrunc},
		{1, 3, "date_diff", (*maker).dateDiff},
		{1, 3, "date_part", (*maker).datePart},
		{1, 6, "a part of a time", func(g *maker) (operand, bool) { return g.part(timePart{}) }},
		{1, 3, "strftime", (*maker).strftime},
		{1, 2, "to_timestamp", (*maker).toTimestamp},
	})
}

// numbers are the values of these numbers.
func numbers(texts []string) []value {
	var out []value
	for _, t := range texts {
		out = append(out, number(t))
	}
	return out
}

// timeMistake is a call of a function of a time that quern stops at before any
// row, the kind of quern's error, and the difference that lets DuckDB run it, or
// "" if DuckDB stops too.
func (g *maker) timeMistake() (*node, string, string, bool) {
	type mistake struct {
		node  *node
		err   string
		stops string
	}
	m, ok := choose(g, []rule[mistake]{
		{1, 3, "a text as a time", func(g *maker) (mistake, bool) {
			o, ok := g.find(func(o operand) bool { return (o.kind() == kText || o.kind() == kMixed) && !nullInside(o.node) })
			if !ok {
				return mistake{}, false
			}
			return mistake{call(scalar(kNull), oneOf(g.r, []string{
				"year({0})", "date_trunc('day', {0})", "date_part('month', {0})", "strftime({0}, '%Y')", "strftime('%Y', {0})",
				"last_day({0})", "epoch({0})", "date_diff('day', {0}, date '2026-12-16')", "to_timestamp({0})",
			}), o.node), "type-mismatch", ""}, true
		}},
		{1, 2, "a text in quotes as a time", func(g *maker) (mistake, bool) {
			return mistake{leaf(scalar(kNull), oneOf(g.r, []string{
				"year('2026-12-16')", "date_trunc('day', '2026-12-16 17:10:00')", "date_part('day', '2026-12-16')",
				"strftime('2026-12-16', '%Y')", "last_day('2026-12-16')", "epoch('2026-12-16T00:00:00Z')",
				"date_diff('day', '2026-12-16', '2026-12-18')",
			})), "type-mismatch", ""}, true
		}},
		{1, 3, "a part that a TIME has not", func(g *maker) (mistake, bool) {
			o, ok := g.moment(true, false)
			if !ok || o.kind() != kTime || nullInside(o.node) {
				return mistake{}, false
			}
			return mistake{call(scalar(kNull), oneOf(g.r, []string{
				"year({0})", "dayname({0})", "last_day({0})", "era({0})", "date_trunc('hour', {0})", "strftime({0}, '%H')",
				"date_part('day', {0})", "date_part('dow', {0})", "date_diff('day', {0}, date '2026-12-16')",
			}), o.node), "type-mismatch", ""}, true
		}},
		{1, 2, "a unit that date_trunc has not", func(g *maker) (mistake, bool) {
			o, ok := g.ofKind(kDate, kStamp)
			form := oneOf(g.r, []string{"date_trunc('era', {0})", "date_trunc('timezone', {0})", "date_trunc('timezone_hour', {0})"})
			return mistake{call(scalar(kNull), form, o.node), "type-mismatch", ""}, ok
		}},
		{1, 3, "a unit that does not exist", func(g *maker) (mistake, bool) {
			// Of a column of nulls, quern gives NULL before it reads the unit (D-010).
			o, ok := g.moment(true, false)
			if !ok || nullInside(o.node) {
				return mistake{}, false
			}
			form := "date_part({0}, {1})"
			if k := o.kind(); (k == kDate || k == kStamp) && chance(g.r, 0.5) {
				form = "date_trunc({0}, {1})"
			}
			return mistake{call(scalar(kNull), form, g.typo(), o.node), "sql-syntax", ""}, true
		}},
		{1, 3, "a format that does not exist", func(g *maker) (mistake, bool) {
			o, ok := g.moment(false, false)
			if !ok || nullInside(o.node) {
				return mistake{}, false
			}
			format := leaf(scalar(kText), literalText(oneOf(g.r, wrongFormats)))
			// DuckDB reads the format after a TIMESTAMPTZ for each row: rowMistake.
			if o.kind() == kStampTZ || chance(g.r, 0.3) {
				return mistake{call(scalar(kNull), "strftime({0}, {1})", format, o.node), "sql-syntax", ""}, true
			}
			return mistake{call(scalar(kNull), "strftime({0}, {1})", o.node, format), "sql-syntax", ""}, true
		}},
		{1, 2, "a format before a TIMESTAMPTZ", func(g *maker) (mistake, bool) {
			o, ok := g.ofKind(kStampTZ)
			if !ok || nullInside(o.node) {
				return mistake{}, false
			}
			format := leaf(scalar(kText), literalText(oneOf(g.r, formats)))
			return mistake{call(scalar(kNull), "strftime({0}, {1})", format, o.node), "sql-syntax", "D-053"}, true
		}},
		{1, 2, "the minute for the month in a format", func(g *maker) (mistake, bool) {
			o, ok := g.moment(false, false)
			if !ok || nullInside(o.node) {
				return mistake{}, false
			}
			format := leaf(scalar(kText), literalText(oneOf(g.r, []string{"%Y-%M", "%Y-%M-%d", "%d/%M/%y", "%H:%m %d.%m"})))
			return mistake{call(scalar(kNull), "strftime({0}, {1})", o.node, format), "sql-syntax", "D-034"}, true
		}},
	})
	return m.node, m.err, m.stops, ok
}

// rowMistake is a call of a function of a time that quern stops at, and DuckDB
// at the first row that it computes the call for, and the kind of quern's error:
// a unit that does not exist in date_diff, or in date_trunc of a TIMESTAMPTZ, a
// format that does not exist after a TIMESTAMPTZ, or the time zone of a DATE, at
// which quern stops before any row. So the query has to compute the call: it is an
// item, there is no WHERE, LIMIT or OFFSET, no unnest that can leave every row
// out, and its time is not null in a row. No conversion may fail before it
// (failing).
func (g *maker) rowMistake(q *query, failing bool) (*node, string, bool) {
	if q.where != nil || q.limit != "" || q.offset != "" || failing || len(q.from) > 0 || q.opensItems() || q.source != nil {
		return nil, "", false
	}
	o, ok := g.find(func(o operand) bool {
		return sameFamily(o.kind(), kDate) && o.values != nil && slices.ContainsFunc(o.values, func(v value) bool { return !v.isNull() })
	})
	if !ok {
		return nil, "", false
	}
	switch k := o.kind(); {
	case k == kDate && chance(g.r, 0.4):
		form := oneOf(g.r, []string{"timezone_hour({0})", "timezone({0})", "date_part('timezone_minute', {0})", "date_diff('timezone', {0}, {0})"})
		return call(scalar(kNull), form, o.node), "type-mismatch", true
	case k == kStampTZ && chance(g.r, 0.3):
		return call(scalar(kNull), "date_trunc({0}, {1})", g.typo(), o.node), "sql-syntax", true
	case k == kStampTZ && chance(g.r, 0.4):
		return call(scalar(kNull), "strftime({0}, {1})", o.node, leaf(scalar(kText), literalText(oneOf(g.r, wrongFormats)))), "sql-syntax", true
	}
	return call(scalar(kNull), "date_diff({0}, {1}, {1})", g.typo(), o.node), "sql-syntax", true
}
