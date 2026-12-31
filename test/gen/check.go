package gen

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/test/compare"
	"github.com/akira-toriyama/quern/test/oracle"
)

// Engine runs a query as quern does. It is compare.QuernWarnings, or something
// else in a test of this package.
type Engine func(input io.Reader, sql string) (*compare.Output, []quern.Warning)

// Class is what became of a case.
type Class int

// The classes. Every case is in one of them.
const (
	// Same: quern gave the result of DuckDB, or both refused the query and quern
	// gave the right kind of error.
	Same Class = iota
	// Listed: quern did what docs/duckdb-differences.md says, where DuckDB does
	// something else with the same SQL. Where DuckDB refuses that SQL and no
	// other has the result of quern (listedRefusal), nothing says that the rows
	// of quern are right: the case counts that the form was made and that quern
	// ran it, and the cases of testdata/parity compare the rows.
	Listed
	// Unsupported: quern stopped with unsupported-syntax. The generator makes the
	// SQL of the stages that quern has, so either a rule has the wrong stage or
	// quern refuses what it should read. The run fails with it.
	Unsupported
	// ToFix: quern did anything else.
	ToFix
	// Mistake: this package made SQL that DuckDB refuses where no listed
	// difference lets it, or expected an error that DuckDB does not give. It says
	// nothing about quern.
	Mistake
	// QuernStops: the query has a conversion that fails, DuckDB answers, quern stops
	// at the conversion, and docs/duckdb-differences.md does not list the form
	// (listedStop). quern gave no wrong answer: it does not follow every step of
	// DuckDB's optimizer, which takes out a part that cannot change the result. The
	// number shows how often such a form comes up, and a case of it is not a failure.
	// The other way round is ToFix: an answer of quern where DuckDB stops has nothing
	// to be compared with, and a quern that left a conversion out would give one.
	QuernStops
	// CutTies: a query of a list whose LIMIT cuts the rows with the same keys of
	// ORDER BY at the end of the result, or whose OFFSET cuts them at the start,
	// and whose rows differ from DuckDB's only among those. DuckDB keeps any of
	// them, so quern may keep others, which is no failure. Such rows may differ in a
	// column that is no key, so a row of quern may also be wrong there, and the
	// report prints the first of these queries with the failures. A case of New has
	// none: its last key differs in every row.
	CutTies
	classes
)

func (c Class) String() string {
	return [...]string{
		"same", "listed difference", "unsupported-syntax", "to fix", "mistake of the generator", "stops in quern alone",
		"cut among the same keys",
	}[c]
}

// name is the name of the class in a report: of a list if list is set, and else
// of the cases that New made.
func (c Class) name(list bool) string {
	if list && c == Mistake {
		return "mistake of the list"
	}
	return c.String()
}

// Verdict is the class of a case. Problem says what is wrong in a case that
// fails the run: one that is ToFix, Unsupported or a Mistake.
type Verdict struct {
	Class   Class
	Problem string
	// Kind is the kind of quern's error, or "".
	Kind string
	// Empty says that the right result has no row.
	Empty bool
	// Stop is the listed difference by which only one of the two stopped at a
	// conversion that fails, or by which DuckDB refused the query, or "", and Rule
	// is the rule of listedStop or of listedRefusal that found it in a case of
	// New, or "".
	Stop, Rule string
	// Refused says that DuckDB refused the query, as Stop lets it, and gave no
	// answer to compare with.
	Refused bool
	// Planted is the form of a conversion that fails where neither has to compute
	// it (Case.planted), and which of the two stopped, or "".
	Planted string
}

var names = regexp.MustCompile(`"[^"]*"|'[^']*'|\d+`)

// summary is the first line of the problem without names and values, which is the
// same for two cases with the same cause more often than not.
func (v Verdict) summary() string {
	first, _, _ := strings.Cut(v.Problem, "\n")
	return names.ReplaceAllString(first, "…")
}

// Check runs the cases on DuckDB and on quern.
func Check(ctx context.Context, db *oracle.DuckDB, engine Engine, cases []*Case) ([]Verdict, error) {
	queries := make([]oracle.Query, len(cases))
	for i, c := range cases {
		queries[i] = oracle.Query{JSON: c.Input(), SQL: c.DuckDB(), Zone: c.zone}
	}
	right, err := db.RunAll(ctx, queries)
	if err != nil {
		return nil, err
	}
	verdicts := make([]Verdict, len(cases))
	for i, c := range cases {
		got, _ := engine(strings.NewReader(queries[i].JSON), c.SQL())
		verdicts[i] = judge(c.expect(), right[i], got)
	}
	return verdicts, nil
}

