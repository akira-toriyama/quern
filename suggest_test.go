package quern

import (
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/parse"
)

// hintRows has an x that is null in row 3, a v that is a text of a number, and
// a t that is no year in row 2.
const hintRows = `[{"x":1,"v":"9","t":"2026"},{"x":2,"v":"10","t":"x"},{"x":null,"v":"8","t":"2027"}]`

// The hint of a warning of exec gets through the parser and the binder, as that
// of an error of theirs does: the query with the hint in the place of the span of
// the warning. Where it would stop, the warning has no hint.
func TestRun_HintOfAWarningGetsThroughTheBinder(t *testing.T) {
	for _, c := range []struct {
		sql  string
		kind diag.WarningKind
	}{
		// HAVING writes the group again, and a hint that changes it there alone no
		// longer reads the group.
		{"select count(*) as c from stdin group by x <= 1 having x <= 1", diag.RowsDroppedByNull},
		// contains takes no number.
		{"select contains('a', max(v)) as c from stdin", diag.ComparedAsText},
	} {
		res, err := Run(strings.NewReader(hintRows), c.sql, Options{})
		if err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		if len(res.Warnings) != 1 || res.Warnings[0].Kind != c.kind {
			t.Errorf("%s: warnings %+v, want one of %s", c.sql, res.Warnings, c.kind)
			continue
		}
		w := res.Warnings[0]
		if w.Hint == "" {
			continue
		}
		fixed := c.sql[:w.Span.Offset] + w.Hint + c.sql[w.Span.End():]
		if _, err := Run(strings.NewReader(hintRows), fixed, Options{}); err != nil {
			t.Errorf("%s\n    the hint stops: %s: %v", c.sql, fixed, err)
		}
	}
}

// The hint of an error that a value raised gets through the parser and the
// binder, as that of an error of theirs does. Where it would stop, there is no
// hint, and the message goes on with why.
func TestRun_HintOfAnErrorOfAValueGetsThroughTheBinder(t *testing.T) {
	// strptime groups, and the select list writes it again: a hint that changes
	// the group alone no longer reads it.
	const sql = "select strptime(t, '%Y') as d from stdin group by strptime(t, '%Y')"
	_, err := Run(strings.NewReader(hintRows), sql, Options{})
	e, ok := errors.AsType[*Error](err)
	if !ok || e.Kind != diag.Conversion {
		t.Fatalf("%s: %v, want an error that a value does not fit the format", sql, err)
	}
	if e.Hint != "" {
		if _, err := Run(strings.NewReader(hintRows), e.Hint, Options{}); err != nil {
			t.Errorf("%s\n    the hint stops: %s: %v", sql, e.Hint, err)
		}
		return
	}
	if !strings.Contains(e.Message, ". After that, ") {
		t.Errorf("%s: message %q, want it to say why there is no hint", sql, e.Message)
	}
}

// checkedHints leaves out a hint whose query stops in the binder, and keeps one
// that gets through it, one without a span, and the table of FROM that
// rows-dropped-by-unnest suggests, which is no text for its span.
func TestCheckedHints(t *testing.T) {
	const sql = "select n from stdin where n > 1"
	query, err := parse.Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	var in loaded
	if _, err := in.read(strings.NewReader(board), query, Options{}); err != nil {
		t.Fatal(err)
	}
	at := func(text string) *diag.Span {
		return &diag.Span{Offset: strings.Index(sql, text), Length: len(text)}
	}
	for _, c := range []struct {
		w    diag.Warning
		kept bool
	}{
		{diag.Warning{Kind: diag.RowsDroppedByNull, Span: at("n > 1"), Hint: "coalesce(n, 0) > 1"}, true},
		{diag.Warning{Kind: diag.RowsDroppedByNull, Span: at("n > 1"), Hint: "coalesce(nn, 0) > 1"}, false},
		{diag.Warning{Kind: diag.RowsDroppedByNull, Span: at("n > 1"), Hint: "coalesce(n, 0) >"}, false},
		{diag.Warning{Kind: diag.ComparedAsText, Hint: "try_cast(nn as double)"}, true},
		{diag.Warning{Kind: diag.RowsDroppedByUnnest, Span: at("n"), Hint: "left join unnest(labels) as u(x) on true"}, true},
	} {
		c.w.Message = "what happened"
		got := checkedHints([]diag.Warning{c.w}, sql, in.binding(fn.Builtins()))
		if kept := got[0].Hint != ""; kept != c.kept {
			t.Errorf("%s: hint %q kept %v, want %v", c.w.Kind, c.w.Hint, kept, c.kept)
		}
		if got[0].Message != c.w.Message {
			t.Errorf("%s: message %q, want %q", c.w.Kind, got[0].Message, c.w.Message)
		}
	}
}
