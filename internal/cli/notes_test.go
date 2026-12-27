package cli

import (
	"bytes"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/render"
)

func TestRowsLine(t *testing.T) {
	cases := []struct {
		result quern.Result
		want   string
	}{
		{quern.Result{Rows: 232, Matched: 232, Read: 1391}, "rows: 232 (read 1391)"},
		{quern.Result{Rows: 5, Matched: 232, Read: 1391, HasLimit: true, Limit: 5}, "rows: 5 of 232, cut by limit 5 (read 1391)"},
		{quern.Result{Rows: 5, Matched: 5, Read: 9, HasLimit: true, Limit: 5}, "rows: 5 (read 9)"},
		{quern.Result{Rows: 0, Matched: 3, Read: 3, HasLimit: true}, "rows: 0 of 3, cut by limit 0 (read 3)"},
		{quern.Result{Rows: 2, Matched: 9, Read: 9, HasLimit: true, Limit: 2, Offset: 4}, "rows: 2 of 9, cut by limit 2 offset 4 (read 9)"},
		{quern.Result{Rows: 5, Matched: 9, Read: 9, HasLimit: true, Limit: 7, Offset: 4}, "rows: 5 of 9, cut by offset 4 (read 9)"},
		{quern.Result{Rows: 0, Matched: 9, Read: 9, HasLimit: true, Limit: 7, Offset: 99}, "rows: 0 of 9, cut by offset 99 (read 9)"},
	}
	for _, c := range cases {
		if got := rowsLine(&c.result); got != c.want+"\n" {
			t.Errorf("rowsLine = %q, want %q", got, c.want)
		}
	}
}

func TestSizeLine(t *testing.T) {
	long := render.Size{Bytes: 143_900, Characters: 30_001, Column: "values", InColumn: 103_700}
	cases := []struct {
		size            render.Size
		short, describe bool
		want            string
	}{
		{render.Size{Bytes: 90_000, Characters: 30_000, Column: "title", InColumn: 80_000}, false, false, ""},
		{render.Size{Bytes: 143_900, Characters: 30_001, Column: "title", InColumn: 103_700}, false, false, "output: 143 KB, 72% of it in title; to read less, select fewer columns, add a limit or use --short\n"},
		{render.Size{Bytes: 2_560_000, Characters: 2_560_000, Column: "a\nb", InColumn: 2_559_999}, true, false, `output: 2.6 MB, 99% of it in "a\nb"; to read less, select fewer columns or add a limit` + "\n"},
		{long, false, true, "output: 143 KB, 72% of it in values; to read less, describe a place inside the rows, as quern --describe stdin.items does, or use --short\n"},
		{long, true, true, "output: 143 KB, 72% of it in values; to read less, describe a place inside the rows, as quern --describe stdin.items does\n"},
	}
	for _, c := range cases {
		if got := sizeLine(c.size, c.short, c.describe); got != c.want {
			t.Errorf("sizeLine(%+v, %v, %v) = %q, want %q", c.size, c.short, c.describe, got, c.want)
		}
	}
}

// The line about the time zone comes only where a function calculated in it or
// where a computed time is printed in it.
func TestExecute_TimeZoneOfFunctions(t *testing.T) {
	const input = `[{"at":"2026-12-16T18:30:00Z","local":"2026-12-16T18:30:00","due":"2026-12-20"}]`
	for _, zone := range []struct{ name, day, trunc string }{
		{"UTC", "16", "2026-12-16T00:00:00Z"},
		{"Asia/Tokyo", "17", "2026-12-17T00:00:00+09:00"},
		{"America/New_York", "16", "2026-12-16T00:00:00-05:00"},
	} {
		t.Setenv("TZ", zone.name)
		for _, c := range []struct {
			sql, want string
			used      bool
		}{
			{`select day("at") as v from stdin`, zone.day, true},
			{`select date_trunc('day', "at") as v from stdin`, zone.trunc, true},
			{`select strftime("at", '%d') as v from stdin`, zone.day, true},
			{`select date_diff('day', "at", "at") as v from stdin`, "0", true},
			{`select date_diff('day', due, "at") as v from stdin where day(due) = 1`, "", false},
			{`select epoch_ms("at") as v from stdin`, "1797445800000", false},
			{`select date_diff('second', "at", "at") as v from stdin`, "0", false},
			{`select day(local) as v from stdin`, "16", false},
			{`select date_trunc('month', due) as v from stdin`, "2026-12-01T00:00:00", false},
			{`select strftime(due, '%d/%m') as v from stdin`, "20/12", false},
			{`select date_diff('day', local, due) as v from stdin`, "4", false},
		} {
			var stdout, stderr bytes.Buffer
			if got := execute([]string{c.sql}, strings.NewReader(input), &stdout, &stderr); got != codeOK {
				t.Errorf("%s: exit code %d: %s", c.sql, got, stderr.String())
				continue
			}
			if got := strings.TrimSpace(strings.TrimPrefix(stdout.String(), "v\n")); got != c.want {
				t.Errorf("%s in %s = %q, want %q", c.sql, zone.name, got, c.want)
			}
			if got := strings.Contains(stderr.String(), "time zone: "+zone.name+", from TZ\n"); got != c.used {
				t.Errorf("%s in %s: the line about the time zone is there: %v, want %v", c.sql, zone.name, got, c.used)
			}
		}
	}
}

