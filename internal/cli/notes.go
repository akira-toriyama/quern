package cli

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/keyword"
	"github.com/akira-toriyama/quern/internal/render"
)

// rowsLine says how many rows the result and the input have, and what LIMIT and
// OFFSET took away.
func rowsLine(r *quern.Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "rows: %d", r.Rows)
	if r.Rows < r.Matched {
		fmt.Fprintf(&b, " of %d, cut by", r.Matched)
		if r.HasLimit && r.Limit < int64(r.Matched)-r.Offset {
			fmt.Fprintf(&b, " limit %d", r.Limit)
		}
		if r.Offset > 0 {
			fmt.Fprintf(&b, " offset %d", r.Offset)
		}
	}
	fmt.Fprintf(&b, " (read %d)\n", r.Read)
	return b.String()
}

// placesLine is rowsLine for the list of --describe: how many places it has, and
// how many rows the input has. Its words differ from those of a query, so that
// neither number is taken for the other. An input of one row that holds a list of
// objects has the command that describes them.
func placesLine(r *quern.Result) string {
	rows := "rows"
	if r.Read == 1 {
		rows = "row"
	}
	if r.Inside != "" {
		return fmt.Sprintf("places: %d (read %d %s; the %d objects inside may be the rows: %s)\n", r.Rows, r.Read, rows, r.InsideRows, r.Inside)
	}
	return fmt.Sprintf("places: %d (read %d %s)\n", r.Rows, r.Read, rows)
}

// shownWhole is how many characters of output Claude Code shows in full. Of a
// longer one it shows the first 2,000.
const shownWhole = 30_000

// sizeLine says how large the output is, if that is more than shownWhole, and
// otherwise nothing. The list of --describe has a row for each place, so it is
// long if the rows have many places, and one place inside them has fewer.
func sizeLine(size render.Size, short, describe bool) string {
	if size.Characters <= shownWhole {
		return ""
	}
	var next string
	switch {
	case describe && short:
		next = "describe a place inside the rows, as quern --describe stdin.items does"
	case describe:
		next = "describe a place inside the rows, as quern --describe stdin.items does, or use --short"
	case short:
		next = "select fewer columns or add a limit"
	default:
		next = "select fewer columns, add a limit or use --short"
	}
	return fmt.Sprintf("output: %s, %d%% of it in %s; to read less, %s\n",
		bytesText(size.Bytes), size.InColumn*100/size.Bytes, keyword.Shown(size.Column), next)
}

func bytesText(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.1f GB", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%d KB", n/1e3)
	}
	return fmt.Sprintf("%d bytes", n)
}

// clipped is the warning about the cells that --short cut, if it cut any.
func clipped(r render.Report, describe bool) []quern.Warning {
	cut := r.Clipped
	if cut.Count == 0 {
		return nil
	}
	cells := "1 cell to its"
	if cut.Count > 1 {
		cells = fmt.Sprintf("%d cells to their", cut.Count)
	}
	next := "to read a cell in full, select its column and row without --short"
	if describe {
		next = "to read a cell in full, describe without --short"
	}
	return []quern.Warning{{
		Kind:    diag.Clipped,
		Message: fmt.Sprintf("--short cut %s first %d characters", cells, render.ShortWidth),
		Cells:   cut.Count,
		Columns: cut.Columns,
		Hint:    next,
	}}
}

// warningLine is the one line of JSON a warning is on stderr, with the fields
// of an error where they apply.
type warningLine struct {
	Warning warningBody `json:"warning"`
}

type warningBody struct {
	Kind       diag.WarningKind `json:"kind"`
	Message    string           `json:"message"`
	Position   *diag.Span       `json:"position,omitempty"`
	Rows       int              `json:"rows,omitempty"`
	Cells      int              `json:"cells,omitempty"`
	Columns    []string         `json:"columns,omitempty"`
	Candidates []string         `json:"candidates,omitempty"`
	Hint       string           `json:"hint,omitempty"`
}

func writeWarning(stderr io.Writer, w quern.Warning) {
	writeLine(stderr, warningLine{Warning: warningBody{
		Kind:       w.Kind,
		Message:    w.Message,
		Position:   w.Span,
		Rows:       w.Rows,
		Cells:      w.Cells,
		Columns:    w.Columns,
		Candidates: w.Candidates,
		Hint:       w.Hint,
	}})
}

// patience is how long quern reads before it says what it waits for.
const patience = 10 * time.Second

// watched is standard input. If it does not end in time, one line on stderr says
// how much came, because quern prints nothing before the end.
type watched struct {
	input io.Reader
	after time.Duration
	timer *time.Timer

	// mu keeps the line apart from what is written after stop.
	mu    sync.Mutex
	read  int64
	ended bool
}

// watch starts the clock. The caller calls stop before it writes to stderr
// itself.
func watch(input io.Reader, stderr io.Writer, after time.Duration) *watched {
	w := &watched{input: input, after: after}
	w.timer = time.AfterFunc(after, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if !w.ended {
			fmt.Fprint(stderr, w.line())
		}
	})
	return w
}

func (w *watched) line() string {
	if w.read == 0 {
		return fmt.Sprintf("no input after %.0f s: standard input is open but empty; if this command has no pipe, stop it and add one\n", w.after.Seconds())
	}
	return fmt.Sprintf("still reading after %.0f s: %s so far; quern answers when the input ends\n", w.after.Seconds(), bytesText(w.read))
}

func (w *watched) Read(p []byte) (int, error) {
	n, err := w.input.Read(p)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.read += int64(n)
	w.ended = w.ended || err != nil
	return n, err
}

func (w *watched) stop() {
	w.timer.Stop()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ended = true
}
