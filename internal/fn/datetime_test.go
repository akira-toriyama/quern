package fn

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

var dateTimeCases = []callCase{
	{sql: "date_trunc('month', day)", want: `"2026-01-01 00:00:00"`},
	{sql: "date_trunc('day', seen)", want: `"2026-03-04 00:00:00+09"`},
	{sql: "datetrunc('HOUR', local)", want: `"2026-03-04 05:00:00"`},
	{sql: "date_trunc(unit, seen)", want: `"2026-03-01 00:00:00+09"`},
	{sql: "date_trunc(null, seen)", want: `null`},
	{sql: "date_trunc(none, day)", want: `null`},
	// A NULL that the query writes ends the call before the unit is read.
	{sql: "date_trunc('foo', null::date)", want: `null`},
	{sql: "date_trunc('foo', null::timestamptz)", want: `null`},
	{sql: "date_trunc(null::varchar, day)", want: `null`},
	{sql: "date_trunc('foo', seen)", fails: diag.SQLSyntax},
	{sql: "date_trunc('foo', day)", fails: diag.SQLSyntax},
	{sql: "date_trunc(' month', day)", fails: diag.SQLSyntax},
	{sql: "date_trunc(s, day)", fails: diag.SQLSyntax},
	{sql: "date_trunc('timezone', seen)", fails: diag.TypeMismatch},
	{sql: "date_trunc('timezone', day)", fails: diag.TypeMismatch},
	{sql: "date_trunc('era', day)", fails: diag.TypeMismatch},
	{sql: "date_trunc('hour', clock)", fails: diag.TypeMismatch},
	{sql: "date_trunc('month', s)", fails: diag.TypeMismatch},
	{sql: "date_trunc('month', n)", fails: diag.TypeMismatch},
	{sql: "date_trunc('month', '2026-01-02')", fails: diag.TypeMismatch},
	{sql: "date_trunc(day, 'month')", fails: diag.TypeMismatch},
	{sql: "date_trunc('month')", fails: diag.TypeMismatch},

	{sql: "date_part('month', day)", want: `1`},
	{sql: "datepart('dow', seen)", want: `3`},
	{sql: "date_part(unit, day)", want: `1.0`},
	{sql: "date_part(null, day)", want: `null`},
	{sql: "date_part(none, clock)", want: `null`},
	{sql: "date_part('foo', null::date)", want: `null`},
	{sql: "date_part('year', null::timestamp)", want: `null`},
	{sql: "date_part('foo', null::time)", want: `null`},
	{sql: "date_part(null::varchar, day)", want: `null`},
	{sql: "date_part('epoch', seen)", want: `1772600767.123456`},
	{sql: "date_part('JD', day)", want: `2461043.0`},
	{sql: "date_part('hour', clock)", want: `5`},
	{sql: "date_part('timezone', seen)", want: `32400`},
	{sql: "date_part('timezone_hour', local)", want: `0`},
	{sql: "date_part('timezone', day)", fails: diag.TypeMismatch},
	{sql: "date_part('month', clock)", fails: diag.TypeMismatch},
	{sql: "date_part(unit, clock)", fails: diag.TypeMismatch},
	{sql: "date_part('foo', seen)", fails: diag.SQLSyntax},
	{sql: "date_part('nanosecond', seen)", fails: diag.SQLSyntax},
	{sql: "date_part(n, seen)", fails: diag.TypeMismatch},
	{sql: "date_part(day, 'month')", fails: diag.TypeMismatch},
	{sql: "date_part('month', '2026-01-02')", fails: diag.TypeMismatch},
	{sql: "date_part(tags, day)", fails: diag.UnsupportedSyntax},

	{sql: "year(day)", want: `2026`},
	{sql: "month(seen)", want: `3`},
	{sql: "day(local)", want: `4`},
	{sql: "dayofmonth(seen)", want: `4`},
	{sql: "hour(seen)", want: `14`},
	{sql: "hour(local)", want: `5`},
	{sql: "hour(clock)", want: `5`},
	{sql: "hour(day)", want: `0`},
	{sql: "minute(seen)", want: `6`},
	{sql: "second(seen)", want: `7`},
	{sql: "millisecond(seen)", want: `7123`},
	{sql: "microsecond(seen)", want: `7123456`},
	{sql: "nanosecond(seen)", want: `7123456000`},
	{sql: "quarter(day)", want: `1`},
	{sql: "week(day)", want: `1`},
	{sql: "weekofyear(seen)", want: `10`},
	{sql: "isoyear(day)", want: `2026`},
	{sql: "yearweek(day)", want: `202601`},
	{sql: "dayofweek(day)", want: `5`},
	{sql: "weekday(day)", want: `5`},
	{sql: "isodow(day)", want: `5`},
	{sql: "dayofyear(seen)", want: `63`},
	{sql: "decade(day)", want: `202`},
	{sql: "century(day)", want: `21`},
	{sql: "millennium(day)", want: `3`},
	{sql: "era(day)", want: `1`},
	{sql: "julian(day)", want: `2461043.0`},
	{sql: "timezone(seen)", want: `32400`},
	{sql: "timezone_hour(seen)", want: `9`},
	{sql: "timezone_minute(seen)", want: `0`},
	{sql: "dayname(seen)", want: `"Wednesday"`},
	{sql: "monthname(day)", want: `"January"`},
	{sql: "last_day(seen)", want: `"2026-03-31"`},
	// DuckDB chooses the form of a DATE for a NULL of no type (D-010).
	{sql: "last_day(none)", want: `null`},
	{sql: "last_day(null)", want: `null`},
	{sql: "julian(none)", want: `null`},
	{sql: "dayname(none)", want: `null`},
	{sql: "monthname(null)", want: `null`},
	{sql: "timezone(day)", fails: diag.TypeMismatch},
	{sql: "timezone('Asia/Tokyo', seen)", fails: diag.UnsupportedSyntax},
	{sql: "year(clock)", fails: diag.TypeMismatch},
	{sql: "last_day(clock)", fails: diag.TypeMismatch},
	{sql: "year(s)", fails: diag.TypeMismatch},
	{sql: "year('2026-01-02')", fails: diag.TypeMismatch},
	{sql: "year(n)", fails: diag.TypeMismatch},
	{sql: "year(tags)", fails: diag.TypeMismatch},
	{sql: "year()", fails: diag.TypeMismatch},
	{sql: "year(day, day)", fails: diag.TypeMismatch},

	{sql: "date_diff('day', day, seen)", want: `61`},
	{sql: "date_diff('day', local, seen)", want: `0`},
	{sql: "date_diff('hour', local, day)", want: `-1469`},
	{sql: "datediff('day', day, '2026-02-01 23:00')", want: `30`},
	{sql: "date_diff('day', '2026-01-01', seen)", want: `62`},
	{sql: "date_diff('hour', clock, '06:00')", want: `1`},
	{sql: "date_diff(unit, day, local)", want: `2`},
	{sql: "date_diff(null, day, local)", want: `null`},
	{sql: "date_diff('day', day, none)", want: `null`},
	{sql: "date_diff('foo', day, null)", want: `null`},
	{sql: "date_diff('era', seen, seen)", want: `0`},
	{sql: "date_diff('era', day, day)", fails: diag.TypeMismatch},
	{sql: "date_diff('foo', day, day)", fails: diag.SQLSyntax},
	{sql: "date_diff('timezone', seen, seen)", fails: diag.TypeMismatch},
	{sql: "date_diff('day', clock, clock)", fails: diag.TypeMismatch},
	{sql: "date_diff('hour', clock, day)", fails: diag.TypeMismatch},
	{sql: "date_diff('day', day, s)", fails: diag.TypeMismatch},
	{sql: "date_diff('day', '2026-01-01', '2026-02-01')", fails: diag.TypeMismatch},
	{sql: "date_diff(day, seen, 'day')", fails: diag.TypeMismatch},
	{sql: "date_diff('day', day)", fails: diag.TypeMismatch},

	{sql: "epoch(day)", want: `1767312000.0`},
	{sql: "epoch(seen)", want: `1772600767.123456`},
	{sql: "epoch(clock)", want: `18367.0`},
	{sql: "epoch_ms(seen)", want: `1772600767123`},
	{sql: "epoch_ms(clock)", want: `18367000`},
	{sql: "epoch_us(seen)", want: `1772600767123456`},
	{sql: "epoch_ns(seen)", want: `1772600767123456000`},
	// DuckDB chooses the form of a BIGINT for a NULL of no type, which gives a
	// TIMESTAMP (D-010).
	{sql: "epoch_ms(none)", want: `null`},
	{sql: "epoch_ms(null)", want: `null`},
	{sql: "epoch_ms(null::bigint)", want: `null`},
	{sql: "epoch_ms(null::date)", want: `null`},
	{sql: "epoch(n)", fails: diag.TypeMismatch},
	{sql: "epoch_us(s)", fails: diag.TypeMismatch},
	{sql: "epoch_ms(n)", fails: diag.UnsupportedSyntax},
	{sql: "epoch_ms(-5)", fails: diag.UnsupportedSyntax},
	{sql: "to_timestamp(n)", want: `"1970-01-01 09:00:05+09"`},
	{sql: "to_timestamp(x)", want: `"1970-01-01 09:00:02.5+09"`},
	{sql: "to_timestamp('5')", want: `"1970-01-01 09:00:05+09"`},
	{sql: "to_timestamp(1772600767.123456)", want: `"2026-03-04 14:06:07.123456+09"`},
	{sql: "to_timestamp(-0.0000015)", want: `"1970-01-01 08:59:59.999998+09"`},
	{sql: "to_timestamp(0.0000005)", want: `"1970-01-01 09:00:00+09"`},
	{sql: "to_timestamp(none)", want: `null`},
	{sql: "to_timestamp(9223372036854.775807)", fails: diag.Conversion},
	{sql: "to_timestamp(1e20)", fails: diag.Conversion},
	{sql: "to_timestamp(s)", fails: diag.TypeMismatch},
	{sql: "to_timestamp(b)", fails: diag.TypeMismatch},
	{sql: "to_timestamp(day)", fails: diag.TypeMismatch},
	{sql: "to_timestamp(s, '%Y')", fails: diag.TypeMismatch},

	{sql: "strftime(seen, '%Y-%m-%d %H:%M %z')", want: `"2026-03-04 14:06 +09"`},
	{sql: "strftime(day, '%d/%m/%y [%Z] %z')", want: `"02/01/26 [] +00"`},
	{sql: "strftime('%d/%m/%y %H [%Z] %z', local)", want: `"04/03/26 05 [] +00"`},
	{sql: "strftime('%d/%m/%y', day)", want: `"02/01/26"`},
	{sql: "strftime(seen, '%M:%S')", want: `"06:07"`},
	{sql: "strftime(seen, '%H:%M %m/%d')", want: `"14:06 03/04"`},
	{sql: "strftime(local, 'x')", want: `"x"`},
	{sql: "strftime(seen, unit)", want: `"month"`},
	{sql: "strftime(seen, none)", want: `null`},
	{sql: "strftime(none, '%Y')", want: `null`},
	{sql: "strftime(null, '%Q')", want: `null`},
	{sql: "strftime(day, null)", want: `null`},
	{sql: "strftime(s, null)", want: `null`},
	{sql: "strftime(null::date, '%Q')", want: `null`},
	{sql: "strftime(null::date, '%Y-%M')", want: `null`},
	{sql: "strftime('%H', null::timestamptz)", want: `null`},
	{sql: "strftime('%Q', null::timestamptz)", want: `null`},
	{sql: "strftime(day, null::varchar)", want: `null`},
	{sql: "strptime('2026', null::varchar)", want: `null`},
	// The types are checked first, and strptime reads its format all the same.
	{sql: "date_trunc('foo', null::time)", fails: diag.TypeMismatch},
	{sql: "strftime(null::time, '%H')", fails: diag.TypeMismatch},
	{sql: "strptime(null::varchar, '%Q')", fails: diag.SQLSyntax},
	{sql: "strftime(seen, '%Q')", fails: diag.SQLSyntax},
	{sql: "strftime(day, '%Q')", fails: diag.SQLSyntax},
	{sql: "strftime(day, '%-')", fails: diag.SQLSyntax},
	{sql: "strftime(day, '%')", fails: diag.SQLSyntax},
	{sql: "strftime(day, '')", fails: diag.SQLSyntax},
	{sql: "strftime(seen, '')", fails: diag.SQLSyntax},
	{sql: "strftime(day, s)", fails: diag.TypeMismatch},
	// DuckDB refuses a format of a column before a TIMESTAMPTZ, and quern stops at
	// any format there (D-053).
	{sql: "strftime(s, seen)", fails: diag.SQLSyntax},
	{sql: "strftime(clock, '%H')", fails: diag.TypeMismatch},
	{sql: "strftime(s, '%Y')", fails: diag.TypeMismatch},
	{sql: "strftime(n, '%Y')", fails: diag.TypeMismatch},
	{sql: "strftime('2026-01-02', '%Y')", fails: diag.TypeMismatch},
	{sql: "strftime(day)", fails: diag.TypeMismatch},
}