// The order of the lines, and the bytes of the ones that a tool may read.
func TestExecute_Notes(t *testing.T) {
	t.Setenv("TZ", "Asia/Tokyo")
	long := strings.Repeat("石", 41)
	input := `[{"id":"t-1","title":"` + long + `"},{"id":"t-2","title":"` + strings.Repeat("a", 30_000) + `"}]`
	cases := []struct {
		name, input string
		args        []string
		want        string
	}{
		{
			name: "all of them", input: input,
			args: []string{"select title, '2026-12-16'::timestamptz as since from stdin limit 9"},
			want: "rows: 2 (read 2)\ntime zone: Asia/Tokyo, from TZ\noutput: 30 KB, 99% of it in title; to read less, select fewer columns, add a limit or use --short\n",
		},
		{
			name: "--short", input: input, args: []string{"--short", "select * from stdin"},
			want: "rows: 2 (read 2)\n" + `{"warning":{"kind":"clipped","message":"--short cut 2 cells to their first 40 characters","cells":2,"columns":["title"],"hint":"to read a cell in full, select its column and row without --short"}}` + "\n",
		},
		{
			name: "--short, one cell", input: input, args: []string{"--json", "--short", "select title as t from stdin limit 1"},
			want: "rows: 1 of 2, cut by limit 1 (read 2)\n" + `{"warning":{"kind":"clipped","message":"--short cut 1 cell to its first 40 characters","cells":1,"columns":["t"],"hint":"to read a cell in full, select its column and row without --short"}}` + "\n",
		},
		{
			name: "no bytes", args: []string{"select id from stdin"},
			want: "rows: 0 (read 0)\n" +
				`{"warning":{"kind":"input-empty","message":"the input is empty, not even an empty JSON array: the command before the pipe found nothing or failed","hint":"run that command alone and check its exit code"}}` + "\n",
		},
		{
			name: "null", input: "null", args: []string{"select id from stdin"},
			want: "rows: 0 (read 0)\n" + `{"warning":{"kind":"input-null","message":"the input is null, which quern reads as no rows"}}` + "\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var stderr bytes.Buffer
			stdout := &afterNotes{notes: &stderr}
			if got := execute(c.args, strings.NewReader(c.input), stdout, &stderr); got != codeOK {
				t.Fatalf("exit code = %d, want %d (stderr: %q)", got, codeOK, stderr.String())
			}
			if stderr.String() != c.want {
				t.Errorf("stderr = %s\n want    %s", stderr.String(), c.want)
			}
			if stdout.before != c.want {
				t.Errorf("before the first byte of stdout, stderr had %q, want all of it", stdout.before)
			}
		})
	}
}

// afterNotes is a stdout that keeps what stderr had before the first write.
type afterNotes struct {
	notes  *bytes.Buffer
	before string
}

func (w *afterNotes) Write(p []byte) (int, error) {
	if w.before == "" {
		w.before = w.notes.String()
	}
	return len(p), nil
}

// The keys of a warning come in the order that docs/design.md gives.
func TestWriteWarning_Bytes(t *testing.T) {
	var out bytes.Buffer
	writeWarning(&out, quern.Warning{
		Kind: "k", Message: "m", Span: &diag.Span{Offset: 1, Length: 2}, Rows: 3, Cells: 4,
		Columns: []string{"c"}, Candidates: []string{"d"}, Hint: "h",
	})
	want := `{"warning":{"kind":"k","message":"m","position":{"offset":1,"length":2},"rows":3,"cells":4,"columns":["c"],"candidates":["d"],"hint":"h"}}` + "\n"
	if out.String() != want {
		t.Errorf("line = %s want   %s", out.String(), want)
	}
}

