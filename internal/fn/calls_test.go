package fn

import (
	"encoding/json/v2"
	"testing"
	"time"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/parse"
	"github.com/akira-toriyama/quern/internal/value"
)

// callCase is a call as a query has it, and what DuckDB 2.0.1 answers. The
// plain tests hold quern to that answer without DuckDB, and duckdb_test.go
// measures it again.
type callCase struct {
	sql string
	// want is the result as JSON.
	want string
	// fails is the kind of quern's error, and "" for a call that has a result.
	// DuckDB fails too, except where quern does not support the call.
	fails diag.Kind
}

// callRow is the input that the columns of a callCase come from. callColumns
// has the same row, with the types that DuckDB infers.
const callRow = `[{"s":"abc","n":5,"x":2.5,"b":true,"day":"2026-01-02","tags":["a","b"],"nums":[1,null,2],"lists":[["a"]],"o":{"a":1},"none":null,"mixed":"V-1"}]`

type callColumn struct {
	typ value.Type
	val value.Value
}

// mixed is a text for DuckDB. In quern it is a column that mixes types, and a
// text function reads it as the text inside the JSON (D-013 in
// docs/duckdb-differences.md).
var callColumns = map[string]callColumn{
	"s":     {value.VarcharType, value.Varchar("abc")},
	"n":     {value.BigIntType, value.BigInt(5)},
	"x":     {value.DoubleType, value.Double(2.5)},
	"b":     {value.BooleanType, value.Boolean(true)},
	"day":   {value.DateType, value.Date(20455)},
	"tags":  {value.ListOf(value.VarcharType), value.List([]value.Value{value.Varchar("a"), value.Varchar("b")})},
	"nums":  {value.ListOf(value.BigIntType), value.List([]value.Value{value.BigInt(1), value.Null, value.BigInt(2)})},
	"lists": {value.ListOf(value.ListOf(value.VarcharType)), value.List([]value.Value{value.List([]value.Value{value.Varchar("a")})})},
	"o":     {value.StructOf(value.Field{Name: "a", Type: value.BigIntType}), value.Struct([]value.Value{value.BigInt(1)})},
	"none":  {value.NullType, value.Null},
	"mixed": {value.JSONType, value.JSON(`"V-1"`)},
}

func runCallCases(t *testing.T, cases []callCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			got, _, err := runCall(t, c.sql)
			if c.fails != "" {
				if err == nil {
					t.Fatalf("the result is %s, want the error %s", got, c.fails)
				}
				if de := asDiag(t, err); de.Kind != c.fails {
					t.Fatalf("the error is %s (%s), want %s", de.Kind, de.Message, c.fails)
				}
				return
			}
			if err != nil {
				t.Fatalf("the error is %v, want %s", err, c.want)
			}
			if got != c.want {
				t.Fatalf("the result is %s, want %s", got, c.want)
			}
		})
	}
}

func asDiag(t *testing.T, err error) *diag.Error {
	t.Helper()
	de, ok := err.(*diag.Error)
	if !ok {
		t.Fatalf("the error is a %T and not a *diag.Error: %v", err, err)
	}
	return de
}

// runCall runs a call as the binder and the executor do: it types the
// arguments, binds the function, casts the arguments to its Params and computes
// it. The result is JSON, with its type.
func runCall(t *testing.T, sql string) (string, value.Type, error) {
	t.Helper()
	q, err := parse.Parse("select " + sql + " from stdin")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	call, ok := q.Select[0].Expr.(*ast.Call)
	if !ok {
		t.Fatalf("%s is a %T and not a call", sql, q.Select[0].Expr)
	}
	f, ok := Builtins().Lookup(call.Name.Name)
	if !ok {
		t.Fatalf("no function %s", call.Name.Name)
	}
	types, vals := make([]value.Type, len(call.Args)), make([]value.Value, len(call.Args))
	for i, arg := range call.Args {
		types[i], vals[i] = callArgument(t, arg)
	}
	impl, err := f.Bind(operands(types...))
	if err != nil {
		return "", value.Type{}, err
	}
	if len(impl.Params) != len(types) {
		t.Fatalf("%d Params for %d arguments", len(impl.Params), len(types))
	}
	zone := &value.Zone{Loc: time.UTC}
	for i := range vals {
		from := types[i]
		if from.Kind == value.KindStringLiteral {
			from = value.VarcharType
		}
		if err := value.CheckCast(from, impl.Params[i]); err != nil && asDiag(t, err).Kind == diag.UnsupportedSyntax {
			return "", value.Type{}, err
		}
		if vals[i], err = value.Cast(vals[i], from, impl.Params[i], zone); err != nil {
			return "", value.Type{}, err
		}
	}
	v, err := impl.Scalar(Values(vals))
	if err != nil {
		return "", value.Type{}, err
	}
	out, err := json.Marshal(callResult(t, v))
	if err != nil {
		t.Fatal(err)
	}
	return string(out), impl.Result, nil
}

func callArgument(t *testing.T, e ast.Expr) (value.Type, value.Value) {
	t.Helper()
	switch e := e.(type) {
	case *ast.ColumnRef:
		col, ok := callColumns[e.Path[0].Name]
		if !ok {
			t.Fatalf("no column %s", e.Path[0].Name)
		}
		return col.typ, col.val
	case *ast.Unary:
		typ, v := callArgument(t, e.X)
		v, typ = value.NegateLiteral(v, typ)
		return typ, v
	case *ast.Literal:
		switch e.Kind {
		case ast.LiteralNull:
			return value.NullType, value.Null
		case ast.LiteralString:
			return value.StringLiteralType, value.Varchar(e.Text)
		case ast.LiteralBoolean:
			return value.BooleanType, value.Boolean(e.Text == "true")
		case ast.LiteralNumber:
			v, typ, ok := value.NumberLiteral(e.Text)
			if !ok {
				t.Fatalf("%s is not a number", e.Text)
			}
			return typ, v
		}
	}
	t.Fatalf("a %T cannot be an argument in these tests", e)
	return value.Type{}, value.Null
}

// callResult is a result in the types of package encoding/json.
func callResult(t *testing.T, v value.Value) any {
	t.Helper()
	switch v.Kind() {
	case value.KindNull:
		return nil
	case value.KindBoolean:
		return v.Bool()
	case value.KindBigInt:
		return v.Int64()
	case value.KindVarchar:
		return v.Str()
	case value.KindList:
		out := make([]any, len(v.Elems()))
		for i, e := range v.Elems() {
			out[i] = callResult(t, e)
		}
		return out
	}
	t.Fatalf("no function here returns a value of the kind %d", v.Kind())
	return nil
}

// argTypes returns the types of the arguments of a call.
func argTypes(t *testing.T, sql string) []value.Type {
	t.Helper()
	q, err := parse.Parse("select " + sql + " from stdin")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var types []value.Type
	for _, arg := range q.Select[0].Expr.(*ast.Call).Args {
		typ, _ := callArgument(t, arg)
		types = append(types, typ)
	}
	return types
}

// operands are arguments of which only the types are known.
func operands(types ...value.Type) []Operand {
	out := make([]Operand, len(types))
	for i, t := range types {
		out[i] = computed(t)
	}
	return out
}

func textValues(texts ...string) Values {
	vals := make(Values, len(texts))
	for i, s := range texts {
		vals[i] = value.Varchar(s)
	}
	return vals
}
