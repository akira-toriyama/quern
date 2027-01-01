package fn

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"slices"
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
const callRow = `[{"s":"abc","n":5,"zero":0,"x":2.5,"b":true,"day":"2026-01-02","tags":["a","b"],"nums":[1,null,2],"lists":[["a"]],"o":{"a":1},"none":null,"mixed":"V-1","seen":"2026-03-04T05:06:07.123456Z","local":"2026-03-04T05:06:07","clock":"05:06:07","unit":"month"}]`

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
	"zero":  {value.BigIntType, value.BigInt(0)},
	"x":     {value.DoubleType, value.Double(2.5)},
	"b":     {value.BooleanType, value.Boolean(true)},
	"day":   {value.DateType, value.Date(20455)},
	"tags":  {value.ListOf(value.VarcharType), value.List([]value.Value{value.Varchar("a"), value.Varchar("b")})},
	"nums":  {value.ListOf(value.BigIntType), value.List([]value.Value{value.BigInt(1), value.Null, value.BigInt(2)})},
	"lists": {value.ListOf(value.ListOf(value.VarcharType)), value.List([]value.Value{value.List([]value.Value{value.Varchar("a")})})},
	"o":     {value.StructOf(value.Field{Name: "a", Type: value.BigIntType}), value.Struct([]value.Value{value.BigInt(1)})},
	"none":  {value.Type{NullInDuckDB: true}, value.Null},
	"mixed": {value.JSONType, value.JSON(`"V-1"`)},
	"seen":  {value.TimestampTZType, value.TimestampTZ(1772600767_123456)},
	"local": {value.TimestampType, value.Timestamp(1772600767_000000)},
	"clock": {value.TimeType, value.Time(18367_000000)},
	"unit":  {value.VarcharType, value.Varchar("month")},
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
	de, ok := errors.AsType[*diag.Error](err)
	if !ok {
		t.Fatalf("the error is a %T and not a *diag.Error: %v", err, err)
	}
	return de
}

// runCall computes a call on callRow. The result is JSON, with its type.
func runCall(t *testing.T, sql string) (string, value.Type, error) {
	t.Helper()
	v, typ, err := evalCall(t, sql, callColumns)
	if err != nil {
		return "", value.Type{}, err
	}
	out, err := json.Marshal(callResult(t, v))
	if err != nil {
		t.Fatal(err)
	}
	return string(out), typ, nil
}

// callZone is the time zone of the calls, the one of oracle.Zone.
var callZone = &value.Zone{Loc: time.FixedZone("Asia/Tokyo", 9*60*60)}

// inZone are Values of a query that runs in the zone.
type inZone struct {
	Values
	zone *value.Zone
}

func (v inZone) Zone() *value.Zone { return v.zone }

// evalCall runs a call as the binder and the executor do: it types the
// arguments, binds the function, casts the arguments to its Params and computes
// it.
func evalCall(t *testing.T, sql string, columns map[string]callColumn) (value.Value, value.Type, error) {
	t.Helper()
	f, args, vals := parsedCall(t, sql, columns)
	return evalOperands(t, f, args, vals)
}

// parsedCall returns the function of a call, and the type and the value of each
// argument.
func parsedCall(t *testing.T, sql string, columns map[string]callColumn) (*Func, []Operand, []value.Value) {
	t.Helper()
	q, err := parse.Parse("select " + sql + " from stdin")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	call, ok := q.Select[0].Expr.(*ast.Call)
	if !ok {
		t.Fatalf("%s is a %T and not a call", sql, q.Select[0].Expr)
	}
	return operandsOf(t, call, columns)
}

