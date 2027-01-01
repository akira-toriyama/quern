package fn

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// dateTimeFuncs is the date and time family: functions that take or return a date, a time or a timestamp.
var dateTimeFuncs = Group{Family: FamilyDateTime, Funcs: slices.Concat(unitFuncs, partFuncs(), wholeTimeFuncs)}

// wholeTimeFuncs turn a time into something else as a whole, or make one.
var wholeTimeFuncs = []*Func{
	{
		Name:    "last_day",
		Usage:   "last_day(time)",
		Summary: "the last day of the month, as a date",
		Bind:    bindOfTime("last_day", value.DateType, unitMonth, lastDay),
	},
	{
		Name:    "epoch",
		Usage:   "epoch(time)",
		Summary: "the seconds from 1970-01-01 00:00 UTC to a time; epoch_ms, epoch_us and epoch_ns count smaller units",
		Bind: bindOfTime("epoch", value.DoubleType, unitEpoch, func(v value.Value, zone *value.Zone) (value.Value, error) {
			return partOf(v, unitEpoch, zone)
		}),
	},
	{
		Name: "epoch_ms",
		Bind: func(args []Operand) (*Impl, error) {
			if len(args) == 1 {
				switch t := args[0].Type; {
				case t.Kind == value.KindNull && t.NullInDuckDB:
					// The forms give two types, and DuckDB chooses for a NULL of no
					// type the form that costs it least: that of a BIGINT, which
					// gives a TIMESTAMP (D-010 in docs/duckdb-differences.md). It
					// refuses any other NULL, which is a BIGINT as of a time.
					return nullFor(args, value.TimestampType), nil
				case args[0].isNull() && (t.Kind == value.KindInteger || t.Kind == value.KindBigInt):
					return nullFor(args, value.TimestampType), nil // DuckDB's epoch_ms(BIGINT) of NULL
				case isNumber(t):
					return nil, millisToTime(args[0])
				}
			}
			return bindEpoch("epoch_ms", func(kind value.Kind, micros int64) (int64, bool) {
				if kind == value.KindTime {
					return micros / microsPerMilli, true
				}
				return roundedMillis(micros), true
			})(args)
		},
	},
	{
		Name: "epoch_us",
		Bind: bindEpoch("epoch_us", func(_ value.Kind, micros int64) (int64, bool) { return micros, true }),
	},
	{
		Name: "epoch_ns",
		Bind: bindEpoch("epoch_ns", func(_ value.Kind, micros int64) (int64, bool) {
			return micros * 1000, micros <= math.MaxInt64/1000 && micros >= math.MinInt64/1000
		}),
	},
	{
		Name:    "to_timestamp",
		Usage:   "to_timestamp(seconds)",
		Summary: "the time that is so many seconds after 1970-01-01 00:00 UTC",
		Bind:    bindToTimestamp,
	},
	{
		Name:    "strftime",
		Usage:   "strftime(time, format)",
		Summary: "a time as a text, by a format such as '%Y-%m-%d %H:%M'",
		Bind:    bindStrftime,
	},
	{
		Name:    "strptime",
		Usage:   "strptime(text, format)",
		Summary: "the time in a text, read by a format such as '%d/%m/%Y'; an error if it does not fit",
		Bind: func(args []Operand) (*Impl, error) {
			return bindStrptime("strptime", args, (*Format).Parse)
		},
	},
	{
		Name:    "try_strptime",
		Usage:   "try_strptime(text, format)",
		Summary: "strptime, with NULL for a text that does not fit",
		Bind: func(args []Operand) (*Impl, error) {
			return bindStrptime("try_strptime", args, func(f *Format, text string) (value.Value, error) {
				v, _ := f.TryParse(text)
				return v, nil
			})
		},
	},
}

// isNumber reports whether t is a number of the query or of the input.
func isNumber(t value.Type) bool {
	switch t.Kind {
	case value.KindInteger, value.KindBigInt, value.KindHugeInt, value.KindUHugeInt, value.KindBigNum, value.KindDouble, value.KindDecimal:
		return true
	}
	return false
}