// quernDateTimeCases are calls that DuckDB answers and quern stops at on purpose:
// a TIMESTAMPTZ after the format, which DuckDB writes in UTC (D-053 in
// docs/duckdb-differences.md), and a format that mixes up the month and the
// minute (D-034).
var quernDateTimeCases = []callCase{
	{sql: "strftime('%H %z [%Z]', seen)", fails: diag.SQLSyntax},
	{sql: "strftime(seen, '%Y-%M-%d')", fails: diag.SQLSyntax},
	{sql: "strftime(day, '%Y-%M')", fails: diag.SQLSyntax},
	{sql: "strftime('%Y-%M', day)", fails: diag.SQLSyntax},
	{sql: "strftime(local, '%d %H:%m:%m')", fails: diag.SQLSyntax},
}

func TestDateTimeCases(t *testing.T) {
	runCallCases(t, slices.Concat(dateTimeCases, quernDateTimeCases))
}

// A column that is null in every row fits every function (D-010 in
// docs/duckdb-differences.md), and nothing says which form of the function the
// call is. The call is NULL, and has the type that every form gives.
//
// DuckDB chooses a form where one costs it least, as the DATE of last_day, and
// dateTimeCases compare those with it. It cannot choose among the forms of
// these, so only quern answers. date_trunc gives a TIMESTAMPTZ of a TIMESTAMPTZ
// and a TIMESTAMP of any other, so its NULL has no type.
func TestDateTime_NullColumn(t *testing.T) {
	for sql, want := range map[string]value.Type{
		"year(none)":                           value.BigIntType,
		"hour(none)":                           value.BigIntType,
		"nanosecond(none)":                     value.BigIntType,
		"timezone(none)":                       value.BigIntType,
		"epoch(none)":                          value.DoubleType,
		"epoch_us(none)":                       value.BigIntType,
		"epoch_ns(null)":                       value.BigIntType,
		"date_part('day', none)":               value.BigIntType,
		"date_part('hour', none)":              value.BigIntType,
		"date_part('timezone', none)":          value.BigIntType,
		"date_part('epoch', none)":             value.DoubleType,
		"date_part('julian', null)":            value.DoubleType,
		"date_part(unit, none)":                value.DoubleType,
		"date_part(none, none)":                value.DoubleType,
		"date_part(null, none)":                value.DoubleType,
		"date_diff('day', none, none)":         value.BigIntType,
		"date_diff('foo', none, null)":         value.BigIntType,
		"date_diff('day', '2026-01-01', none)": value.BigIntType,
		"strftime(none, none)":                 value.VarcharType,
		"strftime(null, none)":                 value.VarcharType,
		"date_trunc('day', none)":              value.NullType,
		"date_trunc('foo', none)":              value.NullType,
		"date_trunc(none, null)":               value.NullType,
	} {
		if got, typ, err := runCall(t, sql); err != nil || got != "null" || !typ.Equal(want) {
			t.Errorf("%s = %s of the type %s (%v), want null of the type %s", sql, got, typ, err, want)
		}
	}
	// date_part reads the unit for the type, and no form has this one.
	if _, _, err := runCall(t, "date_part('foo', none)"); err == nil || asDiag(t, err).Kind != diag.SQLSyntax {
		t.Errorf("date_part('foo', none): the error is %v, want %s", err, diag.SQLSyntax)
	}
}

