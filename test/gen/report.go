package gen

import (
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
}

// Report is what Run counted.
type Report struct {
	Classes [classes]int
	// Empty counts the right results without a row. If there are many, the
	// comparisons say little.
	Empty int
	// Kinds counts the errors of quern by their kind, and Problems the cases that
	// failed by what is wrong. Stops counts the cases at which only one of the two
	// stopped to convert and that did not fail: by the listed difference, or by the
	// form of the conversion where quern alone stopped.
	Kinds, Problems, Stops map[string]int
	// Partitions is how many cases Partition ran on, and Warnings how many warnings
	// Dropped checked.
	Partitions, Warnings int
	// WrongPartitions and WrongWarnings are how many of them had a problem.
	WrongPartitions, WrongWarnings int
	// Failures describe the first cases that failed, in the order of their numbers.
	Failures []string
}

// Failed reports that a case showed a mistake in quern or in this package.
func (r *Report) Failed() bool {
	return r.Classes[ToFix]+r.Classes[Mistake]+r.Classes[Unsupported]+r.WrongPartitions+r.WrongWarnings > 0
}

// Write writes the counts and the failures.
func (r *Report) Write(w io.Writer) {
	for class, n := range r.Classes {
		fmt.Fprintf(w, "%-24s %7d\n", Class(class), n)
	}
	fmt.Fprintf(w, "%-24s %7d\n", "results without a row", r.Empty)
	fmt.Fprintf(w, "%-24s %7d, %d wrong\n", "WHERE in three parts", r.Partitions, r.WrongPartitions)
	fmt.Fprintf(w, "%-24s %7d, %d wrong\n", "warnings about NULL", r.Warnings, r.WrongWarnings)
	for _, kind := range slices.Sorted(maps.Keys(r.Kinds)) {
		fmt.Fprintf(w, "quern's error %-22s %7d\n", kind, r.Kinds[kind])
	}
	for _, form := range slices.Sorted(maps.Keys(r.Stops)) {
		fmt.Fprintf(w, "%7d x %s\n", r.Stops[form], form)
	}
	for _, problem := range slices.SortedFunc(maps.Keys(r.Problems), func(a, b string) int { return r.Problems[b] - r.Problems[a] }) {
		fmt.Fprintf(w, "%7d x %s\n", r.Problems[problem], problem)
	}
	for _, failure := range r.Failures {
		fmt.Fprintf(w, "\n%s\n", failure)
	}
}

// failure is a case that failed.
type failure struct {
	c       *Case
	verdict Verdict
	// problem is what Partition or Dropped said, or "".
	problem string
}

// Run makes the cases of the plan and checks them all. Each of its workers has a
// DuckDB of its own, with one thread.
func Run(ctx context.Context, db *oracle.DuckDB, engine Engine, plan Plan) (*Report, error) {
	const perProcess = 1000
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	report := &Report{Kinds: map[string]int{}, Problems: map[string]int{}, Stops: map[string]int{}}
	var failures []failure
	var failed error
	var mu sync.Mutex
	starts := make(chan int)
	var workers sync.WaitGroup
	for range min(4, max(1, runtime.NumCPU()/2)) {
		workers.Go(func() {
			for start := range starts {
				var cases []*Case
				for i := start; i < min(start+perProcess, plan.From+plan.Count); i++ {
					cases = append(cases, New(plan.Seed, i))
				}
				part, bad, err := check(ctx, db, engine, cases)
				mu.Lock()
				if err != nil {
					if failed == nil {
						failed = err
					}
					cancel()
				} else {
					report.add(part)
					failures = append(failures, bad...)
				}
				mu.Unlock()
			}
		})
	}
	for start := plan.From; start < plan.From+plan.Count && ctx.Err() == nil; start += perProcess {
		starts <- start
	}
	close(starts)
	workers.Wait()
	if failed != nil {
		return nil, failed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	slices.SortFunc(failures, func(a, b failure) int { return a.c.Index - b.c.Index })
	for _, f := range pickFailures(failures, plan.Shrink) {
		text, err := f.describe(ctx, db, engine)
		if err != nil {
			return nil, err
		}
		report.Failures = append(report.Failures, text)
	}
	return report, nil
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
	r.Empty += other.Empty
	r.Partitions += other.Partitions
	r.Warnings += other.Warnings
	r.WrongPartitions += other.WrongPartitions
	r.WrongWarnings += other.WrongWarnings
}

func check(ctx context.Context, db *oracle.DuckDB, engine Engine, cases []*Case) (*Report, []failure, error) {
	verdicts, err := Check(ctx, db, engine, cases)
	if err != nil {
		return nil, nil, err
	}
	report := &Report{Kinds: map[string]int{}, Problems: map[string]int{}, Stops: map[string]int{}}
	var failures []failure
	for i, c := range cases {
		v := verdicts[i]
		report.Classes[v.Class]++
		if v.Empty {
			report.Empty++
		}
		if v.Kind != "" {
			report.Kinds[v.Kind]++
		}
		if v.Class == ToFix || v.Class == Mistake || v.Class == Unsupported {
			failures = append(failures, failure{c: c, verdict: v})
			report.Problems[v.Class.String()+": "+v.summary()]++
			continue
		}
		if v.Class == QuernStops {
			report.Stops[v.Class.String()+": "+c.Failing()]++
			continue
		}
		if v.Stop != "" {
			report.Stops["listed as "+v.Stop]++
			continue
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
	}
	return report, failures, nil
}

// pickFailures returns up to n of them, first one of each kind of problem.
func pickFailures(failures []failure, n int) []failure {
	var first, again []failure
	seen := map[string]bool{}
	for _, f := range failures {
		about, _, _ := strings.Cut(f.problem, "\n")
		key := about + f.verdict.summary() + f.verdict.Kind
		if seen[key] {
			again = append(again, f)
			continue
		}
		seen[key] = true
		first = append(first, f)
	}
	all := append(first, again...)
	return all[:min(n, len(all))]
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
				return partition != "" || dropped != ""
			}), nil
		})
		if err != nil {
			return "", err
		}
		partition, _ := Partition(engine, small)
		dropped, _ := Dropped(engine, small)
		fmt.Fprintf(&b, "case %d of seed %d: %s%s\n  input  %s\n", c.Index, c.Seed, partition, dropped, small.Input())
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