// bindEpoch binds one of the functions that count from 1970-01-01 00:00 UTC in a
// unit smaller than a second. of makes that count from the microseconds of a value
// of the kind, and reports false if it has more than 64 bits.
func bindEpoch(name string, of func(kind value.Kind, micros int64) (int64, bool)) func([]Operand) (*Impl, error) {
	return bindOfTime(name, value.BigIntType, unitEpoch, func(v value.Value, _ *value.Zone) (value.Value, error) {
		if !finite(v) {
			return value.Null, nil
		}
		micros := v.Int64()
		if v.Kind() == value.KindDate {
			if micros > math.MaxInt64/microsPerDay || micros < math.MinInt64/microsPerDay {
				return value.Null, diag.Errorf(diag.Conversion, "%s of this date has more than 64 bits", name)
			}
			micros *= microsPerDay
		}
		n, ok := of(v.Kind(), micros)
		if !ok {
			return value.Null, diag.Errorf(diag.Conversion, "%s of this time has more than 64 bits", name)
		}
		return value.BigInt(n), nil
	})
}

// roundedMillis returns the milliseconds that are nearest, and from the middle of
// two the one that is further from 0.
func roundedMillis(micros int64) int64 {
	halves := micros / (microsPerMilli / 2)
	if halves < 0 {
		return (halves - 1) / 2
	}
	return (halves + 1) / 2
}

// millisToTime is the error for epoch_ms of a number, which in DuckDB is the way
// back: the time that is so many milliseconds after 1970-01-01 00:00 UTC. That is
// a TIMESTAMP in UTC, and to_timestamp gives a TIMESTAMPTZ: another answer, so it
// is in the message and not in the hint.
func millisToTime(a Operand) error {
	seconds, rest := "1767225600.123", ". To divide a column by 1000, "+diag.Elsewhere
	if a.Const != nil && (a.Type.Kind == value.KindInteger || a.Type.Kind == value.KindBigInt) {
		sign, millis := "", a.Const.Int64()
		if millis < 0 {
			sign, millis = "-", -millis
		}
		seconds, rest = sign+strconv.FormatInt(millis/1000, 10), ""
		if part := millis % 1000; part != 0 {
			seconds += "." + strings.TrimRight(strconv.FormatInt(1000+part, 10)[1:], "0")
		}
	}
	return diag.Errorf(diag.UnsupportedSyntax, "quern cannot make a time from milliseconds (epoch_ms of a number) in this version: to_timestamp takes the seconds, as in to_timestamp(%s)%s", seconds, rest)
}

func bindToTimestamp(args []Operand) (*Impl, error) {
	const call = "to_timestamp(1767225600)"
	switch {
	case len(args) == 1 && (isNumber(args[0].Type) || args[0].Type.Kind == value.KindNull || args[0].Type.Kind == value.KindStringLiteral):
	case len(args) > 0 && len(args) <= 2 && isText(args[0].Type):
		return nil, diag.Errorf(diag.TypeMismatch, "to_timestamp takes a number of seconds, and not a text: strptime(text, '%%d/%%m/%%Y') reads a time by a format, and text::timestamptz reads 2026-12-31T09:30:00Z")
	default:
		return nil, refuse("to_timestamp", "write "+call+", with the seconds after 1970-01-01 00:00 UTC", args)
	}
	return &Impl{Params: []value.Type{value.DoubleType}, Result: value.TimestampTZType, Scalar: strict(func(args []value.Value) (value.Value, error) {
		// To the nearest microsecond, and from the middle of two to the even one.
		micros := math.RoundToEven(args[0].Float64() * microsPerSecond)
		if !(micros >= -1<<63 && micros < 1<<63) { // NaN too
			return value.Null, diag.Errorf(diag.Conversion, "%s seconds after 1970 is out of the range of a time. A number of milliseconds has to be divided by 1000 first", value.Shown(strconv.FormatFloat(args[0].Float64(), 'g', -1, 64)))
		}
		return value.TimestampTZ(int64(micros)), nil
	})}, nil
}

