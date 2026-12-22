// Package render writes a result table as text. It decides the output format
// and nothing else: it knows no SQL, and what it is given to print is already
// the final result.
//
// The text never depends on where it goes: no colour, no alignment, no row
// left out, whether the writer is a terminal or a pipe.
//
// This build writes tab-separated lines and prints the scalar kinds and JSON.
// A LIST, a STRUCT or a MAP column is refused with unsupported-syntax.
package render

import (
	"bytes"
	"io"
	"strings"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// TSV writes t as tab-separated lines: the column names, then one line per
// row. NULL is written NULL. Inside a name or a value, a tab, a newline, a
// carriage return and a backslash are written \t, \n, \r and \\ (the escapes
// of jq's @tsv), so a line break always ends a row and a tab always ends a
// cell. A table with no columns writes nothing.
//
// The whole text reaches w in one Write, so a failure leaves w with all of the
// result or none of it. The error is a *diag.Error for a column this build
// cannot print, and the writer's own error otherwise.
func TSV(w io.Writer, t value.Table) error {
	if len(t.Columns) == 0 {
		return nil
	}
	for _, col := range t.Columns {
		switch col.Type.Kind {
		case value.KindList, value.KindStruct, value.KindMap:
			return diag.Errorf(diag.UnsupportedSyntax, "column %q is a %s, and printing that type is not supported yet", col.Name, col.Type)
		}
	}
	var out bytes.Buffer
	for i, col := range t.Columns {
		writeCell(&out, i, col.Name)
	}
	out.WriteByte('\n')
	for _, row := range t.Rows {
		for i, v := range row {
			writeCell(&out, i, v.Text())
		}
		out.WriteByte('\n')
	}
	_, err := w.Write(out.Bytes())
	return err
}

var escapes = strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`)

func writeCell(out *bytes.Buffer, i int, text string) {
	if i > 0 {
		out.WriteByte('\t')
	}
	out.WriteString(escapes.Replace(text))
}
