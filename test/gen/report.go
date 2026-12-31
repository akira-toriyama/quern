package gen

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/akira-toriyama/quern/test/oracle"
)

// Plan says which cases Run makes and what it does with those that fail.
type Plan struct {
	Seed uint64
	// From is the number of the first case, and Count how many there are.
	From, Count int
	// Shrink is how many failures Run makes smaller and prints. It counts all.
	Shrink int
	// Stops is how many cases that stop in quern alone Run prints, first one of
	// each form. It counts all.
	Stops int
	// Zone is the time zone in which DuckDB runs the queries, or "" for
	// oracle.Zone. The engine has to run quern in the same one.
	Zone string
	// Rules says that Run prints each case at which only one of the two stopped to
	// convert and that listedStop counts as a listed difference, and each that
	// DuckDB refused as listedRefusal lets it, with the rule that counted it, and
	// counts these cases by the rule.
	Rules bool
}

// Report is what Run counted.
type Report struct {
	Classes [classes]int
	// Empty counts the right results without a row. If there are many, the
	// comparisons say little.
	Empty int
	// Kinds counts the errors of quern by their kind, and Problems the cases that
	// failed, and the queries of a list that are CutTies, by what is wrong. Stops
	// counts the cases at which only one of the two stopped to convert and that did
	// not fail: by the listed difference, or by the form of the conversion where
	// quern alone stopped. It counts by the listed difference too the cases that
	// DuckDB refused as one lets it.
	Kinds, Problems, Stops map[string]int
	// Planted counts the cases with a conversion that fails where neither of the
	// two has to compute it, by its form and by which of the two stopped.
	Planted map[string]int
	// Rules counts the cases of Ruled by the listed difference and the rule of
	// listedStop or of listedRefusal that counted it.
	Rules map[string]int
	// Partitions is how many cases Partition ran on, Warnings how many warnings
	// Dropped checked, and Unnests how many Unnested checked.
	Partitions, Warnings, Unnests int
	// WrongPartitions, WrongWarnings and WrongUnnests are how many of them had a
	// problem.
	WrongPartitions, WrongWarnings, WrongUnnests int
	// Failures describe the first cases that failed, and the first queries of a
	// list that are CutTies, in the order of their numbers, and Stopped the first
	// that stop in quern alone. Ruled describes, if Plan.Rules is set, every case
	// at which only one of the two stopped to convert and that a listed difference
	// lets stop, and every case that DuckDB refused as one lets it.
	Failures, Stopped, Ruled []string

	// list says that the queries came from a list, which has no Partition and no
	// Dropped.
	list bool
}

func newReport() *Report {
	return &Report{Kinds: map[string]int{}, Problems: map[string]int{}, Stops: map[string]int{}, Planted: map[string]int{}, Rules: map[string]int{}}
}

// Failed reports that a case showed a mistake in quern or in this package.
func (r *Report) Failed() bool {
	return r.Classes[ToFix]+r.Classes[Mistake]+r.Classes[Unsupported]+r.WrongPartitions+r.WrongWarnings+r.WrongUnnests > 0
}

// Write writes the counts and the failures.
func (r *Report) Write(w io.Writer) {
	for class, n := range r.Classes {
		// Only a query of a list can be CutTies.
		if Class(class) == CutTies && !r.list {
			continue
		}
		fmt.Fprintf(w, "%-24s %7d\n", Class(class).name(r.list), n)
	}
	fmt.Fprintf(w, "%-24s %7d\n", "results without a row", r.Empty)
	if !r.list {
		fmt.Fprintf(w, "%-24s %7d, %d wrong\n", "WHERE in three parts", r.Partitions, r.WrongPartitions)
		fmt.Fprintf(w, "%-24s %7d, %d wrong\n", "warnings about NULL", r.Warnings, r.WrongWarnings)
		fmt.Fprintf(w, "%-24s %7d, %d wrong\n", "warnings about unnest", r.Unnests, r.WrongUnnests)
	}
	for _, kind := range slices.Sorted(maps.Keys(r.Kinds)) {
		fmt.Fprintf(w, "quern's error %-22s %7d\n", kind, r.Kinds[kind])
	}
	for _, form := range slices.Sorted(maps.Keys(r.Stops)) {
		fmt.Fprintf(w, "%7d x %s\n", r.Stops[form], form)
	}
	for _, rule := range slices.Sorted(maps.Keys(r.Rules)) {
		fmt.Fprintf(w, "%7d x %s\n", r.Rules[rule], rule)
	}
	for _, form := range slices.Sorted(maps.Keys(r.Planted)) {
		fmt.Fprintf(w, "%7d x a conversion in %s\n", r.Planted[form], form)
	}
	for _, problem := range slices.SortedFunc(maps.Keys(r.Problems), func(a, b string) int { return cmp.Or(r.Problems[b]-r.Problems[a], strings.Compare(a, b)) }) {
		fmt.Fprintf(w, "%7d x %s\n", r.Problems[problem], problem)
	}
	for _, text := range slices.Concat(r.Failures, r.Stopped, r.Ruled) {
		fmt.Fprintf(w, "\n%s\n", text)
	}
}

