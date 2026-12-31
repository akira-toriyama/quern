package value

import "testing"

// The expected strings are what DuckDB 2.0.1 prints for the same type:
// `describe select * from read_json(…, sample_size=-1)` for the inferred ones
// and `select typeof(…)` for the literals.
func TestType_String(t *testing.T) {
	cases := []struct {
		name string
		typ  Type
		want string
	}{
		{name: "all-null column", typ: NullType, want: `"NULL"`},
		{name: "boolean", typ: BooleanType, want: "BOOLEAN"},
		{name: "integer literal", typ: IntegerType, want: "INTEGER"},
		{name: "bigint", typ: BigIntType, want: "BIGINT"},
		{name: "hugeint", typ: HugeIntType, want: "HUGEINT"},
		{name: "uhugeint", typ: UHugeIntType, want: "UHUGEINT"},
		{name: "bignum", typ: BigNumType, want: "BIGNUM"},
		{name: "double", typ: DoubleType, want: "DOUBLE"},
		{name: "decimal literal 1.5", typ: DecimalOf(2, 1), want: "DECIMAL(2,1)"},
		{name: "decimal of coalesce(1, 2.5)", typ: DecimalOf(11, 1), want: "DECIMAL(11,1)"},
		{name: "varchar", typ: VarcharType, want: "VARCHAR"},
		{name: "date", typ: DateType, want: "DATE"},
		{name: "time", typ: TimeType, want: "TIME"},
		{name: "timestamp", typ: TimestampType, want: "TIMESTAMP"},
		{name: "timestamp with offset", typ: TimestampTZType, want: "TIMESTAMP WITH TIME ZONE"},
		{name: "uuid", typ: UUIDType, want: "UUID"},
		{name: "mixed column", typ: JSONType, want: "JSON"},
		{name: "list of strings", typ: ListOf(VarcharType), want: "VARCHAR[]"},
		{name: "empty list", typ: ListOf(JSONType), want: "JSON[]"},
		{name: "nested list", typ: ListOf(ListOf(IntegerType)), want: "INTEGER[][]"},
		{name: "empty object", typ: MapOf(VarcharType, JSONType), want: "MAP(VARCHAR, JSON)"},
		{
			name: "list of structs",
			typ:  ListOf(StructOf(Field{Name: "x", Type: BigIntType})),
			want: "STRUCT(x BIGINT)[]",
		},
		{
			name: "nested struct with an all-null field",
			typ: StructOf(
				Field{Name: "a", Type: StructOf(Field{Name: "b", Type: ListOf(BigIntType)})},
				Field{Name: "c", Type: NullType},
			),
			want: `STRUCT(a STRUCT(b BIGINT[]), c "NULL")`,
		},
		{name: "a string literal, as DuckDB names it in an error", typ: StringLiteralType, want: "STRING_LITERAL"},
		{
			name: "field names that are keywords, in any case",
			typ: StructOf(
				Field{Name: "text", Type: VarcharType},
				Field{Name: "Value", Type: BigIntType},
				Field{Name: "done", Type: BooleanType},
			),
			want: `STRUCT("text" VARCHAR, "Value" BIGINT, done BOOLEAN)`,
		},
		{
			name: "field names that need quotes",
			typ: StructOf(
				Field{Name: "Upper", Type: BigIntType},
				Field{Name: "with space", Type: BigIntType},
				Field{Name: "a_b1", Type: BigIntType},
				Field{Name: "1x", Type: BigIntType},
				Field{Name: "日本", Type: BigIntType},
				Field{Name: `x"y`, Type: BigIntType},
				Field{Name: "_u", Type: BigIntType},
				Field{Name: "a-b", Type: BigIntType},
			),
			want: `STRUCT(Upper BIGINT, "with space" BIGINT, a_b1 BIGINT, "1x" BIGINT, "日本" BIGINT, "x""y" BIGINT, _u BIGINT, "a-b" BIGINT)`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.typ.String(); got != c.want {
				t.Fatalf("String() = %s, want %s", got, c.want)
			}
		})
	}
}

