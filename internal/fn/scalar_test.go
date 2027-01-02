package fn

import (
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// The operands of the tests: a column of the input, a literal, and a value that
// the query computed or a schema declares.
func column(t value.Type) Operand {
	t.Inferred = true
	return Operand{Type: t, PerRow: true}
}

func computed(t value.Type) Operand { return Operand{Type: t} }

func text(s string) Operand {
	v := value.Varchar(s)
	return Operand{Type: value.StringLiteralType, Const: &v}
}

func null() Operand {
	v := value.Null
	return Operand{Type: value.NullType, Const: &v}
}

func whole(n int64) Operand {
	v := value.BigInt(n)
	return Operand{Type: value.IntegerType, Const: &v}
}

func bind(t *testing.T, name string, args []Operand) (*Impl, error) {
	t.Helper()
	f, ok := Builtins().Lookup(name)
	if !ok {
		t.Fatalf("there is no function %s", name)
	}
	return f.Bind(args)
}

// What coalesce returns of a date of the input beside a text is a text that a
// query only prints and passes on (value.Type.Written, D-022 in
// docs/duckdb-differences.md), and so is what it returns of such a text. Its
// parameters have no mark: a conversion to one makes a value.
func TestBind_CoalesceMarksADateBesideAText(t *testing.T) {
	shown := value.VarcharType
	shown.Written = true
	cases := []struct {
		name string
		args []Operand
		want bool
	}{
		{"a date and a text", []Operand{column(value.DateType), text("-")}, true},
		{"a UUID, NULL and a text column", []Operand{column(value.UUIDType), null(), column(value.VarcharType)}, true},
		{"such a text and a text", []Operand{computed(shown), text("x")}, true},
		{"such a text and a date", []Operand{computed(shown), column(value.DateType)}, true},
		{"NULL and such a text", []Operand{null(), computed(shown)}, true},
		{"lists of such texts", []Operand{computed(value.ListOf(shown)), computed(value.ListOf(value.VarcharType))}, true},
		{"a date and a date in quotes", []Operand{column(value.DateType), text("2026-12-16")}, false},
		{"a computed date and a text", []Operand{computed(value.DateType), text("-")}, false},
		{"two texts", []Operand{column(value.VarcharType), text("-")}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			impl, err := bind(t, "coalesce", c.args)
			if err != nil {
				t.Fatal(err)
			}
			if got := impl.Result.HoldsWritten(); got != c.want {
				t.Errorf("the result %s has the mark: %v, want %v", impl.Result, got, c.want)
			}
			for i, p := range impl.Params {
				if p.HoldsWritten() {
					t.Errorf("the parameter %d, %s, has the mark", i, p)
				}
			}
		})
	}
}