// bindStrftime binds both orders of the arguments. DuckDB has one more form for a
// TIMESTAMPTZ that is first, which writes it in the time zone of the query and
// takes a format from a column too. After the format, DuckDB writes a TIMESTAMPTZ
// in UTC, and quern stops (D-053 in docs/duckdb-differences.md).
func bindStrftime(args []Operand) (*Impl, error) {
	const call = "strftime(time, '%Y-%m-%d')"
	if len(args) != 2 {
		return nil, refuse("strftime", "write "+call, args)
	}
	at, format := 0, 1
	if isTime(args[1].Type, false) {
		at, format = 1, 0
	}
	of := args[at].Type
	switch {
	case of.Kind == value.KindTime:
		return nil, diag.Errorf(diag.TypeMismatch, "strftime needs a date, and a TIME has none: time::varchar is its text, as in 09:30:00")
	case of.Kind == value.KindNull && isText(args[format].Type), isText(of) && args[format].Type.Kind == value.KindNull:
		return nullFor(args, value.VarcharType), nil
	case !isTime(of, false):
		return nil, notTime("strftime", call, args, at)
	case !isText(args[format].Type):
		return nil, refuse("strftime", "write "+call, args)
	case args[format].Type.Kind == value.KindNull:
		// A column that is null in every row: DuckDB reads no format of it (D-010).
		return nullFor(args, value.VarcharType), nil
	}
	if null := nullCall(args, value.VarcharType); null != nil {
		return null, nil
	}
	impl := &Impl{Params: []value.Type{of, of}, Result: value.VarcharType}
	impl.Params[format] = value.VarcharType
	zoned := of.Kind == value.KindTimestampTZ && at == 0
	var fixed *Format
	var wrong error
	switch c := args[format].Const; {
	case c != nil:
		if fixed, wrong = parseFormat("strftime", c.Str()); wrong != nil && !zoned {
			return nil, wrong
		}
		if fixed != nil {
			if err := fixed.monthForMinute(format); err != nil {
				return nil, err
			}
		}
	case !zoned && of.Kind != value.KindTimestampTZ:
		return nil, diag.Errorf(diag.TypeMismatch, "the format of strftime has to be a string in the query for a %s: %s", of, call)
	}
	if of.Kind == value.KindTimestampTZ && !zoned {
		// The time first takes a format of a column too.
		return nil, &Mistake{Arg: format, Order: []int{at, format}, Err: diag.Errorf(diag.SQLSyntax,
			"strftime with the format first writes a %s in UTC, and not in the time zone of the query: write the time first", of)}
	}
	impl.Scalar = func(args Args) (value.Value, error) {
		vals, err := present(args)
		if err != nil || vals == nil {
			return value.Null, err
		}
		f, err := fixed, wrong
		v, zone := vals[at], args.Zone()
		if f == nil && err == nil && finite(v) {
			f, err = parseFormat("strftime", vals[format].Str())
		}
		if err != nil {
			return value.Null, err
		}
		text, err := f.write(v, zone)
		return value.Varchar(text), err
	}
	return impl, nil
}

// bindStrptime binds a call that reads its text with parse. The format has to be
// a literal, as in DuckDB: it decides the type of the result.
func bindStrptime(name string, args []Operand, parse func(*Format, string) (value.Value, error)) (*Impl, error) {
	want := name + "(text, '%Y-%m-%d')"
	if len(args) != 2 || !isText(args[0].Type) || !isText(args[1].Type) {
		return nil, refuse(name, "write "+want, args)
	}
	impl := &Impl{
		Params: []value.Type{value.VarcharType, value.VarcharType},
		Result: value.TimestampType,
	}
	format := args[1].Const
	switch {
	case format == nil && args[1].Type.Kind != value.KindNull && !args[1].Null:
		return nil, diag.Errorf(diag.TypeMismatch, "the format of %s has to be a string in the query, because it decides the type of the result: %s", name, want)
	case format == nil || format.IsNull():
		return nullFor(args, value.TimestampType), nil
	}
	f, err := ParseFormat(format.Str())
	if err != nil {
		return nil, err
	}
	if args[0].isNull() {
		// DuckDB reads the format, and the result is NULL in every row: no format
		// makes it wrong then (D-034).
		return nullFor(args, f.Type()), nil
	}
	if err := f.monthForMinute(1); err != nil {
		return nil, err
	}
	impl.Result = f.Type()
	impl.Scalar = func(args Args) (value.Value, error) {
		text, err := args.Arg(0)
		if err != nil || text.IsNull() {
			return value.Null, err
		}
		return parse(f, text.Str())
	}
	return impl, nil
}

// DuckDB keeps infinity and -infinity at the ends of a TIMESTAMP.
const (
	timestampInfinity = math.MaxInt64
	microsPerSecond   = 1_000_000
)

func isSpace(c byte) bool { return c == ' ' || c >= '\t' && c <= '\r' }
func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// isZoneChar reports whether c can be in the name of a time zone.
func isZoneChar(c byte) bool {
	return isDigit(c) || c|0x20 >= 'a' && c|0x20 <= 'z' || c == '_' || c == '/' || c == '+' || c == '-' || c == ':'
}

func skipSpaces(s string, pos int) int {
	for pos < len(s) && isSpace(s[pos]) {
		pos++
	}
	return pos
}

func itoa(n int) string { return strconv.Itoa(n) }
