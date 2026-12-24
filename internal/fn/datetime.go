package fn

import (
	"math"
	"strconv"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// dateTimeFuncs is the date and time family: functions that take or return a date, a time or a timestamp.
var dateTimeFuncs = Group{Family: FamilyDateTime, Funcs: []*Func{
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
}}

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
	case format == nil && args[1].Type.Kind != value.KindNull:
		return nil, diag.Errorf(diag.TypeMismatch, "the format of %s has to be a string in the query, because it decides the type of the result: %s", name, want)
	case format == nil || format.IsNull():
		impl.Scalar = func(Args) (value.Value, error) { return value.Null, nil }
		return impl, nil
	}
	f, err := ParseFormat(format.Str())
	if err != nil {
		return nil, err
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
