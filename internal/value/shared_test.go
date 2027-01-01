package value

import "testing"

// inferred is t as package load marks the type of a place of the input.
func inferred(t Type) Type {
	t.Inferred = true
	return t
}

func TestSharedType(t *testing.T) {
	object := func(fields ...Field) Type { return StructOf(fields...) }
	key := func(name string, t Type) Field { return Field{Name: name, Type: t} }
	nullInDuckDB := Type{Kind: KindNull, NullInDuckDB: true}
	cases := []struct {
		name  string
		types []Type
		want  string
	}{
		{"one type", []Type{BigIntType, BigIntType}, "BIGINT"},
		{"whole numbers of two widths", []Type{BigIntType, HugeIntType}, "HUGEINT"},
		{"a whole number and a fraction", []Type{BigIntType, DoubleType, BigIntType}, "DOUBLE"},
		{"strings", []Type{VarcharType, VarcharType}, "VARCHAR"},
		{"dates", []Type{DateType, DateType}, "DATE"},
		{"a date and a string", []Type{DateType, VarcharType}, "VARCHAR"},
		{"a date and a time", []Type{DateType, TimestampType}, "VARCHAR"},
		{"a UUID and a date", []Type{UUIDType, DateType}, "VARCHAR"},
		{"a string of the query", []Type{StringLiteralType}, "VARCHAR"},
		{"booleans", []Type{BooleanType, BooleanType}, "BOOLEAN"},
		{"a number and a string", []Type{BigIntType, VarcharType}, "JSON"},
		{"a boolean and a number", []Type{BooleanType, BigIntType}, "JSON"},
		{"a JSON", []Type{JSONType, JSONType}, "JSON"},
		{"a JSON and a number", []Type{BigIntType, JSONType}, "JSON"},
		{"a place that is null in every row does not count", []Type{nullInDuckDB, BigIntType, NullType}, "BIGINT"},
		{"only places that are null in every row", []Type{nullInDuckDB, nullInDuckDB}, `"NULL"`},
		{"no place", nil, `"NULL"`},
		{"lists", []Type{ListOf(BigIntType), ListOf(DoubleType)}, "DOUBLE[]"},
		{"a list without an element in any row", []Type{ListOf(NullType), ListOf(VarcharType)}, "VARCHAR[]"},
		{"lists of two shapes", []Type{ListOf(BigIntType), ListOf(VarcharType)}, "JSON[]"},
		{"a list and a number", []Type{ListOf(BigIntType), BigIntType}, "JSON"},
		{"objects have the keys of all", []Type{object(key("n", BigIntType), key("s", VarcharType)), object(key("t", DateType), key("n", DoubleType))},
			"STRUCT(n DOUBLE, s VARCHAR, t DATE)"},
		{"objects with a key of two shapes", []Type{object(key("n", BigIntType)), object(key("n", VarcharType))}, "STRUCT(n JSON)"},
		{"an object without a key in any row", []Type{NullType, object(key("n", BigIntType))}, "STRUCT(n BIGINT)"},
		{"keys that differ in case are two", []Type{object(key("n", BigIntType)), object(key("N", VarcharType))}, "STRUCT(n BIGINT, N VARCHAR)"},
		{"an object and a string", []Type{object(key("n", BigIntType)), VarcharType}, "JSON"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := SharedType(c.types).String(); got != c.want {
				t.Errorf("SharedType(%v) = %s, want %s", c.types, got, c.want)
			}
		})
	}
}

// A "NULL" is one of DuckDB only where every place is one: an object or a list
// that is empty in every row is a JSON there.
func TestSharedType_NullInDuckDB(t *testing.T) {
	nullInDuckDB := Type{Kind: KindNull, NullInDuckDB: true}
	cases := []struct {
		types []Type
		want  bool
	}{
		{[]Type{nullInDuckDB, nullInDuckDB}, true},
		{[]Type{nullInDuckDB, NullType}, false},
		{[]Type{NullType}, false},
		{nil, false},
	}
	for _, c := range cases {
		if got := SharedType(c.types); got.Kind != KindNull || got.NullInDuckDB != c.want {
			t.Errorf("SharedType(%v) = %+v, want a NULL with NullInDuckDB %v", c.types, got, c.want)
		}
	}
}

// The mark of a value of the input stays where every place has it, so that the
// column is compared as a column of the input is.
func TestSharedType_Inferred(t *testing.T) {
	cases := []struct {
		name  string
		types []Type
		want  bool
	}{
		{"every place", []Type{inferred(DateType), inferred(DateType)}, true},
		{"one place is made by the query", []Type{inferred(DateType), DateType}, false},
		{"a place that does not count", []Type{inferred(DateType), NullType}, true},
		{"numbers", []Type{inferred(BigIntType), inferred(DoubleType)}, true},
		{"strings of two types", []Type{inferred(DateType), inferred(VarcharType)}, true},
		{"two shapes", []Type{inferred(BigIntType), inferred(VarcharType)}, true},
		{"two shapes, one made by the query", []Type{inferred(BigIntType), VarcharType}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := SharedType(c.types); got.Inferred != c.want {
				t.Errorf("SharedType(%v).Inferred = %v, want %v", c.types, got.Inferred, c.want)
			}
		})
	}
}