// expectation is what judge knows of a query besides the two results: what New
// put into a case, or what a list says of a query.
type expectation struct {
	// err is the kind of the error that quern has to stop with, or "", and stops
	// is the difference that lets DuckDB run the query then, or "".
	err, stops string
	// converts says that a conversion in the query may fail, which may stop
	// either of the two.
	converts bool
	// listedStop returns the difference by which only one of the two stops at a
	// conversion that fails, only quern if quern is set and else only DuckDB, and
	// the rule that found it.
	listedStop func(quern bool) (diff, rule string)
	// differs says that a listed difference applies.
	differs bool
	// ordered says that the query settles the order of the rows.
	ordered bool
	// sorted is the query of a list that DuckDB runs, if it has an ORDER BY that
	// sortedBy reads: rows with the same keys may then be in any order, and LIMIT
	// and OFFSET may keep any of them. It is nil for a case of New, whose last key
	// differs in every row.
	sorted *ast.Query
	// planted is the form of the one conversion that fails in the query, where
	// neither of the two has to compute it, or "". quern then fails if it stops
	// there and DuckDB does not, and the other way round too, whatever
	// listedStop says.
	planted string
	// inside is the form of the one conversion that fails, if it is a form of a
	// query in a query, or "". It names the problem.
	inside string
	// refused is the listed difference by which DuckDB refuses the query that
	// quern runs, or nil.
	refused *refusal
}

func (c *Case) expect() expectation {
	return expectation{
		err: c.Error, stops: c.stops, converts: c.Failing() != "", listedStop: c.listedStop,
		differs: len(c.Differences()) > 0, ordered: c.Ordered(), planted: c.planted(), inside: c.inside(),
		refused: c.listedRefusal(),
	}
}