// epoch_ms is a TIMESTAMP of a NULL that DuckDB has as a "NULL" too, as in
// DuckDB, which reads it as a number of milliseconds (dateTimeCases). DuckDB
// refuses any other NULL, as an element of a column of nulls, which it has as a
// VARCHAR. That one is the BIGINT of a time, the only form that quern has for a
// value.
func TestEpochMS_NullThatDuckDBRefuses(t *testing.T) {
	f, _ := Builtins().Lookup("epoch_ms")
	for _, c := range []struct {
		arg  value.Type
		want value.Type
	}{
		{value.Type{NullInDuckDB: true}, value.TimestampType},
		{value.NullType, value.BigIntType},
	} {
		impl, err := f.Bind([]Operand{{Type: c.arg, PerRow: true}})
		if err != nil || !impl.Null || !impl.Result.Equal(c.want) {
			t.Errorf("epoch_ms of a NULL with NullInDuckDB %t: %+v, %v, want a NULL of the type %s", c.arg.NullInDuckDB, impl, err, c.want)
		}
	}
}

// DuckDB stops at a wrong unit or format before any row, or only where a row has a
// time. The two depend on the type of the time.
func TestDateTime_ErrorOfAConstantWaitsForARow(t *testing.T) {
	at, day, clock, literal := computed(value.TimestampTZType), computed(value.DateType), computed(value.TimeType), func(s string) Operand {
		v := value.Varchar(s)
		return Operand{Type: value.StringLiteralType, Const: &v}
	}
	for _, c := range []struct {
		name  string
		args  []Operand
		waits bool
	}{
		{"date_trunc", []Operand{literal("foo"), at}, true},
		{"date_trunc", []Operand{literal("foo"), day}, false},
		{"date_part", []Operand{literal("foo"), at}, false},
		{"date_part", []Operand{literal("month"), clock}, false},
		{"date_diff", []Operand{literal("foo"), day, day}, true},
		{"date_diff", []Operand{literal("day"), clock, clock}, true},
		{"strftime", []Operand{at, literal("%Q")}, true},
		{"strftime", []Operand{literal("%Q"), at}, false},
		{"strftime", []Operand{day, literal("%Q")}, false},
	} {
		f, _ := Builtins().Lookup(c.name)
		impl, err := f.Bind(c.args)
		if (err == nil) != c.waits {
			t.Errorf("%s(%s): the error of Bind is %v", c.name, types(c.args), err)
			continue
		}
		if !c.waits {
			continue
		}
		vals := make(Values, len(c.args))
		if v, err := impl.Scalar(vals); err != nil || !v.IsNull() {
			t.Errorf("%s(%s) of NULLs = %v, %v", c.name, types(c.args), v, err)
		}
	}
}

