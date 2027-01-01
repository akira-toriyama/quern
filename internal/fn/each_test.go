package fn

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// entriesOf runs json_each over one value of the type t, as the binder and the
// executor do, and returns the type of the column value and the entries, each
// as `key value type`. A value has the text that it was read from where it kept
// one, as it is printed.
func entriesOf(t *testing.T, typ value.Type, v value.Value) (value.Type, []string, error) {
	t.Helper()
	impl, err := JSONEach.Bind([]Operand{{Type: typ, PerRow: true}})
	if err != nil {
		return value.Type{}, nil, err
	}
	from := typ
	if from.Kind == value.KindStringLiteral {
		from = value.VarcharType
	}
	arg, err := value.Cast(v, from, impl.Params[0], callZone)
	if err != nil {
		return value.Type{}, nil, err
	}
	out, err := impl.Scalar(inZone{Values{arg}, callZone})
	if err != nil {
		return value.Type{}, nil, err
	}
	entry := *impl.Result.Elem
	if out.IsNull() {
		return entry.Fields[1].Type, nil, nil
	}
	entries := []string{}
	for _, e := range out.Elems() {
		fields := e.Elems()
		texts := make([]string, len(fields))
		for i, f := range fields {
			texts[i] = f.Text()
			if src, ok := f.Source(); ok {
				texts[i] = src
			}
		}
		entries = append(entries, strings.Join(texts, " "))
	}
	return entry.Fields[1].Type, entries, nil
}

func TestJSONEach(t *testing.T) {
	field := func(name string, t value.Type) value.Field { return value.Field{Name: name, Type: t} }
	written := func(text string, v value.Value) value.Value { return v.WithSource(text) }
	day, _ := value.Cast(value.Varchar("2026-01-02"), value.VarcharType, value.DateType, callZone)
	counts := value.StructOf(field("x", value.BigIntType), field("y", value.BigIntType))
	sizes := value.StructOf(field("a", value.BigIntType), field("b", value.DoubleType))
	various := value.StructOf(field("s", value.VarcharType), field("n", value.BigIntType), field("d", value.DateType), field("o", counts))
	days := value.StructOf(field("a", value.DateType), field("b", value.DateType))
	nested := value.StructOf(field("p", value.StructOf(field("n", value.BigIntType))), field("q", value.StructOf(field("n", value.DoubleType), field("s", value.VarcharType))))
	cases := []struct {
		name string
		typ  value.Type
		v    value.Value
		// value is the type of the column value, and entries are `key value type`.
		value   string
		entries []string
	}{
		{"an object", counts, value.Struct([]value.Value{value.BigInt(10), value.BigInt(9)}), "BIGINT", []string{"x 10 UBIGINT", "y 9 UBIGINT"}},
		{"a key that the row does not have gives no entry", counts, value.Struct([]value.Value{value.Null, value.BigInt(-9)}), "BIGINT", []string{"y -9 BIGINT"}},
		{"a key whose value is null gives one", counts, value.Struct([]value.Value{value.JSONNull, value.BigInt(9)}), "BIGINT", []string{"x null NULL", "y 9 UBIGINT"}},
		{"an object without a key", counts, value.Struct([]value.Value{value.Null, value.Null}), "BIGINT", []string{}},
		{"NULL", counts, value.Null, "BIGINT", nil},
		{"numbers of two types keep what the input wrote", sizes, value.Struct([]value.Value{written("1", value.BigInt(1)), written("2.50", value.Double(2.5))}), "DOUBLE",
			[]string{"a 1 UBIGINT", "b 2.50 DOUBLE"}},
		{"values of several shapes are JSON", various,
			value.Struct([]value.Value{value.Varchar("x"), written("7", value.BigInt(7)), written("2026-01-02", day), written(`{"x":1}`, value.Struct([]value.Value{value.BigInt(1), value.Null}))}),
			"JSON", []string{`s "x" VARCHAR`, "n 7 UBIGINT", `d "2026-01-02" VARCHAR`, `o {"x":1} OBJECT`}},
		{"dates stay dates, and JSON has them as strings", days, value.Struct([]value.Value{written("2026-01-02", day), value.JSONNull}), "DATE",
			[]string{"a 2026-01-02 VARCHAR", "b null NULL"}},
		{"objects get the keys of each other", nested,
			value.Struct([]value.Value{written(`{"n":1}`, value.Struct([]value.Value{written("1", value.BigInt(1))})), value.Null}),
			"STRUCT(n DOUBLE, s VARCHAR)", []string{`p {"n":1} OBJECT`}},
		{"a list has its places as keys", value.ListOf(value.VarcharType), value.List([]value.Value{value.Varchar("a"), value.JSONNull, value.Varchar("c")}), "VARCHAR",
			[]string{"0 a VARCHAR", "1 null NULL", "2 c VARCHAR"}},
		{"an empty list", value.ListOf(value.VarcharType), value.List(nil), "VARCHAR", []string{}},
		{"a number is one entry without a key", value.BigIntType, value.BigInt(5), "BIGINT", []string{"NULL 5 UBIGINT"}},
		{"a boolean", value.BooleanType, value.Boolean(false), "BOOLEAN", []string{"NULL false BOOLEAN"}},
		{"a date", value.DateType, written("2026-01-02", day), "DATE", []string{"NULL 2026-01-02 VARCHAR"}},
		{"a text holds JSON: an object", value.VarcharType, value.Varchar(`{"k": [1, 2.50,  {"a" : "\u65e5"}], "n": null}`), "JSON", []string{`k [1,2.50,{"a":"日"}] ARRAY`, "n null NULL"}},
		{"a text holds JSON: an array", value.VarcharType, value.Varchar(`[7, "x"]`), "JSON", []string{"0 7 UBIGINT", `1 "x" VARCHAR`}},
		{"a text holds JSON: a number", value.VarcharType, value.Varchar("1.5"), "JSON", []string{"NULL 1.5 DOUBLE"}},
		{"a JSON of a column that mixes types", value.JSONType, value.JSON(`{"a":"x"}`), "JSON", []string{`a "x" VARCHAR`}},
		{"a place that is null in every row", value.NullType, value.Null, `"NULL"`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			typ, entries, err := entriesOf(t, c.typ, c.v)
			if err != nil {
				t.Fatal(err)
			}
			if typ.String() != c.value {
				t.Errorf("the type of value is %s, want %s", typ, c.value)
			}
			if (entries == nil) != (c.entries == nil) || strings.Join(entries, "; ") != strings.Join(c.entries, "; ") {
				t.Errorf("the entries are %q, want %q", entries, c.entries)
			}
		})
	}
}

