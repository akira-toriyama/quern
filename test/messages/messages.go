// Package messages holds the errors of quern to their form: what quern cannot do,
// what happened in this run, and what to type next. testdata/messages has the
// queries, each with its whole error.
//
// The tests also run what an error suggests, because a suggestion that stops is
// worse than none. The hint of an unsupported-syntax error has to give the answer
// that DuckDB gives to the query that came in.
//
// After a change of a text, this writes the errors anew, for a review of the diff:
//
//	go test ./test/messages -update
package messages

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// File is one file of testdata/messages.
type File struct {
	// Inputs are the inputs of the cases by name.
	Inputs map[string]jsontext.Value `json:"inputs"`
	Cases  []*Case                   `json:"cases"`
}

// Case is a query that stops, and its error.
type Case struct {
	Name  string `json:"name"`
	Input string `json:"input"`
	SQL   string `json:"sql"`
	// Try are queries in the message that give something else than the query asks
	// for. They have to run.
	Try []string `json:"try,omitempty"`
	// Pipe is queries in the message, each over the result of the one before. The
	// last result has to be the answer to the query.
	Pipe []string `json:"pipe,omitempty"`
	// NotInDuckDB says why the answer to an unsupported-syntax query cannot be
	// compared with that of DuckDB.
	NotInDuckDB string `json:"not_in_duckdb,omitempty"`
	Error       Error  `json:"error"`
}

// Error is what the caller of quern reads.
type Error struct {
	Kind       string   `json:"kind"`
	Message    string   `json:"message"`
	Candidates []string `json:"candidates,omitempty"`
	Hint       string   `json:"hint,omitempty"`
}

const dir = "../../testdata/messages"

// load returns the files by path.
func load() (map[string]*File, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	files := map[string]*File{}
	for _, path := range paths {
		text, err := os.ReadFile(path) // #nosec G304 -- a file of the repository
		if err != nil {
			return nil, err
		}
		files[path] = &File{}
		if err := json.Unmarshal(text, files[path], json.RejectUnknownMembers(true)); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	return files, nil
}

// suggested is the query in a hint, which can be a command that has it as the
// argument of quern.
func suggested(hint string) (string, error) {
	command := hint
	if _, after, piped := strings.Cut(hint, " -dc "); piped && strings.Contains(after, " | quern ") {
		// A command that unpacks a file in front of quern.
		_, command, _ = strings.Cut(after, " | ")
	} else if !strings.HasPrefix(hint, "quern ") {
		return hint, nil
	}
	command, _, _ = strings.Cut(command, " < ")
	// The shell undoes its own quotes.
	out, err := exec.Command("sh", "-c", `quern() { printf %s "$1"; }; `+command).Output() // #nosec G204 -- a text of the tests
	return string(out), err
}