func TestDateTime_Hints(t *testing.T) {
	for _, c := range []struct {
		sql     string
		instead map[int]string
		order   []int
		message string
	}{
		{sql: "year('2026-01-02')", instead: map[int]string{0: "'2026-01-02'::date"}, message: "'2026-01-02'::date"},
		{sql: "strftime('%H', seen)", order: []int{1, 0}, message: "in UTC"},
		{sql: "strftime(s, seen)", order: []int{1, 0}, message: "in UTC"},
		{sql: "strftime(seen, '%Y-%M-%d')", instead: map[int]string{1: "'%Y-%m-%d'"}, message: "%M in the format '%Y-%M-%d' is the minute"},
		{sql: "strftime('%d.%m %H:%m', day)", instead: map[int]string{0: "'%d.%m %H:%M'"}, message: "%m in the format '%d.%m %H:%m' is the month"},
		{sql: "date_trunc('day', '2026-01-02 03:04')", instead: map[int]string{1: "'2026-01-02 03:04'::timestamp"}},
		{sql: "date_trunc('day', '2026-01-02T03:04:05Z')", instead: map[int]string{1: "'2026-01-02T03:04:05Z'::timestamptz"}},
		{sql: "date_diff('day', '2026-01-02', '2026-01-03')", instead: map[int]string{1: "'2026-01-02'::date"}},
		{sql: "year('soon')", message: "'soon' is a text"},
	} {
		_, _, err := runCall(t, c.sql)
		m, ok := err.(*Mistake)
		if !ok {
			t.Errorf("%s: the error is a %T: %v", c.sql, err, err)
			continue
		}
		if len(m.Instead) != len(c.instead) || !slices.Equal(m.Order, c.order) || m.Name != "" || !strings.Contains(m.Err.Message, c.message) {
			t.Errorf("%s: %+v (%s)", c.sql, m, m.Err.Message)
		}
		for i, want := range c.instead {
			if m.Instead[i] != want {
				t.Errorf("%s: argument %d becomes %s, want %s", c.sql, i, m.Instead[i], want)
			}
		}
	}
	for sql, want := range map[string]string{
		"epoch_ms(1767225600123)": "to_timestamp(1767225600.123)", "epoch_ms(-1500)": "to_timestamp(-1.5)", "epoch_ms(2000)": "to_timestamp(2)",
		"epoch_ms(n)":              "To divide a column by 1000, use jq",
		"date_trunc('days ', day)": "write 'days'", "date_trunc('Q', day)": "write 'quarter'", "date_trunc('foo', day)": "the usual ones are 'year'",
		"date_trunc(day, 'month')": "with the unit first", "year(s)": "::date after a text", "strftime(day, '%F')": "strftime does not know %F in the format '%F': write %Y-%m-%d",
	} {
		if _, _, err := runCall(t, sql); err == nil || !strings.Contains(asDiag(t, err).Message, want) {
			t.Errorf("%s: the error is %v, want it to have %s", sql, err, want)
		}
	}
}

