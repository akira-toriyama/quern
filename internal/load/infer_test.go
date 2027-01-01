package load

import (
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/value"
)

func load(t *testing.T, input string, opts Options) *Input {
	t.Helper()
	in, err := Read(strings.NewReader(input), opts)
	if err != nil {
		t.Fatalf("Read(%s): %v", input, err)
	}
	return in
}

// The keys inside a column that mixes types are in its type, in every spelling
// and in the order in which they first appear.
func TestRead_KeysOfAMixedColumn(t *testing.T) {
	in := load(t, `[{"v":{"b":1,"a":{"x":1}}},{"v":7},{"v":{"A":2,"a":{"y":[{"z":1},2]}}},{"v":[{"k":1}]}]`, Options{})
	var keys func(value.Type) string
	keys = func(typ value.Type) string {
		if typ.Kind != value.KindJSON {
			t.Errorf("a place in a mixed column has the type %s", typ)
		}
		var out []string
		for _, f := range typ.Fields {
			out = append(out, f.Name+keys(f.Type))
		}
		if typ.Elem != nil {
			out = append(out, "[]"+keys(*typ.Elem))
		}
		if len(out) == 0 {
			return ""
		}
		return "(" + strings.Join(out, " ") + ")"
	}
	typ := in.Table.Columns[0].Type
	if got, want := keys(typ), "(b a(x y([](z))) A [](k))"; got != want {
		t.Errorf("keys %s, want %s", got, want)
	}
	if !typ.Equal(value.JSONType) || typ.String() != "JSON" {
		t.Errorf("the type %s is not equal to JSON", typ)
	}
}

// What a value remembers of the input (D-006, D-012).
func TestRead_Sources(t *testing.T) {
	in := load(t, `[{"n":12.50,"o":{"a":1,"at":"2026-12-16T17:10:00Z"},"l":[1.0,"\/"]},{"n":null,"o":{"at":null}},{"o":{}}]`, Options{})
	rows := in.Table.Rows
	cases := []struct {
		name   string
		v      value.Value
		source string
	}{
		{"a number", rows[0][0], "12.50"},
		{"an object", rows[0][1], `{"a":1,"at":"2026-12-16T17:10:00Z"}`},
		{"a number in an object", rows[0][1].Elems()[0], "1"},
		{"a time in an object", rows[0][1].Elems()[1], "2026-12-16T17:10:00Z"},
		{"a list", rows[0][2], `[1.0,"/"]`},
		{"an object without its keys", rows[2][1], `{}`},
	}
	for _, c := range cases {
		if got, _ := c.v.Source(); got != c.source {
			t.Errorf("%s has the source %q, want %q", c.name, got, c.source)
		}
	}
	for _, c := range []struct {
		name    string
		v       value.Value
		missing bool
	}{
		{"n is null", rows[1][0], false},
		{"no key n", rows[2][0], true},
		{"o.a is missing", rows[1][1].Elems()[0], true},
		{"o.at is null", rows[1][1].Elems()[1], false},
	} {
		if !c.v.IsNull() || c.v.IsMissing() != c.missing {
			t.Errorf("%s: IsNull %v, IsMissing %v, want a NULL with IsMissing %v", c.name, c.v.IsNull(), c.v.IsMissing(), c.missing)
		}
	}
}

// A cast reads fewer spaces around a time than the inference does, and a value
// that it does not read would become NULL.
func TestRead_SpacesAroundATime(t *testing.T) {
	for _, c := range []struct{ input, typ, last string }{
		{`["2026-12-16 17:10:00\n"]`, "TIMESTAMP", "2026-12-16 17:10:00"},
		{`["2026-12-16T17:10:00Z","2026-12-16T17:10:00Z\n"]`, "TIMESTAMP WITH TIME ZONE", "2026-12-16 17:10:00+00"},
		{`["2026-12-16T17:10:00Z"," inf"]`, "TIMESTAMP WITH TIME ZONE", "infinity"},
		{`["2026-12-16T17:10:00Z","inf "]`, "VARCHAR", "inf "},
	} {
		table := load(t, c.input, Options{}).Table
		typ := table.Columns[0].Type
		last, err := value.Cast(table.Rows[len(table.Rows)-1][0], typ, value.VarcharType, nil)
		if err != nil || typ.String() != c.typ || last.Str() != c.last {
			t.Errorf("%s: the last value of the %s is %q, %v, want %q of a %s", c.input, typ, last.Str(), err, c.last, c.typ)
		}
	}
}

