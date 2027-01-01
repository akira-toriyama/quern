package compare

import (
	"encoding/json/jsontext"
	"strings"
	"testing"
)

func TestCellEqual(t *testing.T) {
	cases := []struct {
		typ  string
		duck string
		cell string
		want bool
	}{
		{typ: "BIGINT", duck: `10`, cell: "10", want: true},
		{typ: "BIGINT", duck: `9007199254740993`, cell: "9007199254740992", want: false},
		{typ: "HUGEINT", duck: `"3"`, cell: "3", want: true},
		{typ: "DECIMAL(3,2)", duck: `"1.50"`, cell: "1.5", want: true},
		{typ: "DOUBLE", duck: `1000.0`, cell: "1e3", want: true},
		{typ: "DOUBLE", duck: `0.1`, cell: "0.10000000000000002", want: false},
		{typ: "DECIMAL(3,2)", duck: `"1.50"`, cell: "3/2", want: false},
		{typ: "DOUBLE", duck: `1000.0`, cell: "1_000", want: false},
		{typ: "BIGINT", duck: `null`, cell: `\N`, want: true},
		{typ: "BIGINT", duck: `null`, cell: "NULL", want: false},
		{typ: "BIGINT", duck: `0`, cell: `\N`, want: false},
		{typ: "VARCHAR", duck: `"NULL"`, cell: "NULL", want: true},
		{typ: "VARCHAR", duck: `"NULL"`, cell: `\N`, want: false},
		{typ: "VARCHAR", duck: `"\\N"`, cell: `\N`, want: false},
		{typ: "VARCHAR", duck: `"\\N"`, cell: `\\N`, want: true},
		{typ: "JSON", duck: `null`, cell: "null", want: true},
		{typ: "JSON", duck: `null`, cell: null, want: true},
		{typ: "JSON", duck: `"null"`, cell: "null", want: false},
		{typ: "JSON", duck: `"x"`, cell: null, want: false},
		{typ: "VARCHAR", duck: `null`, cell: "", want: false},
		{typ: "VARCHAR", duck: `"1"`, cell: "1.0", want: false},
		{typ: "TIMESTAMP WITH TIME ZONE", duck: `"2026-12-16 17:10:00+09"`, cell: "2026-12-16T08:10:00Z", want: true},
		{typ: "TIMESTAMP WITH TIME ZONE", duck: `"2026-12-16 17:10:00.5+05:30"`, cell: "2026-12-16T17:10:00.500+05:30", want: true},
		{typ: "TIMESTAMP WITH TIME ZONE", duck: `"2026-12-16 17:10:00+09"`, cell: "2026-12-16T17:10:00Z", want: false},
		// The text of a time is not a time: a cast to VARCHAR has one right spelling.
		{typ: "VARCHAR", duck: `"2026-12-16 17:10:00+09"`, cell: "2026-12-16T17:10:00+09:00", want: false},
		{typ: "TIMESTAMP", duck: `"2026-12-16 17:10:00"`, cell: "2026-12-16T17:10:00", want: true},
		{typ: "DATE", duck: `"2026-09-01"`, cell: "2026-9-1", want: true},
		// The years that time.Parse does not read, and an offset with seconds.
		{typ: "TIMESTAMP", duck: `"294247-01-10 04:00:54.775806"`, cell: "294247-01-10T04:00:54.775806", want: true},
		{typ: "TIMESTAMP", duck: `"294247-01-10 04:00:54.775806"`, cell: "29424-01-10T04:00:54.775806", want: false},
		{typ: "TIMESTAMP", duck: `"290309-12-22 (BC) 00:00:00"`, cell: "-290308-12-22T00:00:00", want: true},
		{typ: "TIMESTAMP", duck: `"290309-12-22 (BC) 00:00:00"`, cell: "-290309-12-22T00:00:00", want: false},
		{typ: "TIMESTAMP", duck: `"0001-01-01 (BC) 00:00:00"`, cell: "0000-01-01T00:00:00", want: true},
		{typ: "TIMESTAMP", duck: `"0001-01-01 00:00:00"`, cell: "0000-01-01T00:00:00", want: false},
		{typ: "DATE", duck: `"0044-03-15 (BC)"`, cell: "-0043-03-15", want: true},
		{typ: "TIMESTAMP WITH TIME ZONE", duck: `"0044-03-13 (BC) 18:52:40+09:18:59"`, cell: "-0043-03-13T09:33:41Z", want: true},
		{typ: "TIMESTAMP WITH TIME ZONE", duck: `"1582-01-01 00:00:00+09:18:59"`, cell: "1581-12-31T14:41:01Z", want: true},
		{typ: "TIMESTAMP WITH TIME ZONE", duck: `"1582-01-01 00:00:00+09:18:59"`, cell: "1582-12-31T14:41:01Z", want: false},
		{typ: "TIMESTAMP", duck: `"infinity"`, cell: "infinity", want: true},
		{typ: "TIMESTAMP", duck: `"infinity"`, cell: "294247-01-10T04:00:54.775807", want: false},
		{typ: "TIME", duck: `"17:10:00"`, cell: "17:10", want: true},
		{typ: "UUID", duck: `"550e8400-e29b-41d4-a716-446655440000"`, cell: "550E8400-E29B-41D4-A716-446655440000", want: true},
		{typ: "INTERVAL", duck: `"1 day"`, cell: "24:00:00", want: false},
		{typ: `"NULL"`, duck: `null`, cell: `\N`, want: true},

		{typ: "VARCHAR", duck: `"a\tb\\n"`, cell: `a\tb\\n`, want: true},
		{typ: "VARCHAR", duck: `"a\\nb"`, cell: `a\nb`, want: false},
		{typ: "VARCHAR", duck: `"[\"a\nb\"]"`, cell: `["a\nb"]`, want: true},

		{typ: "VARCHAR[]", duck: `["a\nb\\"]`, cell: `["a\nb\\"]`, want: true},
		{typ: "VARCHAR[]", duck: `["a\nb"]`, cell: `["a\\nb"]`, want: false},
		{typ: "VARCHAR[]", duck: `["a","b"]`, cell: `["a", "b"]`, want: true},
		{typ: "VARCHAR[]", duck: `["a","b"]`, cell: `["b","a"]`, want: false},
		{typ: "VARCHAR[]", duck: `["1"]`, cell: `[1]`, want: false},
		{typ: "VARCHAR[]", duck: `["a"]`, cell: `a`, want: false},
		{typ: "HUGEINT[]", duck: `["1"]`, cell: `[1]`, want: true},
		{typ: "BIGINT[]", duck: `[1]`, cell: `["1"]`, want: false},
		{typ: "TIMESTAMP WITH TIME ZONE[]", duck: `["2026-12-16 17:10:00+09"]`, cell: `["2026-12-16T17:10:00+09:00"]`, want: true},
		{typ: `STRUCT("a b" DATE, x STRUCT(y BIGINT)[], "c""d" "NULL")`, duck: `{"a b":"2026-09-01","x":[{"y":1}],"c\"d":null}`, cell: `{"a b":"2026-9-1","x":[{"y":1}],"c\"d":null}`, want: true},
		{typ: "STRUCT(a BIGINT, b BIGINT)", duck: `{"a":1,"b":null}`, cell: `{"a":1}`, want: true},
		{typ: "STRUCT(a BIGINT, b BIGINT)", duck: `{"a":1,"b":null}`, cell: `{"b":null,"a":1}`, want: true},
		{typ: "STRUCT(a BIGINT, b BIGINT)", duck: `{"a":1,"b":2}`, cell: `{"a":1}`, want: false},
		{typ: "STRUCT(a BIGINT, b BIGINT)", duck: `{"a":1,"b":2}`, cell: `{"a":2,"b":1}`, want: false},
		{typ: "STRUCT(a BIGINT)", duck: `{"a":1}`, cell: `{"a":1,"b":null}`, want: false},
		{typ: "STRUCT(a BIGINT, b DATE)", duck: `{"a":1,"b":"2026-09-01"}`, cell: `{"b":"2026-9-1","a":1}`, want: true},
		{typ: "STRUCT(a BIGINT)", duck: `{"a":1}`, cell: `{"A":1}`, want: false},
		{typ: "STRUCT(a STRUCT(b BIGINT))", duck: `{"a":{"b":null}}`, cell: `{"a":{}}`, want: true},
		{typ: "STRUCT(a STRUCT(b BIGINT))", duck: `{"a":{"b":null}}`, cell: `{}`, want: false},
		{typ: "STRUCT(a DOUBLE)[]", duck: `[{"a":1000.0},{"a":null}]`, cell: `[{"a":1e3},{}]`, want: true},
		{typ: "MAP(VARCHAR, BIGINT)", duck: `{"a":1,"b":null}`, cell: `{"a":1}`, want: false},
		{typ: "MAP(VARCHAR, DATE)", duck: `{"k":"2026-09-01","l":"2026-09-02"}`, cell: `{"k":"2026-9-1","l":"2026-9-2"}`, want: true},
		{typ: "JSON", duck: `{"a":1.0}`, cell: `{"a":1}`, want: true},
		{typ: "JSON", duck: `1000.0`, cell: "1e3", want: true},
		{typ: "JSON", duck: `0.1`, cell: "0.10", want: true},
		{typ: "JSON", duck: `9007199254740993`, cell: "9007199254740992", want: false},
		{typ: "JSON", duck: `{"a":1,"b":null}`, cell: `{"a":1}`, want: false},
		{typ: "JSON", duck: `"web"`, cell: `"web"`, want: true},
		{typ: "JSON", duck: `"web"`, cell: `web`, want: false},
	}
	for _, c := range cases {
		typ, err := parseType(c.typ)
		if err != nil {
			t.Errorf("parseType: %v", err)
			continue
		}
		if got := cellEqual(typ, jsontext.Value(c.duck), c.cell); got != c.want {
			t.Errorf("cellEqual(%s, %s, %q) = %t, want %t", c.typ, c.duck, c.cell, got, c.want)
		}
	}
}