// A command without a pipe gets a terminal or /dev/null, and that is no input.
func TestExecute_NoInput(t *testing.T) {
	device, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	var stdout, stderr bytes.Buffer
	if got := execute([]string{"select id from"}, device, &stdout, &stderr); got != codeRejected {
		t.Fatalf("exit code = %d, want %d (stderr: %q)", got, codeRejected, stderr.String())
	}
	want := `{"error":{"kind":"usage","retryable":false,"exit":2,"message":"no input: quern reads JSON from a pipe or a redirected file, and standard input is neither","hint":"<command> | quern \"select id from stdin\""}}` + "\n"
	if stderr.String() != want || stdout.Len() != 0 {
		t.Errorf("stderr = %s want     %s (stdout: %q)", stderr.String(), want, stdout.String())
	}

	// An empty file is an input, and so is an empty pipe.
	empty, err := os.Create(t.TempDir() + "/empty")
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	stderr.Reset()
	if got := execute([]string{"select id from stdin"}, empty, &stdout, &stderr); got != codeOK {
		t.Errorf("exit code = %d for an empty file, want %d (stderr: %q)", got, codeOK, stderr.String())
	}
}

func TestExecute_UnknownTimeZone(t *testing.T) {
	t.Setenv("TZ", "Nope/X")
	var stdout, stderr bytes.Buffer
	if got := execute([]string{"select id from stdin"}, failingReader{}, &stdout, &stderr); got != codeRejected {
		t.Fatalf("exit code = %d, want %d (stderr: %q)", got, codeRejected, stderr.String())
	}
	if body := decodeError(t, stderr.String()); body.Kind != diag.Usage || !strings.Contains(body.Message, `"Nope/X"`) {
		t.Errorf("error = %s, want usage with the value of TZ", show(body))
	}
}

// lines is a stderr that a test reads line by line.
type lines chan string

func (l lines) Write(p []byte) (int, error) {
	l <- string(p)
	return len(p), nil
}

func (l lines) next(t *testing.T) string {
	t.Helper()
	select {
	case line := <-l:
		return line
	case <-time.After(10 * time.Second):
		t.Fatal("no line after 10 seconds")
		return ""
	}
}

func TestWatch(t *testing.T) {
	const wait = time.Millisecond
	t.Run("nothing came", func(t *testing.T) {
		stderr := make(lines, 1)
		w := watch(strings.NewReader("[]"), stderr, wait)
		defer w.stop()
		want := "no input after 0 s: standard input is open but empty; if this command has no pipe, stop it and add one\n"
		if got := stderr.next(t); got != want {
			t.Errorf("line = %q, want %q", got, want)
		}
	})
	t.Run("the input goes on", func(t *testing.T) {
		w := watch(strings.NewReader(strings.Repeat(" ", 5_000)), io.Discard, patience)
		defer w.stop()
		if _, err := io.ReadFull(w, make([]byte, 4_321)); err != nil {
			t.Fatal(err)
		}
		if want := "still reading after 10 s: 4 KB so far; quern answers when the input ends\n"; w.line() != want {
			t.Errorf("line = %q, want %q", w.line(), want)
		}
	})
	for _, c := range []struct {
		name string
		end  func(w *watched)
	}{
		{"the input ended", func(w *watched) { _, _ = io.Copy(io.Discard, w) }},
		{"the query stopped", func(w *watched) { w.stop() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			stderr := make(lines, 1)
			w := watch(strings.NewReader("[]"), stderr, 50*wait)
			c.end(w)
			select {
			case line := <-stderr:
				t.Errorf("line = %q, want none", line)
			case <-time.After(150 * wait):
			}
		})
	}
}

// --help shows the lines on stderr, so that a reader knows them.
func TestExecute_HelpDocumentsNotes(t *testing.T) {
	for _, want := range []string{
		"rows: 5 of 232, cut by limit 5 (read 1391)\n",
		zone{name: "Asia/Tokyo"}.line(),
		"longer than " + strconv.Itoa(shownWhole) + " characters",
		"still reading after 10 s",
		"first 40 characters",
	} {
		if !strings.Contains(usage(), want) {
			t.Errorf("--help does not have %q", want)
		}
	}
}
