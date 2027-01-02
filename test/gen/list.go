package gen

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/test/compare"
	"github.com/akira-toriyama/quern/test/oracle"
)

// Query is a query of a list, which someone wrote instead of this package. Its
// keys are those of a case of testdata/parity, so that a query can move there, but
// for case.
type Query struct {
	// Name may be left out.
	Name string `json:"name,omitempty"`
	// Case is the seed and the number of a case of New, as "2/76897", or "". The
	// case then gives the input, and the SQL for DuckDB if DuckDB is "": that of
	// the case, with the changes that SQL makes to the SQL of the case (carry).
	Case string `json:"case,omitempty"`
	// Input is the path of a file with the JSON if it is a string, and the JSON
	// itself if it is anything else. A relative path starts at the directory of
	// the list. A query with a case has none.
	Input jsontext.Value `json:"input,omitzero"`
	SQL   string         `json:"sql"`
	// Expect is "same", which it is if it is left out, or "differs: D-005" for a
	// difference of docs/duckdb-differences.md. Then DuckDB or Error says what
	// quern does, unless DuckDB gives the result of quern for the same SQL, or
	// only one of the two stops to convert (stopsAlone).
	Expect string `json:"expect,omitempty"`
	// DuckDB is the SQL that has the result of quern in DuckDB.
	DuckDB string `json:"duckdb,omitempty"`
	// Error is the kind of the error that quern has to stop with.
	Error string `json:"error,omitempty"`

	// json is the input itself, and path the file it is in, or "".
	json, path string
	// carried is the SQL for DuckDB that the case gives, or "".
	carried string
	// differs is the id in Expect, or "".
	differs string
	// sorted is the query that DuckDB runs, as sortedBy reads it.
	sorted *ast.Query
}

var (
	differsForm = regexp.MustCompile(`^differs: (D-\d{3})$`)
	caseForm    = regexp.MustCompile(`^(\d+)/(\d+)$`)
)

// ReadQueries reads a list: a JSON array of queries, or one query after another,
// one on each line as `jq -c` writes them.
func ReadQueries(path string) ([]*Query, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := jsontext.NewDecoder(bytes.NewReader(text))
	strict := json.RejectUnknownMembers(true)
	var queries []*Query
	if dec.PeekKind() == jsontext.KindBeginArray {
		if err := json.UnmarshalDecode(dec, &queries, strict); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	for dec.PeekKind() == jsontext.KindBeginObject {
		q := &Query{}
		if err := json.UnmarshalDecode(dec, q, strict); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		queries = append(queries, q)
	}
	if token, err := dec.ReadToken(); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("a %s at byte %d", token.Kind(), dec.InputOffset())
		}
		return nil, fmt.Errorf("%s: a list is an array of objects, or one object after another: %w", path, err)
	}
	if len(queries) == 0 {
		return nil, fmt.Errorf("%s: the list has no query", path)
	}
	// DuckDB starts a relative path at the root of the repository, not here.
	dir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for i, q := range queries {
		if err := q.prepare(dir, files); err != nil {
			return nil, fmt.Errorf("query %d of %s: %w", i, path, err)
		}
	}
	return queries, nil
}

// prepare checks q and reads its input. files holds the inputs read already.
func (q *Query) prepare(dir string, files map[string]string) error {
	switch {
	case q == nil:
		return errors.New("it is null, and not an object")
	case strings.TrimSpace(q.SQL) == "":
		return errors.New("it has no sql")
	}
	if q.Case != "" {
		if err := q.fromCase(); err != nil {
			return err
		}
	} else if err := q.read(dir, files); err != nil {
		return err
	}
	switch m := differsForm.FindStringSubmatch(q.Expect); {
	case q.Expect == "" || q.Expect == "same":
	case m == nil:
		return fmt.Errorf("expect is %q: a list takes \"same\" or \"differs: D-005\", and the rest of what a case of testdata/parity takes belongs there", q.Expect)
	default:
		q.differs = m[1]
	}
	q.sorted = sortedBy(q.Oracle().SQL)
	return nil
}