func operandsOf(t *testing.T, call *ast.Call, columns map[string]callColumn) (*Func, []Operand, []value.Value) {
	t.Helper()
	f, ok := Builtins().Lookup(call.Name.Name)
	if !ok {
		t.Fatalf("no function %s", call.Name.Name)
	}
	args, vals := make([]Operand, len(call.Args)), make([]value.Value, len(call.Args))
	for i, arg := range call.Args {
		if call, ok := arg.(*ast.Call); ok {
			var err error
			f, inner, innerVals := operandsOf(t, call, columns)
			if vals[i], args[i].Type, err = evalOperands(t, f, inner, innerVals); err != nil {
				t.Fatal(err)
			}
			args[i].PerRow = slices.ContainsFunc(inner, func(a Operand) bool { return a.PerRow })
			continue
		}
		args[i].Type, vals[i] = callArgument(t, arg, columns)
		switch arg.(type) {
		case *ast.ColumnRef:
			args[i].Type.Inferred, args[i].PerRow = true, true
		case *ast.Cast:
			// As the binder has it: a cast is no literal, and one of a NULL is NULL
			// before any row.
			args[i].Null = vals[i].IsNull()
		default:
			args[i].Const = &vals[i]
		}
	}
	return f, args, vals
}

func evalOperands(t *testing.T, f *Func, args []Operand, vals []value.Value) (value.Value, value.Type, error) {
	t.Helper()
	impl, err := f.Bind(args)
	if err != nil {
		return value.Null, value.Type{}, err
	}
	if len(impl.Params) != len(args) {
		t.Fatalf("%d Params for %d arguments", len(impl.Params), len(args))
	}
	cast := make(Values, len(vals))
	for i, a := range args {
		from := a.Type
		if from.Kind == value.KindStringLiteral {
			from = value.VarcharType
		}
		if err := value.CheckCast(from, impl.Params[i]); err != nil && asDiag(t, err).Kind == diag.UnsupportedSyntax {
			return value.Null, value.Type{}, err
		}
		if cast[i], err = value.Cast(vals[i], from, impl.Params[i], callZone); err != nil {
			return value.Null, value.Type{}, err
		}
	}
	if impl.Aggregate != nil {
		// An aggregate over the one row.
		state := impl.Aggregate()
		if err := state.Step(cast); err != nil {
			return value.Null, value.Type{}, err
		}
		v, err := state.Result()
		return v, impl.Result, err
	}
	v, err := impl.Scalar(inZone{cast, callZone})
	return v, impl.Result, err
}

// castTypes are the types that a cast in these tests converts to.
var castTypes = map[ast.TypeKind]value.Type{
	ast.TypeVarchar:     value.VarcharType,
	ast.TypeBigInt:      value.BigIntType,
	ast.TypeDate:        value.DateType,
	ast.TypeTime:        value.TimeType,
	ast.TypeTimestamp:   value.TimestampType,
	ast.TypeTimestampTZ: value.TimestampTZType,
}

func callArgument(t *testing.T, e ast.Expr, columns map[string]callColumn) (value.Type, value.Value) {
	t.Helper()
	switch e := e.(type) {
	case *ast.ColumnRef:
		col, ok := columns[e.Path[0].Name]
		if !ok {
			t.Fatalf("no column %s", e.Path[0].Name)
		}
		return col.typ, col.val
	case *ast.Unary:
		typ, v := callArgument(t, e.X, columns)
		v, typ = value.NegateLiteral(v, typ)
		return typ, v
	case *ast.Cast:
		to, ok := castTypes[e.Type.Kind]
		if !ok {
			t.Fatalf("no cast to %s in these tests", e.Type.Digits)
		}
		from, v := callArgument(t, e.X, columns)
		if from.Kind == value.KindStringLiteral {
			from = value.VarcharType
		}
		v, err := value.Cast(v, from, to, callZone)
		if err != nil {
			t.Fatal(err)
		}
		return to, v
	case *ast.Literal:
		switch e.Kind {
		case ast.LiteralNull:
			// A "NULL" in DuckDB too, as the binder has it.
			return value.Type{NullInDuckDB: true}, value.Null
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
	case value.KindDouble:
		return jsontext.Value(v.Text())
	case value.KindDate, value.KindTimestamp, value.KindTimestampTZ:
		return textIn(callZone, v)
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

// textIn returns what a cast of v to VARCHAR gives in the zone.
func textIn(zone *value.Zone, v value.Value) string {
	from := map[value.Kind]value.Type{value.KindDate: value.DateType, value.KindTimestamp: value.TimestampType, value.KindTimestampTZ: value.TimestampTZType}
	text, err := value.Cast(v, from[v.Kind()], value.VarcharType, zone)
	if err != nil {
		return err.Error()
	}
	return text.Str()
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
		typ, _ := callArgument(t, arg, callColumns)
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