// failure is a case that failed.
type failure struct {
	c       *Case
	verdict Verdict
	// problem is what Partition or Dropped said, or "".
	problem string
}

// Run makes the cases of the plan and checks them all.
func Run(ctx context.Context, db *oracle.DuckDB, engine Engine, plan Plan) (*Report, error) {
	report := newReport()
	var failures, stopped, ruled []failure
	var mu sync.Mutex
	err := inParts(ctx, plan.From, plan.From+plan.Count, func(ctx context.Context, start, end int) error {
		var cases []*Case
		for i := start; i < end; i++ {
			c := New(plan.Seed, i)
			c.zone = plan.Zone
			cases = append(cases, c)
		}
		part, bad, stops, allowed, err := check(ctx, db, engine, cases)
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		report.add(part)
		failures = append(failures, bad...)
		stopped = append(stopped, stops...)
		if plan.Rules {
			ruled = append(ruled, allowed...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	byNumber := func(a, b failure) int { return a.c.Index - b.c.Index }
	slices.SortFunc(failures, byNumber)
	for _, f := range firstOfEach(failures, plan.Shrink, failure.key) {
		text, err := f.describe(ctx, db, engine)
		if err != nil {
			return nil, err
		}
		report.Failures = append(report.Failures, text)
	}
	slices.SortFunc(stopped, byNumber)
	for _, f := range firstOfEach(stopped, plan.Stops, func(f failure) string { return f.c.Failing() }) {
		report.Stopped = append(report.Stopped, f.describeStop(engine))
	}
	slices.SortFunc(ruled, byNumber)
	for _, f := range ruled {
		report.Rules["listed as "+f.verdict.Stop+" by "+f.verdict.Rule]++
		report.Ruled = append(report.Ruled, f.describeRule())
	}
	return report, nil
}

// inParts calls do for each part of the numbers from first up to end, of up to
// perProcess numbers, in a few workers at a time. Each part is a process of
// DuckDB, with one thread. inParts returns the first error, and starts no part
// after it.
func inParts(ctx context.Context, first, end int, do func(ctx context.Context, start, end int) error) error {
	const perProcess = 1000
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var failed error
	var once sync.Once
	starts := make(chan int)
	var workers sync.WaitGroup
	for range min(4, max(1, runtime.NumCPU()/2)) {
		workers.Go(func() {
			for start := range starts {
				if err := do(ctx, start, min(start+perProcess, end)); err != nil {
					once.Do(func() { failed = err })
					cancel()
				}
			}
		})
	}
	for start := first; start < end && ctx.Err() == nil; start += perProcess {
		starts <- start
	}
	close(starts)
	workers.Wait()
	if failed != nil {
		return failed
	}
	return ctx.Err()
}

// count adds a verdict to the class, to the results without a row and to the
// kinds of quern's errors.
func (r *Report) count(v Verdict) {
	r.Classes[v.Class]++
	if v.Empty {
		r.Empty++
	}
	if v.Kind != "" {
		r.Kinds[v.Kind]++
	}
}

func (r *Report) add(other *Report) {
	for i, n := range other.Classes {
		r.Classes[i] += n
	}
	for kind, n := range other.Kinds {
		r.Kinds[kind] += n
	}
	for problem, n := range other.Problems {
		r.Problems[problem] += n
	}
	for form, n := range other.Stops {
		r.Stops[form] += n
	}
	for form, n := range other.Planted {
		r.Planted[form] += n
	}
	r.Empty += other.Empty
	r.Partitions += other.Partitions
	r.Warnings += other.Warnings
	r.Unnests += other.Unnests
	r.WrongPartitions += other.WrongPartitions
	r.WrongWarnings += other.WrongWarnings
	r.WrongUnnests += other.WrongUnnests
}

// check returns what it counted, the cases that failed, those that stop in quern
// alone, and those at which only one of the two stops to convert, or which
// DuckDB refuses, where a listed difference lets it.
func check(ctx context.Context, db *oracle.DuckDB, engine Engine, cases []*Case) (_ *Report, failures, stopped, ruled []failure, _ error) {
	verdicts, err := Check(ctx, db, engine, cases)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	report := newReport()
	for i, c := range cases {
		v := verdicts[i]
		report.count(v)
		if v.Planted != "" {
			report.Planted[v.Planted]++
		}
		if v.Class == ToFix || v.Class == Mistake || v.Class == Unsupported {
			failures = append(failures, failure{c: c, verdict: v})
			problem := v.Class.String() + ": " + v.summary()
			if len(c.query.from) > 0 {
				// A table of FROM after the input can leave rows out.
				problem += " (with unnest in FROM)"
			}
			if c.query.source != nil {
				problem += " (with a query in FROM)"
			}
			report.Problems[problem]++
			continue
		}
		if v.Class == QuernStops {
			report.Stops[v.Class.String()+": "+c.Failing()]++
			stopped = append(stopped, failure{c: c, verdict: v})
			continue
		}
		if v.Stop != "" {
			report.Stops["listed as "+v.Stop]++
			ruled = append(ruled, failure{c: c, verdict: v})
			// The checks below need quern alone, and are all that checks a query
			// that DuckDB refuses. Where one of the two stopped to convert, a
			// part of the query may stop quern.
			if !v.Refused {
				continue
			}
		}
		problem, ran := Partition(engine, c)
		if ran {
			report.Partitions++
		}
		if problem != "" {
			report.WrongPartitions++
			failures = append(failures, failure{c: c, problem: problem})
		}
		problem, warnings := Dropped(engine, c)
		report.Warnings += warnings
		if problem != "" {
			report.WrongWarnings++
			failures = append(failures, failure{c: c, problem: problem})
		}
		problem, warnings = Unnested(engine, c)
		report.Unnests += warnings
		if problem != "" {
			report.WrongUnnests++
			failures = append(failures, failure{c: c, problem: problem})
		}
	}
	return report, failures, stopped, ruled, nil
}

// firstOfEach returns up to n of the items, first one of each key, and then the
// rest, each in the order they are given.
func firstOfEach[T any](items []T, n int, key func(T) string) []T {
	var first, again []T
	seen := map[string]bool{}
	for _, item := range items {
		if k := key(item); !seen[k] {
			seen[k] = true
			first = append(first, item)
			continue
		}
		again = append(again, item)
	}
	all := append(first, again...)
	return all[:min(max(n, 0), len(all))]
}

// key is the kind of problem of a failure.
func (f failure) key() string {
	about, _, _ := strings.Cut(f.problem, "\n")
	return about + f.verdict.summary() + f.verdict.Kind
}

// describeStop says where quern alone stopped and how to repeat it.
func (f failure) describeStop(engine Engine) string {
	c := f.c
	got, _ := engine(strings.NewReader(c.Input()), c.SQL())
	said, _, _ := strings.Cut(got.Stderr, "\n")
	return fmt.Sprintf("case %d of seed %d: %s at %s: %s\n  sql    %s\n  input  %s\n", c.Index, c.Seed, f.verdict.Class, c.Failing(), said, c.SQL(), c.Input())
}

// describeRule says which of the two alone stopped to convert, or that DuckDB
// refused the query, the listed difference that lets it and the rule of
// listedStop or of listedRefusal that found that, and how to repeat it. quern
// has the kind of its error if it stopped.
func (f failure) describeRule() string {
	c, v := f.c, f.verdict
	did := "DuckDB alone stops: " + c.Failing()
	switch {
	case v.Refused && v.Kind != "":
		did = "DuckDB refuses the query, and quern stops: " + c.Failing()
	case v.Refused:
		did = "DuckDB refuses the query"
	case v.Kind != "":
		did = "quern alone stops: " + c.Failing()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "case %d of seed %d: listed as %s by %s, %s\n  sql    %s\n", c.Index, c.Seed, v.Stop, v.Rule, did, c.SQL())
	if sql := c.DuckDB(); sql != c.SQL() {
		fmt.Fprintf(&b, "  duckdb %s\n", sql)
	}
	fmt.Fprintf(&b, "  input  %s\n", c.Input())
	return b.String()
}

// describe makes the case smaller and says how to repeat it.
func (f failure) describe(ctx context.Context, db *oracle.DuckDB, engine Engine) (string, error) {
	c, verdict := f.c, f.verdict
	var b strings.Builder
	if f.problem != "" {
		small, err := shrink(c, func(cases []*Case) (int, error) {
			return slices.IndexFunc(cases, func(c *Case) bool {
				partition, _ := Partition(engine, c)
				dropped, _ := Dropped(engine, c)
				unnested, _ := Unnested(engine, c)
				return partition != "" || dropped != "" || unnested != ""
			}), nil
		})
		if err != nil {
			return "", err
		}
		partition, _ := Partition(engine, small)
		dropped, _ := Dropped(engine, small)
		unnested, _ := Unnested(engine, small)
		fmt.Fprintf(&b, "case %d of seed %d: %s%s%s\n  input  %s\n", c.Index, c.Seed, partition, dropped, unnested, small.Input())
		return b.String(), nil
	}
	small, verdict, err := Shrink(ctx, db, engine, c, verdict)
	if err != nil {
		return "", err
	}
	exported, err := Export(ctx, db, small)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&b, "case %d of seed %d: %s: %s\n  %s\n", c.Index, c.Seed, verdict.Class, verdict.Problem, exported)
	if sql := small.DuckDB(); sql != small.SQL() {
		fmt.Fprintf(&b, "  DuckDB was given: %s\n", sql)
	}
	return b.String(), nil
}
