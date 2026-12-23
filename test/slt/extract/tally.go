package main

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/akira-toriyama/quern/test/slt"
)

// tally counts what happens to the queries.
type tally struct {
	mu sync.Mutex
	// counts are totals. left are the queries that were left out, by reason, and
	// detail divides a count or a reason further.
	counts, left map[string]int
	detail       map[string]map[string]int
	stages       [6]stageCount
}

type stageCount struct{ all, gaps, fails, ordered int }

func newTally() *tally {
	return &tally{counts: map[string]int{}, left: map[string]int{}, detail: map[string]map[string]int{}}
}

func (t *tally) count(what string, n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.counts[what] += n
}

// because adds one to a detail of what.
func (t *tally) because(what, why string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.detail[what] == nil {
		t.detail[what] = map[string]int{}
	}
	t.detail[what][why]++
}

// leave counts a query that is left out. why may be "".
func (t *tally) leave(reason, why string) {
	t.mu.Lock()
	t.left[reason]++
	t.mu.Unlock()
	if why != "" {
		t.because(reason, why)
	}
}

func (t *tally) keep(c slt.Case) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range []*stageCount{&t.stages[0], &t.stages[c.Stage]} {
		s.all++
		if len(c.Gaps) > 0 {
			s.gaps++
		}
		if c.Fails {
			s.fails++
		}
		if c.Ordered {
			s.ordered++
		}
	}
}

func (t *tally) print(w io.Writer) {
	for _, what := range slices.Sorted(maps.Keys(t.counts)) {
		fmt.Fprintf(w, "%6d %s\n", t.counts[what], what)
		t.details(w, what)
	}
	total := 0
	for _, n := range t.left {
		total += n
	}
	fmt.Fprintf(w, "\n%6d queries left out:\n", total)
	for _, reason := range byCount(t.left) {
		fmt.Fprintf(w, "%6d %s\n", t.left[reason], reason)
		t.details(w, reason)
	}
	fmt.Fprintf(w, "\n%6d queries selected:\n", t.stages[0].all)
	fmt.Fprintf(w, "%-8s%8s%12s%12s%12s\n", "stage", "all", "with gaps", "fail", "in order")
	for stage, s := range t.stages {
		if stage > 0 {
			fmt.Fprintf(w, "%-8d%8d%12d%12d%12d\n", stage, s.all, s.gaps, s.fails, s.ordered)
		}
	}
}

// details prints the most common details of what, and how many others there are.
func (t *tally) details(w io.Writer, what string) {
	const most = 25
	all := byCount(t.detail[what])
	for _, why := range all[:min(most, len(all))] {
		fmt.Fprintf(w, "       %6d %s\n", t.detail[what][why], why)
	}
	rest := 0
	for _, why := range all[min(most, len(all)):] {
		rest += t.detail[what][why]
	}
	if rest > 0 {
		fmt.Fprintf(w, "       %6d %d others\n", rest, len(all)-most)
	}
}

func byCount(m map[string]int) []string {
	return slices.SortedFunc(maps.Keys(m), func(a, b string) int { return cmp.Or(m[b]-m[a], strings.Compare(a, b)) })
}