// read reads the input of q.
func (q *Query) read(dir string, files map[string]string) error {
	switch q.Input.Kind() {
	case jsontext.KindInvalid, jsontext.KindNull:
		return errors.New("it has no input: a path, the JSON itself, or a case")
	case jsontext.KindString:
		var path string
		if err := json.Unmarshal(q.Input, &path); err != nil {
			return err
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		text, ok := files[path]
		if !ok {
			read, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			text = string(read)
			files[path] = text
		}
		q.json, q.path = text, path
	default:
		q.json = string(q.Input)
	}
	return nil
}

// fromCase takes the input of q from its case, and the SQL for DuckDB unless q
// has it.
func (q *Query) fromCase() error {
	m := caseForm.FindStringSubmatch(q.Case)
	if m == nil {
		return fmt.Errorf("case is %q: a case is its seed and its number, as \"2/76897\" for case 76897 of seed 2", q.Case)
	}
	seed, err := strconv.ParseUint(m[1], 10, 64)
	index, err2 := strconv.Atoi(m[2])
	if err = cmp.Or(err, err2); err != nil {
		return fmt.Errorf("case is %q: %w", q.Case, err)
	}
	if q.Input != nil {
		return fmt.Errorf("it has an input and case %s, which gives the input", q.Case)
	}
	c := New(seed, index)
	q.json = c.Input()
	if q.DuckDB == "" {
		if q.carried, err = carry(c.SQL(), c.DuckDB(), q.SQL); err != nil {
			return fmt.Errorf("case %s: %w: give duckdb, the SQL that has its result in DuckDB", q.Case, err)
		}
	}
	return nil
}

// Oracle is q in the form for DuckDB, in which DuckDB runs it to check it: the
// SQL for DuckDB over the input, in no zone. The program test/gen/run asks DuckDB
// for its plan in this form.
func (q *Query) Oracle() oracle.Query {
	sql := cmp.Or(q.DuckDB, q.carried, q.SQL)
	if q.path != "" {
		return oracle.Query{Input: q.path, SQL: sql}
	}
	return oracle.Query{JSON: q.json, SQL: sql}
}

// expect says what the list says of q. Nothing says whether a conversion in it
// fails, so each of the two may stop to convert, as in a case of New that has
// one. DuckDB may refuse the query where expect names a difference of refusals.
func (q *Query) expect() expectation {
	e := expectation{
		err: q.Error, converts: true, differs: q.differs != "", ordered: compare.EndsInOrderBy(q.SQL), sorted: q.sorted,
	}
	if q.Error != "" {
		e.stops = q.differs
	}
	e.listedStop = func(quern bool) (string, string) {
		if slices.Contains(stopsAlone[quern], q.differs) {
			return q.differs, ""
		}
		return "", ""
	}
	if says, ok := refusals[q.differs]; ok {
		e.refused = &refusal{diff: q.differs, says: says}
	}
	return e
}

// stopsAlone are the listed differences by which only quern stops at a conversion
// that fails, at true, and only DuckDB, at false: those that listedStop finds in a
// case of New. An expect of a list names one of them where only that one of the
// two stops.
var stopsAlone = map[bool][]string{
	true:  {"D-009", "D-038"},
	false: {"D-009", "D-010", "D-023", "D-029", "D-049"},
}

// listed is a query of a list with what became of it.
type listed struct {
	at      int
	q       *Query
	verdict Verdict
	// right is the result of DuckDB, and got what quern did.
	right *oracle.Result
	got   *compare.Output
	// said is the first line of quern's error, or "".
	said string
}

// key groups what quern said, without names and values.
func (l listed) key() string { return names.ReplaceAllString(l.said, "…") }

// RunQueries checks the queries of a list as Run checks the cases that it makes:
// up to a thousand at a time in each process of DuckDB. Partition and Dropped need
// the parts of a query, which a list does not have. Of the plan, RunQueries reads
// Shrink, which is how many of the queries that fail or are CutTies it prints,
// first one of each kind of problem, Stops, which is how many of those that stop
// in quern alone it prints, and Zone, in which DuckDB runs them and the engine has
// to run quern. The queries are printed as they are, and not made smaller.
func RunQueries(ctx context.Context, db *oracle.DuckDB, engine Engine, queries []*Query, plan Plan) (*Report, error) {
	report := newReport()
	report.list = true
	var bad, stopped []listed
	var mu sync.Mutex
	err := inParts(ctx, 0, len(queries), func(ctx context.Context, start, end int) error {
		checked, err := checkQueries(ctx, db, engine, queries[start:end], plan.Zone)
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		for _, l := range checked {
			v := l.verdict
			l.at += start
			report.count(v)
			switch {
			case v.Class == ToFix || v.Class == Mistake || v.Class == Unsupported || v.Class == CutTies:
				report.Problems[v.Class.name(true)+": "+v.summary()]++
				bad = append(bad, l)
			case v.Class == QuernStops:
				l.said, _, _ = strings.Cut(l.got.Stderr, "\n")
				report.Stops[v.Class.String()+": "+l.key()]++
				stopped = append(stopped, l)
			case v.Stop != "":
				report.Stops["listed as "+v.Stop]++
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	byNumber := func(a, b listed) int { return a.at - b.at }
	slices.SortFunc(bad, byNumber)
	for _, l := range firstOfEach(bad, plan.Shrink, func(l listed) string { return l.verdict.summary() + l.verdict.Kind }) {
		report.Failures = append(report.Failures, l.describe())
	}
	slices.SortFunc(stopped, byNumber)
	for _, l := range firstOfEach(stopped, plan.Stops, listed.key) {
		report.Stopped = append(report.Stopped, l.describe())
	}
	return report, nil
}

// CheckQueries runs the queries of a list on DuckDB and on quern, as Check runs
// cases. DuckDB runs them in the time zone of this name, or in oracle.Zone if it
// is "", and the engine has to run quern in the same one.
func CheckQueries(ctx context.Context, db *oracle.DuckDB, engine Engine, queries []*Query, zone string) ([]Verdict, error) {
	checked, err := checkQueries(ctx, db, engine, queries, zone)
	if err != nil {
		return nil, err
	}
	verdicts := make([]Verdict, len(checked))
	for i, l := range checked {
		verdicts[i] = l.verdict
	}
	return verdicts, nil
}

// checkQueries is CheckQueries with the results of the two, and the number of
// each query in queries.
func checkQueries(ctx context.Context, db *oracle.DuckDB, engine Engine, queries []*Query, zone string) ([]listed, error) {
	asked := make([]oracle.Query, len(queries))
	for i, q := range queries {
		asked[i] = q.Oracle()
		asked[i].Zone = zone
	}
	right, err := db.RunAll(ctx, asked)
	if err != nil {
		return nil, err
	}
	checked := make([]listed, len(queries))
	for i, q := range queries {
		got, _ := engine(strings.NewReader(q.json), q.SQL)
		checked[i] = listed{at: i, q: q, verdict: judge(q.expect(), right[i], got), right: right[i], got: got}
	}
	return checked, nil
}

// answerRows is how many rows of each of the two results describe prints, of a
// query whose rows differ.
const answerRows = 50

// describe says what became of the query, and writes it as in the list.
func (l listed) describe() string {
	about := l.verdict.Problem
	if l.verdict.Class == QuernStops {
		about = l.said
	}
	name := ""
	if l.q.Name != "" {
		name = " (" + l.q.Name + ")"
	}
	q := *l.q
	q.Input = q.Input.Clone()
	_ = q.Input.Compact()
	text, _ := json.Marshal(q)
	described := fmt.Sprintf("query %d%s: %s: %s\n  %s\n", l.at, name, l.verdict.Class.name(true), about, text)
	if sql := l.q.carried; sql != "" && sql != l.q.SQL {
		described += "  DuckDB was given: " + sql + "\n"
	}
	// The problem has only the rows that differ, which are easy to take for the
	// whole result.
	if l.right == nil || l.right.Err != "" || l.got.Kind != "" || l.got.Broken != "" {
		return described
	}
	columns := make([]string, len(l.right.Columns))
	for i, col := range l.right.Columns {
		columns[i] = col.Name
	}
	rows := make([][]string, len(l.right.Rows))
	for i, row := range l.right.Rows {
		rows[i] = compare.Cells(row, l.right.Columns)
	}
	return described + answer("DuckDB", columns, rows) + answer("quern", l.got.Columns, l.got.Rows)
}

// answer writes the result of one of the two in the form of compare.TableText: a
// line for the columns, and one for each row, up to answerRows of them.
func answer(who string, columns []string, rows [][]string) string {
	noun := "rows"
	if len(rows) == 1 {
		noun = "row"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "  %s answers %d %s:\n", who, len(rows), noun)
	for line := range strings.Lines(compare.TableText(columns, rows[:min(len(rows), answerRows)])) {
		b.WriteString("    " + line)
	}
	if more := len(rows) - answerRows; more > 0 {
		fmt.Fprintf(&b, "    and %d more\n", more)
	}
	return b.String()
}
