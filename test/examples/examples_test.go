// Package examples runs the commands that README.md and docs/examples.md show,
// and compares what each prints with the page. The commands go to a shell and to
// a process of quern, so a page shows what its reader gets, stderr included.
//
// A command is a line that starts with "$ " in a block marked as console, and the
// lines under it are its output. `cat tasks.json` is the one command that does
// not run: its output is the file tasks.json for the commands after it.
//
// docs/examples.md also says where DuckDB gives another result. The parity tests
// check that, with the same queries in testdata/parity/examples.json, and
// TestParityCases holds the two together.
//
// After a change of quern, this writes the outputs anew, and the inputs into
// testdata/parity/inputs/examples, for a review of the diff:
//
//	go test ./test/examples -update
package examples

import (
	"cmp"
	"encoding/json/v2"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/cli"
	"github.com/akira-toriyama/quern/test/oracle"
)

var update = flag.Bool("update", false, "write the outputs into the pages, and the inputs into testdata")

const (
	page   = "../../docs/examples.md"
	readme = "../../README.md"

	testdata = "../../testdata"
	// cases is under testdata.
	cases = "parity/examples.json"
)

// TestMain is quern itself if the test binary runs under that name, as it does
// in the shell of a test. Go then sees that a test depends on the source of
// quern, which it does not for a binary that the test builds, and does not
// answer from its cache.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "quern" {
		os.Exit(cli.Execute())
	}
	os.Exit(m.Run())
}

// part is a piece of a page: a command with its output, or text without one.
// Put together again, the parts are the page.
type part struct {
	line    int
	section int
	command string
	output  string
}

func load(t *testing.T, path string) string {
	t.Helper()
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func save(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) []*part {
	t.Helper()
	line, section, fence := 0, 0, ""
	parts := []*part{{}}
	for s := range strings.Lines(load(t, path)) {
		line++
		command, isCommand := strings.CutPrefix(s, "$ ")
		switch {
		case fence == "```console" && isCommand:
			parts = append(parts, &part{line: line, section: section, command: strings.TrimSuffix(command, "\n")})
			continue
		case fence == "" && strings.HasPrefix(s, "```"):
			fence = strings.TrimSpace(s)
		case strings.HasPrefix(s, "```"):
			fence = ""
			parts = append(parts, &part{section: section})
		case fence == "" && strings.HasPrefix(s, "#"):
			section++
			parts = append(parts, &part{section: section})
		}
		parts[len(parts)-1].output += s
	}
	return parts
}

func write(t *testing.T, path string, parts []*part) {
	t.Helper()
	var b strings.Builder
	for _, p := range parts {
		if p.command != "" {
			b.WriteString("$ " + p.command + "\n")
		}
		b.WriteString(p.output)
	}
	save(t, path, b.String())
}

// file is the name of the file whose content the page shows here, or "".
func (p *part) file() string {
	name, ok := strings.CutPrefix(p.command, "cat ")
	if !ok || strings.ContainsAny(name, " |") {
		return ""
	}
	return name
}

// shell runs command in dir, after setup, and returns stdout and stderr in the
// order in which they were written. A command that quern rejects is no failure.
func shell(t *testing.T, dir, setup, command string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sh", "-c", setup+command)
	cmd.Dir = dir
	// An empty TZ is the time zone of the machine, so an example that depends on
	// it and does not say so fails in CI.
	cmd.Env = append(os.Environ(), "TZ=", "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, _ := cmd.CombinedOutput()
	return string(out)
}

func TestPages(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{readme, page} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Symlink(self, filepath.Join(dir, "quern")); err != nil {
				t.Fatal(err)
			}
			parts, ran := read(t, path), 0
			for _, p := range parts {
				if p.command == "" {
					continue
				}
				if name := p.file(); name != "" {
					save(t, filepath.Join(dir, name), p.output)
					continue
				}
				ran++
				got := shell(t, dir, "", p.command)
				if *update {
					p.output = got
				} else if got != p.output {
					t.Errorf("%s:%d: %s\n got %s\nwant %s", path, p.line, p.command, got, p.output)
				}
			}
			if ran == 0 {
				t.Errorf("%s has no command", path)
			}
			if *update {
				write(t, path, parts)
			}
		})
	}
}

// question is what a command asks quern.
type question struct{ zone, sql, input string }

func ask(t *testing.T, dir, command string) question {
	t.Helper()
	// This stands in for quern: the time zone, the last argument and the input.
	const setup = `quern() { for arg do :; done; printf '%s\0%s\0' "$TZ" "$arg"; cat; }; `
	got := strings.SplitN(shell(t, dir, setup, command), "\x00", 3)
	if len(got) != 3 {
		t.Fatalf("this command of %s does not run quern: %s", page, command)
	}
	return question{cmp.Or(got[0], oracle.Zone), got[1], got[2]}
}

// TestParityCases checks that DuckDB is asked every question of the page, and
// that the text around a command links to the difference that its case names.
func TestParityCases(t *testing.T) {
	dir := t.TempDir()
	prose := map[int]string{}
	asked := map[question][]*part{}
	for _, p := range read(t, page) {
		name := p.file()
		switch {
		case p.command == "":
			prose[p.section] += p.output
		case name == "":
			q := ask(t, dir, p.command)
			asked[q] = append(asked[q], p)
		default:
			save(t, filepath.Join(dir, name), p.output)
			if *update {
				save(t, filepath.Join(testdata, "parity/inputs/examples", name), p.output)
			}
		}
	}

	var listed []struct {
		Name   string `json:"name"`
		Input  string `json:"input"`
		SQL    string `json:"sql"`
		Zone   string `json:"zone"`
		Expect string `json:"expect"`
		Then   string `json:"then"`
	}
	if err := json.Unmarshal([]byte(load(t, filepath.Join(testdata, cases))), &listed); err != nil {
		t.Fatal(err)
	}
	for _, c := range listed {
		q := question{cmp.Or(c.Zone, oracle.Zone), c.SQL, load(t, filepath.Join(testdata, c.Input))}
		if len(asked[q]) == 0 {
			t.Errorf("%s: %s is not on the page, with this query, input and time zone", cases, c.Name)
		}
		_, id, differs := strings.Cut(cmp.Or(c.Then, c.Expect), "differs: ")
		for _, p := range asked[q] {
			if differs && !strings.Contains(prose[p.section], "#"+strings.ToLower(id)+"-") {
				t.Errorf("%s:%d: %s\nDuckDB gives another result, and the text has no link to %s", page, p.line, p.command, id)
			}
		}
		delete(asked, q)
	}
	for _, parts := range asked {
		t.Errorf("%s:%d: %s\n%s has no case with this query, input and time zone", page, parts[0].line, parts[0].command, cases)
	}
}
