package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
)

// asQuern makes the test binary quern itself, so that a test can run it as a
// process: with a pipe for standard input, and the exit code of the process.
const asQuern = "QUERN_TEST_AS_QUERN"

func TestMain(m *testing.M) {
	if os.Getenv(asQuern) == "1" {
		os.Exit(Execute())
	}
	os.Exit(m.Run())
}

// process is what one run of quern printed.
type process struct {
	stdout, stderr string
	exit           int
}

// runQuern runs quern as a process with input on standard input.
func runQuern(t *testing.T, input string, args ...string) process {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...) // #nosec G204 G702 -- the test binary, as quern
	cmd.Env = append(os.Environ(), asQuern+"=1", "TZ=UTC")
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	p := process{}
	if err := cmd.Run(); err != nil {
		exited, ok := errors.AsType[*exec.ExitError](err)
		if !ok {
			t.Fatalf("quern %q: %v", args, err)
		}
		p.exit = exited.ExitCode()
	}
	p.stdout, p.stderr = stdout.String(), stderr.String()
	return p
}

// tasks has the shape of the output of a task board with --json. The values are
// made up.
const tasks = `[
{"id":"t-a1","title":"Grind the wheat","lane":"ready","priority":120,"labels":["mill"],"repos":["mill/stone"],"epic":"e-1","checklist":[{"text":"sharpen the stone","done":true},{"text":"weigh the sacks","done":false}],"created":"2026-12-14T08:00:00+09:00","due":null},
{"id":"t-a2","title":"Bake the bread","lane":"done","priority":80,"labels":[],"repos":["mill/oven"],"epic":null,"checklist":[],"created":"2026-12-15T08:00:00+09:00","due":"2026-12-20"},
{"id":"t-a3","title":"Sell the loaves","lane":"ready","priority":40,"labels":["shop","mill"],"repos":[],"created":"2026-12-16T08:00:00+09:00","due":"2026-12-22"},
{"id":"t-a4","title":"Sweep the floor","lane":"backlog","priority":null,"labels":["mill"],"repos":["mill/stone"],"epic":"e-1","checklist":[{"text":"find the broom","done":false}],"created":"2026-12-17T08:00:00+09:00"}
]`

// The places of tasks, with their type, count, missing, nulls, empty and values.
var tasksPlaces = []string{
	"id\tVARCHAR\t4\t0\t0\t0\t't-a1' (1), 't-a2' (1), 't-a3' (1), 't-a4' (1)\t",
	"title\tVARCHAR\t4\t0\t0\t0\t'Grind the wheat' (1), 'Bake the bread' (1), 'Sell the loaves' (1), 'Sweep the floor' (1)\t",
	"lane\tVARCHAR\t4\t0\t0\t0\t'ready' (2), 'done' (1), 'backlog' (1)\t",
	"priority\tBIGINT\t4\t0\t1\t0\t120 (1), 80 (1), 40 (1)\t",
	"labels\tVARCHAR[]\t4\t0\t0\t1\t\t",
	"labels[]\tVARCHAR\t4\t0\t0\t0\t'mill' (3), 'shop' (1)\t",
	"repos\tVARCHAR[]\t4\t0\t0\t1\t\t",
	"repos[]\tVARCHAR\t3\t0\t0\t0\t'mill/stone' (2), 'mill/oven' (1)\t",
	"epic\tVARCHAR\t4\t1\t1\t0\t'e-1' (2)\t",
	"checklist\tSTRUCT[]\t4\t1\t0\t1\t\t",
	"checklist[]\tSTRUCT\t3\t0\t0\t0\t\t",
	"checklist[].text\tVARCHAR\t3\t0\t0\t0\t'sharpen the stone' (1), 'weigh the sacks' (1), 'find the broom' (1)\t",
	"checklist[].done\tBOOLEAN\t3\t0\t0\t0\tfalse (2), true (1)\t",
	"created\tTIMESTAMP WITH TIME ZONE\t4\t0\t0\t0\t'2026-12-14T08:00:00+09:00' (1), '2026-12-15T08:00:00+09:00' (1), '2026-12-16T08:00:00+09:00' (1), '2026-12-17T08:00:00+09:00' (1)\t",
	"due\tDATE\t4\t1\t1\t0\t'2026-12-20' (1), '2026-12-22' (1)\tread as %Y-%m-%d",
}

