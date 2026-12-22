package render

import (
	"bytes"
	"errors"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

func TestTSV(t *testing.T) {
	cases := []struct {
		name  string
		table value.Table
		want  string
	}{
		{
			name: "a header line, then the rows",
			table: value.Table{
				Columns: []value.Field{{Name: "id", Type: value.VarcharType}, {Name: "priority", Type: value.BigIntType}, {Name: "open", Type: value.BooleanType}},
				Rows: [][]value.Value{
					{value.Varchar("t-1"), value.BigInt(9007199254740993), value.Boolean(true)},
					{value.Varchar("t-2"), value.BigInt(-1), value.Boolean(false)},
				},
			},
			want: "id\tpriority\topen\nt-1\t9007199254740993\ttrue\nt-2\t-1\tfalse\n",
		},
		{
			name: "NULL, the empty string and the string NULL",
			table: value.Table{
				Columns: []value.Field{{Name: "a", Type: value.VarcharType}, {Name: "b", Type: value.NullType}},
				Rows: [][]value.Value{
					{value.Null, value.Null},
					{value.Varchar(""), value.Null},
					{value.Varchar("NULL"), value.Null},
				},
			},
			want: "a\tb\nNULL\tNULL\n\tNULL\nNULL\tNULL\n",
		},
		{
			name: "a tab, a line break and a backslash never break a line or a cell",
			table: value.Table{
				Columns: []value.Field{{Name: "t\tx", Type: value.VarcharType}, {Name: "n", Type: value.VarcharType}},
				Rows: [][]value.Value{
					{value.Varchar("a\tb"), value.Varchar("line 1\nline 2\r\n")},
					{value.Varchar(`C:\dir`), value.Varchar(`\t`)},
				},
			},
			want: "t\\tx\tn\n" + "a\\tb\tline 1\\nline 2\\r\\n\n" + "C:\\\\dir\t\\\\t\n",
		},
		{
			name: "text beyond ASCII is written as it is",
			table: value.Table{
				Columns: []value.Field{{Name: "件名", Type: value.VarcharType}},
				Rows:    [][]value.Value{{value.Varchar("石臼 🪨")}},
			},
			want: "件名\n石臼 🪨\n",
		},
		{
			name: "JSON is written as its text",
			table: value.Table{
				Columns: []value.Field{{Name: "labels", Type: value.JSONType}},
				Rows:    [][]value.Value{{value.JSON(`["a","b\\c"]`)}, {value.JSON(`"x"`)}, {value.Null}},
			},
			want: "labels\n[\"a\",\"b\\\\\\\\c\"]\n\"x\"\nNULL\n",
		},
		{
			name:  "no rows is only the header",
			table: value.Table{Columns: []value.Field{{Name: "id", Type: value.VarcharType}}},
			want:  "id\n",
		},
		{name: "no columns is nothing", table: value.Table{}, want: ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := TSV(&out, c.table); err != nil {
				t.Fatalf("TSV: %v", err)
			}
			if got := out.String(); got != c.want {
				t.Errorf("wrote %q, want %q", got, c.want)
			}
		})
	}
}

// A column that cannot be printed stops the output before its first byte, so
// stdout never holds part of a result.
func TestTSV_RefusesNestedColumnsBeforeWriting(t *testing.T) {
	table := value.Table{
		Columns: []value.Field{{Name: "id", Type: value.VarcharType}, {Name: "labels", Type: value.ListOf(value.VarcharType)}},
		Rows:    [][]value.Value{{value.Varchar("t-1"), value.List([]value.Value{value.Varchar("a")})}},
	}
	var out bytes.Buffer
	err := TSV(&out, table)
	de, ok := errors.AsType[*diag.Error](err)
	if !ok {
		t.Fatalf("error %v is %T, want *diag.Error", err, err)
	}
	if de.Kind != diag.UnsupportedSyntax {
		t.Errorf("Kind = %q, want %q", de.Kind, diag.UnsupportedSyntax)
	}
	if want := `column "labels" is a VARCHAR[], and printing that type is not supported yet`; de.Message != want {
		t.Errorf("Message = %q, want %q", de.Message, want)
	}
	if out.Len() != 0 {
		t.Errorf("wrote %q before failing", out.String())
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed pipe") }

func TestTSV_ReturnsTheWriteError(t *testing.T) {
	table := value.Table{Columns: []value.Field{{Name: "id", Type: value.VarcharType}}}
	if err := TSV(failingWriter{}, table); err == nil || err.Error() != "closed pipe" {
		t.Fatalf("error = %v, want the writer's error", err)
	}
}