func TestRead_Exclude(t *testing.T) {
	const rows = `[{"id":1,"body":"long","Body":"x"},{"id":2}]`
	cases := []struct {
		name  string
		input string
		opts  Options
		want  string
	}{
		{"only the same spelling", rows, Options{Exclude: []string{"body"}}, "id BIGINT | Body VARCHAR\n1 | x\n2 | NULL"},
		{"a key that no row has", rows, Options{Exclude: []string{"BODY"}}, "id BIGINT | body VARCHAR | Body VARCHAR\n1 | long | x\n2 | NULL | NULL"},
		{"of some columns", rows, Options{Columns: []string{"id", "body"}, Exclude: []string{"body"}}, "id BIGINT | Body VARCHAR\n1 | x\n2 | NULL"},
		{"rows that are no objects", `[1,{"body":2}]`, Options{Exclude: []string{"body"}}, "\n\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := shape(load(t, c.input, c.opts)); got != c.want {
				t.Errorf("loaded:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

// What --describe can say about why a column has its type.
// bite-exempt: pins the counts as they are; the change to it only drops one that nothing read
func TestRead_Seen(t *testing.T) {
	in := load(t, `[{"d":"2026-12-16T08:00:00.123456789Z","n":9007199254740993,"v":1},
		{"d":"2026-12-16 08:00:00+09:00","n":0.5},
		{"d":"unknown","v":"x"},{"d":null,"n":2,"v":[{"k":true}]}]`, Options{})
	d, n, v := in.Table.Seen[0], in.Table.Seen[1], in.Table.Seen[2]
	if got := in.Table.Columns[0].Type; !got.Equal(value.VarcharType) {
		t.Fatalf("d is a %s", got)
	}
	if d.Strings != 3 || d.Nulls != 1 || !slices.Equal(d.Offsets, []string{"Z", "+09:00"}) {
		t.Errorf("d: %+v", d)
	}
	for _, r := range d.Readings {
		count, missed := 0, value.Example{Row: 0, Text: `"2026-12-16T08:00:00.123456789Z"`}
		if r.Kind == value.KindTimestampTZ {
			count, missed = 2, value.Example{Row: 2, Text: `"unknown"`}
		}
		if r.Count != count || r.Missed == nil || *r.Missed != missed {
			t.Errorf("reading %+v missed %+v, want %d and %+v", r, r.Missed, count, missed)
		}
	}
	if n.Rounded != 1 || n.FirstRounded == nil || *n.FirstRounded != (value.Example{Row: 0, Text: "9007199254740993"}) || n.Mixed != nil {
		t.Errorf("n: %+v", n)
	}
	if v.Mixed == nil || *v.Mixed != (value.Example{Row: 2, Text: `"x"`}) || v.Numbers != 1 || v.Strings != 1 || v.Lists != 1 {
		t.Errorf("v: %+v, mixed %+v", v, v.Mixed)
	}
	if v.Elem == nil || v.Elem.Objects != 1 || len(v.Elem.Fields) != 1 || v.Elem.Fields[0].Booleans != 1 {
		t.Errorf("inside v: %+v", v.Elem)
	}
}

func TestHugeInt(t *testing.T) {
	for _, text := range []string{"0", "-1", "18446744073709551615", "18446744073709551616", "-18446744073709551616", "-18446744073709551617",
		"170141183460469231731687303715884105727", "-170141183460469231731687303715884105728"} {
		if got := hugeInt(text).Text(); got != text {
			t.Errorf("hugeInt(%s) = %s", text, got)
		}
	}
	for text, want := range map[string]numberSet{
		"9223372036854775807": notNegative, "9223372036854775808": notNegative | pastBigInt,
		"18446744073709551615": notNegative | pastBigInt, "18446744073709551616": notNegative | pastBigInt | past64Bits,
		"-9223372036854775808": negative, "-9223372036854775809": negative | pastBigInt | past64Bits, "-0": negative,
		"170141183460469231731687303715884105727": notNegative | pastBigInt | past64Bits, "170141183460469231731687303715884105728": double,
		"-170141183460469231731687303715884105728": negative | pastBigInt | past64Bits, "-170141183460469231731687303715884105729": double,
		"1.0": double, "1e3": double, "NaN": double, "-Infinity": double,
	} {
		if got := numberOf(text); got != want {
			t.Errorf("numberOf(%s) = %b, want %b", text, got, want)
		}
	}
}

// A place of whole numbers is a DOUBLE in DuckDB as soon as one of them is
// outside 64 bits. Here it is a HUGEINT with the mark of that, in a column, in
// a field and in a list. The answers of DuckDB are in testdata/infer/numbers.json.
func TestRead_HugeIntThatDuckDBHasAsDouble(t *testing.T) {
	for _, c := range []struct {
		values string
		want   bool
	}{
		{`5, 1`, false}, // a BIGINT
		{`-5, 1`, false},
		{`18446744073709551615, 1`, false},
		{`-9223372036854775808, 9223372036854775808`, false},
		{`18446744073709551616, 1`, true},
		{`1, null, 18446744073709551616`, true},
		{`-9223372036854775809, 1`, true},
		{`10000000000000000000000000000000000000, 1, 0`, true},
		{`18446744073709551616, 0.5`, false}, // a DOUBLE
	} {
		var rows []string
		for v := range strings.SplitSeq(c.values, ", ") {
			rows = append(rows, `{"n":`+v+`,"o":{"n":`+v+`},"l":[`+v+`]}`)
		}
		in := load(t, "["+strings.Join(rows, ",")+"]", Options{})
		n, o, l := in.Table.Columns[0].Type, in.Table.Columns[1].Type, in.Table.Columns[2].Type
		for name, typ := range map[string]value.Type{"the column": n, "the field": o.Fields[0].Type, "the element": *l.Elem} {
			if typ.DoubleInDuckDB != c.want {
				t.Errorf("%s: %s is a %s with the mark %t, want %t", c.values, name, typ, typ.DoubleInDuckDB, c.want)
			}
			if c.want && typ.Kind != value.KindHugeInt {
				t.Errorf("%s: %s is a %s, want a HUGEINT", c.values, name, typ)
			}
		}
	}
}

// A place that is null in every row is a "NULL" in DuckDB too, and has the mark
// of that: in a column, in a field and in a list. What a list without an element
// holds is a NULL here and a JSON in DuckDB, and has none. An object without a
// key in any row is a JSON in DuckDB too, and here an object: a STRUCT without
// fields (D-009), also where some rows have null in its place. The answers of
// DuckDB are in testdata/parity/subquery.json, where a condition on the one goes
// into a query in FROM and one on the other does not.
func TestRead_NullThatDuckDBHasAsNull(t *testing.T) {
	for _, c := range []struct {
		values string
		want   string
	}{
		{`null, null`, `a "NULL" in DuckDB too`},
		{`null`, `a "NULL" in DuckDB too`},
		{`{}, {}`, "an object without a key"},
		{`null, {}`, "an object without a key"},
		{`{}, null`, "an object without a key"},
	} {
		var rows []string
		for v := range strings.SplitSeq(c.values, ", ") {
			rows = append(rows, `{"n":`+v+`,"o":{"n":`+v+`},"l":[`+v+`]}`)
		}
		in := load(t, "["+strings.Join(rows, ",")+"]", Options{})
		n, o, l := in.Table.Columns[0].Type, in.Table.Columns[1].Type, in.Table.Columns[2].Type
		for name, typ := range map[string]value.Type{"the column": n, "the field": o.Fields[0].Type, "the element": *l.Elem} {
			got := typ.String()
			switch {
			case typ.Kind == value.KindNull && typ.NullInDuckDB:
				got = `a "NULL" in DuckDB too`
			case typ.NoKeys() && !typ.NullInDuckDB:
				got = "an object without a key"
			}
			if got != c.want {
				t.Errorf("%s: %s is %s, want %s", c.values, name, got, c.want)
			}
		}
	}

	// A key that some rows leave out is null there, and what a list without an
	// element holds is no value at all.
	in := load(t, `[{"id":1,"gone":null,"refs":[],"nones":[]},{"id":2,"refs":[],"nones":[null]}]`, Options{})
	for name, want := range map[string]bool{"gone": true, "refs": false, "nones": true} {
		at := slices.IndexFunc(in.Table.Columns, func(f value.Field) bool { return f.Name == name })
		typ := in.Table.Columns[at].Type
		if typ.Elem != nil {
			typ = *typ.Elem
		}
		if typ.Kind != value.KindNull || typ.NullInDuckDB != want {
			t.Errorf("%s is a %s with the mark %t, want a \"NULL\" with the mark %t", name, typ, typ.NullInDuckDB, want)
		}
	}
}

// Every type that the values give has the mark of a value of the input, also
// inside a list, an object and a column that mixes types (D-022).
func TestRead_TypesOfTheInputAreInferred(t *testing.T) {
	in := load(t, `[{"due":"2026-12-16","steps":[{"due":"2026-12-17","n":1}],"m":[1,{"k":"x"}],"none":null}]`, Options{})
	var walk func(at string, typ value.Type)
	walk = func(at string, typ value.Type) {
		if !typ.Inferred {
			t.Errorf("%s is a %s without the mark", at, typ)
		}
		if typ.Elem != nil {
			walk(at+"[]", *typ.Elem)
		}
		for _, f := range typ.Fields {
			walk(at+"."+f.Name, f.Type)
		}
	}
	for _, col := range in.Table.Columns {
		walk(col.Name, col.Type)
	}
}

// A value in the last row counts as much as one in the first. DuckDB decides
// from 2,048 rows at a time (D-014).
func TestRead_LastRowDecides(t *testing.T) {
	for _, c := range []struct{ first, last, want string }{
		{`1`, `0.5`, "DOUBLE"},
		{`1`, `"x"`, "JSON"},
		{`"2026-12-16 17:10:00"`, `"2026-12-16T17:10:00"`, "VARCHAR"},
		{`"17:10"`, `"2026-12-16"`, "VARCHAR"},
		{`{"a":1}`, `{"b":"x"}`, "STRUCT(a BIGINT, b VARCHAR)"},
	} {
		in := load(t, "["+strings.Repeat(`{"v":`+c.first+"},", 2048)+`{"v":`+c.last+"}]", Options{})
		if got := in.Table.Columns[0].Type.String(); got != c.want {
			t.Errorf("2048 rows of %s and then %s are a %s, want %s", c.first, c.last, got, c.want)
		}
	}
}