const header = "name\ttype\tcount\tmissing\tnulls\tempty\tvalues\tnote"

// The list of a board, alone and in an envelope, is the same, and so is the line
// with its counts. Without the place, the envelope is one row.
func TestProcess_Describe(t *testing.T) {
	envelope := `{"total":4,"tasks":` + tasks + `}`
	inside := make([]string, len(tasksPlaces))
	for i, place := range tasksPlaces {
		inside[i] = "tasks[]." + place
	}
	cases := []struct {
		name, input string
		args        []string
		stderr      string
		places      []string
	}{
		{"a board", tasks, []string{"--describe"}, "places: 15 (read 4 rows)\n", tasksPlaces},
		{"a board, with the place stdin after the flag", tasks, []string{"--describe", "stdin"}, "places: 15 (read 4 rows)\n", tasksPlaces},
		{"an envelope with its place", envelope, []string{"stdin.tasks", "--describe"}, "places: 15 (read 4 rows)\n", tasksPlaces},
		{"an envelope without it", envelope, []string{"--describe"}, "places: 18 (read 1 row; the 4 objects inside may be the rows: quern --describe stdin.tasks)\n", append([]string{
			"total\tBIGINT\t1\t0\t0\t0\t4 (1)\t",
			"tasks\tSTRUCT[]\t1\t0\t0\t0\t\t",
			"tasks[]\tSTRUCT\t4\t0\t0\t0\t\t",
		}, inside...)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := runQuern(t, c.input, c.args...)
			want := header + "\n" + strings.Join(c.places, "\n") + "\n"
			if got.exit != 0 || got.stdout != want || got.stderr != c.stderr {
				t.Errorf("exit %d, stderr %q, stdout\n%s\nwant exit 0, stderr %q, stdout\n%s", got.exit, got.stderr, got.stdout, c.stderr, want)
			}
		})
	}

	// --json prints the list as JSON, where the counts are numbers.
	got := runQuern(t, envelope, "--describe", "--json", "stdin.tasks")
	var rows []map[string]any
	if err := json.Unmarshal([]byte(got.stdout), &rows); err != nil || len(rows) != len(tasksPlaces) {
		t.Fatalf("--json printed %d rows (%v):\n%s", len(rows), err, got.stdout)
	}
	if lane := rows[2]; lane["name"] != "lane" || lane["count"] != 4.0 || lane["values"] != "'ready' (2), 'done' (1), 'backlog' (1)" {
		t.Errorf("the row of lane is %v", lane)
	}
}

// A name of the list, with [1] for [], goes into a query over the same place as
// it is, and that query runs.
func TestProcess_DescribedNamesRun(t *testing.T) {
	envelope := `{"total":4,"tasks":` + tasks + `}`
	for _, place := range []string{"stdin", "stdin.tasks"} {
		list := runQuern(t, envelope, "--describe", place)
		lines := strings.Split(strings.TrimSuffix(list.stdout, "\n"), "\n")
		if list.exit != 0 || len(lines) < 2 {
			t.Fatalf("--describe %s: exit %d, %s", place, list.exit, list.stderr)
		}
		for _, line := range lines[1:] {
			name, _, _ := strings.Cut(line, "\t")
			sql := "select " + strings.ReplaceAll(name, "[]", "[1]") + " from " + place
			if got := runQuern(t, envelope, sql); got.exit != 0 {
				t.Errorf("%s: exit %d, %s", sql, got.exit, got.stderr)
			}
		}
	}
}