// The types are those that typeof gives in DuckDB 2.0.1, but for the ones that
// name a difference. What the calls compute is in TestEval of internal/exec.
func TestBind(t *testing.T) {
	texts, mixedList := value.ListOf(value.VarcharType), value.ListOf(value.JSONType)
	one := value.StructOf(value.Field{Name: "k", Type: value.BigIntType})
	cases := []struct {
		name string
		fn   string
		args []Operand
		// want is the types of the parameters and the result, or the message of
		// the error.
		want string
	}{
		{"a number and a whole number", "coalesce", []Operand{column(value.BigIntType), whole(5)}, "BIGINT, BIGINT -> BIGINT"},
		{"a number and a boolean", "coalesce", []Operand{column(value.BigIntType), column(value.BooleanType)}, "BIGINT, BIGINT -> BIGINT"},
		{"only NULL", "coalesce", []Operand{null()}, `"NULL" -> "NULL"`},
		{"a quoted string alone", "coalesce", []Operand{null(), text("x")}, "VARCHAR, VARCHAR -> VARCHAR"},
		{"a text and a number", "coalesce", []Operand{column(value.VarcharType), whole(5)}, "coalesce cannot mix VARCHAR and INTEGER: convert one of them, for example with ::varchar"},
		{"no argument", "coalesce", nil, "coalesce needs an argument: write coalesce(value, default)"},

		// No cast makes a text of an object or a list, so the way out is a JSON of
		// each (the binder writes the hint).
		{"an object and a number", "coalesce", []Operand{column(one), whole(1)}, "coalesce cannot mix STRUCT(k BIGINT) and INTEGER: an object mixes only with another object. to_json makes a JSON of any value, and a JSON mixes with another one"},
		{"a text and an object", "coalesce", []Operand{column(value.VarcharType), column(one)}, "coalesce cannot mix VARCHAR and STRUCT(k BIGINT): an object mixes only with another object. to_json makes a JSON of any value, and a JSON mixes with another one"},
		{"an object and a list", "coalesce", []Operand{column(one), column(texts)}, "coalesce cannot mix STRUCT(k BIGINT) and VARCHAR[]: an object mixes only with another object. to_json makes a JSON of any value, and a JSON mixes with another one"},
		{"a list and a text", "coalesce", []Operand{column(texts), column(value.VarcharType)}, "coalesce cannot mix VARCHAR[] and VARCHAR: a list mixes only with another list. to_json makes a JSON of any value, and a JSON mixes with another one"},
		{"an object without a key and a number", "coalesce", []Operand{column(value.StructOf()), whole(1)}, "coalesce cannot mix STRUCT() and INTEGER: an object mixes only with another object. to_json makes a JSON of any value, and a JSON mixes with another one"},
		{"two objects whose keys do not mix", "coalesce", []Operand{column(one), column(value.StructOf(value.Field{Name: "k", Type: value.VarcharType}))}, "coalesce cannot mix STRUCT(k BIGINT) and STRUCT(k VARCHAR): two objects mix only where each key of both holds values that mix. to_json makes a JSON of any value, and a JSON mixes with another one"},
		{"two objects of other keys", "coalesce", []Operand{column(one), column(value.StructOf(value.Field{Name: "j", Type: value.VarcharType}))}, "STRUCT(k BIGINT, j VARCHAR), STRUCT(k BIGINT, j VARCHAR) -> STRUCT(k BIGINT, j VARCHAR)"},
		{"two lists whose elements do not mix", "coalesce", []Operand{column(value.ListOf(value.BigIntType)), column(texts)}, "coalesce cannot mix BIGINT[] and VARCHAR[]: two lists mix only where their elements do. to_json makes a JSON of any value, and a JSON mixes with another one"},
		{"two JSONs that to_json made", "coalesce", []Operand{computed(value.DocumentType), computed(value.DocumentType)}, "JSON, JSON -> JSON"},

		// D-022: a date of the input beside a text that is no date.
		{"a date and a date in quotes", "coalesce", []Operand{column(value.DateType), text("2026-12-16")}, "DATE, DATE -> DATE"},
		{"a date and a text", "coalesce", []Operand{column(value.DateType), text("-")}, "VARCHAR, VARCHAR -> VARCHAR, as written"},
		{"a time and a date in quotes", "coalesce", []Operand{column(value.TimestampTZType), text("2026-12-16")}, "TIMESTAMP WITH TIME ZONE, TIMESTAMP WITH TIME ZONE -> TIMESTAMP WITH TIME ZONE"},
		{"a UUID, NULL and a text column", "coalesce", []Operand{column(value.UUIDType), null(), column(value.VarcharType)}, "VARCHAR, VARCHAR, VARCHAR -> VARCHAR, as written"},
		{"a computed date and a text", "coalesce", []Operand{computed(value.DateType), text("-")}, "DATE, DATE -> DATE"},
		{"a date, a UUID and a text", "coalesce", []Operand{column(value.DateType), column(value.UUIDType), text("-")}, "VARCHAR, VARCHAR, VARCHAR -> VARCHAR, as written"},
		{"a date and a UUID without a text", "coalesce", []Operand{column(value.DateType), column(value.UUIDType)}, "coalesce cannot mix DATE and UUID: convert one of them, for example with ::varchar"},
		{"a date, a text and a number", "coalesce", []Operand{column(value.DateType), text("-"), whole(1)}, "coalesce cannot mix DATE and INTEGER: convert one of them, for example with ::varchar"},

		{"a list", "len", []Operand{column(texts)}, "VARCHAR[] -> BIGINT"},
		{"a quoted string", "len", []Operand{text("abc")}, "VARCHAR -> BIGINT"},
		{"NULL", "len", []Operand{null()}, `"NULL" -> BIGINT`},
		{"a date", "len", []Operand{column(value.DateType)}, "len does not take (DATE): it counts the elements of one list or the characters of one text"},
		{"an object", "len", []Operand{column(one)}, "len does not take (STRUCT(k BIGINT)): it counts the elements of one list or the characters of one text"},
		{"a column that mixes types", "len", []Operand{column(value.JSONType)}, "len does not take a column that mixes types: it counts the elements of one list or the characters of one text. json_type tells what a value of the column is"},
		{"two arguments", "len", []Operand{column(texts), whole(1)}, "len does not take (VARCHAR[], INTEGER): it counts the elements of one list or the characters of one text"},

		{"a list and a quoted string", "list_contains", []Operand{column(texts), text("a")}, "VARCHAR[], VARCHAR -> BOOLEAN"},
		{"numbers and a wider number", "list_contains", []Operand{column(value.ListOf(value.BigIntType)), computed(value.DecimalOf(2, 1))}, "DECIMAL(20,1)[], DECIMAL(20,1) -> BOOLEAN"},
		// D-009: no row has an element.
		{"a list without elements", "list_contains", []Operand{column(value.ListOf(value.NullType)), text("a")}, "VARCHAR[], VARCHAR -> BOOLEAN"},
		// D-013: the elements compare by the type of the value.
		{"elements that mix types and a text", "list_contains", []Operand{column(mixedList), text("a")}, "VARCHAR[], VARCHAR -> BOOLEAN"},
		{"elements that mix types and a number", "list_contains", []Operand{column(mixedList), whole(1)}, "JSON[], INTEGER -> BOOLEAN"},
		{"texts and a number", "list_contains", []Operand{column(texts), whole(5)}, "list_contains cannot look for the type INTEGER in a list of VARCHAR: look for a value of the type of the elements"},
		{"a text and not a list", "list_contains", []Operand{column(value.VarcharType), text("a")}, "list_contains looks in a list, and this is a text: write text like '%part%'"},
		{"a number and not a list", "list_contains", []Operand{column(value.BigIntType), text("a")}, "list_contains does not take (BIGINT, VARCHAR): write list_contains(list, value)"},

		{"a format of a day", "strptime", []Operand{column(value.VarcharType), text("%d/%m/%Y")}, "VARCHAR, VARCHAR -> TIMESTAMP"},
		{"a format with an offset", "strptime", []Operand{column(value.VarcharType), text("%Y-%m-%d %z")}, "VARCHAR, VARCHAR -> TIMESTAMP WITH TIME ZONE"},
		{"a format with a zone", "try_strptime", []Operand{column(value.VarcharType), text("%Y-%m-%d %Z")}, "VARCHAR, VARCHAR -> TIMESTAMP WITH TIME ZONE"},
		// D-010 and D-013.
		{"a column of nulls", "strptime", []Operand{column(value.NullType), text("%Y")}, "VARCHAR, VARCHAR -> TIMESTAMP"},
		{"a text of a column that mixes types", "strptime", []Operand{column(value.JSONType), text("%Y")}, "VARCHAR, VARCHAR -> TIMESTAMP"},
		{"a format that is a column", "strptime", []Operand{column(value.VarcharType), column(value.VarcharType)}, "the format of strptime has to be a string in the query, because it decides the type of the result: strptime(text, '%Y-%m-%d')"},
		{"a date that is one already", "try_strptime", []Operand{column(value.DateType), text("%Y")}, "try_strptime does not take (DATE, VARCHAR): write try_strptime(text, '%Y-%m-%d')"},
	}
	for _, c := range cases {
		t.Run(c.fn+" of "+c.name, func(t *testing.T) {
			impl, err := bind(t, c.fn, c.args)
			var got string
			if err != nil {
				if de, ok := errors.AsType[*diag.Error](err); !ok || de.Kind != diag.TypeMismatch || de.Span != nil {
					t.Errorf("error %v, want a type-mismatch without a span", err)
				}
				got = err.Error()
			} else {
				var params []string
				for _, p := range impl.Params {
					params = append(params, p.String())
				}
				got = strings.Join(params, ", ") + " -> " + impl.Result.String()
				if impl.AsWritten {
					got += ", as written"
				}
			}
			if got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}

// A HUGEINT that DuckDB has as a DOUBLE (value.Type.DoubleInDuckDB) beside the
// arguments that give another type for a DOUBLE than for a HUGEINT: a quoted
// string that is no whole number, a DECIMAL and a BOOLEAN. marked says that the
// result, or the element of a list that is the result, carries the mark on.
func TestBind_hugeIntThatDuckDBHasAsDouble(t *testing.T) {
	wide := value.HugeIntType
	wide.DoubleInDuckDB = true
	wides, bigs := value.ListOf(wide), value.ListOf(value.HugeIntType)
	const refused = "coalesce cannot mix HUGEINT and BOOLEAN: convert one of them, for example with ::varchar"
	for _, c := range []struct {
		name   string
		fn     string
		args   []Operand
		want   string
		marked bool
	}{
		{"a quoted fraction", "coalesce", []Operand{column(wide), text("0.5")}, "DOUBLE, DOUBLE -> DOUBLE", false},
		{"a quoted fraction before it", "coalesce", []Operand{column(value.BigIntType), text("0.5"), column(wide)}, "DOUBLE, DOUBLE, DOUBLE -> DOUBLE", false},
		{"a quoted infinity", "coalesce", []Operand{column(wide), text("inf")}, "DOUBLE, DOUBLE -> DOUBLE", false},
		{"a DECIMAL", "coalesce", []Operand{column(wide), computed(value.DecimalOf(2, 1))}, "DOUBLE, DOUBLE -> DOUBLE", false},
		{"a quoted whole number", "coalesce", []Operand{column(wide), text("5")}, "HUGEINT, HUGEINT -> HUGEINT", true},
		{"a quoted text", "coalesce", []Operand{column(wide), text("none")}, "HUGEINT, HUGEINT -> HUGEINT", true},
		{"a whole number", "coalesce", []Operand{column(wide), whole(5)}, "HUGEINT, HUGEINT -> HUGEINT", true},
		{"a HUGEINT of DuckDB after it", "coalesce", []Operand{column(wide), column(value.HugeIntType)}, "HUGEINT, HUGEINT -> HUGEINT", true},
		{"a HUGEINT of DuckDB before it", "coalesce", []Operand{column(value.HugeIntType), null(), column(wide)}, "HUGEINT, HUGEINT, HUGEINT -> HUGEINT", true},
		{"a BOOLEAN", "coalesce", []Operand{column(wide), column(value.BooleanType)}, refused, false},
		// Without the mark, DuckDB has a HUGEINT too.
		{"a HUGEINT of DuckDB and a quoted fraction", "coalesce", []Operand{column(value.HugeIntType), text("0.5")}, "HUGEINT, HUGEINT -> HUGEINT", false},
		{"a HUGEINT of DuckDB and a BOOLEAN", "coalesce", []Operand{column(value.HugeIntType), column(value.BooleanType)}, "HUGEINT, HUGEINT -> HUGEINT", false},

		{"a quoted fraction", "list_contains", []Operand{column(wides), text("0.5")}, "DOUBLE[], DOUBLE -> BOOLEAN", false},
		{"a DECIMAL", "list_contains", []Operand{column(wides), computed(value.DecimalOf(2, 1))}, "DOUBLE[], DOUBLE -> BOOLEAN", false},
		{"a quoted whole number", "list_contains", []Operand{column(wides), text("1")}, "HUGEINT[], HUGEINT -> BOOLEAN", false},
		{"a BOOLEAN", "list_contains", []Operand{column(wides), column(value.BooleanType)},
			"list_contains cannot look for the type BOOLEAN in a list of HUGEINT: look for a value of the type of the elements", false},
		{"a HUGEINT of DuckDB and a quoted fraction", "list_contains", []Operand{column(bigs), text("0.5")}, "HUGEINT[], HUGEINT -> BOOLEAN", false},

		{"its list", "list_sum", []Operand{column(wides)}, "HUGEINT[] -> HUGEINT", true},
		{"a list of HUGEINTs of DuckDB", "list_sum", []Operand{column(bigs)}, "HUGEINT[] -> HUGEINT", false},
		{"its list", "list_max", []Operand{column(wides)}, "HUGEINT[] -> HUGEINT", true},
		{"its list", "list_min", []Operand{column(wides)}, "HUGEINT[] -> HUGEINT", true},
		{"its list", "list_sort", []Operand{column(wides)}, "HUGEINT[] -> HUGEINT[]", true},
		{"its list", "list_distinct", []Operand{column(wides)}, "HUGEINT[] -> HUGEINT[]", true},
	} {
		t.Run(c.fn+" of "+c.name, func(t *testing.T) {
			impl, err := bind(t, c.fn, c.args)
			if err != nil {
				if got := err.Error(); got != c.want {
					t.Errorf("got  %s\nwant %s", got, c.want)
				}
				return
			}
			var params []string
			for _, p := range impl.Params {
				params = append(params, p.String())
			}
			if got := strings.Join(params, ", ") + " -> " + impl.Result.String(); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
			result := impl.Result
			if result.Kind == value.KindList {
				result = *result.Elem
			}
			if result.DoubleInDuckDB != c.marked {
				t.Errorf("the result carries the mark of a DOUBLE in DuckDB: %t, want %t", result.DoubleInDuckDB, c.marked)
			}
		})
	}
}

func TestCoalesce_StopsAtTheFirstValue(t *testing.T) {
	impl, err := bind(t, "coalesce", []Operand{whole(0), whole(1), whole(2)})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	args := &lazyArgs{n: 3, failAt: 1}
	got, err := impl.Scalar(args)
	if err != nil || got.Int64() != 0 || len(args.asked) != 1 {
		t.Errorf("coalesce = %v, %v after asking for %v, want 0 after the first argument", got, err, args.asked)
	}
	if _, err := impl.Scalar(&lazyArgs{n: 1, failAt: 0}); err == nil {
		t.Errorf("an argument that is needed fails, and coalesce does not")
	}
}

func TestParseFormat_Errors(t *testing.T) {
	cases := []struct {
		format string
		kind   diag.Kind
		msg    string
	}{
		{"", diag.SQLSyntax, "the format is empty: strptime needs one such as '%Y-%m-%d'"},
		{"%Y-%", diag.SQLSyntax, "the format '%Y-%' ends with a %: write %% for the character itself"},
		{"%Q", diag.SQLSyntax, "strptime does not know %Q in the format '%Q': '%Y-%m-%d %H:%M:%S' has the parts of most dates"},
		{"%Y%年", diag.SQLSyntax, "strptime does not know %年 in the format '%Y%年': '%Y-%m-%d %H:%M:%S' has the parts of most dates"},
		{"%-年", diag.SQLSyntax, "strptime does not know %-年 in the format '%-年': '%Y-%m-%d %H:%M:%S' has the parts of most dates"},
		{"%-Y", diag.SQLSyntax, "strptime does not know %-Y in the format '%-Y': '%Y-%m-%d %H:%M:%S' has the parts of most dates"},
		{"%F", diag.SQLSyntax, "strptime does not know %F in the format '%F': write %Y-%m-%d"},
		{"%H:%M:%S.%n", diag.UnsupportedSyntax, "quern does not read nanoseconds, the %n in the format '%H:%M:%S.%n': it keeps a time to the microsecond, which is %f"},
	}
	for _, c := range cases {
		t.Run(c.format, func(t *testing.T) {
			_, err := ParseFormat(c.format)
			de, ok := errors.AsType[*diag.Error](err)
			if !ok {
				t.Fatalf("ParseFormat error = %v, want a *diag.Error", err)
			}
			if de.Kind != c.kind || de.Message != c.msg {
				t.Errorf("got  %s %q\nwant %s %q", de.Kind, de.Message, c.kind, c.msg)
			}
		})
	}
}

// The tests that compare every directive with DuckDB are in test/parity. These
// are the values once more, and why a text does not fit.
func TestFormat_Parse(t *testing.T) {
	cases := []struct {
		format, text string
		// want is the value in UTC, or the end of the message.
		want string
	}{
		{"%d/%m/%Y", "16/12/2026", "2026-12-16 00:00:00"},
		{"%d/%m/%y %I:%M %p", " 6/1/69 12:05 am ", "1969-01-06 00:05:00"},
		{"%a, %d %b %Y %H:%M:%S %Z", "Wed, 16 Dec 2026 17:10:00 JST", "2026-12-16 08:10:00+00"},
		{"%Y-%m-%dT%H:%M:%S.%f%z", "2026-12-16T17:10:00.25-0330", "2026-12-16 20:40:00.25+00"},
		{"%Y-%m-%d %H:%M %Z", "2026-07-01 00:00 gmt+0930", "2026-06-30 14:30:00+00"},
		{"%Y-%m-%d %H:%M %Z", "2026-07-01 00:00 UTC-3", "2026-07-01 03:00:00+00"},
		{"%G-%V-%u", "2026-01-1", "2025-12-29 00:00:00"},
		{"%Y-%j", "2026-60", "2026-03-01 00:00:00"},

		{"%d/%m/%Y", "12/16/2026", "at '16/2026', a month is from 1 to 12"},
		{"%d/%m/%Y", "16-12-2026", "at '-12-2026', the format has '/'"},
		{"%Y年%m月", "2026年12時", "at '時', the format has '月'"},
		{"%z%-d", "+095 ", "at '+095 ', %z is an offset such as +09:00"},
		{"%d/%m/%Y", "16/12/", "at its end, there is no number for %Y"},
		{"%d/%m/%Y", "16/12/2026 17:10", "at '17:10', the format has already ended"},
		{"%d %b %Y", "16 Foo 2026", "at 'Foo 2026', %b is the short name of a month, such as Jan"},
		{"%Y-%m-%d", "2026-02-30", "that month has no day 30"},
		{"%H:%M %p", "13:00 PM", "an hour with AM or PM is at most 12"},
		{"%H %Z", "7 Nowhere", "there is no time zone Nowhere"},
		{"%Y", "epoch now", "at 'now', epoch stands alone"},
	}
	for _, c := range cases {
		t.Run(c.format+" "+c.text, func(t *testing.T) {
			f, err := ParseFormat(c.format)
			if err != nil {
				t.Fatalf("ParseFormat: %v", err)
			}
			v, err := f.Parse(c.text)
			tried, ok := f.TryParse(c.text)
			if ok != (err == nil) || value.Compare(v, tried) != 0 {
				t.Errorf("Parse = %v, %v, and TryParse = %v, %v", v, err, tried, ok)
			}
			got, want := v.Text(), c.want
			if err != nil {
				got, want = err.Error(), "the string '"+c.text+"' does not fit the format '"+c.format+"': "+c.want
			}
			if got != want {
				t.Errorf("got  %s\nwant %s", got, want)
			}
		})
	}
}

// Every name in zones.txt has a zone in Go.
func TestZones(t *testing.T) {
	for name := range knownZones() {
		if _, ok := zoneNamed(name); !ok {
			t.Errorf("there is no zone for %s", name)
		}
	}
	if len(knownZones()) != 625 {
		t.Errorf("%d zones, want 625", len(knownZones()))
	}
}

// The rules are about a year without a month and an hour without a minute, so a
// format of a time alone and the days and weeks of a year are left alone.
func TestFormat_monthForMinute(t *testing.T) {
	for format, instead := range map[string]string{
		"%Y-%M-%d":       "%Y-%m-%d",
		"%Y%M%d":         "%Y%m%d",
		"%d/%M/%y":       "%d/%m/%y",
		"%Y-%M-%d %H:%M": "%Y-%m-%d %H:%M",
		"%H:%M %d.%M.%Y": "%H:%M %d.%m.%Y",
		"%Y-%-M-%-d":     "%Y-%-m-%-d",
		"%G-%M":          "%G-%m",
		"%Y %H:%M":       "none",
		"%Y %X":          "none",

		"%Y-%m-%d %H:%m":    "%Y-%m-%d %H:%M",
		"%H:%m %d.%m.%Y":    "%H:%M %d.%m.%Y",
		"%m/%d %I:%-m %p":   "%m/%d %I:%-M %p",
		"%Y-%m-%d %H %m":    "%Y-%m-%d %H %M",
		"%m-%d %H Uhr %d%m": "none",

		"%Y-%m-%d":       "",
		"%Y-%m-%d %H:%M": "",
		"%M:%S":          "",
		"%H:%M":          "",
		"%Y-%b-%d %H:%M": "",
		"%Y-%j %H:%M":    "",
		"%Y-%U-%w %H:%M": "",
		"%G-%V-%u %H:%M": "",
		"%c":             "",
		"%x %X":          "",
		"%m %m":          "",
		"%Y %%M":         "",
	} {
		f, err := ParseFormat(format)
		if err != nil {
			t.Errorf("%s: %v", format, err)
			continue
		}
		got := ""
		if m, ok := errors.AsType[*Mistake](f.monthForMinute(1)); ok {
			if got = "none"; m.Instead != nil {
				got = strings.Trim(m.Instead[1], "'")
			}
		}
		if got != instead {
			t.Errorf("%s: the format to write instead is %q, want %q", format, got, instead)
		}
	}
	for format, want := range map[string]string{
		"%Y-%M-%d":       "%M in the format '%Y-%M-%d' is the minute, and the format has no month: %m is the month",
		"%Y-%m-%d %H:%m": "%m in the format '%Y-%m-%d %H:%m' is the month, and the format has it twice and no minute: %M is the minute",
	} {
		_, err := bind(t, "try_strptime", []Operand{column(value.VarcharType), text(format)})
		m, ok := errors.AsType[*Mistake](err)
		if !ok || m.Err.Kind != diag.SQLSyntax || m.Err.Message != want || m.Arg != 1 {
			t.Errorf("%s: the error is %v, want %s about the second argument", format, err, want)
		}
	}
}
