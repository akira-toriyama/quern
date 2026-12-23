package fn

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// aggColumn is a column of values with the SQL that writes each of them, so that
// a test row and the query that aggregate_duckdb_test.go runs for it cannot
// drift apart.
type aggColumn struct {
	typ  value.Type
	vals []value.Value
	sqls []string
}

// aggZone is the time zone in which the tests print, that of oracle.Zone.
var aggZone = &value.Zone{Loc: time.FixedZone("Asia/Tokyo", 9*60*60)}

// aggTypes are the types that a string is cast to, under their DuckDB names.
var aggTypes = map[string]value.Type{
	"BOOLEAN": value.BooleanType, "INTEGER": value.IntegerType, "BIGINT": value.BigIntType, "HUGEINT": value.HugeIntType,
	"UHUGEINT": value.UHugeIntType, "BIGNUM": value.BigNumType, "DOUBLE": value.DoubleType, "VARCHAR": value.VarcharType,
	"DATE": value.DateType, "TIME": value.TimeType, "TIMESTAMP": value.TimestampType, "TIMESTAMPTZ": value.TimestampTZType,
	"UUID": value.UUIDType, "JSON": value.JSONType, `"NULL"`: value.NullType,
	"DECIMAL(2,1)": value.DecimalOf(2, 1), "DECIMAL(4,2)": value.DecimalOf(4, 2), "DECIMAL(38,0)": value.DecimalOf(38, 0),
}

// aggOf is a column of the type that DuckDB calls name. A cell is the string that
// is cast to it, and NULL is a NULL.
func aggOf(t *testing.T, name string, cells ...string) aggColumn {
	t.Helper()
	typ, ok := aggTypes[name]
	if !ok {
		t.Fatalf("no type named %s", name)
	}
	col := aggColumn{typ: typ}
	for _, cell := range cells {
		v, sql := value.Null, "NULL::"+name
		switch {
		case cell == "NULL" && typ.Kind == value.KindNull:
			sql = "NULL"
		case cell != "NULL":
			var err error
			if v, err = value.Cast(value.Varchar(cell), value.VarcharType, typ, aggZone); err != nil {
				t.Fatalf("cast %q to %s: %v", cell, name, err)
			}
			sql = "'" + cell + "'::" + name
		}
		col.vals, col.sqls = append(col.vals, v), append(col.sqls, sql)
	}
	return col
}

// aggLists is a column of lists of whole numbers.
func aggLists(lists ...[]value.Value) aggColumn {
	col := aggColumn{typ: value.ListOf(value.BigIntType)}
	for _, elems := range lists {
		if elems == nil {
			col.vals, col.sqls = append(col.vals, value.Null), append(col.sqls, "NULL::BIGINT[]")
			continue
		}
		v := value.List(elems)
		col.vals, col.sqls = append(col.vals, v), append(col.sqls, aggText(v, col.typ)+"::BIGINT[]")
	}
	return col
}

