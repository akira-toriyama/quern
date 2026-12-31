package exec

import (
	"encoding/json/v2"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
	"github.com/akira-toriyama/quern/test/oracle"
)

// The tests of expressions run a plan that is written by hand over the rows
// below, beside the SQL that it stands for. Every expectation is what DuckDB
// 2.0.1 answered for that SQL, or for the SQL in the field duckdb where quern
// differs on purpose. The tests themselves never need DuckDB. To measure the
// expectations again, build with the tag that the other tests on DuckDB carry
// (test/oracle):
//
//	go test -tags parity ./internal/exec/

// cellsJSON is the input of the tests of expressions, and cells the same rows as
// quern holds them. The columns m, p and j mix types.
const cellsJSON = `[
{"id":"r1","n":1,"s":"abc","b":true,"d":"2026-12-16","u":"2026-12-16T17:10:00Z","l":["a","b"],"o":{"k":5},"x":"7","m":10,"p":1,"j":{"k":1,"K":2,"z":null}},
{"id":"r2","n":2,"s":"É_%","b":false,"d":"2026-12-17","u":"2026-12-17T00:00:00+09:00","l":[],"o":{"k":null},"x":"zz","m":"10","p":"http","j":[1,"x",null]},
{"id":"r3","n":null,"s":null,"b":null,"d":null,"u":null,"l":null,"o":null,"x":null,"m":null,"p":null,"j":null},
{"id":"r4","n":0,"s":"","b":true,"d":"2027-01-01","u":"2027-01-01T00:00:00Z","l":["a",null],"o":{"k":7},"x":"2.5","m":9.5,"p":2,"j":"text"}
]`

var tokyo = time.FixedZone("", 9*60*60)

var cells = value.Table{
	Columns: []value.Field{
		{Name: "id", Type: value.VarcharType},
		{Name: "n", Type: value.BigIntType},
		{Name: "s", Type: value.VarcharType},
		{Name: "b", Type: value.BooleanType},
		{Name: "d", Type: value.DateType},
		{Name: "u", Type: value.TimestampTZType},
		{Name: "l", Type: value.ListOf(value.VarcharType)},
		{Name: "o", Type: value.StructOf(value.Field{Name: "k", Type: value.BigIntType})},
		{Name: "x", Type: value.VarcharType},
		{Name: "m", Type: value.JSONType},
		{Name: "p", Type: value.JSONType},
		{Name: "j", Type: value.JSONType},
	},
	Rows: [][]value.Value{
		{
			value.Varchar("r1"), value.BigInt(1), value.Varchar("abc"), value.Boolean(true),
			read("2026-12-16", value.DateType), read("2026-12-16T17:10:00Z", value.TimestampTZType),
			value.List([]value.Value{value.Varchar("a"), value.Varchar("b")}), value.Struct([]value.Value{value.BigInt(5)}),
			value.Varchar("7"), value.JSON("10"), value.JSON("1"), value.JSON(`{"k":1,"K":2,"z":null}`),
		},
		{
			value.Varchar("r2"), value.BigInt(2), value.Varchar("É_%"), value.Boolean(false),
			read("2026-12-17", value.DateType), read("2026-12-17T00:00:00+09:00", value.TimestampTZType),
			value.List(nil), value.Struct([]value.Value{value.JSONNull}),
			value.Varchar("zz"), value.JSON(`"10"`), value.JSON(`"http"`), value.JSON(`[1,"x",null]`),
		},
		{
			value.Varchar("r3"), value.JSONNull, value.JSONNull, value.JSONNull, value.JSONNull, value.JSONNull,
			value.JSONNull, value.JSONNull, value.JSONNull, value.JSONNull, value.JSONNull, value.JSONNull,
		},
		{
			value.Varchar("r4"), value.BigInt(0), value.Varchar(""), value.Boolean(true),
			read("2027-01-01", value.DateType), read("2027-01-01T00:00:00Z", value.TimestampTZType),
			value.List([]value.Value{value.Varchar("a"), value.JSONNull}), value.Struct([]value.Value{value.BigInt(7)}),
			value.Varchar("2.5"), value.JSON("9.5"), value.JSON("2"), value.JSON(`"text"`),
		},
	},
}

// read is a value as the loader reads it from a string of the input.
func read(text string, typ value.Type) value.Value {
	v, err := value.Cast(value.Varchar(text), value.VarcharType, typ, &value.Zone{})
	if err != nil {
		panic(err)
	}
	return v.WithSource(text)
}

func cellsScan() *plan.Scan { return &plan.Scan{Table: "stdin", Cols: cells.Columns} }

// The functions below build the parts of a plan as the binder does.

func col(name string) *plan.Column {
	for i, c := range cells.Columns {
		if c.Name == name {
			return &plan.Column{Index: i, Name: name, Typ: c.Type}
		}
	}
	panic("no column " + name)
}

// lit is a literal: nil, a bool, an int, a string or a value.Value of the type
// typ.
func lit(x any, typ ...value.Type) *plan.Const {
	switch x := x.(type) {
	case nil:
		return &plan.Const{Typ: value.NullType}
	case bool:
		return &plan.Const{Value: value.Boolean(x), Typ: value.BooleanType}
	case int:
		return &plan.Const{Value: value.BigInt(int64(x)), Typ: value.BigIntType}
	case string:
		return &plan.Const{Value: value.Varchar(x), Typ: value.VarcharType}
	case value.Value:
		return &plan.Const{Value: x, Typ: typ[0]}
	}
	panic(fmt.Sprintf("no literal for %T", x))
}

