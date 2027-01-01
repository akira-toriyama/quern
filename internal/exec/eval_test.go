package exec

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// notInDuckDB stands in the field duckdb of a case that no SQL of DuckDB can show.
const notInDuckDB = "-"

func TestEval(t *testing.T) {
	two, half := lit(2), lit(value.Decimal(0, 95, 1), value.DecimalOf(2, 1))
	letters := lit(value.Map([]value.Value{value.Varchar("a"), value.BigInt(1), value.Varchar("b"), value.BigInt(2)}), value.MapOf(value.VarcharType, value.BigIntType))
	mixedList := lit(value.List([]value.Value{value.JSON("10"), value.JSON(`"9.5"`)}), value.ListOf(value.JSONType))
	kinds := lit(value.List([]value.Value{value.JSON("1"), value.JSON("0.0"), value.JSON("true"), value.JSON(`"a"`)}), value.ListOf(value.JSONType))
	ints := lit(value.List([]value.Value{value.BigInt(2), value.BigInt(10)}), value.ListOf(value.BigIntType))
	intsAndNull := lit(value.List([]value.Value{value.BigInt(2), value.Null}), value.ListOf(value.BigIntType))
	withNull := lit(value.List([]value.Value{value.JSON("1"), value.JSON(`"a"`), value.JSONNull}), value.ListOf(value.JSONType))
	numbers := lit(value.List([]value.Value{value.Decimal(0, 10, 1), value.Decimal(0, 25, 1), value.Null}), value.ListOf(value.DecimalOf(2, 1)))
	in := func(x plan.Expr, negated bool, list ...plan.Expr) plan.Expr {
		return &plan.In{X: x, List: list, Negated: negated}
	}
	cases := []struct {
		sql string
		e   plan.Expr
		// want is the value for each row of cells.
		want string
		// duckdb is the SQL that has the result in DuckDB, if it is not sql.
		duckdb string
	}{
		// Comparisons.
		{sql: "n = 1", e: cmp(col("n"), plan.Eq, lit(1)), want: "true; false; NULL; false"},
		{sql: "n <> 1", e: cmp(col("n"), plan.Ne, lit(1)), want: "false; true; NULL; true"},
		{sql: "n < 1", e: cmp(col("n"), plan.Lt, lit(1)), want: "false; false; NULL; true"},
		{sql: "n <= 1", e: cmp(col("n"), plan.Le, lit(1)), want: "true; false; NULL; true"},
		{sql: "n > 1", e: cmp(col("n"), plan.Gt, lit(1)), want: "false; true; NULL; false"},
		{sql: "n >= 1", e: cmp(col("n"), plan.Ge, lit(1)), want: "true; true; NULL; false"},
		{sql: "n is distinct from 1", e: cmp(col("n"), plan.Distinct, lit(1)), want: "false; true; true; true"},
		{sql: "n is not distinct from null", e: cmp(col("n"), plan.NotDistinct, lit(nil)), want: "false; false; true; false"},
		{sql: "o = o", e: cmp(col("o"), plan.Eq, col("o")), want: "true; true; NULL; true"},

		// Three-valued logic.
		{sql: "b and null", e: and(col("b"), lit(nil)), want: "NULL; false; NULL; NULL"},
		{sql: "null and b", e: and(lit(nil), col("b")), want: "NULL; false; NULL; NULL"},
		{sql: "b and n > 0", e: and(col("b"), cmp(col("n"), plan.Gt, lit(0))), want: "true; false; NULL; false"},
		{sql: "b or null", e: or(col("b"), lit(nil)), want: "true; NULL; NULL; true"},
		{sql: "null or b", e: or(lit(nil), col("b")), want: "true; NULL; NULL; true"},
		{sql: "b or n > 1", e: or(col("b"), cmp(col("n"), plan.Gt, lit(1))), want: "true; true; NULL; true"},
		{sql: "not b", e: &plan.Not{X: col("b")}, want: "false; true; NULL; false"},
		{sql: "n is null", e: &plan.IsNull{X: col("n")}, want: "false; false; true; false"},
		{sql: "n is not null", e: &plan.IsNull{X: col("n"), Negated: true}, want: "true; true; false; true"},
		{sql: "b is true", e: &plan.IsBool{X: col("b"), Value: true}, want: "true; false; false; true"},
		{sql: "b is not true", e: &plan.IsBool{X: col("b"), Value: true, Negated: true}, want: "false; true; true; false"},
		{sql: "b is false", e: &plan.IsBool{X: col("b")}, want: "false; true; false; false"},
		{sql: "b is not false", e: &plan.IsBool{X: col("b"), Negated: true}, want: "true; false; true; true"},

		// IN and = ANY.
		{sql: "n in (1, 2)", e: in(col("n"), false, lit(1), two), want: "true; true; NULL; false"},
		{sql: "n not in (1, 2)", e: in(col("n"), true, lit(1), two), want: "false; false; NULL; true"},
		{sql: "n in (1, null)", e: in(col("n"), false, lit(1), lit(nil)), want: "true; NULL; NULL; NULL"},
		{sql: "n not in (1, null)", e: in(col("n"), true, lit(1), lit(nil)), want: "false; NULL; NULL; NULL"},
		{sql: "'a' = any(l)", e: &plan.EqualsAny{X: lit("a"), List: col("l")}, want: "true; false; false; true"},
		{sql: "'z' = any(l)", e: &plan.EqualsAny{X: lit("z"), List: col("l")}, want: "false; false; false; NULL"},
		{sql: "null = any(l)", e: &plan.EqualsAny{X: lit(nil), List: col("l")}, want: "NULL; false; false; NULL"},

		// LIKE. The escape character is itself when it stands twice.
		{sql: "s like 'a%'", e: &plan.Like{X: col("s"), Pattern: lit("a%")}, want: "true; false; NULL; false"},
		{sql: "s not like 'a%'", e: &plan.Like{X: col("s"), Pattern: lit("a%"), Negated: true}, want: "false; true; NULL; true"},
		{sql: "s like '%'", e: &plan.Like{X: col("s"), Pattern: lit("%")}, want: "true; true; NULL; true"},
		{sql: "s like '___'", e: &plan.Like{X: col("s"), Pattern: lit("___")}, want: "true; true; NULL; false"},
		{sql: "s like '%b%_'", e: &plan.Like{X: col("s"), Pattern: lit("%b%_")}, want: "true; false; NULL; false"},
		{sql: "s like '%b'", e: &plan.Like{X: col("s"), Pattern: lit("%b")}, want: "false; false; NULL; false"},
		{sql: "s like '%$_$%' escape '$'", e: &plan.Like{X: col("s"), Pattern: lit("%$_$%"), Escape: lit("$")}, want: "false; true; NULL; false"},
		{sql: `s like '%\_\%'`, e: &plan.Like{X: col("s"), Pattern: lit(`%\_\%`)}, want: "false; false; NULL; false"},
		{sql: "'a$b' like 'a$$b' escape '$'", e: &plan.Like{X: lit("a$b"), Pattern: lit("a$$b"), Escape: lit("$")}, want: "true; true; true; true"},
		{sql: "s like 'z$' escape '$'", e: &plan.Like{X: col("s"), Pattern: lit("z$"), Escape: lit("$")}, want: "false; false; NULL; false"},
		{sql: "s like 'a%' escape ''", e: &plan.Like{X: col("s"), Pattern: lit("a%"), Escape: lit("")}, want: "true; false; NULL; false"},
		{sql: "s like 'a%' escape null", e: &plan.Like{X: col("s"), Pattern: lit("a%"), Escape: lit(nil)}, want: "NULL; NULL; NULL; NULL"},
		{sql: "s like null", e: &plan.Like{X: col("s"), Pattern: lit(nil)}, want: "NULL; NULL; NULL; NULL"},
		{sql: "s like 'ABC'", e: &plan.Like{X: col("s"), Pattern: lit("ABC")}, want: "false; false; NULL; false"},
		{sql: "s ilike 'AB_'", e: &plan.Like{X: col("s"), Pattern: lit("AB_"), IgnoreCase: true}, want: "true; false; NULL; false"},
		{sql: "s ilike 'é%'", e: &plan.Like{X: col("s"), Pattern: lit("é%"), IgnoreCase: true}, want: "false; true; NULL; false"},
		{sql: "s ilike '%X_X%' escape 'X'", e: &plan.Like{X: col("s"), Pattern: lit("%X_X%"), Escape: lit("X"), IgnoreCase: true}, want: "false; true; NULL; false"},
		{sql: "s ilike s", e: &plan.Like{X: col("s"), Pattern: col("s"), IgnoreCase: true}, want: "true; true; NULL; true"},
		// One character is lowered to one, so the two forms of a sigma differ.
		{sql: "'Σ' ilike 'ς'", e: &plan.Like{X: lit("Σ"), Pattern: lit("ς"), IgnoreCase: true}, want: "false; false; false; false"},

		// Fields and elements.
		{sql: "o.k", e: &plan.Field{X: col("o"), Name: "k", Typ: value.BigIntType}, want: "5; NULL; NULL; 7"},
		{sql: "l[1]", e: element(col("l"), lit(1)), want: "a; NULL; NULL; a"},
		{sql: "l[2]", e: element(col("l"), two), want: "b; NULL; NULL; NULL"},
		{sql: "l[3]", e: element(col("l"), lit(3)), want: "NULL; NULL; NULL; NULL"},
		{sql: "l[-2]", e: element(col("l"), lit(-2)), want: "a; NULL; NULL; a"},
		{sql: "l[-3]", e: element(col("l"), lit(-3)), want: "NULL; NULL; NULL; NULL"},
		{sql: "l[(0-0)::bigint]", e: element(col("l"), lit(0)), want: "NULL; NULL; NULL; NULL"},
		{sql: "l[n]", e: element(col("l"), col("n")), want: "a; NULL; NULL; NULL"},
		{sql: "l[null]", e: element(col("l"), lit(nil)), want: "NULL; NULL; NULL; NULL"},
		{sql: "s[1]", e: element(col("s"), lit(1)), want: "a; É; NULL; ''"},
		{sql: "s[-3]", e: element(col("s"), lit(-3)), want: "a; É; NULL; ''"},
		{sql: "s[n]", e: element(col("s"), col("n")), want: "a; _; NULL; ''"},
		{sql: "map {'a': 1::bigint, 'b': 2}['b']", e: element(letters, lit("b")), want: "2; 2; 2; 2"},
		{sql: "map {'a': 1::bigint, 'b': 2}['B']", e: element(letters, lit("B")), want: "NULL; NULL; NULL; NULL"},
		{sql: "null[1]", e: element(lit(nil), lit(1)), want: "NULL; NULL; NULL; NULL", duckdb: "null"},
		// In a column that mixes types. An element is counted from 1, and a null
		// inside the value is NULL (D-013).
		{sql: "j.k", e: &plan.Field{X: col("j"), Name: "k", Index: -1, Typ: value.JSONType}, want: "1; NULL; NULL; NULL"},
		{sql: "j.K", e: &plan.Field{X: col("j"), Name: "K", Index: -1, Typ: value.JSONType}, want: "2; NULL; NULL; NULL"},
		{sql: "j.z", e: &plan.Field{X: col("j"), Name: "z", Index: -1, Typ: value.JSONType}, want: "NULL; NULL; NULL; NULL", duckdb: "nullif(j.z, 'null'::json)"},
		{sql: "j.z is null", e: &plan.IsNull{X: &plan.Field{X: col("j"), Name: "z", Index: -1, Typ: value.JSONType}}, want: "true; true; true; true", duckdb: "nullif(j.z, 'null'::json) is null"},
		{sql: "j['k']", e: element(col("j"), lit("k")), want: "1; NULL; NULL; NULL"},
		{sql: "j['z']", e: element(col("j"), lit("z")), want: "NULL; NULL; NULL; NULL", duckdb: "nullif(j['z'], 'null'::json)"},
		{sql: "j[2]", e: element(col("j"), two), want: `NULL; "x"; NULL; NULL`, duckdb: "j[1]"},
		{sql: "j[-1]", e: element(col("j"), lit(-1)), want: "NULL; NULL; NULL; NULL", duckdb: "nullif(j[-1], 'null'::json)"},
		{sql: "j[9]", e: element(col("j"), lit(9)), want: "NULL; NULL; NULL; NULL"},

		// Casts.
		{sql: "try_cast(x as bigint)", e: tryCast(col("x"), value.BigIntType), want: "7; NULL; NULL; 3"},
		{sql: "n::varchar", e: cast(col("n"), value.VarcharType), want: "1; 2; NULL; 0"},
		{sql: "u::varchar", e: cast(col("u"), value.VarcharType), want: "2026-12-17 02:10:00+09; 2026-12-17 00:00:00+09; NULL; 2027-01-01 09:00:00+09"},
		{sql: "d::timestamptz", e: cast(col("d"), value.TimestampTZType), want: "2026-12-16 00:00:00+09; 2026-12-17 00:00:00+09; NULL; 2027-01-01 00:00:00+09"},
		// DuckDB has no conversion from a boolean to a date.
		{sql: "try_cast(b as date)", e: tryCast(col("b"), value.DateType), want: "NULL; NULL; NULL; NULL"},

		// A column that mixes types beside a number: the values compare as numbers
		// (D-013).
		{sql: "m = 10", e: mixed(col("m"), plan.Eq, lit(10)), want: "true; true; NULL; false", duckdb: "(m->>'$')::double = 10"},
		{sql: "10 > m", e: mixed(lit(10), plan.Gt, col("m")), want: "false; false; NULL; true", duckdb: "10 > (m->>'$')::double"},
		{sql: "m is distinct from 10", e: mixed(col("m"), plan.Distinct, lit(10)), want: "false; false; true; true", duckdb: "(m->>'$')::double is distinct from 10"},
		{sql: "m in (9.5, 2)", e: &plan.In{X: col("m"), List: []plan.Expr{half, two}, Mixed: true}, want: "false; false; NULL; true", duckdb: "(m->>'$')::double in (9.5, 2)"},
		{sql: "m not in (10, null)", e: &plan.In{X: col("m"), List: []plan.Expr{lit(10), lit(nil)}, Mixed: true, Negated: true}, want: "false; false; NULL; NULL", duckdb: "(m->>'$')::double not in (10, null)"},
		// In a list that mixes types, a number equals only a number (D-035).
		{sql: "9.5 = any([10, '9.5'])", e: &plan.EqualsAny{X: half, List: mixedList, Mixed: true}, want: "false; false; false; false", duckdb: notInDuckDB},
		{sql: "n = any([1, 0.0, true, 'a'])", e: &plan.EqualsAny{X: col("n"), List: kinds, Mixed: true}, want: "true; false; NULL; true", duckdb: notInDuckDB},
		{sql: "b = any([1, 0.0, true, 'a'])", e: &plan.EqualsAny{X: col("b"), List: kinds, Mixed: true}, want: "true; false; NULL; true", duckdb: notInDuckDB},
		{sql: "n = any([1, 'a', null])", e: &plan.EqualsAny{X: col("n"), List: withNull, Mixed: true}, want: "true; NULL; NULL; NULL", duckdb: notInDuckDB},
		// And a value of a column that mixes types equals only an element of its own
		// type. DuckDB compares the JSON text of both.
		{sql: "m = any([2, 10])", e: &plan.EqualsAny{X: col("m"), List: ints, Mixed: true}, want: "true; false; NULL; false", duckdb: notInDuckDB},
		{sql: "m = any([2, null])", e: &plan.EqualsAny{X: col("m"), List: intsAndNull, Mixed: true}, want: "NULL; NULL; NULL; NULL", duckdb: notInDuckDB},

		// Functions.
		{sql: "coalesce(n, 9)", e: call("coalesce", col("n"), lit(9)), want: "1; 2; 9; 0"},
		{sql: "coalesce(n, 1.5)", e: call("coalesce", col("n"), lit(value.Decimal(0, 15, 1), value.DecimalOf(2, 1))), want: "1.0; 2.0; 1.5; 0.0"},
		{sql: "coalesce(null, s, 'none')", e: call("coalesce", lit(nil), col("s"), lit("none")), want: "abc; É_%; none; ''"},
		{sql: "coalesce(null, null)", e: call("coalesce", lit(nil), lit(nil)), want: "NULL; NULL; NULL; NULL"},
		{sql: "coalesce(d, '2000-01-01')", e: call("coalesce", col("d"), lit("2000-01-01")), want: "2026-12-16; 2026-12-17; 2000-01-01; 2027-01-01"},
		// zz does not convert, but the row has an n.
		{sql: "coalesce(n, x::bigint)", e: call("coalesce", col("n"), cast(col("x"), value.BigIntType)), want: "1; 2; NULL; 0"},
		// A date beside a text is the string of the input (D-022).
		{sql: "coalesce(d, '-')", e: call("coalesce", col("d"), lit("-")), want: "2026-12-16; 2026-12-17; -; 2027-01-01", duckdb: "coalesce(d::varchar, '-')"},
		{sql: "coalesce(u, '-')", e: call("coalesce", col("u"), lit("-")), want: "2026-12-16T17:10:00Z; 2026-12-17T00:00:00+09:00; -; 2027-01-01T00:00:00Z", duckdb: notInDuckDB},
		{sql: "coalesce(u, s)", e: call("coalesce", col("u"), col("s")), want: "2026-12-16T17:10:00Z; 2026-12-17T00:00:00+09:00; NULL; 2027-01-01T00:00:00Z", duckdb: notInDuckDB},
		{sql: "len(s)", e: call("len", col("s")), want: "3; 3; NULL; 0"},
		{sql: "len(l)", e: call("len", col("l")), want: "2; 0; NULL; 2"},
		{sql: "len(null)", e: call("len", lit(nil)), want: "NULL; NULL; NULL; NULL"},
		{sql: "list_contains(l, 'a')", e: call("list_contains", col("l"), lit("a")), want: "true; false; NULL; true"},
		{sql: "list_contains(l, 'z')", e: call("list_contains", col("l"), lit("z")), want: "false; false; NULL; false"},
		{sql: "list_contains(l, null)", e: call("list_contains", col("l"), lit(nil)), want: "NULL; false; NULL; NULL"},
		{sql: "list_contains([1, 2.5, null], n)", e: call("list_contains", numbers, col("n")), want: "true; false; NULL; false"},
		{sql: "list_contains([10, '9.5'], 10)", e: call("list_contains", mixedList, lit(10)), want: "true; true; true; true", duckdb: notInDuckDB},
		{sql: "list_contains(null, n)", e: call("list_contains", lit(nil), col("n")), want: "NULL; NULL; NULL; NULL"},
		{sql: "strptime('22-12-2026', '%d-%m-%Y')", e: call("strptime", lit("22-12-2026"), lit("%d-%m-%Y")), want: "2026-12-22 00:00:00; 2026-12-22 00:00:00; 2026-12-22 00:00:00; 2026-12-22 00:00:00"},
		{sql: "strptime('2026-07-01 +01', '%Y-%m-%d %z')", e: call("strptime", lit("2026-07-01 +01"), lit("%Y-%m-%d %z")), want: "2026-07-01 08:00:00+09; 2026-07-01 08:00:00+09; 2026-07-01 08:00:00+09; 2026-07-01 08:00:00+09"},
		{sql: "try_strptime(x, '%H')", e: call("try_strptime", col("x"), lit("%H")), want: "1900-01-01 07:00:00; NULL; NULL; NULL"},
		{sql: "strptime(s, null)", e: call("strptime", col("s"), lit(nil)), want: "NULL; NULL; NULL; NULL"},
	}

	var asked []string
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			q := &plan.Query{Root: &plan.Project{Input: cellsScan(), Items: []plan.Item{{Name: "v", Expr: c.e}}}}
			res, err := Execute(q, cells, tokyo)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			var got []string
			for _, row := range res.Table.Rows {
				got = append(got, show(t, row[0], c.e.Type()))
			}
			if got := strings.Join(got, "; "); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
		if c.duckdb == "" {
			c.duckdb = c.sql
		}
		if c.duckdb != notInDuckDB {
			asked = append(asked, c.duckdb)
		}
	}
	if !withDuckDB {
		return
	}
	for i, c := range runDuckDB(t, "select * from stdin").Columns {
		if col := cells.Columns[i]; c.Name != col.Name || c.Type != col.Type.String() {
			t.Fatalf("DuckDB reads column %s %s, and cells has %s %s", c.Name, c.Type, col.Name, col.Type)
		}
	}
	types, vals := askDuckDB(t, asked)
	i := 0
	for _, c := range cases {
		if c.duckdb == notInDuckDB {
			continue
		}
		if vals[i] != c.want {
			t.Errorf("%s: DuckDB no longer agrees with this row\n got %s\nwant %s", asked[i], vals[i], c.want)
		}
		if typ := c.e.Type().String(); c.duckdb == "" && types[i] != typ {
			t.Errorf("%s: DuckDB gives a %s, and the plan has a %s", asked[i], types[i], typ)
		}
		i++
	}
}