// The reader is told the time zone only if a result depends on it.
func TestDateTime_UsesTheZone(t *testing.T) {
	at := value.TimestampTZ(1772600767_123456)
	unit := value.Varchar("day")
	for _, c := range []struct {
		name  string
		types []value.Type
		vals  Values
		used  bool
	}{
		{"date_trunc", []value.Type{value.VarcharType, value.TimestampTZType}, Values{unit, at}, true},
		{"date_trunc", []value.Type{value.VarcharType, value.TimestampType}, Values{unit, value.Timestamp(5)}, false},
		{"date_diff", []value.Type{value.VarcharType, value.TimestampTZType, value.TimestampTZType}, Values{unit, at, at}, true},
		{"date_diff", []value.Type{value.VarcharType, value.TimestampTZType, value.TimestampTZType}, Values{value.Varchar("second"), at, at}, false},
		{"date_part", []value.Type{value.VarcharType, value.TimestampTZType}, Values{unit, at}, true},
		{"hour", []value.Type{value.TimestampTZType}, Values{at}, true},
		{"hour", []value.Type{value.TimestampType}, Values{value.Timestamp(5)}, false},
		{"last_day", []value.Type{value.TimestampTZType}, Values{at}, true},
		{"epoch", []value.Type{value.TimestampTZType}, Values{at}, false},
		{"epoch_ms", []value.Type{value.TimestampTZType}, Values{at}, false},
		{"to_timestamp", []value.Type{value.DoubleType}, Values{value.Double(5)}, false},
		{"strftime", []value.Type{value.TimestampTZType, value.VarcharType}, Values{at, value.Varchar("%d")}, true},
	} {
		f, _ := Builtins().Lookup(c.name)
		impl, err := f.Bind(operands(c.types...))
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		zone := &value.Zone{Loc: time.UTC}
		if _, err := impl.Scalar(inZone{c.vals, zone}); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if zone.Used != c.used {
			t.Errorf("%s of %v: the zone is used: %v, want %v", c.name, c.types, zone.Used, c.used)
		}
	}
}

