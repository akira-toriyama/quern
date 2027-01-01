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

// aggTypes are the types that a string is cast to, under their DuckDB names. A
// "NULL" has the mark of one (value.Type.NullInDuckDB), as a column that is null
// in every row has.
var aggTypes = map[string]value.Type{
	"BOOLEAN": value.BooleanType, "INTEGER": value.IntegerType, "BIGINT": value.BigIntType, "HUGEINT": value.HugeIntType,
	"UHUGEINT": value.UHugeIntType, "BIGNUM": value.BigNumType, "DOUBLE": value.DoubleType, "VARCHAR": value.VarcharType,
	"DATE": value.DateType, "TIME": value.TimeType, "TIMESTAMP": value.TimestampType, "TIMESTAMPTZ": value.TimestampTZType,
	"UUID": value.UUIDType, "JSON": value.JSONType, `"NULL"`: {NullInDuckDB: true},
	"DECIMAL(2,1)": value.DecimalOf(2, 1), "DECIMAL(4,2)": value.DecimalOf(4, 2), "DECIMAL(18,0)": value.DecimalOf(18, 0),
	"DECIMAL(38,0)": value.DecimalOf(38, 0), "DECIMAL(38,2)": value.DecimalOf(38, 2),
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
	// by is the second argument of arg_max and the like: a column with one cell
	// for each row, or nil for none.
	by *aggColumn
	// separator is the last argument, or nil for none.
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

// String is the call as SQL, over a table with the columns x and y.
func (c aggCall) String() string {
	args := "x"
	if c.star {
		args = "*"
	}
	if c.by != nil {
		args += ", y"
	}
	if c.separator != nil {
		args += ", " + c.separator.sql
	}
	return c.name + "(" + args + ")"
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
	if c.by != nil {
		types = append(types, c.by.typ)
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
	for i, v := range col.vals {
		row := []value.Value{v}
		if c.by != nil {
			row = append(row, c.by.vals[i])
		}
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
	by := func(name string, order aggColumn) aggCall { return aggCall{name: name, by: &order} }
	same := func(cell string, n int) []string { return slices.Repeat([]string{cell}, n) }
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

		{by("arg_max", aggOf(t, "DATE", "2026-01-02", "2026-01-03", "2026-01-01")), aggOf(t, "VARCHAR", "a", "b", "c"), "VARCHAR", "b"},
		{by("arg_min", aggOf(t, "DATE", "2026-01-02", "2026-01-03", "2026-01-01")), aggOf(t, "VARCHAR", "a", "b", "c"), "VARCHAR", "c"},
		// The value of the last row and that of the first are NULL.
		{by("arg_max", aggOf(t, "BIGINT", "1", "2", "3", "4")), aggOf(t, "BOOLEAN", "NULL", "true", "false", "NULL"), "BOOLEAN", "false"},
		{by("arg_min", aggOf(t, "BIGINT", "1", "2", "3", "4")), aggOf(t, "BOOLEAN", "NULL", "true", "false", "NULL"), "BOOLEAN", "true"},
		{by("arg_max_null", aggOf(t, "BIGINT", "1", "2", "3", "4")), aggOf(t, "BOOLEAN", "NULL", "true", "false", "NULL"), "BOOLEAN", "NULL"},
		{by("arg_min_null", aggOf(t, "BIGINT", "1", "2", "3", "4")), aggOf(t, "BOOLEAN", "NULL", "true", "false", "NULL"), "BOOLEAN", "NULL"},
		// A later row replaces the NULL, also one that has a NULL itself.
		{by("arg_max_null", aggOf(t, "BIGINT", "1", "2")), aggOf(t, "BIGINT", "NULL", "7"), "BIGINT", "7"},
		{by("arg_max_null", aggOf(t, "BIGINT", "2", "1")), aggOf(t, "BIGINT", "NULL", "7"), "BIGINT", "NULL"},
		// A row whose order is NULL is never taken.
		{by("arg_max", aggOf(t, "BIGINT", "NULL", "1", "NULL")), aggOf(t, "BIGINT", "7", "8", "9"), "BIGINT", "8"},
		{by("arg_min", aggOf(t, "BIGINT", "NULL", "1", "NULL")), aggOf(t, "BIGINT", "7", "8", "9"), "BIGINT", "8"},
		{by("arg_max_null", aggOf(t, "BIGINT", "NULL", "1", "NULL")), aggOf(t, "BIGINT", "7", "8", "9"), "BIGINT", "8"},
		{by("arg_min_null", aggOf(t, "BIGINT", "NULL", "1", "NULL")), aggOf(t, "BIGINT", "7", "8", "9"), "BIGINT", "8"},
		{by("arg_max_null", aggOf(t, "BIGINT", "NULL", "NULL")), aggOf(t, "BIGINT", "7", "8"), "BIGINT", "NULL"},
		{by("arg_max", aggOf(t, `"NULL"`, "NULL")), aggOf(t, "BIGINT", "7"), "BIGINT", "NULL"},
		{by("arg_max", aggOf(t, "BIGINT", "7")), aggOf(t, `"NULL"`, "NULL"), `"NULL"`, "NULL"},
		{by("arg_max", aggOf(t, "BIGINT")), aggOf(t, "BIGINT"), "BIGINT", "NULL"},
		// Of rows with the same order the first is taken. With arg_max, it is the
		// first that has a value.
		{by("arg_max", aggOf(t, "BIGINT", "5", "5", "5")), aggOf(t, "BIGINT", "NULL", "8", "9"), "BIGINT", "8"},
		{by("arg_min", aggOf(t, "BIGINT", "5", "5", "5")), aggOf(t, "BIGINT", "NULL", "8", "9"), "BIGINT", "8"},
		{by("arg_max_null", aggOf(t, "BIGINT", "5", "5", "5")), aggOf(t, "BIGINT", "NULL", "8", "9"), "BIGINT", "NULL"},
		{by("arg_min_null", aggOf(t, "BIGINT", "5", "5", "5")), aggOf(t, "BIGINT", "NULL", "8", "9"), "BIGINT", "NULL"},
		{by("arg_max", aggOf(t, "DOUBLE", "0.0", "-0.0")), aggOf(t, "BIGINT", "7", "8"), "BIGINT", "7"},
		{by("arg_max", aggOf(t, "DOUBLE", "inf", "nan", "nan")), aggOf(t, "BIGINT", "7", "8", "9"), "BIGINT", "8"},
		{by("arg_max", aggLists(n(1, 2), oneAndNull, nil)), aggOf(t, "BIGINT", "7", "8", "9"), "BIGINT", "8"},

		{call("any_value"), aggOf(t, "VARCHAR", "NULL", "b", "a"), "VARCHAR", "b"},
		{call("any_value"), aggOf(t, "BIGINT", "NULL"), "BIGINT", "NULL"},
		{call("any_value"), aggOf(t, "BIGINT"), "BIGINT", "NULL"},
		{call("any_value"), aggOf(t, `"NULL"`, "NULL"), `"NULL"`, "NULL"},

		// first and last take the value of the row as it is, also where it is NULL.
		{call("first"), aggOf(t, "VARCHAR", "NULL", "b", "a"), "VARCHAR", "NULL"},
		{call("first"), aggOf(t, "VARCHAR", "b", "NULL", "a"), "VARCHAR", "b"},
		{call("last"), aggOf(t, "VARCHAR", "b", "a", "NULL"), "VARCHAR", "NULL"},
		{call("last"), aggOf(t, "VARCHAR", "NULL", "b", "a"), "VARCHAR", "a"},
		{call("first"), aggOf(t, "BIGINT"), "BIGINT", "NULL"},
		{call("last"), aggOf(t, "BIGINT"), "BIGINT", "NULL"},
		{call("first"), aggOf(t, `"NULL"`, "NULL"), `"NULL"`, "NULL"},
		{call("last"), aggOf(t, `"NULL"`, "NULL"), `"NULL"`, "NULL"},
		{call("first"), aggOf(t, "DECIMAL(4,2)", "1.50", "-0.10"), "DECIMAL(4,2)", "1.50"},
		{call("last"), aggLists(n(1), oneAndNull, nil), "BIGINT[]", "NULL"},
		{call("last"), aggLists(nil, n(1), oneAndNull), "BIGINT[]", "[1, NULL]"},

		{call("count_if"), aggOf(t, "BOOLEAN", "true", "false", "NULL", "true"), "HUGEINT", "2"},
		{call("count_if"), aggOf(t, "BOOLEAN", "false", "NULL"), "HUGEINT", "0"},
		{call("count_if"), aggOf(t, "BOOLEAN", "NULL"), "HUGEINT", "NULL"},
		{call("count_if"), aggOf(t, "BOOLEAN"), "HUGEINT", "NULL"},
		{call("count_if"), aggOf(t, `"NULL"`, "NULL"), "HUGEINT", "NULL"},

		{call("bool_or"), aggOf(t, "BOOLEAN", "false", "true", "NULL", "false"), "BOOLEAN", "true"},
		{call("bool_or"), aggOf(t, "BOOLEAN", "NULL", "false"), "BOOLEAN", "false"},
		{call("bool_or"), aggOf(t, "BOOLEAN", "NULL"), "BOOLEAN", "NULL"},
		{call("bool_or"), aggOf(t, "BOOLEAN"), "BOOLEAN", "NULL"},
		{call("bool_or"), aggOf(t, `"NULL"`, "NULL"), "BOOLEAN", "NULL"},
		{call("bool_and"), aggOf(t, "BOOLEAN", "true", "false", "NULL", "true"), "BOOLEAN", "false"},
		{call("bool_and"), aggOf(t, "BOOLEAN", "NULL", "true"), "BOOLEAN", "true"},
		{call("bool_and"), aggOf(t, "BOOLEAN", "NULL"), "BOOLEAN", "NULL"},
		{call("bool_and"), aggOf(t, "BOOLEAN"), "BOOLEAN", "NULL"},

		{call("median"), aggOf(t, "BIGINT", "9", "NULL", "1", "2"), "DOUBLE", "2.0"},
		{call("median"), aggOf(t, "BIGINT", "9", "1", "2", "4"), "DOUBLE", "3.0"},
		{call("median"), aggOf(t, "BIGINT", "NULL"), "DOUBLE", "NULL"},
		{call("median"), aggOf(t, "BIGINT"), "DOUBLE", "NULL"},
		{call("median"), aggOf(t, `"NULL"`, "NULL"), "DOUBLE", "NULL"},
		{call("median"), aggOf(t, "BIGINT", "9007199254740993"), "DOUBLE", "9007199254740992.0"},
		{call("median"), aggOf(t, "BIGINT", minBig, maxBig), "DOUBLE", "0.0"},
		{call("median"), aggOf(t, "UHUGEINT", "340282366920938463463374607431768211455", "0"), "DOUBLE", "1.7014118346046923e+38"},
		{call("median"), aggOf(t, "DOUBLE", "0.1", "0.2"), "DOUBLE", "0.15000000000000002"},
		{call("median"), aggOf(t, "DOUBLE", "1.7e308", "1.7e308"), "DOUBLE", "1.7e+308"},
		{call("median"), aggOf(t, "DOUBLE", "5e-324"), "DOUBLE", "5e-324"},
		{call("median"), aggOf(t, "DOUBLE", "nan", "1", "2"), "DOUBLE", "2.0"},
		{call("median"), aggOf(t, "DOUBLE", "inf", "1"), "DOUBLE", "inf"},
		// Half a unit of the last digit is dropped: from the median, and with more
		// than 18 digits from the distance between the two.
		{call("median"), aggOf(t, "DECIMAL(4,2)", "0.01", "0.04"), "DECIMAL(4,2)", "0.02"},
		{call("median"), aggOf(t, "DECIMAL(4,2)", "-0.01", "-0.02"), "DECIMAL(4,2)", "-0.01"},
		{call("median"), aggOf(t, "DECIMAL(38,2)", "0.01", "0.04"), "DECIMAL(38,2)", "0.02"},
		{call("median"), aggOf(t, "DECIMAL(38,2)", "-0.01", "-0.02"), "DECIMAL(38,2)", "-0.02"},
		{call("median"), aggOf(t, "DECIMAL(38,2)", "-0.03", "0.00"), "DECIMAL(38,2)", "-0.02"},
		{call("median"), aggOf(t, "DECIMAL(18,0)", same(strings.Repeat("9", 18), 2)...), "DECIMAL(18,0)", "1" + strings.Repeat("0", 18)},
		{call("median"), aggOf(t, "DECIMAL(18,0)", same(strings.Repeat("9", 18), 3)...), "DECIMAL(18,0)", strings.Repeat("9", 18)},
		{call("median"), aggOf(t, "DECIMAL(38,0)", same(strings.Repeat("9", 38), 2)...), "DECIMAL(38,0)", strings.Repeat("9", 38)},
		{call("median"), aggOf(t, "DECIMAL(38,0)", "12345678901234567891", "12345678901234567893"), "DECIMAL(38,0)", "12345678901234567892"},
		{call("median"), aggOf(t, "DECIMAL(38,0)", "0", strings.Repeat("9", 38)), "DECIMAL(38,0)", "49999999999999998874404911728017014784"},
		// The distance between the two does not fit in 128 bits.
		{call("median"), aggOf(t, "DECIMAL(38,0)", "-"+strings.Repeat("9", 38), "8"+strings.Repeat("0", 37)), "DECIMAL(38,0)", "-10000000000000000719354278919532445696"},
		{call("median"), aggOf(t, "TIMESTAMP", "2026-01-01 00:00:00", "2026-01-01 00:00:00.000001"), "TIMESTAMP", "2026-01-01 00:00:00.000001"},
		{call("median"), aggOf(t, "TIMESTAMP", "1960-01-01 00:00:00", "1960-01-01 00:00:00.000001"), "TIMESTAMP", "1960-01-01 00:00:00.000001"},
		{call("median"), aggOf(t, "TIMESTAMP", "infinity", "2026-01-01 00:00:00"), "TIMESTAMP", "148136-07-06 14:00:27.387904"},
		{call("median"), aggOf(t, "TIMESTAMP", "infinity", "-infinity"), "TIMESTAMP", "1970-01-01 00:00:00"},
		{call("median"), aggOf(t, "TIMESTAMPTZ", "2026-01-01 00:00:00+09", "2026-01-02 00:00:00+09"), stamptz, "2026-01-01 12:00:00+09"},
		{call("median"), aggOf(t, "TIME", "01:00:00", "02:00:01"), "TIME", "01:30:00.5"},
		{call("median"), aggOf(t, "DATE", "2026-01-01", "2026-01-02"), "TIMESTAMP", "2026-01-01 12:00:00"},
		{call("median"), aggOf(t, "DATE", "2026-01-01"), "TIMESTAMP", "2026-01-01 00:00:00"},
		{call("median"), aggOf(t, "DATE"), "TIMESTAMP", "NULL"},
		// The largest date is outside the range of a TIMESTAMP, and not in the middle.
		{call("median"), aggOf(t, "DATE", "294248-01-01", "2026-01-01", "2025-01-01"), "TIMESTAMP", "2026-01-01 00:00:00"},
		{call("median"), aggOf(t, "VARCHAR", "d", "a", "NULL", "b", "c"), "VARCHAR", "b"},
		{call("median"), aggOf(t, "VARCHAR", "c", "a", "b"), "VARCHAR", "b"},
		{call("median"), aggOf(t, "BOOLEAN", "true", "false"), "BOOLEAN", "false"},
		{call("median"), aggOf(t, "BIGNUM", "1", "2", "3", "4"), "BIGNUM", "2"},
		{call("median"), aggLists(n(1, 2), oneAndNull, n(1)), "BIGINT[]", "[1, 2]"},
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
	one := aggOf(t, "BIGINT", "1")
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

		{aggCall{name: "arg_max"}, aggOf(t, "BIGINT", "1"), diag.TypeMismatch, "as in arg_max(id, day), and this call has 1"},
		{aggCall{name: "arg_min_null", star: true}, aggOf(t, "BIGINT", "1"), diag.TypeMismatch, "as in arg_min_null(id, day), and this call has 0"},
		{aggCall{name: "arg_max_null", by: &one, separator: number}, one, diag.TypeMismatch, "takes two arguments"},
		{aggCall{name: "any_value", star: true}, one, diag.TypeMismatch, "any_value takes one argument, and this call has 0"},
		{aggCall{name: "first", star: true}, one, diag.TypeMismatch, "first takes one argument, and this call has 0"},
		{aggCall{name: "last", separator: number}, one, diag.TypeMismatch, "last takes one argument, and this call has 2"},
		{aggCall{name: "median", separator: number}, one, diag.TypeMismatch, "median takes one argument, and this call has 2"},
		{aggCall{name: "count_if", star: true}, one, diag.TypeMismatch, "count_if takes one argument, and this call has 0"},
		{aggCall{name: "count_if"}, one, diag.TypeMismatch, "count_if does not take BIGINT: it takes a condition, as in count_if(n > 0)"},
		{aggCall{name: "bool_or"}, aggOf(t, "VARCHAR", "true"), diag.TypeMismatch, "bool_or does not take a text: it takes a condition, as in bool_or(v = 'x')"},
		{aggCall{name: "bool_and"}, aggOf(t, "JSON", "true"), diag.TypeMismatch, "bool_and does not take a column that mixes types"},
		{aggCall{name: "median"}, aggOf(t, "DATE", "294248-01-01"), diag.Conversion, "TIMESTAMP"},
		{aggCall{name: "median"}, aggOf(t, "DATE", "2026-01-01", "294248-01-01"), diag.Conversion, "TIMESTAMP"},

		{aggCall{name: "arg_max", by: &one, separator: number}, one, diag.UnsupportedSyntax, "quern cannot keep more than one value with arg_max in this version: use jq or DuckDB"},
		{aggCall{name: "sum"}, aggOf(t, "BIGNUM", "1"), diag.UnsupportedSyntax, "quern cannot add up values of the type BIGNUM in this version: use jq or DuckDB"},
		{aggCall{name: "avg"}, aggOf(t, "DATE", "2026-01-01"), diag.UnsupportedSyntax, "avg(d::timestamp)"},
		{aggCall{name: "max", separator: number}, aggOf(t, "BIGINT", "1"), diag.UnsupportedSyntax, "quern cannot keep more than one value with max in this version: use jq or DuckDB"},
		{aggCall{name: "string_agg", separator: &aggSeparator{typ: value.VarcharType, v: value.Varchar("ab"), sql: "'a' || 'b'"}}, aggOf(t, "VARCHAR", "a"), diag.UnsupportedSyntax, "quern cannot calculate the separator of string_agg in this version: write it as a text in quotes, as in string_agg(v, ', ')"},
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

// A value that one of these returns is printed as the input wrote it, and of
// equal values the first one is (D-006). DuckDB prints 1.0 for each.
func TestAggregates_KeepTheTextOfTheInput(t *testing.T) {
	numbers := aggColumn{typ: value.DoubleType, vals: []value.Value{
		value.Double(1).WithSource("1"), value.Double(1).WithSource("1.00"), value.Double(1).WithSource("1e0"),
	}}
	for _, c := range []aggCall{
		{name: "min"}, {name: "max"}, {name: "any_value"}, {name: "first"}, {name: "arg_max", by: &numbers}, {name: "arg_min_null", by: &numbers},
	} {
		_, v, err := aggRun(t, c, numbers)
		if src, _ := v.Source(); err != nil || src != "1" {
			t.Errorf("%s = %q, %v, want the first spelling, 1", c, src, err)
		}
	}
	if _, v, err := aggRun(t, aggCall{name: "last"}, numbers); err != nil || v.Text() != "1e0" {
		t.Errorf("last = %s, %v, want the last spelling, 1e0", v.Text(), err)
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
	// A sum is computed, so it has the form of DuckDB, and so has the median of
	// numbers and times, also if it is one of them.
	for _, name := range []string{"sum", "median"} {
		if _, v, _ := aggRun(t, aggCall{name: name}, aggColumn{typ: value.DoubleType, vals: numbers.vals[1:2]}); v.Text() != "1.0" {
			t.Errorf("%s = %s, want 1.0", name, v.Text())
		}
	}
	day := value.Date(0).WithSource("1970-01-01")
	if _, v, _ := aggRun(t, aggCall{name: "median"}, aggColumn{typ: value.DateType, vals: []value.Value{day}}); v.Text() != "1970-01-01 00:00:00" {
		t.Errorf("median = %s, want 1970-01-01 00:00:00", v.Text())
	}
	// The median of any other type is a value of the input.
	spelled := func(s string) value.Value { return value.UUID(1, 0xa).WithSource(s) }
	ids := aggColumn{typ: value.UUIDType, vals: []value.Value{value.UUID(9, 9), spelled("first"), spelled("second"), spelled("third"), value.UUID(0, 0)}}
	if _, v, _ := aggRun(t, aggCall{name: "median"}, ids); v.Text() != "first" {
		t.Errorf("median = %s, want the first spelling", v.Text())
	}
}

// A comparison with min(lane) is checked against the values of the schema as one
// with lane is.
func TestAggregates_ExtremesKeepTheValuesOfTheSchema(t *testing.T) {
	lane := value.VarcharType
	lane.Allowed = []value.Value{value.Varchar("ready"), value.Varchar("done")}
	for _, c := range []aggCall{{name: "min"}, {name: "any_value"}, {name: "first"}, {name: "last"}, {name: "median"}, {name: "arg_max", by: &aggColumn{typ: value.BigIntType}}} {
		typ, _, err := aggRun(t, c, aggColumn{typ: lane})
		if err != nil || len(typ.Allowed) != 2 {
			t.Errorf("%s has the values %v, %v, want the two of its argument", c, typ.Allowed, err)
		}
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
		{aggCall{name: "any_value"}, `"http"`},
		{aggCall{name: "first"}, `"http"`},
		{aggCall{name: "last"}, "true"},
		{aggCall{name: "arg_min", by: &col}, "true"},
		{aggCall{name: "arg_max", by: &col}, `"http"`},
		{aggCall{name: "median"}, "100"},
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
func TestAggregates_BothInfinitiesGiveNaN(t *testing.T) {
	for _, name := range []string{"sum", "avg", "median"} {
		_, v, err := aggRun(t, aggCall{name: name}, aggOf(t, "DOUBLE", "inf", "-inf"))
		if err != nil || v.IsNull() || !math.IsNaN(v.Float64()) {
			t.Errorf("%s = %s, %v, want NaN", name, v.Text(), err)
		}
	}
}

// DuckDB converts a quoted text to a BOOLEAN, and no other text.
func TestAggregates_QuotedCondition(t *testing.T) {
	quoted := aggColumn{typ: value.StringLiteralType, vals: []value.Value{value.Varchar("true")}}
	for name, want := range map[string]string{"count_if": "1", "bool_or": "true", "bool_and": "true"} {
		if _, v, err := aggRun(t, aggCall{name: name}, quoted); err != nil || v.Text() != want {
			t.Errorf("%s('true') = %s, %v, want %s", name, v.Text(), err, want)
		}
	}
}

// Every group has a state of its own.
func TestAggregates_GroupsShareNothing(t *testing.T) {
	for _, f := range aggregates {
		arg, typ := value.BigInt(7), value.BigIntType
		if strings.HasSuffix(f.Usage, "(condition)") {
			arg, typ = value.Boolean(true), value.BooleanType
		}
		types := []value.Type{typ}
		if strings.HasPrefix(f.Name, "arg_") {
			types = append(types, typ)
		}
		impl, err := f.Bind(operands(types...))
		if err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		used, empty := impl.Aggregate(), impl.Aggregate()
		args := make([]value.Value, len(types))
		for i := range args {
			if args[i], err = value.Cast(arg, typ, impl.Params[i], nil); err != nil {
				t.Fatalf("%s: %v", f.Name, err)
			}
		}
		if err := used.Step(args); err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		v, err := empty.Result()
		if want := f.Name == "count"; err != nil || v.IsNull() == want {
			t.Errorf("%s of a group without rows = %s, %v", f.Name, v.Text(), err)
		}
	}
}

// sum and avg of a DOUBLE take the rows of a constant with Repeat, as DuckDB
// takes a block of them: the value times the number of rows, rounded before it is
// added. Of 10 rows of 2461391.715277778, DuckDB 2.0.1 answers
// 24613917.15277778 and 2461391.715277778 for `select sum(c), avg(c) from stdin`
// with c a constant, and 24613917.152777776 and 2461391.7152777775 with c a
// column: once for each row. Repeat skips a NULL, as Step does. No other
// aggregate is a Repeater: of whole numbers and DECIMALs, a sum is exact.
func TestAggregates_RepeatAConstant(t *testing.T) {
	v := value.Double(2461391.715277778)
	cases := []struct {
		name, sum, avg string
		take           func(acc Accumulator)
	}{
		{"once for each row", "24613917.152777776", "2461391.7152777775", func(acc Accumulator) {
			for range 10 {
				if err := acc.Step([]value.Value{v}); err != nil {
					t.Fatal(err)
				}
			}
		}},
		{"with Repeat", "24613917.15277778", "2461391.715277778", func(acc Accumulator) {
			acc.(Repeater).Repeat([]value.Value{v}, 10)
			acc.(Repeater).Repeat([]value.Value{value.Null}, 5)
		}},
		{"in two blocks", "24613917.15277778", "2461391.715277778", func(acc Accumulator) {
			acc.(Repeater).Repeat([]value.Value{v}, 4)
			acc.(Repeater).Repeat([]value.Value{v}, 6)
		}},
	}
	for _, c := range cases {
		for name, want := range map[string]string{"sum": c.sum, "avg": c.avg} {
			f, _ := Builtins().Lookup(name)
			impl, err := f.Bind(operands(value.DoubleType))
			if err != nil {
				t.Fatal(err)
			}
			acc := impl.Aggregate()
			c.take(acc)
			if got, err := acc.Result(); err != nil || got.Text() != want {
				t.Errorf("%s %s = %s, %v, want %s", name, c.name, got.Text(), err, want)
			}
		}
	}
	for _, f := range aggregates {
		for _, typ := range []value.Type{value.BigIntType, value.DecimalOf(4, 2), value.TimestampType} {
			impl, err := f.Bind(operands(typ))
			if err != nil {
				impl, err = f.Bind(operands(typ, typ))
			}
			if err != nil {
				continue
			}
			if _, ok := impl.Aggregate().(Repeater); ok {
				t.Errorf("%s(%s) is a Repeater", f.Name, typ)
			}
		}
	}
}