// judge compares what quern did with right, the result of DuckDB for the query in
// the form for DuckDB.
func judge(e expectation, right *oracle.Result, got *compare.Output) Verdict {
	v := Verdict{Class: ToFix, Kind: got.Kind, Empty: right.Err == "" && len(right.Rows) == 0}
	// A conversion that fails may stop either of the two, and no other error may.
	open := e.err == "" && e.converts && got.Broken == ""
	converts := strings.HasPrefix(right.Err, "Conversion Error")
	unsupported := "quern does not support the query\n" + got.Stderr
	quernConverts := got.Kind == string(diag.Conversion)
	if open && e.planted != "" {
		v.Planted = e.planted + ": " + [2][2]string{{"neither stops", "quern alone stops"}, {"DuckDB alone stops", "both stop"}}[b2i(converts)][b2i(quernConverts)]
	}
	switch {
	case open && converts && got.Kind == string(diag.UnsupportedSyntax):
		v.Class, v.Problem = Unsupported, unsupported
	case open && converts && quernConverts:
		v.Class = Same
	case open && converts && got.Kind == "" && e.planted != "":
		v.Problem = "quern runs the query, and DuckDB stops to convert in " + e.planted + ", where neither has to\n" + right.Err
	case open && converts && got.Kind == "":
		if v.Stop, v.Rule = e.listedStop(false); v.Stop != "" {
			v.Class = Listed
		} else if e.inside != "" {
			v.Problem = "quern runs the query, and DuckDB stops to convert in " + e.inside + "\n" + right.Err
		} else {
			v.Problem = "quern runs the query, and DuckDB stops to convert\n" + right.Err
		}
	case open && right.Err == "" && quernConverts && e.planted != "":
		v.Problem = "quern stops to convert in " + e.planted + ", where neither has to, and DuckDB runs the query\n" + got.Stderr
	case open && right.Err == "" && quernConverts:
		v.Class = QuernStops
		if v.Stop, v.Rule = e.listedStop(true); v.Stop != "" {
			v.Class = Listed
		}
	case e.err == "" && e.refused != nil && strings.Contains(right.Err, e.refused.says):
		// DuckDB has no answer, so nothing says that the rows of quern are right.
		// quern has to run the query, or to stop at a conversion that fails.
		switch {
		case got.Broken != "":
			v.Problem = "quern broke the contract of its output\n" + got.Broken
		case got.Kind == string(diag.UnsupportedSyntax):
			v.Class, v.Problem = Unsupported, unsupported
		case got.Kind == "" || e.converts && quernConverts:
			v.Class, v.Stop, v.Rule, v.Refused = Listed, e.refused.diff, e.refused.rule, true
		default:
			v.Problem = "quern " + got.Did() + ", and has to run the query, which DuckDB refuses (" + e.refused.diff + ")\n" + got.Stderr
		}
	case right.Err != "" && e.err == "":
		v.Class, v.Problem = Mistake, "DuckDB refuses the query: "+right.Err
	case right.Err == "" && e.err != "" && e.stops == "":
		v.Class, v.Problem = Mistake, "DuckDB runs the query, which expects the error "+e.err
	case got.Broken != "":
		v.Problem = "quern broke the contract of its output\n" + got.Broken
	case got.Kind == string(diag.UnsupportedSyntax):
		v.Class, v.Problem = Unsupported, unsupported
	case e.err != "" && got.Kind != e.err:
		v.Problem = "quern " + got.Did() + ", and the right answer is the error " + e.err
	case e.err != "":
		v.Class = Same
		if right.Err == "" {
			v.Class = Listed
		}
	case got.Kind != "":
		v.Problem = "quern " + got.Did() + ", and DuckDB runs the query\n" + got.Stderr
	default:
		problem := compare.Results(right, got, e.ordered && e.sorted == nil)
		cut := false
		switch {
		case !e.ordered || e.sorted == nil:
		case problem == "":
			problem = inOrder(e.sorted, right, got)
		default:
			problem, cut = paged(e.sorted, right, got, problem)
		}
		switch {
		case problem != "":
			summary, _, _ := strings.Cut(problem, ":")
			v.Problem = summary + "\n" + problem
			if cut {
				v.Class = CutTies
			}
		case e.differs:
			v.Class = Listed
		default:
			v.Class = Same
		}
	}
	return v
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Partition checks a WHERE with quern alone: the rows for which the condition is
// true, those for which it is false and those for which it is NULL are together
// the rows of the query without WHERE. It returns what is wrong, or "". ran is
// false if the case has no WHERE or if quern does not run one of the queries.
func Partition(engine Engine, c *Case) (problem string, ran bool) {
	sqls := c.partition()
	if sqls == nil {
		return "", false
	}
	var all, parts []string
	for i, sql := range sqls {
		got, _ := engine(strings.NewReader(c.Input()), sql)
		if got.Kind != "" || got.Broken != "" {
			return "", false
		}
		for _, row := range got.Rows {
			line := strings.Join(row, "\t")
			if i == 0 {
				all = append(all, line)
			} else {
				parts = append(parts, line)
			}
		}
	}
	slices.Sort(all)
	slices.Sort(parts)
	if slices.Equal(all, parts) {
		return "", true
	}
	return fmt.Sprintf("the three parts of WHERE are not the whole\n    %s\n    whole: %q\n    parts: %q", strings.Join(sqls, "\n    "), all, parts), true
}

// partition returns the query without its WHERE, and that query for the rows of
// each of the three parts. It is nil if the case has no WHERE to test, and if a
// row of the result is no row of the input: of groups or of distinct rows.
func (c *Case) partition() []string {
	where := c.query.where
	if where == nil || c.Error != "" || c.query.folds() {
		return nil
	}
	truth := scalar(kBool)
	var sqls []string
	for _, condition := range []*node{
		nil,
		where,
		op(notLevel, truth, "not {0}", []int{notLevel}, where),
		op(testLevel, truth, "{0} is null", []int{testLevel}, where),
	} {
		sqls = append(sqls, c.with(func(q *query) {
			q.where, q.order, q.settle, q.orderAll, q.orderTail, q.limit, q.offset = condition, nil, 0, false, "", "", ""
		}).SQL())
	}
	return sqls
}

// Dropped checks each warning about rows that a NULL dropped: the query with the
// condition that the warning suggests has that many more rows. It looks at one
// warning at a time and leaves every LIMIT and OFFSET out, also those of the
// queries in FROM and of WITH. A warning about the WHERE of such a query does not
// know the WHERE around it, which can drop the rows that it counts: Dropped runs
// that query alone (alone), and compares its rows. warnings is how many it
// checked, and 0 if quern does not run the query.
func Dropped(engine Engine, c *Case) (problem string, warnings int) {
	// The query of a warning keeps more rows, so a conversion that fails in the
	// select list can stop it. Of groups and of distinct rows, the result does not
	// have a row more for each row of the input.
	// An unnest in the select list makes no row, or several, of a row of the input.
	top := c.query.where != nil && !c.query.folds() && !c.query.opensItems()
	if c.Error != "" || c.Failing() != "" || !top && !slices.ContainsFunc(c.query.allInner(), func(q *query) bool { return q.where != nil }) {
		return "", 0
	}
	c = c.with(func(q *query) { *q = *q.unlimited() })
	sql := c.SQL()
	run := func(sql string) (*compare.Output, []quern.Warning) {
		return engine(strings.NewReader(c.Input()), sql)
	}
	whole, given := run(sql)
	if whole.Kind != "" || whole.Broken != "" {
		return "", 0
	}
	for _, w := range given {
		if w.Kind != diag.RowsDroppedByNull {
			continue
		}
		var inner *query
		start := 0
		if w.Span != nil {
			inner, start = c.holding(sql, w.Span.Offset)
		}
		// As for the whole query above, also of a query in FROM or of WITH.
		if inner == nil && !top || inner != nil && (inner.folds() || inner.opensItems()) {
			continue
		}
		if w.Span == nil || w.Span.Offset < 0 || w.Span.Length < 0 || w.Span.End() > len(sql) || w.Hint == "" {
			return fmt.Sprintf("a warning does not say what to change\n    %s\n    %+v", sql, w), warnings + 1
		}
		query, at, before := sql, w.Span.Offset, whole
		if inner != nil {
			var from int
			query, from = c.alone(inner)
			at += from - start
			if before, _ = run(query); before.Kind != "" || before.Broken != "" {
				return fmt.Sprintf("a query in a query with a warning does not run alone\n    %s\n    %s\n    %s%s", sql, query, before.Stderr, before.Broken), warnings + 1
			}
		}
		warnings++
		fixed := query[:at] + w.Hint + query[at+w.Span.Length:]
		after, _ := run(fixed)
		if after.Kind != "" || after.Broken != "" {
			return fmt.Sprintf("the query that a warning suggests does not run\n    %s\n    %s\n    %s%s", query, fixed, after.Stderr, after.Broken), warnings
		}
		if more := len(after.Rows) - len(before.Rows); more != w.Rows {
			return fmt.Sprintf("a warning counts %d rows, and its query has %d more\n    %s\n    %s", w.Rows, more, query, fixed), warnings
		}
	}
	return "", warnings
}

// holding returns the innermost query in FROM or of WITH whose text in sql, the
// SQL of c, holds the offset, and where that text starts; or nil.
func (c *Case) holding(sql string, offset int) (*query, int) {
	var found *query
	start, size := 0, len(sql)+1
	for _, inner := range c.query.allInner() {
		text := c.write(inner, false)
		// Two queries may have the same text.
		for at := 0; len(text) < size; at++ {
			next := strings.Index(sql[at:], text)
			if next < 0 {
				break
			}
			if at += next; offset >= at && offset < at+len(text) {
				found, start, size = inner, at, len(text)
			}
		}
	}
	return found, start
}

// alone returns the SQL of inner, a query in c, as a query of its own, and where
// the text of inner starts in it: after the queries of WITH of c that inner may
// read, those before the one that inner is or is in, or all of them.
func (c *Case) alone(inner *query) (string, int) {
	text := c.write(inner, false)
	own := *inner
	own.with = c.query.with
	for i, w := range c.query.with {
		if w.query == inner || slices.Contains(w.query.allInner(), inner) {
			own.with = c.query.with[:i]
			break
		}
	}
	sql := c.write(&own, false)
	return sql, len(sql) - len(text)
}

// unlimited is q without LIMIT and OFFSET, and so are the queries in its FROM and
// of WITH, at every depth.
func (q *query) unlimited() *query {
	r := *q
	r.limit, r.offset = "", ""
	r.with = nil
	// A query that reads a query of WITH reads the copy of it.
	copies := map[*withQuery]*withQuery{}
	for _, w := range q.with {
		u := *w
		u.query = w.query.unlimited()
		if s := u.query.source; s != nil && copies[s.with] != nil {
			s.with = copies[s.with]
		}
		copies[w] = &u
		r.with = append(r.with, &u)
	}
	if s := q.source; s != nil {
		t := *s
		if t.query != nil {
			t.query = t.query.unlimited()
		}
		if u := copies[t.with]; u != nil {
			t.with = u
		}
		r.source = &t
	}
	return &r
}

// folds reports that a row of the result is no row of the input, but a group or
// a distinct row.
func (q *query) folds() bool { return q.grouped || q.distinct }

// with returns a copy of c with another query.
func (c *Case) with(change func(*query)) *Case {
	other, q := *c, *c.query
	change(&q)
	other.query = &q
	return &other
}