// The edges of the types.
func TestDateTime_Range(t *testing.T) {
	stamp := func(text string) value.Value {
		v, err := value.Cast(value.Varchar(text), value.VarcharType, value.TimestampType, nil)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	first, last := stamp("290309-12-22 (BC) 00:00:01"), stamp("294247-01-10 04:00:54.7758")
	for _, c := range []struct {
		what string
		got  func() (value.Value, error)
		want string
	}{
		{"the hour of the first time", func() (value.Value, error) { return truncate(first, unitHour, nil) }, "290309-12-22 (BC) 00:00:00"},
		{"the hour of the last time", func() (value.Value, error) { return truncate(last, unitHour, nil) }, "294247-01-10 04:00:00"},
		{"the century of the first time", func() (value.Value, error) { return truncate(first, unitCentury, nil) }, ""},
		{"the century of the first year", func() (value.Value, error) { return truncate(stamp("290301-01-01 (BC) 00:00:00"), unitCentury, nil) }, "290301-01-01 (BC) 00:00:00"},
		{"the year of the first time", func() (value.Value, error) { return truncate(first, unitYear, nil) }, ""},
		{"a date past the last time", func() (value.Value, error) { return truncate(value.Date(106751992), unitDay, nil) }, ""},
		{"infinity", func() (value.Value, error) { return truncate(value.Date(dateInfinity), unitDay, nil) }, "infinity"},
		{"the last day of the last month", func() (value.Value, error) { return lastDay(value.Date(dateInfinity-1), nil) }, ""},
		{"microseconds from the first time to the last", func() (value.Value, error) { return distance(first, last, unitMicrosecond, nil) }, ""},
		{"milliseconds between dates past the times", func() (value.Value, error) {
			return distance(value.Date(-dateInfinity+1), value.Date(5), unitMillisecond, nil)
		}, ""},
	} {
		v, err := c.got()
		switch {
		case c.want == "":
			if err == nil {
				t.Errorf("%s: %s, want an error", c.what, textIn(nil, v))
			} else if de := asDiag(t, err); de.Kind != diag.Conversion {
				t.Errorf("%s: the error is %s", c.what, de.Kind)
			}
		case err != nil:
			t.Errorf("%s: %v", c.what, err)
		case textIn(nil, v) != c.want:
			t.Errorf("%s: %s, want %s", c.what, textIn(nil, v), c.want)
		}
	}
	for _, name := range []string{"epoch_us", "epoch_ns"} {
		f, _ := Builtins().Lookup(name)
		impl, err := f.Bind(operands(value.DateType))
		if err != nil {
			t.Fatal(err)
		}
		if v, err := impl.Scalar(Values{value.Date(106751992)}); err == nil {
			t.Errorf("%s of a date past the times = %d, want an error", name, v.Int64())
		}
	}
}

// %Z writes the name that DuckDB gives the zone, and not the one that Go has.
func TestNameOfZone(t *testing.T) {
	for name, want := range map[string]string{
		"asia/tokyo": "Asia/Tokyo", "jst": "JST", "utc": "UTC", "GMT+9": "GMT+9", "UTC+9": "Etc/GMT-9", "Asia/Tokyo": "Asia/Tokyo", "est5edt": "EST5EDT",
	} {
		loc, ok := Zone(name)
		if !ok {
			t.Errorf("no zone %s", name)
			continue
		}
		if got := nameOfZone(&value.Zone{Loc: loc}); got != want {
			t.Errorf("the zone %s has the name %s, want %s", name, got, want)
		}
	}
	if got := nameOfZone(nil); got != "UTC" {
		t.Errorf("no zone has the name %s, want UTC", got)
	}
}