func TestEndsInOrderBy(t *testing.T) {
	cases := []struct {
		sql  string
		want bool
	}{
		{sql: "select id from stdin ORDER\n BY id", want: true},
		{sql: "select id from (select id from stdin) order by(id)", want: true},
		{sql: "select id from stdin", want: false},
		{sql: "select list(id order by n) as ids from stdin", want: false},
		{sql: `select 'a '' order by b' as "x order by y" from stdin`, want: false},
	}
	for _, c := range cases {
		if got := EndsInOrderBy(c.sql); got != c.want {
			t.Errorf("EndsInOrderBy(%q) = %t, want %t", c.sql, got, c.want)
		}
	}
}

// Quern has to do what a process of quern does, which Read has the form of.
func TestQuern(t *testing.T) {
	const input = `[{"id":"a\tb","n":null},{"id":"c","n":[1, 2]}]`
	cases := []struct {
		name string
		sql  string
		want Output
	}{
		{name: "a result", sql: "select id, n from stdin", want: Output{Columns: []string{"id", "n"}, Rows: [][]string{{`a\tb`, `\N`}, {"c", "[1,2]"}}}},
		{name: "an error", sql: "select x from stdin", want: Output{Kind: "column-not-found"}},
		{name: "SQL that quern cannot run", sql: "select count(*) over () from stdin", want: Output{Kind: "unsupported-syntax"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Quern(strings.NewReader(input), c.sql)
			if got.Kind != c.want.Kind || got.Broken != "" || got.Text() != c.want.Text() {
				t.Errorf("Quern = %+v, want %+v", got, c.want)
			}
		})
	}
}

// panicking is an input that makes quern panic.
type panicking struct{}

func (panicking) Read([]byte) (int, error) { panic("boom") }

func TestQuern_APanicIsBroken(t *testing.T) {
	if got := Quern(panicking{}, "select id from stdin"); !strings.Contains(got.Broken, "boom") {
		t.Errorf("Quern = %+v, want it broken by the panic", got)
	}
}
