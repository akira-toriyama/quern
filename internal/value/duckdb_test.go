package value

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akira-toriyama/quern/internal/diag"
)

// Every expectation in this package's tables is what DuckDB 2.0.1 answered
// for the SQL beside it. The tests themselves never need DuckDB. To measure
// the expectations again, build with the tag that the other tests on DuckDB
// carry (test/oracle):
//
//	go test -tags parity ./internal/value/
//
// With the tag, reference also runs each query on the DuckDB that
// scripts/duckdb.sh pins, and fails where its answer is no longer the expected
// one. That is about 2,900 queries, a process for each, and takes minutes, so
// scripts/parity.sh leaves this package out.

// duckdb returns the path of the pinned DuckDB, which scripts/duckdb.sh
// downloads if it is not there yet.
var duckdb = sync.OnceValues(func() (string, error) {
	cmd := exec.Command("sh", "scripts/duckdb.sh")
	cmd.Dir = filepath.Join("..", "..")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("scripts/duckdb.sh gave no DuckDB: %w\n%s", err, stderr.String())
	}
	return strings.TrimSpace(string(out)), nil
})

// reference checks that DuckDB answers want for sql, a query of one VARCHAR
// column: the cell of a one-row result, the rows of a longer one joined by
// semicolons, NULL for a NULL, or the class of the error ("Conversion
// Error"). zone is the TimeZone setting, "" for UTC, and setup is a statement
// to run first, or "". Without the tag parity it does nothing.
func reference(t *testing.T, zone, setup, sql, want string) {
	t.Helper()
	if !withDuckDB {
		return
	}
	// Under the tag, a missing DuckDB fails the test: a comparison that did
	// not run must not look like one that passed.
	bin, err := duckdb()
	if err != nil {
		t.Fatal(err)
	}
	if zone == "" {
		zone = "UTC"
	}
	// The options are the ones the header of scripts/duckdb.sh asks for.
	args := []string{
		"-no-init", "-json",
		"-cmd", "set autoinstall_known_extensions=false",
		"-cmd", "set TimeZone='" + zone + "'",
	}
	if setup != "" {
		args = append(args, "-cmd", setup)
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(bin, append(args, "-c", sql)...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	got := ""
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		got, _, _ = strings.Cut(msg, ":")
	} else if err != nil {
		t.Fatalf("run DuckDB: %v", err)
	} else {
		var rows []map[string]*string
		if err := json.Unmarshal(stdout.Bytes(), &rows); err != nil {
			t.Fatalf("%s: DuckDB printed %q: %v", sql, stdout.String(), err)
		}
		cells := make([]string, 0, len(rows))
		for _, row := range rows {
			if len(row) != 1 {
				t.Fatalf("%s: a row of %d columns, want 1", sql, len(row))
			}
			for _, cell := range row {
				if cell == nil {
					cells = append(cells, "NULL")
				} else {
					cells = append(cells, *cell)
				}
			}
		}
		got = strings.Join(cells, ";")
	}
	if got != want {
		t.Errorf("DuckDB no longer agrees with this row\n sql: %s\n got: %s\nwant: %s", sql, got, want)
	}
}

// errorClass names an error as reference names DuckDB's: quern's conversion and
// type-mismatch are DuckDB's Conversion Error. What quern does not support
// yet has no counterpart, and a row that expects it says so.
func errorClass(t *testing.T, err error) string {
	t.Helper()
	de, ok := errors.AsType[*diag.Error](err)
	if !ok {
		t.Fatalf("the error is not a *diag.Error: %v", err)
	}
	switch de.Kind {
	case diag.Conversion, diag.TypeMismatch:
		return "Conversion Error"
	case diag.UnsupportedSyntax:
		return "unsupported"
	}
	t.Fatalf("unexpected error kind %s: %v", de.Kind, err)
	return ""
}

// typeNamed returns the type DuckDB calls name.
func typeNamed(t *testing.T, name string) Type {
	t.Helper()
	switch name {
	case "BOOLEAN":
		return BooleanType
	case "INTEGER":
		return IntegerType
	case "BIGINT":
		return BigIntType
	case "HUGEINT":
		return HugeIntType
	case "UHUGEINT":
		return UHugeIntType
	case "BIGNUM":
		return BigNumType
	case "DOUBLE":
		return DoubleType
	case "VARCHAR":
		return VarcharType
	case "DATE":
		return DateType
	case "TIME":
		return TimeType
	case "TIMESTAMP":
		return TimestampType
	case "TIMESTAMPTZ":
		return TimestampTZType
	case "UUID":
		return UUIDType
	case "JSON":
		return JSONType
	}
	var width, scale uint8
	if rest, ok := strings.CutPrefix(name, "DECIMAL("); ok {
		for _, c := range strings.TrimSuffix(rest, ")") {
			if c == ',' {
				width, scale = scale, 0
				continue
			}
			scale = scale*10 + uint8(c-'0')
		}
		return DecimalOf(width, scale)
	}
	t.Fatalf("no type named %s", name)
	return Type{}
}

// zoneNamed returns the Zone for a TimeZone setting: "" for UTC, a fixed
// offset in the form GMT+09:00, or a name from the time zone database.
func zoneNamed(t *testing.T, setting string) *Zone {
	t.Helper()
	if setting == "" {
		return &Zone{Loc: time.UTC}
	}
	if at, err := time.Parse("GMT-07:00", setting); err == nil {
		return &Zone{Loc: at.Location()}
	}
	loc, err := time.LoadLocation(setting)
	if err != nil {
		t.Fatalf("zone %q: %v", setting, err)
	}
	return &Zone{Loc: loc}
}

// fromString casts the string s to typ, for a test that needs a value.
func fromString(t *testing.T, s string, typ Type, z *Zone) Value {
	t.Helper()
	v, err := Cast(Varchar(s), VarcharType, typ, z)
	if err != nil {
		t.Fatalf("cast %q to %s: %v", s, typ, err)
	}
	return v
}

// typed is a value with its type and the SQL that writes it, so that a test
// row and the query DuckDB ran for it cannot drift apart.
type typed struct {
	v   Value
	t   Type
	sql string
}

var null = typed{v: Null, t: NullType, sql: "NULL"}

// nullOf is a NULL of the type DuckDB calls name.
func nullOf(name string, typ Type) typed { return typed{v: Null, t: typ, sql: "NULL::" + name} }

// val is the string text cast to the type DuckDB calls name: val(t, "DOUBLE",
// "nan") is 'nan'::DOUBLE.
func val(t *testing.T, name, text string) typed {
	t.Helper()
	typ := typeNamed(t, name)
	return typed{v: fromString(t, text, typ, zoneNamed(t, "")), t: typ, sql: quote(text) + "::" + name}
}

// num is a number as a query writes it: 1 is an INTEGER, 1.5 a DECIMAL(2,1).
func num(t *testing.T, text string) typed {
	t.Helper()
	digits, negative := strings.CutPrefix(text, "-")
	v, typ, ok := NumberLiteral(digits)
	if !ok {
		t.Fatalf("%q is not a number", text)
	}
	if negative {
		v, typ = NegateLiteral(v, typ)
	}
	return typed{v: v, t: typ, sql: text}
}

// str is a quoted string, whose type is the other side's.
func str(text string) typed {
	return typed{v: Varchar(text), t: StringLiteralType, sql: quote(text)}
}

func quote(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }

// list is [a, b, …]. Its entries get one type, as MixType joins them.
func list(t *testing.T, elems ...typed) typed {
	t.Helper()
	elem, vals, sqls := unify(t, elems)
	return typed{v: List(vals), t: ListOf(elem), sql: "[" + strings.Join(sqls, ", ") + "]"}
}

// row is {'name': value, …}, from names and values in turn.
func row(pairs ...any) typed {
	var fields []Field
	var vals []Value
	var sqls []string
	for i := 0; i < len(pairs); i += 2 {
		name, x := pairs[i].(string), pairs[i+1].(typed)
		typ := x.t
		if typ.Kind == KindStringLiteral {
			typ = VarcharType
		}
		fields, vals = append(fields, Field{Name: name, Type: typ}), append(vals, x.v)
		sqls = append(sqls, quote(name)+": "+x.sql)
	}
	return typed{v: Struct(vals), t: StructOf(fields...), sql: "{" + strings.Join(sqls, ", ") + "}"}
}

// unify brings values to the one type MixType gives them all, as DuckDB does
// for the entries of a list and the rows of VALUES.
func unify(t *testing.T, xs []typed) (Type, []Value, []string) {
	t.Helper()
	typ := NullType
	for _, x := range xs {
		joined, ok := MixType(typ, x.t)
		if !ok {
			t.Fatalf("cannot mix %s and %s", typ, x.t)
		}
		typ = joined
	}
	if typ.Kind == KindStringLiteral {
		typ = VarcharType
	}
	vals, sqls := make([]Value, len(xs)), make([]string, len(xs))
	for i, x := range xs {
		v, err := Cast(x.v, x.t, typ, zoneNamed(t, ""))
		if err != nil {
			t.Fatalf("cast %s to %s: %v", x.sql, typ, err)
		}
		vals[i], sqls[i] = v, x.sql
	}
	return typ, vals, sqls
}

// show prints a value as DuckDB's CAST(v AS VARCHAR) does, with a LIST as
// [a, b], a STRUCT as {'a': x} and a MAP as {k=v}.
func show(t *testing.T, v Value, typ Type) string {
	t.Helper()
	if v.IsNull() {
		return "NULL"
	}
	var parts []string
	switch typ.Kind {
	case KindList:
		for _, e := range v.Elems() {
			parts = append(parts, show(t, e, *typ.Elem))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case KindStruct:
		for i, e := range v.Elems() {
			parts = append(parts, "'"+typ.Fields[i].Name+"': "+show(t, e, typ.Fields[i].Type))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case KindMap:
		for i := 0; i < len(v.Elems()); i += 2 {
			parts = append(parts, show(t, v.Elems()[i], *typ.Key)+"="+show(t, v.Elems()[i+1], *typ.Elem))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	out, err := Cast(v, typ, VarcharType, zoneNamed(t, ""))
	if err != nil {
		t.Fatalf("print a %s: %v", typ, err)
	}
	return out.Str()
}

// mapOf is MAP {key: value, …}, from keys and values in turn.
func mapOf(t *testing.T, pairs ...typed) typed {
	t.Helper()
	var keys, vals []typed
	for i := 0; i < len(pairs); i += 2 {
		keys, vals = append(keys, pairs[i]), append(vals, pairs[i+1])
	}
	keyType, keyVals, keySQL := unify(t, keys)
	valType, valVals, valSQL := unify(t, vals)
	var entries []Value
	var sqls []string
	for i := range keyVals {
		entries = append(entries, keyVals[i], valVals[i])
		sqls = append(sqls, keySQL[i]+": "+valSQL[i])
	}
	return typed{v: Map(entries), t: MapOf(keyType, valType), sql: "MAP {" + strings.Join(sqls, ", ") + "}"}
}
