package fn

import (
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file binds the functions that take a date or a time, and the first of them
// also the name of a unit. calendar.go calculates.

// unitFuncs take the name of a unit first.
var unitFuncs = []*Func{
	{
		Name:    "date_trunc",
		Usage:   "date_trunc(unit, time)",
		Summary: "the start of the 'year', 'quarter', 'month', 'week', 'day', 'hour' or 'minute' that a time is in; a week starts on Monday",
		Bind:    bindDateTrunc("date_trunc"),
	},
	{Name: "datetrunc", Bind: bindDateTrunc("datetrunc")},
	{
		Name:    "date_diff",
		Usage:   "date_diff(unit, since, until)",
		Summary: "how many times a unit starts after since, up to until, at the starts that date_trunc gives; a 'week' is 7 days",
		Bind:    bindDateDiff("date_diff"),
	},
	{Name: "datediff", Bind: bindDateDiff("datediff")},
	{
		Name:    "date_part",
		Usage:   "date_part(unit, time)",
		Summary: "one part of a time as a number, with the units of date_trunc and the names below other than nanosecond, dayname and monthname; timezone, timezone_hour and timezone_minute are the offset of the time zone",
		Bind:    bindDatePart("date_part"),
	},
	{Name: "datepart", Bind: bindDatePart("datepart")},
}

// partFuncs are the functions that are date_part with the unit in their name.
func partFuncs() []*Func {
	funcs := []*Func{
		{
			Name:    "year",
			Usage:   "year(time)",
			Summary: "the year. In the same way quarter, month, day, hour, minute, second, decade, century, millennium and era, and millisecond, microsecond and nanosecond, which include the seconds",
		},
		{
			Name:    "week",
			Usage:   "week(time)",
			Summary: "the week of ISO 8601, from 1 to 53; isoyear is the year that it belongs to, and yearweek has both in one number, as in 202601",
		},
		{
			Name:    "dayofweek",
			Usage:   "dayofweek(time)",
			Summary: "the day of the week, from 0 for Sunday; isodow is from 1 for Monday to 7, and dayname is a text such as Monday",
		},
		{
			Name:    "dayofyear",
			Usage:   "dayofyear(time)",
			Summary: "the day of the year, from 1; monthname is a text such as January, and julian is the Julian day",
		},
	}
	for _, name := range []string{
		"quarter", "month", "day", "dayofmonth", "hour", "minute", "second", "millisecond", "microsecond", "weekofyear", "isoyear", "yearweek",
		"weekday", "isodow", "decade", "century", "millennium", "era", "julian", "timezone_hour", "timezone_minute",
	} {
		funcs = append(funcs, &Func{Name: name})
	}
	for _, f := range funcs {
		u, _ := parseUnit(f.Name)
		result := value.BigIntType
		if u.fraction() {
			result = value.DoubleType
		}
		f.Bind = bindOfTime(f.Name, result, u, func(v value.Value, zone *value.Zone) (value.Value, error) {
			return partOf(v, u, zone)
		})
	}
	offset := bindOfTime("timezone", value.BigIntType, unitTimeZone, func(v value.Value, zone *value.Zone) (value.Value, error) {
		return partOf(v, unitTimeZone, zone)
	})
	name := func(of func(civil) string) func(value.Value, *value.Zone) (value.Value, error) {
		return func(v value.Value, zone *value.Zone) (value.Value, error) {
			if !finite(v) {
				return value.Null, nil
			}
			c, err := civilOf(v, zone)
			if err != nil {
				return value.Null, err
			}
			return value.Varchar(of(c)), nil
		}
	}
	return append(funcs,
		&Func{Name: "nanosecond", Bind: bindOfTime("nanosecond", value.BigIntType, unitMicrosecond, func(v value.Value, _ *value.Zone) (value.Value, error) {
			// Of a TIMESTAMPTZ, DuckDB has this one only in UTC. The seconds are others
			// where the offset of the zone has some, as before 1900.
			if v.Kind() == value.KindTimestampTZ {
				v = value.Timestamp(v.Int64())
			}
			micros, err := partOf(v, unitMicrosecond, nil)
			if err != nil || micros.IsNull() {
				return value.Null, err
			}
			return value.BigInt(micros.Int64() * 1000), nil
		})},
		&Func{Name: "timezone", Bind: func(args []Operand) (*Impl, error) {
			if len(args) == 2 {
				return nil, diag.Errorf(diag.UnsupportedSyntax, "quern cannot move a time to another time zone (timezone with two arguments) in this version: set the environment variable TZ for the whole query, or %s", diag.Elsewhere)
			}
			return offset(args)
		}},
		&Func{Name: "dayname", Bind: bindOfTime("dayname", value.VarcharType, unitDayOfWeek, name(func(c civil) string { return c.date().Weekday().String() }))},
		&Func{Name: "monthname", Bind: bindOfTime("monthname", value.VarcharType, unitMonth, name(func(c civil) string { return c.date().Month().String() }))},
	)
}

// isTime reports whether t is a date or a timestamp, or with clock also a TIME.
func isTime(t value.Type, clock bool) bool {
	switch t.Kind {
	case value.KindDate, value.KindTimestamp, value.KindTimestampTZ:
		return true
	case value.KindTime:
		return clock
	}
	return false
}

// notTime is the error for a call of f whose argument at is no date and no time.
// call is the call as it should be.
func notTime(f, call string, args []Operand, at int) error {
	a := args[at]
	if !isText(a.Type) || a.Type.Kind == value.KindNull {
		return refuse(f, "write "+call+", with a date or a time", args)
	}
	if a.Const == nil {
		return diag.Errorf(diag.TypeMismatch, "%s needs a date or a time, and not a text: write ::date after a text such as 2026-12-31, ::timestamp after 2026-12-31 09:30:00, and ::timestamptz after 2026-12-31T09:30:00Z", f)
	}
	text := quoted(a.Const.Str())
	to, ok := timeIn(a.Const.Str())
	if !ok {
		return &Mistake{Arg: at, Err: diag.Errorf(diag.TypeMismatch, "%s needs a date or a time, and %s is a text", f, text)}
	}
	return &Mistake{Arg: at, Instead: map[int]string{at: text + "::" + to}, Err: diag.Errorf(diag.TypeMismatch,
		"%s needs a date or a time, and %s is a text until a cast says which of the two it is: write %s::%s", f, text, text, to)}
}

// timeIn returns the type that a cast reads the text as without losing a part of
// it: date, timestamp or timestamptz.
func timeIn(text string) (string, bool) {
	offset, ok := value.TimestampOffset(text)
	if !ok {
		return "", false
	}
	if offset != "" {
		return "timestamptz", true
	}
	day, err := value.Cast(value.Varchar(text), value.VarcharType, value.DateType, nil)
	if err != nil {
		return "timestamp", true
	}
	at, err := value.Cast(value.Varchar(text), value.VarcharType, value.TimestampType, nil)
	if err != nil {
		return "", false
	}
	if midnight, err := value.Cast(day, value.DateType, value.TimestampType, nil); err != nil || midnight.Int64() != at.Int64() {
		return "timestamp", true
	}
	return "date", true
}

// ofTime is what a function makes of one date or time that is not NULL.
type ofTime = func(v value.Value, zone *value.Zone) (value.Value, error)

// bindOfTime binds the function name, whose one argument is a date or a time that
// has the unit.
func bindOfTime(name string, result value.Type, u unit, f ofTime) func([]Operand) (*Impl, error) {
	return func(args []Operand) (*Impl, error) {
		call := name + "(time)"
		if len(args) != 1 {
			return nil, refuse(name, "write "+call, args)
		}
		switch of := args[0].Type; {
		case of.Kind == value.KindNull:
			// Nothing says which form this is, and every form gives the same type
			// (D-010 in docs/duckdb-differences.md).
			return nullFor(args, result), nil
		case !isTime(of, true):
			return nil, notTime(name, call, args, 0)
		case of.Kind == value.KindTime && !u.isPartOf(of.Kind):
			return nil, diag.Errorf(diag.TypeMismatch, "%s needs a date, and a TIME has none", name)
		}
		// DuckDB has a form of each of these for a DATE, and stops at a part that
		// a date lacks only where it is not NULL.
		if null := nullCall(args, result); null != nil {
			return null, nil
		}
		if !u.isPartOf(args[0].Type.Kind) {
			return nil, diag.Errorf(diag.TypeMismatch, "%s needs a time of day, and a %s has none", name, args[0].Type)
		}
		return &Impl{Params: []value.Type{args[0].Type}, Result: result, Scalar: func(args Args) (value.Value, error) {
			v, err := args.Arg(0)
			if err != nil || v.IsNull() {
				return value.Null, err
			}
			return f(v, args.Zone())
		}}, nil
	}
}

// unitOperand is the first argument of date_trunc, date_part and date_diff.
type unitOperand struct {
	function string
	// unit is the one that a literal names, and err why it names none that will do.
	// Both are unset if the argument is no literal: each row then names its own.
	constant bool
	unit     unit
	err      error
	// takes reports whether the function has a unit for the type of the time.
	takes func(unit) bool
	of    value.Type
}

// newUnit reads the literal that a is, if it is one.
func newUnit(function string, a Operand, of value.Type, takes func(unit) bool) unitOperand {
	u := unitOperand{function: function, takes: takes, of: of}
	if a.Const != nil && !a.Const.IsNull() {
		u.constant = true
		u.unit, u.err = u.read(a.Const.Str())
	}
	return u
}

func (u unitOperand) read(name string) (unit, error) {
	named, ok := parseUnit(name)
	if !ok {
		return 0, noUnit(name)
	}
	if !u.takes(named) {
		if u.of.Kind == value.KindTime {
			return 0, diag.Errorf(diag.TypeMismatch, "%s has no %s for a TIME, which has only 'hour', 'minute', 'second', 'millisecond' and 'microsecond'", u.function, quoted(name))
		}
		return 0, diag.Errorf(diag.TypeMismatch, "%s has no %s for a %s: the usual units are %s", u.function, quoted(name), u.of, usualUnits)
	}
	return named, nil
}

// row returns the unit of one row from the value of the argument, which is not
// NULL.
func (u unitOperand) row(v value.Value) (unit, error) {
	if u.constant {
		return u.unit, u.err
	}
	return u.read(v.Str())
}

// wrongUnit is the error for a first argument that is no text: often the two are
// the wrong way round.
func wrongUnit(function, call string, args []Operand) error {
	return refuse(function, "write "+call+", with the unit first", args)
}

func bindDateTrunc(name string) func([]Operand) (*Impl, error) {
	call := name + "('month', time)"
	return func(args []Operand) (*Impl, error) {
		switch {
		case len(args) != 2 || !isText(args[0].Type):
			return nil, wrongUnit(name, call, args)
		case args[1].Type.Kind == value.KindNull:
			// Nothing says which form this is, and the forms give two types: a
			// TIMESTAMPTZ of a TIMESTAMPTZ, and a TIMESTAMP of any other (D-010).
			return nullFor(args, value.NullType), nil
		case !isTime(args[1].Type, false):
			return nil, notTime(name, call, args, 1)
		}
		of := args[1].Type
		impl := &Impl{Params: []value.Type{value.VarcharType, of}, Result: of}
		if of.Kind != value.KindTimestampTZ {
			impl.Result = value.TimestampType
		}
		if null := nullCall(args, impl.Result); null != nil {
			return null, nil
		}
		u := newUnit(name, args[0], of, func(u unit) bool { return u.divides(of.Kind) })
		if u.err != nil && of.Kind != value.KindTimestampTZ {
			// DuckDB looks at the unit of the others before any row.
			return nil, u.err
		}
		impl.Scalar = func(args Args) (value.Value, error) {
			vals, err := present(args)
			if err != nil || vals == nil {
				return value.Null, err
			}
			if !u.constant && of.Kind == value.KindTimestampTZ && !finite(vals[1]) {
				return vals[1], nil // DuckDB does not look at the unit then
			}
			unit, err := u.row(vals[0])
			if err != nil {
				return value.Null, err
			}
			return truncate(vals[1], unit, args.Zone())
		}
		return impl, nil
	}
}

func bindDatePart(name string) func([]Operand) (*Impl, error) {
	call := name + "('month', time)"
	return func(args []Operand) (*Impl, error) {
		switch {
		case len(args) == 2 && args[0].Type.Kind == value.KindList:
			return nil, diag.Errorf(diag.UnsupportedSyntax, "quern cannot take several parts at once (%s with a list) in this version: write %s for each part", name, call)
		case len(args) != 2 || !isText(args[0].Type):
			return nil, wrongUnit(name, call, args)
		case args[1].Type.Kind != value.KindNull && !isTime(args[1].Type, true):
			return nil, notTime(name, call, args, 1)
		}
		of := args[1].Type
		// Nothing says which form a NULL of no type is. Some form has each unit,
		// and every form that has the unit gives the same type for it (D-010 in
		// docs/duckdb-differences.md).
		anyForm := of.Kind == value.KindNull
		if !anyForm {
			// DuckDB declares a DOUBLE, and makes it a BIGINT for a unit only when
			// it binds the call.
			if null := nullCall(args, value.DoubleType); null != nil {
				return null, nil
			}
		}
		u := newUnit(name, args[0], of, func(u unit) bool { return anyForm || u.isPartOf(of.Kind) })
		if u.err != nil {
			return nil, u.err
		}
		// A unit that differs from row to row can be a fraction, so all of them are.
		result := value.DoubleType
		if u.constant && !u.unit.fraction() {
			result = value.BigIntType
		}
		if anyForm {
			return nullFor(args, result), nil
		}
		return &Impl{Params: []value.Type{value.VarcharType, of}, Result: result, Scalar: func(args Args) (value.Value, error) {
			vals, err := present(args)
			if err != nil || vals == nil || !finite(vals[1]) {
				return value.Null, err
			}
			unit, err := u.row(vals[0])
			if err != nil {
				return value.Null, err
			}
			part, err := partOf(vals[1], unit, args.Zone())
			if err != nil || part.IsNull() || part.Kind() == result.Kind {
				return part, err
			}
			return value.Double(float64(part.Int64())), nil
		}}, nil
	}
}

func bindDateDiff(name string) func([]Operand) (*Impl, error) {
	call := name + "('day', since, until)"
	return func(args []Operand) (*Impl, error) {
		if len(args) != 3 || !isText(args[0].Type) {
			return nil, wrongUnit(name, call, args)
		}
		of, err := sameTime(name, call, args)
		if err != nil {
			return nil, err
		}
		if of.Kind == value.KindNull {
			// An argument is NULL, and nothing says which form this is. Every form
			// counts in a BIGINT (D-010).
			return nullFor(args, value.BigIntType), nil
		}
		if null := nullCall(args, value.BigIntType); null != nil {
			return null, nil
		}
		u := newUnit(name, args[0], of, func(u unit) bool { return u.divides(of.Kind) })
		return &Impl{Params: []value.Type{value.VarcharType, of, of}, Result: value.BigIntType, Scalar: func(args Args) (value.Value, error) {
			vals, err := present(args)
			if err != nil || vals == nil || !u.constant && (!finite(vals[1]) || !finite(vals[2])) {
				return value.Null, err
			}
			unit, err := u.row(vals[0])
			if err != nil {
				return value.Null, err
			}
			return distance(vals[1], vals[2], unit, args.Zone())
		}}, nil
	}
}

// sameTime returns the one type that the last two arguments of date_diff are
// brought to: that of the one with more in it, and that of the other one for a
// literal. It is the type "NULL" if nothing says which.
func sameTime(name, call string, args []Operand) (value.Type, error) {
	rank := map[value.Kind]int{value.KindDate: 1, value.KindTimestamp: 2, value.KindTimestampTZ: 3}
	of := value.NullType
	for i := 1; i <= 2; i++ {
		switch t := args[i].Type; {
		case t.Kind == value.KindNull || t.Kind == value.KindStringLiteral:
		case !isTime(t, true):
			return of, notTime(name, call, args, i)
		case of.Kind == value.KindNull:
			of = t
		case (of.Kind == value.KindTime) != (t.Kind == value.KindTime):
			return of, diag.Errorf(diag.TypeMismatch, "%s cannot count from a %s to a %s: a TIME has no date", name, args[1].Type, args[2].Type)
		case rank[t.Kind] > rank[of.Kind]:
			of = t
		}
	}
	if of.Kind == value.KindNull && args[1].Type.Kind == value.KindStringLiteral && args[2].Type.Kind == value.KindStringLiteral {
		return of, notTime(name, call, args, 1)
	}
	return of, nil
}

// present returns the arguments, or nil if one of them is NULL.
func present(args Args) ([]value.Value, error) {
	vals := make([]value.Value, args.Len())
	null := false
	for i := range vals {
		v, err := args.Arg(i)
		if err != nil {
			return nil, err
		}
		vals[i], null = v, null || v.IsNull()
	}
	if null {
		return nil, nil
	}
	return vals, nil
}
