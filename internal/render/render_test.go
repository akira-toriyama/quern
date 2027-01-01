package render

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/akira-toriyama/quern/internal/value"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// table is one column named v of the given type.
func table(typ value.Type, cells ...value.Value) value.Table {
	t := value.Table{Columns: []value.Field{{Name: "v", Type: typ}}}
	for _, v := range cells {
		t.Rows = append(t.Rows, []value.Value{v})
	}
	return t
}

// writer renders a table in one of the four formats and writes it.
type writer func(io.Writer, value.Table) (Report, error)

func as(f Format) writer {
	return func(w io.Writer, t value.Table) (Report, error) {
		out := Render(t, f)
		return out.Report, out.Write(w)
	}
}

var (
	TSV       = as(Format{})
	JSON      = as(Format{JSON: true})
	ShortTSV  = as(Format{Short: true})
	ShortJSON = as(Format{JSON: true, Short: true})
)

func render(t *testing.T, write writer, tab value.Table) (string, Report) {
	t.Helper()
	var out bytes.Buffer
	report, err := write(&out, tab)
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	return out.String(), report
}

func checkRender(t *testing.T, form string, write writer, tab value.Table, wantText string, want Report) {
	t.Helper()
	text, report := render(t, write, tab)
	if text != wantText {
		t.Errorf("%s = %q, want %q", form, text, wantText)
	}
	checkReport(t, form, report, want)
}

func checkReport(t *testing.T, of string, got, want Report) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s reports %+v, want %+v", of, got, want)
	}
}

// in1 is one cell in the column v.
func in1() Cells { return Cells{Count: 1, Columns: []string{"v"}} }

const (
	noon      = 1797408600000000 // 2026-12-16T08:10:00Z in microseconds
	writtenAt = "2026-12-16T17:10:00+09:00"
)

var (
	tokyo = time.FixedZone("", 9*3600)
	nan   = value.Double(math.NaN())
)