// aggText prints a value as DuckDB's CAST(v AS VARCHAR) does.
func aggText(v value.Value, typ value.Type) string {
	if v.IsNull() {
		return "NULL"
	}
	var parts []string
	switch typ.Kind {
	case value.KindList:
		for _, e := range v.Elems() {
			text := aggText(e, *typ.Elem)
			// DuckDB puts quotes around a text that would be hard to read back.
			if typ.Elem.Kind != value.KindJSON && len(e.Elems()) == 0 && (text == "" || strings.Contains(text, ":")) {
				text = "'" + text + "'"
			}
			parts = append(parts, text)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case value.KindStruct:
		for i, e := range v.Elems() {
			parts = append(parts, "'"+typ.Fields[i].Name+"': "+aggText(e, typ.Fields[i].Type))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	if typ.Kind == value.KindJSON {
		return v.Str()
	}
	text, err := value.Cast(v, typ, value.VarcharType, aggZone)
	if err != nil {
		return err.Error()
	}
	return text.Str()
}

// aggCall is an aggregate as a query calls it.
type aggCall struct {
	name string
	// star leaves out the argument: count(*).
	star bool
	// separator is the second argument, or nil for none.
	separator *aggSeparator
}

type aggSeparator struct {
	typ value.Type
	v   value.Value
	sql string
}

func aggQuoted(s string) *aggSeparator {
	return &aggSeparator{typ: value.StringLiteralType, v: value.Varchar(s), sql: "'" + s + "'"}
}

func (c aggCall) String() string {
	switch {
	case c.star:
		return c.name + "(*)"
	case c.separator != nil:
		return c.name + "(x, " + c.separator.sql + ")"
	}
	return c.name + "(x)"
}

// aggRun binds the call and steps through the column as the binder and the
// executor do: each argument is cast to its parameter.
func aggRun(t *testing.T, c aggCall, col aggColumn) (value.Type, value.Value, error) {
	t.Helper()
	table, err := NewTable(Group{Family: FamilyAggregate, Funcs: aggregates})
	if err != nil {
		t.Fatalf("NewTable: %v", err)
	}
	f, ok := table.Lookup(c.name)
	if !ok {
		t.Fatalf("no aggregate named %s", c.name)
	}
	var types []value.Type
	if !c.star {
		types = append(types, col.typ)
	}
	if c.separator != nil {
		types = append(types, c.separator.typ)
	}
	impl, err := f.Bind(operands(types...))
	if err != nil {
		return value.Type{}, value.Null, err
	}
	if len(impl.Params) != len(types) || impl.Aggregate == nil || impl.Scalar != nil {
		t.Fatalf("%s bound to %+v, want an aggregate with %d parameters", c, impl, len(types))
	}
	for i, typ := range types {
		if err := value.CheckCast(typ, impl.Params[i]); err != nil {
			return value.Type{}, value.Null, err
		}
	}
	state := impl.Aggregate()
	args := make([]value.Value, len(types)) // one slice for all rows, as an executor may do
	for _, v := range col.vals {
		row := []value.Value{v}
		if c.separator != nil {
			row = append(row, c.separator.v)
		}
		for i := range args {
			if args[i], err = value.Cast(row[i], types[i], impl.Params[i], aggZone); err != nil {
				t.Fatalf("%s: cast an argument: %v", c, err)
			}
		}
		if err := state.Step(args); err != nil {
			return impl.Result, value.Null, err
		}
	}
	v, err := state.Result()
	return impl.Result, v, err
}

// aggCase is a call over a column with what DuckDB 2.0.1 answers.
type aggCase struct {
	call     aggCall
	col      aggColumn
	wantType string
	want     string
}

func aggCases(t *testing.T) []aggCase {
	const (
		maxBig  = "9223372036854775807"
		minBig  = "-9223372036854775808"
		maxHuge = "170141183460469231731687303715884105727"
		minHuge = "-170141183460469231731687303715884105728"
		stamptz = "TIMESTAMP WITH TIME ZONE"
	)
	call := func(name string) aggCall { return aggCall{name: name} }
	joinedBy := func(s string) aggCall { return aggCall{name: "string_agg", separator: aggQuoted(s)} }
	n := func(nums ...int64) []value.Value {
		vals := []value.Value{}
		for _, x := range nums {
			vals = append(vals, value.BigInt(x))
		}
		return vals
	}
	oneAndNull := []value.Value{value.BigInt(1), value.Null}
	return []aggCase{
		{aggCall{name: "count", star: true}, aggOf(t, "BIGINT", "1", "NULL"), "BIGINT", "2"},
		{call("count"), aggOf(t, "BIGINT", "1", "NULL"), "BIGINT", "1"},
		{call("count"), aggOf(t, `"NULL"`, "NULL"), "BIGINT", "0"},
		{call("count"), aggOf(t, "BIGINT"), "BIGINT", "0"},

		{call("sum"), aggOf(t, "INTEGER", "1", "NULL", "2"), "HUGEINT", "3"},
		{call("sum"), aggOf(t, "BIGINT"), "HUGEINT", "NULL"},
		{call("sum"), aggOf(t, "BIGINT", "NULL"), "HUGEINT", "NULL"},
		{call("sum"), aggOf(t, "BIGINT", "-1", "1"), "HUGEINT", "0"},
		{call("sum"), aggOf(t, "BIGINT", maxBig, maxBig, maxBig), "HUGEINT", "27670116110564327421"},
		{call("sum"), aggOf(t, "BIGINT", minBig, minBig, minBig), "HUGEINT", "-27670116110564327424"},
		{call("sum"), aggOf(t, "HUGEINT", maxHuge, minHuge), "HUGEINT", "-1"},
		{call("sum"), aggOf(t, "HUGEINT", minHuge, "1"), "HUGEINT", "-" + maxHuge},
		{call("sum"), aggOf(t, "BOOLEAN", "true", "false", "NULL", "true"), "HUGEINT", "2"},
		{call("sum"), aggOf(t, "DECIMAL(4,2)", "0.50", "-0.25"), "DECIMAL(38,2)", "0.25"},
		{call("sum"), aggOf(t, "DECIMAL(4,2)", "NULL"), "DECIMAL(38,2)", "NULL"},
		{call("sum"), aggOf(t, "DECIMAL(38,0)", strings.Repeat("9", 37), "1"), "DECIMAL(38,0)", "1" + strings.Repeat("0", 37)},
		// Unlike the 128 bits, the 38 digits are checked once, after the last row.
		{call("sum"), aggOf(t, "DECIMAL(38,0)", strings.Repeat("9", 38), "1", "-1"), "DECIMAL(38,0)", strings.Repeat("9", 38)},
		{call("sum"), aggOf(t, "UHUGEINT", "340282366920938463463374607431768211455", "1"), "DOUBLE", "3.402823669209385e+38"},
		{call("sum"), aggOf(t, `"NULL"`, "NULL"), "HUGEINT", "NULL"},
		// The order of the rows decides the last digit, and nothing corrects it.
		{call("sum"), aggOf(t, "DOUBLE", "0.1", "0.2", "0.3"), "DOUBLE", "0.6000000000000001"},
		{call("sum"), aggOf(t, "DOUBLE", "0.3", "0.2", "0.1"), "DOUBLE", "0.6"},
		{call("sum"), aggOf(t, "DOUBLE", "1e100", "1", "-1e100"), "DOUBLE", "0.0"},
		{call("sum"), aggOf(t, "DOUBLE", "1.7e308", "1.7e308"), "DOUBLE", "inf"},
		{call("sum"), aggOf(t, "DOUBLE", "-0.0"), "DOUBLE", "0.0"},

		{call("avg"), aggOf(t, "BIGINT", "1", "NULL", "2"), "DOUBLE", "1.5"},
		{call("avg"), aggOf(t, "BIGINT", "1", "0", "0"), "DOUBLE", "0.3333333333333333"},
		{call("avg"), aggOf(t, "BIGINT"), "DOUBLE", "NULL"},
		{call("avg"), aggOf(t, "BIGINT", "NULL"), "DOUBLE", "NULL"},
		{call("avg"), aggOf(t, `"NULL"`, "NULL"), "DOUBLE", "NULL"},
		// The sum is rounded to a DOUBLE before the division.
		{call("avg"), aggOf(t, "BIGINT", "9007199254740993", "9007199254740993", "9007199254740993"), "DOUBLE", "9007199254740994.0"},
		{call("avg"), aggOf(t, "HUGEINT", maxHuge), "DOUBLE", "1.7014118346046923e+38"},
		{call("avg"), aggOf(t, "BIGNUM", "1", "2"), "DOUBLE", "1.5"},
		{call("avg"), aggOf(t, "DECIMAL(2,1)", "0.1", "0.2", "0.4"), "DOUBLE", "0.2333333333333333"},
		{call("avg"), aggOf(t, "DOUBLE", "0.1", "0.2", "0.4"), "DOUBLE", "0.23333333333333336"},
		// Half a microsecond: down after 1970 and up before it.
		{call("avg"), aggOf(t, "TIMESTAMP", "2026-01-01 00:00:00", "2026-01-01 00:00:00.000003"), "TIMESTAMP", "2026-01-01 00:00:00.000001"},
		{call("avg"), aggOf(t, "TIMESTAMP", "2026-01-01 00:00:00", "2026-01-01 00:00:00", "2026-01-01 00:00:00.000002"), "TIMESTAMP", "2026-01-01 00:00:00.000001"},
		{call("avg"), aggOf(t, "TIMESTAMP", "1960-01-01 00:00:00", "1960-01-01 00:00:00.000001"), "TIMESTAMP", "1960-01-01 00:00:00.000001"},
		{call("avg"), aggOf(t, "TIMESTAMP", "1960-01-01 00:00:00", "1960-01-01 00:00:00", "1960-01-01 00:00:00.000001"), "TIMESTAMP", "1960-01-01 00:00:00.000001"},
		{call("avg"), aggOf(t, "TIMESTAMP", "infinity", "NULL", "2026-01-01"), "TIMESTAMP", "infinity"},
		{call("avg"), aggOf(t, "TIMESTAMP", "-infinity", "2026-01-01"), "TIMESTAMP", "-infinity"},
		{call("avg"), aggOf(t, "TIMESTAMP", "-infinity", "infinity"), "TIMESTAMP", "NULL"},
		{call("avg"), aggOf(t, "TIMESTAMPTZ", "2026-01-01 00:00:00+09", "2026-01-02 00:00:00+09"), stamptz, "2026-01-01 12:00:00+09"},
		{call("avg"), aggOf(t, "TIME", "01:00:00", "02:00:01"), "TIME", "01:30:00.5"},
		{call("avg"), aggOf(t, "TIME", "00:00:00", "00:00:00.000001", "00:00:00.000001"), "TIME", "00:00:00.000001"},
		{call("avg"), aggOf(t, "TIME", "NULL"), "TIME", "NULL"},

		{call("min"), aggOf(t, "VARCHAR", "b", "NULL", "B", "é"), "VARCHAR", "B"},
		{call("max"), aggOf(t, "VARCHAR", "b", "NULL", "B", "é"), "VARCHAR", "é"},
		{call("min"), aggOf(t, "BIGINT", "NULL"), "BIGINT", "NULL"},
		{call("max"), aggOf(t, "BIGINT"), "BIGINT", "NULL"},
		{call("max"), aggOf(t, `"NULL"`, "NULL"), `"NULL"`, "NULL"},
		{call("max"), aggOf(t, "DOUBLE", "nan", "inf", "1"), "DOUBLE", "nan"},
		{call("min"), aggOf(t, "DOUBLE", "nan", "inf"), "DOUBLE", "inf"},
		{call("min"), aggLists(n(1, 2), oneAndNull, n(1), nil), "BIGINT[]", "[1]"},
		{call("max"), aggLists(n(1, 2), oneAndNull, n(1), nil), "BIGINT[]", "[1, NULL]"},

		{call("list"), aggOf(t, "BIGINT", "1", "NULL", "2"), "BIGINT[]", "[1, NULL, 2]"},
		{call("list"), aggOf(t, "BIGINT", "NULL"), "BIGINT[]", "[NULL]"},
		{call("list"), aggOf(t, "BIGINT"), "BIGINT[]", "NULL"},
		{call("list"), aggOf(t, `"NULL"`, "NULL"), `"NULL"[]`, "[NULL]"},
		{call("list"), aggLists(n(1), nil, n()), "BIGINT[][]", "[[1], NULL, []]"},

		{call("string_agg"), aggOf(t, "VARCHAR", "a", "NULL", "b"), "VARCHAR", "a,b"},
		{joinedBy("; "), aggOf(t, "VARCHAR", "NULL", "a", "b", "NULL"), "VARCHAR", "a; b"},
		{joinedBy("-"), aggOf(t, "VARCHAR", "", ""), "VARCHAR", "-"},
		{joinedBy("-"), aggOf(t, "VARCHAR", "NULL"), "VARCHAR", "NULL"},
		{joinedBy("-"), aggOf(t, "VARCHAR"), "VARCHAR", "NULL"},
		{joinedBy("-"), aggOf(t, "DOUBLE", "1.50", "2"), "VARCHAR", "1.5-2.0"},
		{joinedBy("-"), aggOf(t, "TIMESTAMPTZ", "2026-01-01 00:00:00+09"), "VARCHAR", "2026-01-01 00:00:00+09"},
		{aggCall{name: "string_agg", separator: &aggSeparator{sql: "NULL"}}, aggOf(t, "VARCHAR", "a", "b"), "VARCHAR", "NULL"},
	}
}

func TestAggregates_Results(t *testing.T) {
	for _, c := range aggCases(t) {
		t.Run(c.call.String()+" of "+c.col.typ.String()+" "+strings.Join(c.col.sqls, " "), func(t *testing.T) {
			typ, v, err := aggRun(t, c.call, c.col)
			if err != nil {
				t.Fatalf("error: %v", err)
			}
			if typ.String() != c.wantType {
				t.Errorf("type = %s, want %s", typ, c.wantType)
			}
			if got := aggText(v, typ); got != c.want {
				t.Errorf("result = %s, want %s", got, c.want)
			}
		})
	}
}

// aggRefusal is a call that quern refuses. DuckDB refuses it as well, unless the
// kind is unsupported-syntax.
type aggRefusal struct {
	call aggCall
	col  aggColumn
	kind diag.Kind
	want string // a part of the message
}

func aggRefusals(t *testing.T) []aggRefusal {
	const maxHuge = "170141183460469231731687303715884105727"
	nines := strings.Repeat("9", 38)
	number := &aggSeparator{typ: value.IntegerType, v: value.Integer(2), sql: "2"}
	return []aggRefusal{
		{aggCall{name: "sum", star: true}, aggOf(t, "BIGINT", "1"), diag.TypeMismatch, "sum takes one argument, and this call has 0"},
		{aggCall{name: "count", separator: number}, aggOf(t, "BIGINT", "1"), diag.TypeMismatch, "count takes one argument or *, and this call has 2"},
		{aggCall{name: "sum"}, aggOf(t, "VARCHAR", "1"), diag.TypeMismatch, "sum(try_cast(v as double))"},
		{aggCall{name: "sum"}, aggOf(t, "JSON", "1"), diag.TypeMismatch, "sum does not take a column that mixes types"},
		{aggCall{name: "sum"}, aggOf(t, "DATE", "2026-01-01"), diag.TypeMismatch, "sum does not take DATE: it takes numbers and booleans"},
		{aggCall{name: "avg"}, aggOf(t, "JSON", "1"), diag.TypeMismatch, "avg does not take a column that mixes types"},
		{aggCall{name: "avg"}, aggOf(t, "BOOLEAN", "true"), diag.TypeMismatch, "count(*) filter"},
		{aggCall{name: "avg"}, aggLists([]value.Value{value.BigInt(1)}), diag.TypeMismatch, "avg does not take BIGINT[]"},
		{aggCall{name: "string_agg", separator: number}, aggOf(t, "VARCHAR", "a"), diag.TypeMismatch, "the separator of string_agg has to be a text, not INTEGER"},
		// The sum leaves the range for one row, and the next would bring it back.
		{aggCall{name: "sum"}, aggOf(t, "HUGEINT", maxHuge, "1", "-1"), diag.Conversion, "outside the range of a HUGEINT"},
		{aggCall{name: "sum"}, aggOf(t, "HUGEINT", "-"+maxHuge, "-2"), diag.Conversion, "outside the range of a HUGEINT"},
		{aggCall{name: "avg"}, aggOf(t, "HUGEINT", maxHuge, "1"), diag.Conversion, "avg(n::double)"},
		{aggCall{name: "sum"}, aggOf(t, "DECIMAL(38,0)", nines, "1"), diag.Conversion, "outside the range of a DECIMAL(38,0)"},
		{aggCall{name: "sum"}, aggOf(t, "DECIMAL(38,0)", "-"+nines, "-1"), diag.Conversion, "outside the range of a DECIMAL(38,0)"},
		{aggCall{name: "sum"}, aggOf(t, "DECIMAL(38,0)", nines, nines), diag.Conversion, "outside the range of a DECIMAL(38,0)"},

		{aggCall{name: "sum"}, aggOf(t, "BIGNUM", "1"), diag.UnsupportedSyntax, "sum of a BIGNUM"},
		{aggCall{name: "avg"}, aggOf(t, "DATE", "2026-01-01"), diag.UnsupportedSyntax, "avg(d::timestamp)"},
		{aggCall{name: "max", separator: number}, aggOf(t, "BIGINT", "1"), diag.UnsupportedSyntax, "max with a number of values"},
		{aggCall{name: "string_agg", separator: &aggSeparator{typ: value.VarcharType, v: value.Varchar("ab"), sql: "'a' || 'b'"}}, aggOf(t, "VARCHAR", "a"), diag.UnsupportedSyntax, "not a quoted text"},
	}
}

func TestAggregates_Refusals(t *testing.T) {
	for _, c := range aggRefusals(t) {
		t.Run(c.call.String()+" of "+c.col.typ.String(), func(t *testing.T) {
			_, v, err := aggRun(t, c.call, c.col)
			de, ok := errors.AsType[*diag.Error](err)
			if !ok {
				t.Fatalf("result = %+v, error %v, want a *diag.Error", v, err)
			}
			if de.Kind != c.kind || !strings.Contains(de.Message, c.want) {
				t.Errorf("error = %s %q, want %s with %q", de.Kind, de.Message, c.kind, c.want)
			}
		})
	}
}

// A value that min, max or list returns is printed as the input wrote it, and of
// equal values the first one is (D-006). DuckDB prints 1.0 for each.
func TestAggregates_KeepTheTextOfTheInput(t *testing.T) {
	numbers := aggColumn{typ: value.DoubleType, vals: []value.Value{
		value.Double(1).WithSource("1"), value.Double(1).WithSource("1.00"), value.Double(1).WithSource("1e0"),
	}}
	for _, name := range []string{"min", "max"} {
		_, v, err := aggRun(t, aggCall{name: name}, numbers)
		if src, _ := v.Source(); err != nil || src != "1" {
			t.Errorf("%s = %q, %v, want the first spelling, 1", name, src, err)
		}
	}
	_, v, err := aggRun(t, aggCall{name: "list"}, numbers)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var got []string
	for _, e := range v.Elems() {
		src, _ := e.Source()
		got = append(got, src)
	}
	if want := []string{"1", "1.00", "1e0"}; !slices.Equal(got, want) {
		t.Errorf("list has the spellings %q, want %q", got, want)
	}
	// A sum is computed, so it has the form of DuckDB.
	if _, v, _ := aggRun(t, aggCall{name: "sum"}, aggColumn{typ: value.DoubleType, vals: numbers.vals[1:2]}); v.Text() != "1.0" {
		t.Errorf("sum = %s, want 1.0", v.Text())
	}
}

// A comparison with min(lane) is checked against the values of the schema as one
// with lane is.
func TestAggregates_ExtremesKeepTheValuesOfTheSchema(t *testing.T) {
	lane := value.VarcharType
	lane.Allowed = []value.Value{value.Varchar("ready"), value.Varchar("done")}
	typ, _, err := aggRun(t, aggCall{name: "min"}, aggColumn{typ: lane})
	if err != nil || len(typ.Allowed) != 2 {
		t.Errorf("min has the values %v, %v, want the two of its argument", typ.Allowed, err)
	}
}

// A column that mixes types orders by the type first, and a text function reads
// the text inside (D-013). DuckDB compares and joins the JSON text.
func TestAggregates_ColumnThatMixesTypes(t *testing.T) {
	col := aggOf(t, "JSON", `"http"`, "9", "NULL", `"10"`, "100", "true")
	cases := []struct {
		call aggCall
		want string
	}{
		{aggCall{name: "min"}, "true"},
		{aggCall{name: "max"}, `"http"`},
		{aggCall{name: "count"}, "5"},
		{aggCall{name: "list"}, `["http", 9, NULL, "10", 100, true]`},
		{aggCall{name: "string_agg", separator: aggQuoted(" ")}, "http 9 10 100 true"},
	}
	for _, c := range cases {
		typ, v, err := aggRun(t, c.call, col)
		if err != nil {
			t.Errorf("%s: %v", c.call, err)
			continue
		}
		if got := aggText(v, typ); got != c.want {
			t.Errorf("%s = %s, want %s", c.call, got, c.want)
		}
	}
}

// The processor chooses the sign of this NaN: the text is nan on arm64 and -nan
// on amd64. That is why it is not a row of aggCases.
func TestAggregates_SumOfBothInfinitiesIsNaN(t *testing.T) {
	for _, name := range []string{"sum", "avg"} {
		_, v, err := aggRun(t, aggCall{name: name}, aggOf(t, "DOUBLE", "inf", "-inf"))
		if err != nil || v.IsNull() || !math.IsNaN(v.Float64()) {
			t.Errorf("%s = %s, %v, want NaN", name, v.Text(), err)
		}
	}
}

// Every group has a state of its own.
func TestAggregates_GroupsShareNothing(t *testing.T) {
	for _, f := range aggregates {
		impl, err := f.Bind(operands(value.BigIntType))
		if err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		used, empty := impl.Aggregate(), impl.Aggregate()
		arg, err := value.Cast(value.BigInt(7), value.BigIntType, impl.Params[0], nil)
		if err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		if err := used.Step([]value.Value{arg}); err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		v, err := empty.Result()
		if want := f.Name == "count"; err != nil || v.IsNull() == want {
			t.Errorf("%s of a group without rows = %s, %v", f.Name, v.Text(), err)
		}
	}
}