func TestType_Equal(t *testing.T) {
	lane := VarcharType
	lane.Allowed = []Value{Varchar("ready"), Varchar("done")}

	cases := []struct {
		name string
		a, b Type
		want bool
	}{
		{name: "same scalar", a: BigIntType, b: BigIntType, want: true},
		{name: "different scalar", a: BigIntType, b: HugeIntType, want: false},
		{name: "declared values do not count", a: lane, b: VarcharType, want: true},
		{name: "decimal, same digits", a: DecimalOf(4, 1), b: DecimalOf(4, 1), want: true},
		{name: "decimal, other scale", a: DecimalOf(4, 1), b: DecimalOf(4, 2), want: false},
		{name: "list, same element", a: ListOf(lane), b: ListOf(VarcharType), want: true},
		{name: "list, other element", a: ListOf(BigIntType), b: ListOf(VarcharType), want: false},
		{name: "map, other key", a: MapOf(VarcharType, JSONType), b: MapOf(BigIntType, JSONType), want: false},
		{name: "map, other value", a: MapOf(VarcharType, JSONType), b: MapOf(VarcharType, BigIntType), want: false},
		{
			name: "struct, same fields",
			a:    StructOf(Field{Name: "a", Type: BigIntType}, Field{Name: "b", Type: lane}),
			b:    StructOf(Field{Name: "a", Type: BigIntType}, Field{Name: "b", Type: VarcharType}),
			want: true,
		},
		{
			name: "struct, other field name",
			a:    StructOf(Field{Name: "a", Type: BigIntType}),
			b:    StructOf(Field{Name: "z", Type: BigIntType}),
			want: false,
		},
		{
			name: "struct, other field type",
			a:    StructOf(Field{Name: "a", Type: BigIntType}),
			b:    StructOf(Field{Name: "a", Type: VarcharType}),
			want: false,
		},
		{
			name: "struct, fewer fields",
			a:    StructOf(Field{Name: "a", Type: BigIntType}),
			b:    StructOf(Field{Name: "a", Type: BigIntType}, Field{Name: "b", Type: BigIntType}),
			want: false,
		},
		{
			name: "JSON, whatever its objects and arrays hold",
			a:    Type{Kind: KindJSON, Fields: []Field{{Name: "a", Type: JSONType}}, Elem: &VarcharType},
			b:    JSONType,
			want: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.a.Equal(c.b); got != c.want {
				t.Fatalf("%s.Equal(%s) = %v, want %v", c.a, c.b, got, c.want)
			}
		})
	}
}

func TestEqualName(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"id", "ID", true}, {"id", "id", true}, {"", "", true}, {"a_1", "A_1", true},
		{"id", "idx", false}, {"[", "{", false}, {"@", "`", false},
		{"É", "é", false}, {"É1a", "É1A", true}, {"K", "\u212a", false},
	} {
		if got := EqualName(c.a, c.b); got != c.want {
			t.Errorf("EqualName(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestString_JSONHidesItsFields(t *testing.T) {
	typ := ListOf(Type{Kind: KindJSON, Fields: []Field{{Name: "a", Type: JSONType}}, Elem: &JSONType})
	if got := typ.String(); got != "JSON[]" {
		t.Errorf("String() = %s, want JSON[]", got)
	}
}

// A value that the query makes has no mark of a value of the input, also inside
// it, and the type it is made from keeps its own.
func TestType_Made(t *testing.T) {
	due := DateType
	due.Inferred = true
	step := StructOf(Field{Name: "due", Type: due}, Field{Name: "n", Type: BigIntType})
	step.Inferred = true
	steps := ListOf(step)
	steps.Inferred = true
	byKey := MapOf(due, due)
	byKey.Inferred = true

	for _, typ := range []Type{due, step, steps, byKey, ListOf(ListOf(due))} {
		made := typ.Made()
		if !made.Equal(typ) || made.String() != typ.String() {
			t.Errorf("%s.Made() = %s, want the same type", typ, made)
		}
		if made.inferredInside() {
			t.Errorf("%s.Made() has the mark inside it", typ)
		}
		if !typ.inferredInside() {
			t.Errorf("%s lost its mark to Made", typ)
		}
	}
	if !steps.Elem.Fields[0].Type.Inferred || !byKey.Key.Inferred {
		t.Error("Made changed the type that it was made from")
	}
	plain := ListOf(StructOf(Field{Name: "due", Type: DateType}))
	if made := plain.Made(); made.Elem != plain.Elem {
		t.Error("Made copied a type without the mark")
	}
}