func cmp(l plan.Expr, op plan.CompareOp, r plan.Expr) *plan.Compare {
	return &plan.Compare{Op: op, Left: l, Right: r}
}

func mixed(l plan.Expr, op plan.CompareOp, r plan.Expr) *plan.Compare {
	return &plan.Compare{Op: op, Left: l, Right: r, Mixed: true}
}

func and(l, r plan.Expr) plan.Expr { return &plan.Logic{Op: plan.And, Left: l, Right: r} }
func or(l, r plan.Expr) plan.Expr  { return &plan.Logic{Op: plan.Or, Left: l, Right: r} }

func cast(x plan.Expr, to value.Type) *plan.Cast    { return &plan.Cast{X: x, To: to} }
func tryCast(x plan.Expr, to value.Type) *plan.Cast { return &plan.Cast{X: x, To: to, Try: true} }

func element(x, at plan.Expr) *plan.Element {
	typ := x.Type()
	switch {
	case at.Type().Kind == value.KindNull:
		typ = value.NullType
	case typ.Kind == value.KindList, typ.Kind == value.KindMap:
		typ = *typ.Elem
	}
	return &plan.Element{X: x, Index: at, Typ: typ}
}

// call binds a function of the built-in table to args.
func call(name string, args ...plan.Expr) *plan.Call {
	f, ok := fn.Builtins().Lookup(name)
	if !ok {
		panic("no function " + name)
	}
	operands := make([]fn.Operand, len(args))
	for i, arg := range args {
		operands[i].Type = arg.Type()
		switch arg := arg.(type) {
		case *plan.Const:
			operands[i].Const = &arg.Value
			if arg.Typ.Kind == value.KindVarchar {
				operands[i].Type = value.StringLiteralType
			}
		case *plan.Column:
			operands[i].Type.Inferred = true
		}
	}
	impl, err := f.Bind(operands)
	if err != nil {
		panic(err)
	}
	for i, param := range impl.Params {
		if !args[i].Type().Equal(param) {
			args[i] = &plan.Cast{Span: args[i].Pos(), X: args[i], To: param, Implicit: true, AsWritten: impl.AsWritten}
		}
	}
	return &plan.Call{Func: f, Impl: impl, Args: args}
}

// spans finds parts of the text of a query, for the plans of a test about where
// an error is.
type spans string

func (sql spans) at(part string) diag.Span {
	i := strings.Index(string(sql), part)
	if i < 0 {
		panic(fmt.Sprintf("%q is not in %q", part, sql))
	}
	return diag.Span{Offset: i, Length: len(part)}
}

// show prints a value as DuckDB's CAST(v AS VARCHAR) does, but an empty text as
// two quotes.
func show(t *testing.T, v value.Value, typ value.Type) string {
	t.Helper()
	switch {
	case v.IsNull():
		return "NULL"
	case typ.Kind == value.KindJSON:
		// A cast would take the quotes off a string.
		return v.Str()
	case typ.Kind == value.KindList:
		parts := make([]string, len(v.Elems()))
		for i, e := range v.Elems() {
			parts[i] = show(t, e, *typ.Elem)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	text, err := value.Cast(v, typ, value.VarcharType, &value.Zone{Loc: tokyo})
	if err != nil {
		t.Fatalf("print a %s: %v", typ, err)
	}
	if text.Str() == "" {
		return "''"
	}
	return text.Str()
}

// askDuckDB runs expressions over cellsJSON in one query, and returns for each
// its type and its values in the form of show.
func askDuckDB(t *testing.T, exprs []string) (types, vals []string) {
	t.Helper()
	items := make([]string, len(exprs))
	for i, e := range exprs {
		items[i] = fmt.Sprintf("typeof(%s) as t%d, (%s)::varchar as v%d", e, i, e, i)
	}
	res := runDuckDB(t, "select "+strings.Join(items, ", ")+" from stdin")
	if res.Err != "" {
		t.Fatalf("DuckDB: %s", res.Err)
	}
	types, vals = make([]string, len(exprs)), make([]string, len(exprs))
	for _, row := range res.Rows {
		for i := range exprs {
			var typ string
			var v *string
			if err := json.Unmarshal(row[2*i], &typ); err != nil {
				t.Fatalf("%s: %v", row[2*i], err)
			}
			if err := json.Unmarshal(row[2*i+1], &v); err != nil {
				t.Fatalf("%s: %v", row[2*i+1], err)
			}
			types[i] = typ
			switch {
			case v == nil:
				vals[i] += "; NULL"
			case *v == "":
				vals[i] += "; ''"
			default:
				vals[i] += "; " + *v
			}
		}
	}
	for i := range vals {
		vals[i] = strings.TrimPrefix(vals[i], "; ")
	}
	return types, vals
}

func runDuckDB(t *testing.T, sql string) *oracle.Result {
	t.Helper()
	res, err := oracle.Open(t).Run(t.Context(), oracle.Query{JSON: cellsJSON, SQL: sql})
	if err != nil {
		t.Fatalf("run DuckDB: %v", err)
	}
	return res
}