// The JSON of values of several shapes knows the keys of the objects among them
// and what the lists hold, as the type of a column that mixes types does.
func TestSharedType_JSONKnowsWhatIsInside(t *testing.T) {
	got := SharedType([]Type{
		StructOf(Field{Name: "n", Type: BigIntType}, Field{Name: "o", Type: StructOf(Field{Name: "k", Type: VarcharType})}),
		ListOf(StructOf(Field{Name: "e", Type: DateType})),
		VarcharType,
	})
	if got.Kind != KindJSON || len(got.Fields) != 2 || got.Fields[0].Name != "n" || got.Fields[1].Name != "o" {
		t.Fatalf("SharedType = %+v, want a JSON with the keys n and o", got)
	}
	if inside := got.Fields[1].Type; inside.Kind != KindJSON || len(inside.Fields) != 1 || inside.Fields[0].Name != "k" {
		t.Errorf("the key o = %+v, want a JSON with the key k", inside)
	}
	if got.Elem == nil || got.Elem.Kind != KindJSON || len(got.Elem.Fields) != 1 || got.Elem.Fields[0].Name != "e" {
		t.Errorf("the element = %+v, want a JSON with the key e", got.Elem)
	}
}

func TestShared(t *testing.T) {
	zone := &Zone{}
	day, _ := Cast(Varchar("2026-01-02"), VarcharType, DateType, zone)
	written := day.WithSource("2026-01-02")
	point := StructOf(Field{Name: "n", Type: BigIntType}, Field{Name: "s", Type: VarcharType})
	wide := StructOf(Field{Name: "n", Type: DoubleType}, Field{Name: "s", Type: VarcharType}, Field{Name: "t", Type: DateType})
	cases := []struct {
		name     string
		v        Value
		from, to Type
		want     string // the text of the value, or of its source where it has one
		kind     Kind
	}{
		{"the same type", BigInt(5), BigIntType, BigIntType, "5", KindBigInt},
		{"NULL", Null, BigIntType, DoubleType, "NULL", KindNull},
		{"a null of the input stays one", JSONNull, BigIntType, VarcharType, "null", KindNull},
		{"a whole number among fractions keeps its text", BigInt(1).WithSource("1"), BigIntType, DoubleType, "1", KindDouble},
		{"a whole number that the query made", BigInt(1), BigIntType, DoubleType, "1.0", KindDouble},
		{"a date among strings is the string of the input", written, DateType, VarcharType, "2026-01-02", KindVarchar},
		{"a date that the query made, among strings", day, DateType, VarcharType, "2026-01-02", KindVarchar},
		{"a number among other shapes", BigInt(7).WithSource("7"), BigIntType, JSONType, "7", KindJSON},
		{"a string among other shapes", Varchar(`a"b`), VarcharType, JSONType, `"a\"b"`, KindJSON},
		{"a date among other shapes", written, DateType, JSONType, `"2026-01-02"`, KindJSON},
		{"a boolean among other shapes", Boolean(true), BooleanType, JSONType, "true", KindJSON},
		{"a list among other shapes", List([]Value{BigInt(1), Null}), ListOf(BigIntType), JSONType, "[1,null]", KindJSON},
		{"an object among other shapes has the keys of its row", Struct([]Value{BigInt(1), Null}), point, JSONType, `{"n":1}`, KindJSON},
		{"an object among other shapes keeps a null", Struct([]Value{JSONNull, Varchar("x")}), point, JSONType, `{"n":null,"s":"x"}`, KindJSON},
		{"an object that the input wrote", Struct([]Value{BigInt(1), Null}).WithSource(`{"n":1}`), point, JSONType, `{"n":1}`, KindJSON},
		{"an object gets the keys of the others", Struct([]Value{BigInt(1).WithSource("1"), Varchar("x")}).WithSource(`{"n":1,"s":"x"}`), point, wide, `{"n":1,"s":"x"}`, KindStruct},
		{"a list of numbers among lists of fractions", List([]Value{BigInt(1)}).WithSource("[1]"), ListOf(BigIntType), ListOf(DoubleType), "[1]", KindList},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Shared(c.v, c.from, c.to, zone)
			if err != nil {
				t.Fatalf("Shared: %v", err)
			}
			text := got.Text()
			if src, ok := got.Source(); ok {
				text = src
			}
			if got.Kind() != c.kind || text != c.want {
				t.Errorf("Shared(%s to %s) = %v %q, want %v %q", c.from, c.to, got.Kind(), text, c.kind, c.want)
			}
		})
	}
}

// An object among objects with other keys has a place for each key of the
// shared type, and the keys that it lacks stay keys that are not there.
func TestShared_ObjectWithTheKeysOfOthers(t *testing.T) {
	from := StructOf(Field{Name: "s", Type: VarcharType}, Field{Name: "n", Type: BigIntType})
	to := StructOf(Field{Name: "n", Type: DoubleType}, Field{Name: "t", Type: DateType}, Field{Name: "s", Type: VarcharType})
	got, err := Shared(Struct([]Value{Varchar("x"), BigInt(2)}), from, to, &Zone{})
	if err != nil {
		t.Fatal(err)
	}
	fields := got.Elems()
	if len(fields) != 3 {
		t.Fatalf("Shared has %d fields, want 3", len(fields))
	}
	if fields[0].Kind() != KindDouble || fields[0].Float64() != 2 {
		t.Errorf("n = %v, want the DOUBLE 2", fields[0])
	}
	if !fields[1].IsMissing() {
		t.Errorf("t = %v, want a key that is not there", fields[1])
	}
	if fields[2].Kind() != KindVarchar || fields[2].Str() != "x" {
		t.Errorf("s = %v, want x", fields[2])
	}
}