// An error names the row that the value is in, and the part of the query that
// failed. DuckDB stops at each of these too.
func TestEval_Errors(t *testing.T) {
	cases := []struct {
		// sql is the expression. The query is select, sql, from stdin.
		sql  string
		e    func(sql spans) plan.Expr
		kind diag.Kind
		msg  string
		// at is the part of the query that the error points at.
		at   string
		hint string
		// duckdb is how the error of DuckDB starts.
		duckdb string
	}{
		{
			sql: "x::bigint",
			e: func(sql spans) plan.Expr {
				return &plan.Cast{Span: sql.at("x::bigint"), X: &plan.Column{Span: sql.at("x"), Index: 8, Name: "x", Typ: value.VarcharType}, To: value.BigIntType}
			},
			kind: diag.Conversion, msg: "row 2 of the input: in x, the string 'zz' cannot be converted to BIGINT",
			at: "x::bigint", hint: "select try_cast(x as bigint) from stdin", duckdb: "Conversion Error",
		},
		{
			// A constant is converted once, when row 3 needs it. The error is not
			// about that row.
			sql: "coalesce(n, 'q'::bigint)",
			e: func(sql spans) plan.Expr {
				return call("coalesce", col("n"), &plan.Cast{Span: sql.at("'q'::bigint"), X: lit("q"), To: value.BigIntType, Implicit: true})
			},
			kind: diag.Conversion, msg: "the string 'q' cannot be converted to BIGINT",
			at: "'q'::bigint", duckdb: "Conversion Error",
		},
		{
			sql: "b::date",
			e: func(sql spans) plan.Expr {
				return &plan.Cast{Span: sql.at("b::date"), X: col("b"), To: value.DateType}
			},
			kind: diag.TypeMismatch, msg: "row 1 of the input: a BOOLEAN cannot be converted to DATE: DuckDB has no such conversion either, and ::varchar gives the value as a text",
			at: "b::date", duckdb: "Conversion Error",
		},
		{
			// Every entry is computed, although the first one equals n.
			sql: "n in (2, x::bigint)",
			e: func(sql spans) plan.Expr {
				return &plan.In{X: col("n"), List: []plan.Expr{lit(2), &plan.Cast{Span: sql.at("x::bigint"), X: col("x"), To: value.BigIntType, Implicit: true}}}
			},
			kind: diag.Conversion, msg: "row 2 of the input: the string 'zz' cannot be converted to BIGINT",
			at: "x::bigint", duckdb: "Conversion Error",
		},
		{
			// Outside of a condition, both sides of an OR are computed.
			sql: "n = 2 or x::bigint = 7",
			e: func(sql spans) plan.Expr {
				return or(cmp(col("n"), plan.Eq, lit(2)), cmp(&plan.Cast{Span: sql.at("x::bigint"), X: col("x"), To: value.BigIntType, Implicit: true}, plan.Eq, lit(7)))
			},
			kind: diag.Conversion, msg: "row 2 of the input: the string 'zz' cannot be converted to BIGINT",
			at: "x::bigint", duckdb: "Conversion Error",
		},
		{
			sql: "p > 1",
			e: func(sql spans) plan.Expr {
				return mixed(&plan.Column{Span: sql.at("p"), Index: 10, Name: "p", Typ: value.JSONType}, plan.Gt, lit(1))
			},
			kind: diag.Conversion, msg: "row 2 of the input: in p, the string 'http' cannot be converted to a number: try_cast(p as double) is NULL where the value is no number",
			at: "p", duckdb: "Conversion Error",
		},
		{
			sql: "s like 'abc$' escape '$'",
			e: func(sql spans) plan.Expr {
				return &plan.Like{X: col("s"), Pattern: &plan.Const{Span: sql.at("'abc$'"), Value: value.Varchar("abc$"), Typ: value.VarcharType}, Escape: lit("$")}
			},
			kind: diag.SQLSyntax, msg: "the pattern ends with its escape character $, which needs a character after it: write $$ for the character itself",
			at: "'abc$'", duckdb: "Syntax Error",
		},
		{
			sql: "s like 'a' escape 'xy'",
			e: func(sql spans) plan.Expr {
				return &plan.Like{X: col("s"), Pattern: lit("a"), Escape: &plan.Const{Span: sql.at("'xy'"), Value: value.Varchar("xy"), Typ: value.VarcharType}}
			},
			kind: diag.SQLSyntax, msg: "the text after ESCAPE is one ASCII character, or empty, and 'xy' is neither: write one character, as in escape '\\'",
			at: "'xy'", duckdb: "Syntax Error",
		},
		{
			sql: "strptime(x, '%H')",
			e: func(sql spans) plan.Expr {
				c := call("strptime", col("x"), lit("%H"))
				c.Span = sql.at("strptime(x, '%H')")
				return c
			},
			kind: diag.Conversion, msg: "row 2 of the input: the string 'zz' does not fit the format '%H': at 'zz', there is no number for %H",
			at: "strptime(x, '%H')", hint: "select try_strptime(x, '%H') from stdin", duckdb: "Invalid Input Error",
		},
		{
			// The error of an argument keeps its own place and hint.
			sql: "strptime(x::bigint::varchar, '%H')",
			e: func(sql spans) plan.Expr {
				c := call("strptime", cast(&plan.Cast{Span: sql.at("x::bigint"), X: &plan.Column{Span: sql.at("x"), Index: 8, Name: "x", Typ: value.VarcharType}, To: value.BigIntType}, value.VarcharType), lit("%H"))
				c.Span = sql.at("strptime(x::bigint::varchar, '%H')")
				return c
			},
			kind: diag.Conversion, msg: "row 2 of the input: in x, the string 'zz' cannot be converted to BIGINT",
			at: "x::bigint", hint: "select strptime(try_cast(x as bigint)::varchar, '%H') from stdin", duckdb: "Conversion Error",
		},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			sql := spans("select " + c.sql + " from stdin")
			q := &plan.Query{SQL: string(sql), Root: &plan.Project{Input: cellsScan(), Items: []plan.Item{{Name: "v", Expr: c.e(sql)}}}}
			res, err := Execute(q, cells, tokyo)
			if err == nil {
				t.Fatalf("Execute = %v, want an error", res.Table.Rows)
			}
			de, ok := errors.AsType[*diag.Error](err)
			if !ok {
				t.Fatalf("error %v is %T, want *diag.Error", err, err)
			}
			if de.Kind != c.kind || de.Message != c.msg || de.Hint != c.hint {
				t.Errorf("got  %s %q, hint %q\nwant %s %q, hint %q", de.Kind, de.Message, de.Hint, c.kind, c.msg, c.hint)
			}
			if de.Span == nil || *de.Span != sql.at(c.at) {
				t.Errorf("Span = %+v, want that of %s", de.Span, c.at)
			}
			if !withDuckDB {
				return
			}
			if res := runDuckDB(t, string(sql)); !strings.HasPrefix(res.Err, c.duckdb) {
				t.Errorf("DuckDB answers %q, want a %s", res.Err, c.duckdb)
			}
		})
	}
}