func TestJSONEach_Errors(t *testing.T) {
	five := value.BigInt(5)
	cases := []struct {
		name string
		args []Operand
		kind diag.Kind
	}{
		{"no argument", nil, diag.TypeMismatch},
		{"two arguments", []Operand{{Type: value.JSONType}, {Type: value.VarcharType}}, diag.TypeMismatch},
		{"a whole number of the query, as DuckDB refuses it", []Operand{{Type: value.BigIntType, Const: &five}}, diag.TypeMismatch},
		{"a MAP", []Operand{{Type: value.MapOf(value.VarcharType, value.BigIntType)}}, diag.UnsupportedSyntax},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := JSONEach.Bind(c.args)
			if err == nil {
				t.Fatal("Bind gives no error")
			}
			if de := asDiag(t, err); de.Kind != c.kind {
				t.Errorf("the error is %s (%s), want %s", de.Kind, de.Message, c.kind)
			}
		})
	}
	if _, _, err := entriesOf(t, value.VarcharType, value.Varchar("web")); err == nil || asDiag(t, err).Kind != diag.Conversion {
		t.Errorf("a text that is no JSON: the error is %v, want %s", err, diag.Conversion)
	}
}

// The entries have the columns of EachColumns, which the plan spreads over the
// row in that order.
func TestJSONEach_ColumnsOfAnEntry(t *testing.T) {
	impl, err := JSONEach.Bind([]Operand{{Type: value.JSONType}})
	if err != nil {
		t.Fatal(err)
	}
	fields := impl.Result.Elem.Fields
	if len(fields) != len(EachColumns) {
		t.Fatalf("an entry has %d fields, want %d", len(fields), len(EachColumns))
	}
	for i, f := range fields {
		if f.Name != EachColumns[i] {
			t.Errorf("field %d is %s, want %s", i, f.Name, EachColumns[i])
		}
	}
}

// A row of the input keeps the keys that it has, and a row that a query makes
// has every column.
func TestRowOf(t *testing.T) {
	columns := []value.Field{{Name: "id", Type: value.VarcharType}, {Name: "n", Type: value.BigIntType}, {Name: "s", Type: value.VarcharType}}
	args := Values{value.Varchar("a"), value.Null, value.JSONNull}
	for _, made := range []bool{false, true} {
		impl := RowOf(columns, made)
		if got := impl.Result.String(); got != "STRUCT(id VARCHAR, n BIGINT, s VARCHAR)" {
			t.Errorf("the type of the row is %s", got)
		}
		row, err := impl.Scalar(args)
		if err != nil {
			t.Fatal(err)
		}
		fields := row.Elems()
		if len(fields) != 3 || fields[0].Str() != "a" {
			t.Fatalf("the row is %v", fields)
		}
		if got := fields[1].IsMissing(); got == made {
			t.Errorf("made %v: the key that is not there is missing: %v", made, got)
		}
		if fields[2].IsMissing() || !fields[2].IsNull() {
			t.Errorf("made %v: the key that is null is %v, want a null that is there", made, fields[2])
		}
	}
	if !args[1].IsMissing() {
		t.Error("RowOf changed its arguments")
	}
}