// Every type as a cell of TSV and as JSON, which is the same in a cell and
// inside a list. The TSV of an integer or a DECIMAL is what DuckDB 2.0.1 casts
// the same value to as a VARCHAR. The digits of a DOUBLE are value.Value.Text's
// and are tested there.
func TestCells(t *testing.T) {
	person := value.StructOf(value.Field{Name: "name", Type: value.VarcharType}, value.Field{Name: `k"`, Type: value.ListOf(value.BigIntType)})
	cases := []struct {
		name string
		typ  value.Type
		v    value.Value
		zone *time.Location
		tsv  string
		json string
	}{
		{name: "null", typ: value.VarcharType, v: value.Null, tsv: `\N`, json: "null"},
		{name: "null in a column that is always null", typ: value.NullType, v: value.Null, tsv: `\N`, json: "null"},
		{name: "the string NULL", typ: value.VarcharType, v: value.Varchar("NULL"), tsv: "NULL", json: `"NULL"`},
		{name: "the empty string", typ: value.VarcharType, v: value.Varchar(""), tsv: "", json: `""`},
		{
			name: "a string with every escape", typ: value.VarcharType, v: value.Varchar("a\tb\nc\rd\\e\"f\x01/<&>"),
			tsv: `a\tb\nc\rd\\e"f` + "\x01/<&>", json: `"a\tb\nc\rd\\e\"f\u0001/<&>"`,
		},
		{name: "a string beyond ASCII", typ: value.VarcharType, v: value.Varchar("石臼 🪨"), tsv: "石臼 🪨", json: `"石臼 🪨"`},
		{name: "boolean", typ: value.BooleanType, v: value.Boolean(true), tsv: "true", json: "true"},
		{name: "integer", typ: value.IntegerType, v: value.Integer(-7), tsv: "-7", json: "-7"},
		{name: "bigint past 2^53", typ: value.BigIntType, v: value.BigInt(9007199254740993), tsv: "9007199254740993", json: "9007199254740993"},
		{name: "hugeint, however small", typ: value.HugeIntType, v: value.HugeInt(-1, math.MaxUint64), tsv: "-1", json: "-1"},
		{name: "uhugeint", typ: value.UHugeIntType, v: value.UHugeInt(1<<63, 0), tsv: "170141183460469231731687303715884105728", json: "170141183460469231731687303715884105728"},
		{name: "bignum", typ: value.BigNumType, v: value.BigNum("340282366920938463463374607431768211456"), tsv: "340282366920938463463374607431768211456", json: "340282366920938463463374607431768211456"},
		{name: "decimal keeps its last zero", typ: value.DecimalOf(3, 2), v: value.Decimal(0, 150, 2), tsv: "1.50", json: "1.50"},
		{name: "decimal with no digit before the point", typ: value.DecimalOf(1, 1), v: value.Decimal(0, 5, 1), tsv: ".5", json: "0.5"},
		{name: "decimal with no digit before the point, negative", typ: value.DecimalOf(1, 1), v: value.Decimal(-1, math.MaxUint64-4, 1), tsv: "-.5", json: "-0.5"},
		{name: "decimal of 16 digits, none before the point", typ: value.DecimalOf(16, 16), v: value.Decimal(-1, math.MaxUint64-5000000000000000+1, 16), tsv: "-.5000000000000000", json: "-0.5000000000000000"},
		{name: "double", typ: value.DoubleType, v: value.Double(1.5), tsv: "1.5", json: "1.5"},
		{name: "double, not a number", typ: value.DoubleType, v: nan, tsv: nan.Text(), json: `"NaN"`},
		{name: "double, infinite", typ: value.DoubleType, v: value.Double(math.Inf(1)), tsv: value.Double(math.Inf(1)).Text(), json: `"Infinity"`},
		{name: "double, infinite and negative", typ: value.DoubleType, v: value.Double(math.Inf(-1)), tsv: value.Double(math.Inf(-1)).Text(), json: `"-Infinity"`},
		{name: "date", typ: value.DateType, v: value.Date(20803), tsv: "2026-12-16", json: `"2026-12-16"`},
		{name: "time", typ: value.TimeType, v: value.Time(61800500000), tsv: "17:10:00.5", json: `"17:10:00.5"`},
		{name: "computed timestamp", typ: value.TimestampType, v: value.Timestamp(noon + 120000), zone: tokyo, tsv: "2026-12-16T08:10:00.12", json: `"2026-12-16T08:10:00.12"`},
		{name: "timestamp as it was written", typ: value.TimestampType, v: value.Timestamp(noon).WithSource("2026-12-16 08:10"), tsv: "2026-12-16 08:10", json: `"2026-12-16 08:10"`},
		{name: "computed timestamptz in the zone of the table", typ: value.TimestampTZType, v: value.TimestampTZ(noon), zone: tokyo, tsv: writtenAt, json: `"` + writtenAt + `"`},
		{name: "computed timestamptz without a zone", typ: value.TimestampTZType, v: value.TimestampTZ(noon + 1), tsv: "2026-12-16T08:10:00.000001Z", json: `"2026-12-16T08:10:00.000001Z"`},
		{name: "computed timestamptz in a zone RFC 3339 cannot write", typ: value.TimestampTZType, v: value.TimestampTZ(noon), zone: time.FixedZone("", 9*3600+30), tsv: "2026-12-16T08:10:00Z", json: `"2026-12-16T08:10:00Z"`},
		{name: "computed timestamp at the end of the range", typ: value.TimestampType, v: value.Timestamp(math.MaxInt64), zone: tokyo, tsv: "infinity", json: `"infinity"`},
		{name: "computed timestamp at the start of the range", typ: value.TimestampType, v: value.Timestamp(-math.MaxInt64), zone: tokyo, tsv: "-infinity", json: `"-infinity"`},
		{name: "computed timestamptz at the end of the range", typ: value.TimestampTZType, v: value.TimestampTZ(math.MaxInt64), zone: tokyo, tsv: "infinity", json: `"infinity"`},
		{name: "computed timestamptz at the start of the range", typ: value.TimestampTZType, v: value.TimestampTZ(-math.MaxInt64), zone: tokyo, tsv: "-infinity", json: `"-infinity"`},
		{name: "computed timestamp one before the end of the range", typ: value.TimestampType, v: value.Timestamp(math.MaxInt64 - 1), zone: tokyo, tsv: "294247-01-10T04:00:54.775806", json: `"294247-01-10T04:00:54.775806"`},
		{name: "timestamptz as it was written", typ: value.TimestampTZType, v: value.TimestampTZ(noon).WithSource(writtenAt), zone: time.UTC, tsv: writtenAt, json: `"` + writtenAt + `"`},
		{name: "uuid", typ: value.UUIDType, v: value.UUID(0x0123456789abcdef, 0xfedcba9876543210), tsv: "01234567-89ab-cdef-fedc-ba9876543210", json: `"01234567-89ab-cdef-fedc-ba9876543210"`},
		{name: "json", typ: value.JSONType, v: value.JSON(`{"a":[1,"x\n"]}`), tsv: `{"a":[1,"x\n"]}`, json: `{"a":[1,"x\n"]}`},
		{name: "json that is a string", typ: value.JSONType, v: value.JSON(`"x"`), tsv: `"x"`, json: `"x"`},
		{name: "list", typ: value.ListOf(value.VarcharType), v: value.List([]value.Value{value.Varchar("a\nb"), value.Null}), tsv: `["a\nb",null]`, json: `["a\nb",null]`},
		{name: "empty list", typ: value.ListOf(value.JSONType), v: value.List(nil), tsv: "[]", json: "[]"},
		{name: "list of json with a null", typ: value.ListOf(value.JSONType), v: value.List([]value.Value{value.JSON(`"a"`), value.JSON("1"), value.Null}), tsv: `["a",1,null]`, json: `["a",1,null]`},
		{name: "null in place of a list", typ: value.ListOf(value.VarcharType), v: value.Null, tsv: `\N`, json: "null"},
		{
			name: "struct", typ: person, v: value.Struct([]value.Value{value.Varchar("石"), value.List([]value.Value{value.BigInt(1), value.BigInt(2)})}),
			tsv: `{"name":"石","k\"":[1,2]}`, json: `{"name":"石","k\"":[1,2]}`,
		},
		{name: "struct of nulls", typ: person, v: value.Struct([]value.Value{value.JSONNull, value.JSONNull}), tsv: `{"name":null,"k\"":null}`, json: `{"name":null,"k\"":null}`},
		{name: "struct without a key of its type", typ: person, v: value.Struct([]value.Value{value.Null, value.JSONNull}), tsv: `{"k\"":null}`, json: `{"k\"":null}`},
		{name: "struct without any key of its type", typ: person, v: value.Struct([]value.Value{value.Null, value.Null}), tsv: `{}`, json: `{}`},
		{
			name: "map", typ: value.MapOf(value.VarcharType, value.JSONType), v: value.Map([]value.Value{value.Varchar(`a"`), value.JSON("1"), value.Varchar("b"), value.Null}),
			tsv: `{"a\"":1,"b":null}`, json: `{"a\"":1,"b":null}`,
		},
		{name: "empty map", typ: value.MapOf(value.VarcharType, value.JSONType), v: value.Map(nil), tsv: "{}", json: "{}"},
		{name: "map with keys that are not strings", typ: value.MapOf(value.DecimalOf(3, 2), value.HugeIntType), v: value.Map([]value.Value{value.Decimal(0, 150, 2), value.HugeInt(0, 1)}), tsv: `{"1.50":1}`, json: `{"1.50":1}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tab := table(c.typ, c.v)
			tab.Zone = c.zone
			list := table(value.ListOf(c.typ), value.List([]value.Value{c.v}))
			list.Zone = c.zone
			text := `[{"v":` + c.json + "}]\n"
			for _, r := range []struct {
				form  string
				write writer
				table value.Table
				want  string
			}{
				{form: "TSV", write: TSV, table: tab, want: "v\n" + c.tsv + "\n"},
				{form: "JSON", write: JSON, table: tab, want: text},
				{form: "JSON of a list", write: JSON, table: list, want: `[{"v":[` + c.json + "]}]\n"},
			} {
				if got, _ := render(t, r.write, r.table); got != r.want {
					t.Errorf("%s = %q, want %q", r.form, got, r.want)
				}
			}
			if !json.Valid([]byte(text)) {
				t.Errorf("%s is not JSON", text)
			}
		})
	}
}

// No string looks like a NULL, in either format. This is D-027 of
// docs/duckdb-differences.md, which the comparison with DuckDB cannot show.
func TestNull_IsNoString(t *testing.T) {
	tab := table(value.VarcharType, value.Null, value.JSONNull, value.Varchar("NULL"), value.Varchar(""), value.Varchar(`\N`), value.Varchar("null"))
	checkRender(t, "TSV", TSV, tab, "v\n"+`\N`+"\n"+`\N`+"\nNULL\n\n"+`\\N`+"\nnull\n", Report{})
	checkRender(t, "JSON", JSON, tab, `[{"v":null},
{"v":null},
{"v":"NULL"},
{"v":""},
{"v":"\\N"},
{"v":"null"}]
`, Report{})
}

// A value that the query does not change is printed as the input wrote it (D-006
// of docs/duckdb-differences.md). raw is the JSON of the input, and the value
// what the loader makes of it.
func TestAsTheInputWroteIt(t *testing.T) {
	double := func(text string, f float64) value.Value { return value.Double(f).WithSource(text) }
	meta := value.StructOf(value.Field{Name: "owner", Type: value.VarcharType}, value.Field{Name: "price", Type: value.DoubleType}, value.Field{Name: "日", Type: value.VarcharType})
	object := func(raw string, owner, price, day value.Value) value.Value {
		return value.Struct([]value.Value{owner, price, day}).WithSource(value.JSONText(raw))
	}
	inf := math.Inf(1)
	cases := []struct {
		name string
		typ  value.Type
		v    value.Value
		// want is the cell in both formats, and tsv the one of TSV if it differs.
		want, tsv string
	}{
		{name: "a last zero", typ: value.DoubleType, v: double("12.50", 12.5), want: "12.50"},
		{name: "a whole number among decimals", typ: value.DoubleType, v: double("8", 8), want: "8"},
		{name: "an exponent", typ: value.DoubleType, v: double("1e3", 1000), want: "1e3"},
		{name: "minus zero", typ: value.BigIntType, v: value.BigInt(0).WithSource("-0"), want: "-0"},
		{name: "NaN", typ: value.DoubleType, v: double("NaN", math.NaN()), want: `"NaN"`, tsv: "NaN"},
		{name: "an infinity", typ: value.DoubleType, v: double("-inf", -inf), want: `"-Infinity"`, tsv: "-inf"},
		{name: "a field that is missing", typ: meta, v: object(`{"owner": "ann"}`, value.Varchar("ann"), value.Null, value.Null), want: `{"owner":"ann"}`},
		{name: "a field that is null", typ: meta, v: object(`{"owner": null}`, value.JSONNull, value.Null, value.Null), want: `{"owner":null}`},
		{name: "an empty object", typ: meta, v: object(`{ }`, value.Null, value.Null, value.Null), want: `{}`},
		{
			name: "the order of the keys, and a number in it", typ: meta,
			v:    object(`{"price": 1.50, "owner": "ann"}`, value.Varchar("ann"), double("1.50", 1.5), value.Null),
			want: `{"price":1.50,"owner":"ann"}`,
		},
		{
			name: "an escape is its character", typ: meta,
			v:    object(`{"\u65e5": "\u65e5\/\"\n"}`, value.Null, value.Null, value.Varchar("日/\"\n")),
			want: `{"日":"日/\"\n"}`,
		},
		{name: "NaN in a list", typ: value.ListOf(value.DoubleType), v: value.List([]value.Value{double("NaN", math.NaN()), double("-Infinity", -inf), double("1.0", 1)}).WithSource("[NaN,-Infinity,1.0]"), want: `["NaN","-Infinity",1.0]`},
		{name: "a number of mixed types", typ: value.JSONType, v: value.JSON("1.50"), want: "1.50"},
		{name: "NaN among mixed types", typ: value.JSONType, v: value.JSON(`{"NaN":[nan,"NaN",inf]}`), want: `{"NaN":["NaN","NaN","Infinity"]}`},
		{name: "a computed list with an element of the input", typ: value.ListOf(value.DoubleType), v: value.List([]value.Value{double("12.50", 12.5), value.Double(1)}), want: "[12.50,1.0]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tab := table(c.typ, c.v)
			if got, _ := render(t, JSON, tab); got != `[{"v":`+c.want+"}]\n" || !json.Valid([]byte(got)) {
				t.Errorf("JSON = %q, want the cell %s", got, c.want)
			}
			if c.tsv == "" {
				c.tsv = c.want
			}
			if got, _ := render(t, TSV, tab); got != "v\n"+c.tsv+"\n" {
				t.Errorf("TSV = %q, want the cell %s", got, c.tsv)
			}
		})
	}
}

func TestLayout(t *testing.T) {
	two := []value.Field{{Name: "t\tx", Type: value.VarcharType}, {Name: "件名", Type: value.BigIntType}}
	cases := []struct {
		name  string
		table value.Table
		tsv   string
		json  string
	}{
		{
			name:  "rows keep their order, and a name is escaped like a value",
			table: value.Table{Columns: two, Rows: [][]value.Value{{value.Varchar("b"), value.BigInt(2)}, {value.Varchar("a"), value.Null}}},
			tsv:   "t\\tx\t件名\nb\t2\na\t\\N\n",
			json:  "[{\"t\\tx\":\"b\",\"件名\":2},\n{\"t\\tx\":\"a\",\"件名\":null}]\n",
		},
		{name: "no rows", table: value.Table{Columns: two}, tsv: "t\\tx\t件名\n", json: "[]\n"},
		{name: "no columns and no rows", table: value.Table{}, tsv: "", json: "[]\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			checkRender(t, "TSV", TSV, c.table, c.tsv, Report{})
			checkRender(t, "JSON", JSON, c.table, c.json, Report{})
		})
	}
}

func TestShort_CutsByCharacter(t *testing.T) {
	const w = ShortWidth
	labels := value.ListOf(value.VarcharType)
	cases := []struct {
		name string
		typ  value.Type
		v    value.Value
		tsv  string
		json string
		cut  bool
	}{
		{name: "exactly the width", typ: value.VarcharType, v: value.Varchar(strings.Repeat("a", w)), tsv: strings.Repeat("a", w), json: `"` + strings.Repeat("a", w) + `"`},
		{name: "one more", typ: value.VarcharType, v: value.Varchar(strings.Repeat("a", w+1)), tsv: strings.Repeat("a", w) + "…", json: `"` + strings.Repeat("a", w) + `…"`, cut: true},
		{name: "Japanese at the width", typ: value.VarcharType, v: value.Varchar(strings.Repeat("石", w)), tsv: strings.Repeat("石", w), json: `"` + strings.Repeat("石", w) + `"`},
		{name: "Japanese, one more", typ: value.VarcharType, v: value.Varchar(strings.Repeat("石", w+1)), tsv: strings.Repeat("石", w) + "…", json: `"` + strings.Repeat("石", w) + `…"`, cut: true},
		{name: "emoji, one more", typ: value.VarcharType, v: value.Varchar(strings.Repeat("🪨", w+1)), tsv: strings.Repeat("🪨", w) + "…", json: `"` + strings.Repeat("🪨", w) + `…"`, cut: true},
		{name: "a line break counts once and is never split", typ: value.VarcharType, v: value.Varchar(strings.Repeat("\n", w+1)), tsv: strings.Repeat(`\n`, w) + "…", json: `"` + strings.Repeat(`\n`, w) + `…"`, cut: true},
		{name: "null", typ: value.VarcharType, v: value.Null, tsv: `\N`, json: "null"},
		{name: "a short list stays a list", typ: labels, v: value.List([]value.Value{value.Varchar("cli")}), tsv: `["cli"]`, json: `["cli"]`},
		{name: "a long list becomes a string", typ: labels, v: value.List([]value.Value{value.Varchar(strings.Repeat("a", w))}), tsv: `["` + strings.Repeat("a", w-2) + "…", json: `"[\"` + strings.Repeat("a", w-2) + `…"`, cut: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var want Report
			if c.cut {
				want.Clipped = in1()
			}
			checkRender(t, "ShortTSV", ShortTSV, table(c.typ, c.v), "v\n"+c.tsv+"\n", want)
			checkRender(t, "ShortJSON", ShortJSON, table(c.typ, c.v), `[{"v":`+c.json+"}]\n", want)
		})
	}
}

// board has the values that are easy to print wrongly, in the columns of a
// task list.
func board() value.Table {
	task := func(id, title value.Value, labels []value.Value, updated value.Value) []value.Value {
		return []value.Value{id, title, value.List(labels), updated, value.BigInt(1)}
	}
	return value.Table{
		Zone: tokyo,
		Columns: []value.Field{
			{Name: "id", Type: value.VarcharType},
			{Name: "title", Type: value.VarcharType},
			{Name: "labels", Type: value.ListOf(value.VarcharType)},
			{Name: "updated", Type: value.TimestampTZType},
			{Name: "n", Type: value.BigIntType},
		},
		Rows: [][]value.Value{
			task(value.Varchar("t-1"), value.Varchar("grind the grain"), []value.Value{value.Varchar("cli")}, value.TimestampTZ(noon).WithSource("2026-12-16T08:10:00Z")),
			task(value.Varchar("t-2"), value.Varchar(""), nil, value.TimestampTZ(noon)),
			task(value.Varchar("t-3"), value.Null, []value.Value{value.Null}, value.Null),
			task(value.Varchar("t-4"), value.Varchar("NULL"), []value.Value{value.Varchar("NULL")}, value.Null),
			task(value.Varchar("t-5"), value.Varchar("石臼を回す 🪨"), []value.Value{value.Varchar("日本語"), value.Varchar("🪨")}, value.Null),
			task(value.Varchar("t-6"), value.Varchar("a tab\there, a line\nbreak\r\nand C:\\dir"), []value.Value{value.Varchar("x\ty\nz")}, value.Null),
			task(value.Varchar("t-7"), value.Varchar(strings.Repeat("長い題名", 15)), []value.Value{value.Varchar("one"), value.Varchar("two"), value.Varchar("three"), value.Varchar("four"), value.Varchar("five"), value.Varchar("six")}, value.Null),
			task(value.Varchar("t-8"), value.Varchar(strings.Repeat("long ", 12)+"title"), nil, value.Null),
		},
	}
}

func TestGolden(t *testing.T) {
	short := Report{Clipped: Cells{Count: 3, Columns: []string{"title", "labels"}}}
	for name, c := range map[string]struct {
		write writer
		want  Report
	}{
		"board.tsv":        {write: TSV},
		"board.json":       {write: JSON},
		"board.short.tsv":  {write: ShortTSV, want: short},
		"board.short.json": {write: ShortJSON, want: short},
	} {
		t.Run(name, func(t *testing.T) {
			got, report := render(t, c.write, board())
			if !reflect.DeepEqual(report, c.want) {
				t.Errorf("reports %+v, want %+v", report, c.want)
			}
			path := filepath.Join("testdata", name)
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("%s (go test ./internal/render -update rewrites it)\ngot:\n%s\nwant:\n%s", name, got, want)
			}
		})
	}
}

// What a reader relies on, checked with another parser: each line of TSV has
// one cell per column, and the JSON holds the values that went in.
func TestGolden_ReadsBack(t *testing.T) {
	tab := board()
	text, _ := render(t, TSV, tab)
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) != len(tab.Rows)+1 {
		t.Fatalf("TSV has %d lines, want %d", len(lines), len(tab.Rows)+1)
	}
	for _, line := range lines {
		if cells := strings.Split(line, "\t"); len(cells) != len(tab.Columns) {
			t.Errorf("%q has %d cells, want %d", line, len(cells), len(tab.Columns))
		}
	}
	var rows []struct{ Title *string }
	text, _ = render(t, JSON, tab)
	if err := json.Unmarshal([]byte(text), &rows); err != nil {
		t.Fatalf("the JSON does not parse: %v", err)
	}
	if len(rows) != len(tab.Rows) {
		t.Fatalf("JSON has %d rows, want %d", len(rows), len(tab.Rows))
	}
	for i, row := range rows {
		title := tab.Rows[i][1]
		if title.IsNull() != (row.Title == nil) || (row.Title != nil && *row.Title != title.Str()) {
			t.Errorf("row %d: title %v does not read back as %q", i, row.Title, title.Text())
		}
	}
	text, _ = render(t, ShortJSON, tab)
	var short []struct {
		Title  string
		Labels any
	}
	if err := json.Unmarshal([]byte(text), &short); err != nil {
		t.Fatalf("the short JSON does not parse: %v", err)
	}
	if got := utf8.RuneCountInString(short[6].Title); got != ShortWidth+1 {
		t.Errorf("the cut title has %d characters, want %d and the ellipsis", got, ShortWidth)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed pipe") }

func TestWriteError(t *testing.T) {
	long := table(value.VarcharType, value.Varchar(strings.Repeat("a", ShortWidth+1)))
	for name, write := range map[string]writer{"TSV": TSV, "JSON": JSON, "ShortTSV": ShortTSV, "ShortJSON": ShortJSON} {
		t.Run(name, func(t *testing.T) {
			if _, err := write(failingWriter{}, long); err == nil || err.Error() != "closed pipe" {
				t.Errorf("error = %v, want the writer's error", err)
			}
		})
	}
}

// chunks keeps what each call of Write got.
type chunks []string

func (c *chunks) Write(p []byte) (int, error) {
	*c = append(*c, string(p))
	return len(p), nil
}

// A long text is written in pieces, so that it never is in memory as a whole.
// Each piece ends with a row, and together they are the text that Render
// measured.
func TestWrite_LongTextInRows(t *testing.T) {
	const rows = 5
	tab := value.Table{Columns: []value.Field{{Name: "id", Type: value.BigIntType}, {Name: "本文", Type: value.VarcharType}}}
	body := strings.Repeat("石", chunkSize/2/len("石"))
	for i := range rows {
		tab.Rows = append(tab.Rows, []value.Value{value.BigInt(int64(i)), value.Varchar(body)})
	}
	for _, c := range []struct {
		name   string
		format Format
		// head and row are the characters around the bodies. The last row of JSON
		// ends in "]\n" and not in ",\n", which is as long.
		head, row string
		nameBytes int
	}{
		{name: "TSV", head: "id\t本文\n", row: "0\t\n"},
		{name: "JSON", format: Format{JSON: true}, head: "[", row: `{"id":0,"本文":""}` + ",\n", nameBytes: len(`"本文":""`)},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := Render(tab, c.format)
			var got chunks
			if err := out.Write(&got); err != nil {
				t.Fatal(err)
			}
			if len(got) != 3 {
				t.Errorf("%d calls of Write, want 3: two rows fill a chunk", len(got))
			}
			for i, chunk := range got {
				if !strings.HasSuffix(chunk, "\n") && !strings.HasSuffix(chunk, "}") {
					t.Errorf("call %d ends inside a row: %q", i, chunk[len(chunk)-10:])
				}
			}
			text := strings.Join(got, "")
			if n := strings.Count(text, body); n != rows {
				t.Errorf("the text has %d rows, want %d", n, rows)
			}
			if c.format.JSON && !json.Valid([]byte(text)) {
				t.Error("the text is not JSON")
			}
			want := Size{
				Bytes:      int64(len(text)),
				Characters: int64(utf8.RuneCountInString(c.head) + rows*(utf8.RuneCountInString(c.row)+utf8.RuneCountInString(body))),
				Column:     "本文",
				InColumn:   int64(rows * (len(body) + c.nameBytes)),
			}
			if out.Size != want {
				t.Errorf("Size = %+v, want %+v", out.Size, want)
			}
		})
	}
}

// The line about a long output names a column, also if every cell is empty.
func TestRender_SizeOfEmptyCells(t *testing.T) {
	got := Render(table(value.VarcharType, value.Varchar(""), value.Varchar("")), Format{}).Size
	if want := (Size{Bytes: 4, Characters: 4, Column: "v"}); got != want {
		t.Errorf("Size = %+v, want %+v", got, want)
	}
}

// Only a time that the query computed is printed in the time zone, at any depth.
func TestZoneUsed(t *testing.T) {
	computed := value.TimestampTZ(noon)
	cases := []struct {
		name string
		typ  value.Type
		v    value.Value
		want bool
	}{
		{"computed", value.TimestampTZType, computed, true},
		{"computed, in a list", value.ListOf(value.TimestampTZType), value.List([]value.Value{computed}), true},
		{"of the input", value.TimestampTZType, computed.WithSource(writtenAt), false},
		{"without an offset", value.TimestampType, value.Timestamp(noon), false},
		{"computed, and infinity", value.TimestampTZType, value.TimestampTZ(math.MaxInt64), false},
		{"null", value.TimestampTZType, value.Null, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, f := range []Format{{}, {JSON: true}} {
				if got := Render(table(c.typ, c.v), f).ZoneUsed; got != c.want {
					t.Errorf("ZoneUsed = %v with %+v, want %v", got, f, c.want)
				}
			}
		})
	}
}