// A row passes a condition if it is true, so an error counts only where it can
// decide that.
func TestCondition(t *testing.T) {
	bigX := func(op plan.CompareOp, n int) plan.Expr { return cmp(cast(col("x"), value.BigIntType), op, lit(n)) }
	is := func(id string) plan.Expr { return cmp(col("id"), plan.Eq, lit(id)) }
	in := func(x plan.Expr, list ...plan.Expr) plan.Expr { return &plan.In{X: x, List: list} }
	xBig, noNumber := cast(col("x"), value.BigIntType), cast(cast(lit("no"), value.BigIntType), value.VarcharType)
	nullIn := func(negated bool) plan.Expr {
		return &plan.IsNull{X: in(lit(nil), noNumber, lit("a")), Negated: negated}
	}
	// A NOT as the binder makes it where no side can fail when it binds the NOT:
	// with what DuckDB makes of it (plan.Not, Split). The x of these comes into
	// the place of a column later, as an item of a query in FROM does.
	split := func(x plan.Expr) plan.Expr { return &plan.Not{X: x, Split: plan.SplitNot(x)} }
	isNot := func(id string) plan.Expr { return cmp(col("id"), plan.Ne, lit(id)) }
	const fails = "Conversion Error"
	type condition struct {
		sql  string
		cond plan.Expr
		// want are the ids of the rows that pass, or fails.
		want string
	}
	cases := []condition{
		{"b", col("b"), "r1 r4"},
		{"not b", &plan.Not{X: col("b")}, "r2"},
		{"null", lit(nil), ""},
		{"n not in (7, null)", &plan.In{X: col("n"), List: []plan.Expr{lit(7), lit(nil)}, Negated: true}, ""},
		{"b and n > 0", and(col("b"), cmp(col("n"), plan.Gt, lit(0))), "r1"},
		{"b or n > 1", or(col("b"), cmp(col("n"), plan.Gt, lit(1))), "r1 r2 r4"},

		// The x of row 2 does not convert.
		{"x::bigint > 1", bigX(plan.Gt, 1), fails},
		{"id = 'r1' and x::bigint > 1", and(is("r1"), bigX(plan.Gt, 1)), "r1"},
		{"x::bigint > 1 and id = 'r1'", and(bigX(plan.Gt, 1), is("r1")), "r1"},
		{"x::bigint > 1 and id = 'r2'", and(bigX(plan.Gt, 1), is("r2")), fails},
		{"x::bigint > 1 and id = 'r1' and b", and(and(bigX(plan.Gt, 1), is("r1")), col("b")), "r1"},
		{"id = 'r2' or x::bigint = 7", or(is("r2"), bigX(plan.Eq, 7)), "r1 r2"},
		{"x::bigint = 7 or id = 'r2'", or(bigX(plan.Eq, 7), is("r2")), fails},
		{"not (id = 'r1' and x::bigint > 1)", &plan.Not{X: and(is("r1"), bigX(plan.Gt, 1))}, fails},

		// A side that reads no column decides an OR that it makes true and an AND that
		// it makes false. The other side is not computed.
		{"x::bigint > 1 or true", or(bigX(plan.Gt, 1), lit(true)), "r1 r2 r3 r4"},
		{"x::bigint > 1 or 1 = 1", or(bigX(plan.Gt, 1), cmp(lit(1), plan.Eq, lit(1))), "r1 r2 r3 r4"},
		{"x::bigint > 1 and false", and(bigX(plan.Gt, 1), lit(false)), ""},
		{"x::bigint > 1 and id = 'r2' and false", and(and(bigX(plan.Gt, 1), is("r2")), lit(false)), ""},
		{"not (x::bigint > 1 or true)", &plan.Not{X: or(bigX(plan.Gt, 1), lit(true))}, ""},
		{"(x::bigint > 1 or true) and id = 'r2'", and(or(bigX(plan.Gt, 1), lit(true)), is("r2")), "r2"},
		{"x::bigint > 1 or (id = 'r1' or true)", or(bigX(plan.Gt, 1), or(is("r1"), lit(true))), "r1 r2 r3 r4"},
		{"'no'::bigint > 1 or true", or(cmp(cast(lit("no"), value.BigIntType), plan.Gt, lit(1)), lit(true)), "r1 r2 r3 r4"},
		// A constant that changes nothing goes, and the other side stands in the place
		// of the AND or the OR. A NULL stays.
		{"x::bigint > 1 or false", or(bigX(plan.Gt, 1), lit(false)), fails},
		{"x::bigint > 1 and true", and(bigX(plan.Gt, 1), lit(true)), fails},
		{"x::bigint > 1 or null", or(bigX(plan.Gt, 1), lit(nil)), fails},
		{"x::bigint > 1 or 'no'::bigint > 1", or(bigX(plan.Gt, 1), cmp(cast(lit("no"), value.BigIntType), plan.Gt, lit(1))), fails},
		{"(true and n in (2, x::bigint)) or id = 'r9'", or(and(lit(true), in(col("n"), lit(2), xBig)), is("r9")), "r2"},
		{"(id = 'r9' or false) or n in (2, x::bigint)", or(or(is("r9"), lit(false)), in(col("n"), lit(2), xBig)), fails},

		// What stands after a value of the type NULL is not computed.
		{"null = x::bigint", cmp(lit(nil), plan.Eq, xBig), ""},
		{"null < x::bigint or id = 'r1'", or(cmp(lit(nil), plan.Lt, xBig), is("r1")), "r1"},
		{"null::bigint = x::bigint", cmp(cast(lit(nil), value.BigIntType), plan.Eq, xBig), ""},
		{"null is distinct from x::bigint", cmp(lit(nil), plan.Distinct, xBig), fails},
		{"null in (2, x::bigint)", in(lit(nil), lit(2), xBig), ""},
		{"null not in (2, x::bigint)", &plan.In{X: lit(nil), List: []plan.Expr{lit(2), xBig}, Negated: true}, ""},
		{"null in ('7', 'zz', '2.5', '9', 'no'::bigint::varchar)", in(lit(nil), lit("7"), lit("zz"), lit("2.5"), lit("9"), noNumber), fails},
		{"null in ('7', 'zz', '2.5', '9', x::bigint::varchar)", in(lit(nil), lit("7"), lit("zz"), lit("2.5"), lit("9"), cast(xBig, value.VarcharType)), ""},
		{"null like x::bigint::varchar", &plan.Like{X: lit(nil), Pattern: cast(xBig, value.VarcharType)}, ""},
		// So is what stands after a NULL that has the type of the other operand, which
		// the binder makes of a written NULL and of nc.owner in a column of nulls.
		{"null < x::bigint", cmp(lit(value.Null, value.BigIntType), plan.Lt, xBig), ""},
		{"id = 'r1' or null <> x::bigint", or(is("r1"), cmp(lit(value.Null, value.BigIntType), plan.Ne, xBig)), "r1"},
		{"null not like x::bigint::varchar", &plan.Like{X: lit(value.Null, value.VarcharType), Pattern: cast(xBig, value.VarcharType), Negated: true}, ""},
		{"null::bigint in (2, x::bigint)", in(lit(value.Null, value.BigIntType), lit(2), xBig), ""},
		{"null is not distinct from x::bigint", cmp(lit(value.Null, value.BigIntType), plan.NotDistinct, xBig), fails},
		{"id = 'r1' or null::bigint in (2, x::bigint)", or(is("r1"), in(lit(value.Null, value.BigIntType), lit(2), xBig)), fails},
		// An IN after such a value computes every entry, if it is not in the first
		// side of an AND or OR.
		{"null in (2, x::bigint) or id = 'r1'", or(in(lit(nil), lit(2), xBig), is("r1")), "r1"},
		{"id = 'r1' or null in (2, x::bigint)", or(is("r1"), in(lit(nil), lit(2), xBig)), fails},
		{"id = 'r1' or not (null in (2, x::bigint))", or(is("r1"), &plan.Not{X: in(lit(nil), lit(2), xBig)}), fails},
		{"not (id = 'r1' or null in (2, x::bigint))", &plan.Not{X: or(is("r1"), in(lit(nil), lit(2), xBig))}, fails},
		{"not (null in (2, x::bigint) or id = 'r1')", &plan.Not{X: or(in(lit(nil), lit(2), xBig), is("r1"))}, ""},
		{"id <> 'r9' and (id = 'r1' or null in (2, x::bigint))", and(cmp(col("id"), plan.Ne, lit("r9")), or(is("r1"), in(lit(nil), lit(2), xBig))), fails},
		{"(id = 'r2' and null in (2, x::bigint)) or id = 'r9'", or(and(is("r2"), in(lit(nil), lit(2), xBig)), is("r9")), fails},
		{"(null in (2, x::bigint) and id = 'r2') or id = 'r1'", or(and(in(lit(nil), lit(2), xBig), is("r2")), is("r1")), "r1"},
		// COALESCE is as an OR in this: its first argument is the first side.
		{"coalesce(null in (2, x::bigint), b)", call("coalesce", in(lit(nil), lit(2), xBig), col("b")), "r1 r4"},
		{"coalesce(id = 'r2' and null, null in (2, x::bigint))", call("coalesce", and(is("r2"), lit(nil)), in(lit(nil), lit(2), xBig)), fails},
		// So does one in a side that reads no column, which then has no value and
		// stays: the other side is computed, in the place where it is written.
		{"(null in ('no'::bigint::varchar, 'a')) is null or x::bigint > 1", or(nullIn(false), bigX(plan.Gt, 1)), "r1 r2 r3 r4"},
		{"id = 'r1' or (null in ('no'::bigint::varchar, 'a')) is null", or(is("r1"), nullIn(false)), fails},
		{"(null in ('no'::bigint::varchar, 'a')) is not null or n in (2, x::bigint)", or(nullIn(true), in(col("n"), lit(2), xBig)), fails},

		// An IN stops at the entry that equals X, if it is the condition, a side of
		// an AND at its top, or the first side of an AND or OR below that.
		{"n in (2, x::bigint)", in(col("n"), lit(2), xBig), "r2"},
		{"n in (x::bigint, 2)", in(col("n"), xBig, lit(2)), fails},
		{"id <> 'r9' and n in (2, x::bigint)", and(cmp(col("id"), plan.Ne, lit("r9")), in(col("n"), lit(2), xBig)), "r2"},
		{"n in (2, x::bigint) or id = 'r9'", or(in(col("n"), lit(2), xBig), is("r9")), "r2"},
		{"id = 'r9' or n in (2, x::bigint)", or(is("r9"), in(col("n"), lit(2), xBig)), fails},
		{"(n in (2, x::bigint) and id = 'r2') or b", or(and(in(col("n"), lit(2), xBig), is("r2")), col("b")), "r1 r2 r4"},
		{"(id = 'r2' and n in (2, x::bigint)) or b", or(and(is("r2"), in(col("n"), lit(2), xBig)), col("b")), fails},
		{"id <> 'r9' and (id = 'r9' or n in (2, x::bigint))", and(cmp(col("id"), plan.Ne, lit("r9")), or(is("r9"), in(col("n"), lit(2), xBig))), fails},
		{"id <> 'r9' and (n in (2, x::bigint) or id = 'r9')", and(cmp(col("id"), plan.Ne, lit("r9")), or(in(col("n"), lit(2), xBig), is("r9"))), "r2"},
		{"n not in (2, x::bigint)", &plan.In{X: col("n"), List: []plan.Expr{lit(2), xBig}, Negated: true}, fails},
		{"not (n in (2, x::bigint))", &plan.Not{X: in(col("n"), lit(2), xBig)}, fails},
		{"(n in (2, x::bigint)) is true", &plan.IsBool{X: in(col("n"), lit(2), xBig), Value: true}, fails},
		// Five entries that all read no column are looked up, and all computed.
		{"id <> 'r3' and x in ('7', 'zz', '2.5', 'no'::bigint::varchar)", and(cmp(col("id"), plan.Ne, lit("r3")), in(col("x"), lit("7"), lit("zz"), lit("2.5"), noNumber)), "r1 r2 r4"},
		{"id <> 'r3' and x in ('7', 'zz', '2.5', '9', 'no'::bigint::varchar)", and(cmp(col("id"), plan.Ne, lit("r3")), in(col("x"), lit("7"), lit("zz"), lit("2.5"), lit("9"), noNumber)), fails},
		{"id <> 'r3' and x in ('7', 'zz', '2.5', lower('Q'), 'no'::bigint::varchar)", and(cmp(col("id"), plan.Ne, lit("r3")), in(col("x"), lit("7"), lit("zz"), lit("2.5"), call("lower", lit("Q")), noNumber)), fails},
		{"id <> 'r3' and x in ('7', 'zz', '2.5', '9', lower('no'::bigint::varchar))", and(cmp(col("id"), plan.Ne, lit("r3")), in(col("x"), lit("7"), lit("zz"), lit("2.5"), lit("9"), call("lower", noNumber))), fails},
		{"id <> 'r3' and x in ('7', 'zz', '2.5', '9', ('no'::bigint::varchar is null)::varchar)", and(cmp(col("id"), plan.Ne, lit("r3")), in(col("x"), lit("7"), lit("zz"), lit("2.5"), lit("9"), cast(&plan.IsNull{X: noNumber}, value.VarcharType))), fails},
		{"id <> 'r3' and x in ('7', 'zz', '2.5', ('a' = any(['a']))::varchar, 'no'::bigint::varchar)", and(cmp(col("id"), plan.Ne, lit("r3")), in(col("x"), lit("7"), lit("zz"), lit("2.5"), cast(&plan.EqualsAny{X: lit("a"), List: lit(value.List([]value.Value{value.Varchar("a")}), value.ListOf(value.VarcharType))}, value.VarcharType), noNumber)), "r1 r2 r4"},
		{"id <> 'r3' and x in ('7', 'zz', '2.5', lower(id), 'no'::bigint::varchar)", and(cmp(col("id"), plan.Ne, lit("r3")), in(col("x"), lit("7"), lit("zz"), lit("2.5"), call("lower", col("id")), noNumber)), "r1 r2 r4"},
		{"id <> 'r3' and x in ('7', 'zz', '2.5', id, 'no'::bigint::varchar)", and(cmp(col("id"), plan.Ne, lit("r3")), in(col("x"), lit("7"), lit("zz"), lit("2.5"), col("id"), noNumber)), "r1 r2 r4"},
	}
	check := func(from string, c condition) {
		t.Run(c.sql, func(t *testing.T) {
			q := &plan.Query{Root: &plan.Project{Input: &plan.Filter{Input: cellsScan(), Cond: c.cond}, Items: []plan.Item{{Name: "id", Expr: col("id")}}}}
			res, err := Execute(q, cells, nil)
			got := fails
			if err == nil {
				var ids []string
				for _, row := range res.Table.Rows {
					ids = append(ids, row[0].Str())
				}
				got = strings.Join(ids, " ")
			} else if de, ok := errors.AsType[*diag.Error](err); !ok || de.Kind != diag.Conversion {
				t.Fatalf("Execute: %v, want a conversion", err)
			}
			if got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
			if !withDuckDB {
				return
			}
			answer := runDuckDB(t, "select coalesce(string_agg(id, ' ' order by id), '') from "+from+" where "+c.sql)
			duck := fails
			if answer.Err == "" {
				duck = strings.Trim(string(answer.Rows[0][0]), `"`)
			} else if !strings.HasPrefix(answer.Err, fails) {
				t.Fatalf("DuckDB: %s", answer.Err)
			}
			if duck != c.want {
				t.Errorf("DuckDB answers %q, want %q", duck, c.want)
			}
		})
	}
	for _, c := range cases {
		check("stdin", c)
	}
	// The NOT of an AND is the OR of the NOTs, which stops at the first that is
	// true, and the NOT of an OR is the AND of them, whose sides are filters of
	// their own. DuckDB makes them so where no side of the NOT can fail, so the x
	// of these is an item of a query in FROM, which comes into the place of the
	// column later. Where DuckDB leaves the NOT as it is, as in the case of
	// `not (id = 'r1' and x::bigint > 1)` above, and where its value is wanted,
	// every side is computed.
	const items = "(select id, n, b, x::bigint as x, id = 'r1' and x::bigint > 1 as c from stdin)"
	for _, c := range []condition{
		{"not (id <> 'r2' and x > 1)", split(and(isNot("r2"), bigX(plan.Gt, 1))), "r2"},
		{"not (x > 1 and id <> 'r2')", split(and(bigX(plan.Gt, 1), isNot("r2"))), fails},
		{"not (id = 'r2' or x > 7)", split(or(is("r2"), bigX(plan.Gt, 7))), "r1 r4"},
		{"not (x > 7 or id = 'r2')", split(or(bigX(plan.Gt, 7), is("r2"))), "r1 r4"},
		{"not (id <> 'r2' and x > 1) or id = 'r1'", or(split(and(isNot("r2"), bigX(plan.Gt, 1))), is("r1")), "r1 r2"},
		{"id = 'r1' or not (id <> 'r2' and x > 1)", or(is("r1"), split(and(isNot("r2"), bigX(plan.Gt, 1)))), "r1 r2"},
		{"not (id = 'r2' or x > 7) and b", and(split(or(is("r2"), bigX(plan.Gt, 7))), col("b")), "r1 r4"},
		{"not (id <> 'r2' and (x > 1 or b))", split(and(isNot("r2"), or(bigX(plan.Gt, 1), col("b")))), "r2"},
		{"not (id <> 'r2' and not (x <= 1 and b))", split(and(isNot("r2"), split(and(bigX(plan.Le, 1), col("b"))))), "r2"},
		// An AND of such a NOT below an OR is in one filter: its sides from the left.
		{"n = 9 or not (x > 7 or id = 'r2')", or(cmp(col("n"), plan.Eq, lit(9)), split(or(bigX(plan.Gt, 7), is("r2")))), fails},
		{"n = 9 or not (id = 'r2' or x > 7)", or(cmp(col("n"), plan.Eq, lit(9)), split(or(is("r2"), bigX(plan.Gt, 7)))), "r1 r4"},
		{"not (n <> 9 and (x > 7 or id = 'r2'))", split(and(cmp(col("n"), plan.Ne, lit(9)), or(bigX(plan.Gt, 7), is("r2")))), fails},
		{"not not (id = 'r2' or x > 7)", split(split(or(is("r2"), bigX(plan.Gt, 7)))), "r2"},
		{"(not (id <> 'r2' and x > 1)) is true", &plan.IsBool{X: split(and(isNot("r2"), bigX(plan.Gt, 1))), Value: true}, fails},
		{"not (id <> 'r2' and n in (2, x))", split(and(isNot("r2"), in(col("n"), lit(2), xBig))), "r1 r2 r4"},
		{"not (id = 'r9' or n in (2, x))", split(or(is("r9"), in(col("n"), lit(2), xBig))), fails},
		{"not (id <> 'r2' and false)", split(and(isNot("r2"), lit(false))), "r1 r2 r3 r4"},
		{"not (id = 'r2' or true) and x > 1", and(split(or(is("r2"), lit(true))), bigX(plan.Gt, 1)), ""},
		// In an OR with a part that reads no column and has no value, the NOT is
		// computed as it is written.
		{"not (id <> 'r2' and x > 1) or 'no'::bigint > 1", or(split(and(isNot("r2"), bigX(plan.Gt, 1))), cmp(cast(lit("no"), value.BigIntType), plan.Gt, lit(1))), fails},
		{"not (id <> 'r2' and x > 1) or '7'::bigint > 8", or(split(and(isNot("r2"), bigX(plan.Gt, 1))), cmp(cast(lit("7"), value.BigIntType), plan.Gt, lit(8))), "r2"},
		{"not (id <> 'r2' and x > 1) and 'no'::bigint > 1", and(split(and(isNot("r2"), bigX(plan.Gt, 1))), cmp(cast(lit("no"), value.BigIntType), plan.Gt, lit(1))), fails},
		// What came into the place of a column below such a NOT is one value, also
		// where it is an AND, as c is.
		{"not (id = 'r9' or c)", &plan.Not{X: or(is("r9"), and(is("r1"), bigX(plan.Gt, 1))),
			Split: and(&plan.Not{X: is("r9")}, &plan.Not{X: and(is("r1"), bigX(plan.Gt, 1))})}, fails},
		{"not (id = 'r9' or (id = 'r1' and x > 1))", split(or(is("r9"), and(is("r1"), bigX(plan.Gt, 1)))), "r2 r3 r4"},
	} {
		check(items, c)
	}
	// DuckDB takes a part that every side of an OR has out of that OR, and
	// computes it before the rest for each row that reaches the OR
	// (internal/plan/takenout.go). Row 2 fails in x, and neither side of the ORs
	// that these NOTs become computes x for it: the n of the row is 2, and its id
	// is r2.
	nIs := func(op plan.CompareOp, n int) plan.Expr { return cmp(col("n"), op, lit(n)) }
	always := cmp(lit(1), plan.Eq, lit(1))
	// A run of three ORs as a query has it, where each OR has a place in the
	// text: one without a place is no part of the run around it (sidesOf).
	orOf := func(sides ...plan.Expr) plan.Expr {
		run := sides[0]
		for _, side := range sides[1:] {
			run = &plan.Logic{Span: diag.Span{Length: 1}, Op: plan.Or, Left: run, Right: side}
		}
		return run
	}
	for _, c := range []condition{
		// `(n <> 2 and x <= 7) or (id <> 'r2' and x <= 7)` is `x <= 7 and (n <> 2 or id <> 'r2')`.
		{"n = 9 or not ((n = 2 or x > 7) and (id = 'r2' or x > 7))",
			or(nIs(plan.Eq, 9), split(and(or(nIs(plan.Eq, 2), bigX(plan.Gt, 7)), or(is("r2"), bigX(plan.Gt, 7))))), fails},
		{"n = 9 or not ((id = 'r2' or x > 7) and (n = 2 or x > 7))",
			or(nIs(plan.Eq, 9), split(and(or(is("r2"), bigX(plan.Gt, 7)), or(nIs(plan.Eq, 2), bigX(plan.Gt, 7))))), fails},
		{"n = 9 or (n < 9 and (not (n = 2 or x > 7) or not (id = 'r2' or x > 7)))",
			or(nIs(plan.Eq, 9), and(nIs(plan.Lt, 9), or(split(or(nIs(plan.Eq, 2), bigX(plan.Gt, 7))), split(or(is("r2"), bigX(plan.Gt, 7)))))), fails},
		// One side is an AND that the query writes, and the other one that a NOT became.
		{"n = 9 or (n < 9 and ((n <> 2 and x <= 7) or not (id = 'r2' or x > 7)))",
			or(nIs(plan.Eq, 9), and(nIs(plan.Lt, 9), or(and(nIs(plan.Ne, 2), bigX(plan.Le, 7)), split(or(is("r2"), bigX(plan.Gt, 7)))))), fails},
		// Two parts: DuckDB tests them in an order that is not known, and x fails in
		// the row in either.
		{"n = 9 or not ((n = 2 or x > 7 or id = 'r3') and (id = 'r2' or x > 7 or id = 'r3'))",
			or(nIs(plan.Eq, 9), split(and(orOf(nIs(plan.Eq, 2), bigX(plan.Gt, 7), is("r3")), orOf(is("r2"), bigX(plan.Gt, 7), is("r3"))))), fails},
		// No part where one side does not have it.
		{"n = 9 or not ((n = 2 or x > 7) and (id = 'r2' or x > 8))",
			or(nIs(plan.Eq, 9), split(and(or(nIs(plan.Eq, 2), bigX(plan.Gt, 7)), or(is("r2"), bigX(plan.Gt, 8))))), "r1 r4"},
		// An OR at the top: the part is a filter of its own, after the one that cannot fail.
		{"not (n = 2 or x > 7) or not (id = 'r2' or x > 7)",
			or(split(or(nIs(plan.Eq, 2), bigX(plan.Gt, 7))), split(or(is("r2"), bigX(plan.Gt, 7)))), "r1 r4"},
		// A side that DuckDB took out of an AND hides no part, and a NOT of which it
		// has the answer is no side.
		{"n = 9 or (n < 9 and (not (n = 2 or x > 7) or not ((id = 'r2' or x > 7) and 1 = 1)))",
			or(nIs(plan.Eq, 9), and(nIs(plan.Lt, 9), or(split(or(nIs(plan.Eq, 2), bigX(plan.Gt, 7))), split(and(or(is("r2"), bigX(plan.Gt, 7)), always))))), fails},
		{"n = 9 or (n < 9 and (not (n = 2 or x > 7) or not (id = 'r2' or x > 7 or 1 = 1)))",
			or(nIs(plan.Eq, 9), and(nIs(plan.Lt, 9), or(split(or(nIs(plan.Eq, 2), bigX(plan.Gt, 7))), split(orOf(is("r2"), bigX(plan.Gt, 7), always))))), "r1 r4"},
		// The NOT of an OR out of which DuckDB took a part is one filter, `id = 'r9'
		// or (x > 7 and n <> 2)`, which tests its parts in that order: not the
		// filters `id = 'r9' or x > 7` and `id = 'r9' or n <> 2`, of which the second
		// would drop row 2.
		{"not ((id <> 'r9' and x <= 7) or (id <> 'r9' and n = 2))",
			split(or(and(isNot("r9"), bigX(plan.Le, 7)), and(isNot("r9"), nIs(plan.Eq, 2)))), fails},
		{"not ((id <> 'r9' and n = 2) or (id <> 'r9' and x <= 7))",
			split(or(and(isNot("r9"), nIs(plan.Eq, 2)), and(isNot("r9"), bigX(plan.Le, 7)))), ""},
		{"not (not ((id = 'r9' or x > 7) and (id = 'r9' or n <> 2)))",
			split(split(and(or(is("r9"), bigX(plan.Gt, 7)), or(is("r9"), nIs(plan.Ne, 2))))), fails},
		{"n < 9 and not ((id <> 'r9' and x <= 7) or (id <> 'r9' and n = 2))",
			and(nIs(plan.Lt, 9), split(or(and(isNot("r9"), bigX(plan.Le, 7)), and(isNot("r9"), nIs(plan.Eq, 2))))), fails},
		// Of `k or (k and a)` DuckDB keeps k alone, and never computes a.
		{"not (id = 'r2' or (id = 'r2' and x > 7))", split(or(is("r2"), and(is("r2"), bigX(plan.Gt, 7)))), "r1 r3 r4"},
		{"not ((id = 'r2' and x > 7) or id = 'r2')", split(or(and(is("r2"), bigX(plan.Gt, 7)), is("r2"))), "r1 r3 r4"},
	} {
		check(items, c)
	}
	// The other side reads a column: a constant FALSE would decide the AND before a row is read.
	dropped := &plan.Filter{Input: cellsScan(), Cond: and(&plan.IsNull{X: call("strptime", lit("zz"), lit("%H"))}, cmp(col("id"), plan.Eq, lit("no such id")))}
	if _, r, err := execute(&plan.Query{Root: dropped}, cells, nil); err != nil || len(r.ofQuery) != 1 {
		t.Errorf("err = %v, want none, and one error kept for all the rows that fail and do not pass", err)
	}
}