// The notes and errors of --describe are those of a query, in its words.
func TestProcess_DescribeNotes(t *testing.T) {
	cases := []struct{ name, input, place, stderr string }{
		{"no bytes", "", "", "places: 0 (read 0 rows)\n" + `{"warning":{"kind":"input-empty","message":"the input is empty, not even an empty JSON array: the command before the pipe found nothing or failed","hint":"run that command alone and check its exit code"}}` + "\n"},
		{"no rows", "[]", "", "places: 0 (read 0 rows)\n"},
		{"null at the place", `{"tasks":null}`, "stdin.tasks", "places: 0 (read 0 rows)\n" + `{"warning":{"kind":"input-null","message":"tasks in the input is null, which quern reads as no rows"}}` + "\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			args := []string{"--describe"}
			if c.place != "" {
				args = append(args, c.place)
			}
			got := runQuern(t, c.input, args...)
			if got.exit != 0 || got.stdout != header+"\n" || got.stderr != c.stderr {
				t.Errorf("exit %d, stdout %q, stderr\n%s\nwant exit 0, the header, stderr\n%s", got.exit, got.stdout, got.stderr, c.stderr)
			}
		})
	}

	// A place that the input does not have.
	got := runQuern(t, `{"total":4,"tasks":`+tasks+`}`, "--describe", "stdin.taks")
	body := decodeError(t, got.stderr)
	if got.exit != codeRejected || got.stdout != "" || body.Kind != diag.ColumnNotFound ||
		body.Message != `stdin has no key "taks". Its keys are: total, tasks` || len(body.Candidates) != 1 || body.Candidates[0] != "tasks" ||
		body.Position == nil || *body.Position != (diag.Span{Offset: 6, Length: 4}) {
		t.Errorf("exit %d, stdout %q, error %s", got.exit, got.stdout, show(body))
	}
}

func TestExecute_DescribeErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want errorBody
	}{
		{"two places", []string{"--describe", "stdin.a", "stdin.b"}, errorBody{Kind: diag.Usage, Exit: codeRejected,
			Message: "quern --describe takes one argument, the place of the rows, and got 2", Hint: "quern --describe stdin"}},
		{"a query", []string{"--describe", "select id from stdin"}, errorBody{Kind: diag.Usage, Exit: codeRejected,
			Message: "quern --describe takes the place of the rows, as FROM writes it, and not a query", Hint: "quern --describe stdin"}},
		{"another table", []string{"tasks", "--describe"}, errorBody{Kind: diag.TableNotFound, Exit: codeRejected,
			Message: `table "tasks" not found: the input is the table stdin`, Position: &diag.Span{Offset: 0, Length: 5}, Candidates: []string{"stdin"}, Hint: "quern --describe stdin"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			// The input is not read: it would fail.
			if got := execute(c.args, failingReader{}, &stdout, &stderr); got != codeRejected {
				t.Fatalf("exit code = %d, want %d (stderr: %q)", got, codeRejected, stderr.String())
			}
			if got := decodeError(t, stderr.String()); show(got) != show(c.want) || stdout.Len() != 0 {
				t.Errorf("error = %s\nwant    %s", show(got), show(c.want))
			}
		})
	}
}

// --short cuts the cells of the list as those of a result, and the warning says
// how to read them in full.
func TestExecute_DescribeShort(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if got := execute([]string{"--describe", "--short"}, strings.NewReader(tasks), &stdout, &stderr); got != codeOK {
		t.Fatalf("exit code = %d (stderr: %q)", got, stderr.String())
	}
	want := "places: 15 (read 4 rows)\n" +
		`{"warning":{"kind":"clipped","message":"--short cut 4 cells to their first 40 characters","cells":4,"columns":["values"],"hint":"to read a cell in full, describe without --short"}}` + "\n"
	if stderr.String() != want {
		t.Errorf("stderr = %s\nwant     %s", stderr.String(), want)
	}
}

// --help shows --describe, each column of the list, and the line with its counts.
func TestExecute_HelpDocumentsDescribe(t *testing.T) {
	list, err := quern.Describe(strings.NewReader("[]"), "", quern.Options{})
	if err != nil {
		t.Fatal(err)
	}
	out, err := list.Render(quern.Format{})
	if err != nil {
		t.Fatal(err)
	}
	var columns bytes.Buffer
	if err := out.Write(&columns); err != nil {
		t.Fatal(err)
	}
	wants := []string{"| quern --describe\n", "  --describe  ", "\nDescribe:\n", "places: 29 (read 1391 rows)\n"}
	for _, name := range strings.Fields(columns.String()) {
		wants = append(wants, "\n    "+name+" ")
	}
	for _, want := range wants {
		if !strings.Contains(usage(), want) {
			t.Errorf("--help does not have %q", want)
		}
	}
}