// A side that reads no column is folded once. A condition with 64 of them that
// have no value took twice as long with each one, also where another expression
// stands between an OR and the next.
func TestCondition_ConstantSides(t *testing.T) {
	flat, nested := plan.Expr(lit(nil)), plan.Expr(lit(nil))
	for range 64 {
		flat, nested = or(lit(nil), flat), or(lit(nil), &plan.Not{X: nested})
	}
	for name, sides := range map[string]plan.Expr{"null or (null or …)": flat, "null or not (null or not (…))": nested} {
		t.Run(name, func(t *testing.T) {
			q := &plan.Query{Root: &plan.Filter{Input: cellsScan(), Cond: or(cmp(col("id"), plan.Eq, lit("r1")), sides)}}
			done := make(chan error, 1)
			go func() {
				res, err := Execute(q, cells, nil)
				if err == nil && len(res.Table.Rows) != 1 {
					err = errors.New("the rows are not the one of r1")
				}
				done <- err
			}()
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("Execute has not returned after 10 seconds")
			}
		})
	}
}

// DuckDB cannot show this: it takes no text that is not UTF-8.
func TestCharacter_NotUTF8(t *testing.T) {
	for n, want := range map[int64]string{1: "a", 2: "\xff", 3: "b", -2: "\xff", 4: ""} {
		if got := character("a\xffb", n); got != want {
			t.Errorf("character %d = %q, want %q", n, got, want)
		}
	}
}
