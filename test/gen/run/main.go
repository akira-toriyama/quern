// Command run makes queries with package gen and checks them on quern and on
// DuckDB, or checks the queries of a list. The package says what the numbers mean.
//
// Of a list, -classes prints a line for each query instead of the report, in the
// order of the list: its number, its name if it has one, and its class, with the
// listed difference by which only one of the two stopped to convert or by which
// DuckDB refused it, and the first line of what is wrong, or else the kind of
// quern's error:
//
//	query 0: same
//	query 1 (no time): stops in quern alone, quern's error conversion
//	query 2: listed difference D-009, quern's error conversion
//
// A line holds no time and no path, so the lines of two builds of quern differ
// only at the queries whose class changed, and diff shows them. To count the
// queries that a change moves to stops in quern alone, run the list on main and on
// the branch:
//
//	go run ./test/gen/run -queries list.json -classes > main.txt
//	go run ./test/gen/run -queries list.json -classes > branch.txt
//	diff main.txt branch.txt | grep -c '^> .*: stops in quern alone'
//
// -explain prints the same lines, and after a tab on each the condition of each
// FILTER in DuckDB's plan of the query: the Expression of EXPLAIN (FORMAT JSON), from
// the top of the plan down. DuckDB plans the SQL for DuckDB, over the input of the
// query and in the zone of -zone. Its optimizer has rewritten the condition by
// then, so the line shows, for one, whether DuckDB took a term that both sides of
// an OR have out of the OR. Of `where (a = 1 and b = 2) or (a = 1 and c = 3)` it
// prints
//
//	query 3: same	((a = 1) AND ((b = 2) OR (c = 3)))
//
// A plan without a FILTER adds nothing to the line, and a query that DuckDB
// refuses to plan adds "no plan: " and the first line of DuckDB's error.
package main

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/akira-toriyama/quern/test/compare"
	"github.com/akira-toriyama/quern/test/gen"
	"github.com/akira-toriyama/quern/test/oracle"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

// printing is the value of -print: what to print of each case instead of
// running it. -print alone is "true", and "" is -print=false.
type printing string

const (
	printNothing printing = ""
	printCases   printing = "true"
	// printSQL prints the SQL of quern alone, one line for each case.
	printSQL printing = "sql"
)

func (p *printing) String() string {
	if *p == printNothing {
		return "false"
	}
	return string(*p)
}

func (p *printing) Set(s string) error {
	switch v := printing(s); v {
	case "false":
		*p = printNothing
	case printCases, printSQL:
		*p = v
	default:
		return errors.New("-print alone prints the cases, and -print=sql the SQL alone")
	}
	return nil
}

// IsBoolFlag lets -print go without a value.
func (*printing) IsBoolFlag() bool { return true }

// listStops is how many queries of a list that stop in quern alone the program
// prints if -stops is not given: as many as the failures that it prints by itself.
// Someone wrote each query of a list to check it, and a case that stops is one of
// many like it, so of the cases it prints none by itself.
const listStops = 10

// options are what the flags ask for.
type options struct {
	plan gen.Plan
	show printing
	// list is the path of the list of queries, or "".
	list string
	// classes asks for a line for each query of the list instead of the report,
	// and explain for the same lines with the conditions of DuckDB's plans.
	classes, explain bool
}

// parse reads the flags. If they do not go together, it says why and returns
// false.
func parse(args []string, stderr io.Writer) (options, bool) {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	o := options{show: printNothing}
	flags.Uint64Var(&o.plan.Seed, "seed", 1, "the seed of the cases")
	flags.IntVar(&o.plan.From, "from", 0, "the number of the first case")
	flags.IntVar(&o.plan.Count, "n", 5000, "how many cases to make")
	flags.IntVar(&o.plan.Shrink, "shrink", 10, "how many failures to make smaller and print (of a list: to print, with those cut among the same keys)")
	flags.IntVar(&o.plan.Stops, "stops", 0, fmt.Sprintf("how many cases that stop in quern alone to print (of a list: %d if it is not given)", listStops))
	flags.StringVar(&o.plan.Zone, "zone", oracle.Zone, "the time zone of the cases or of the queries of a list, such as UTC or America/New_York")
	flags.Var(&o.show, "print", "print the cases and run nothing; -print=sql prints the SQL of each case on a line of its own")
	flags.StringVar(&o.list, "queries", "", "check the queries of this list instead of making cases")
	flags.BoolVar(&o.classes, "classes", false, "of a list: print a line for each query with its class instead of the report, so that diff compares the lines of two builds")
	flags.BoolVar(&o.explain, "explain", false, "of a list: print the lines of -classes, each with the condition of each FILTER in DuckDB's plan of the query after a tab")
	flags.BoolVar(&o.plan.Rules, "rules", false, "print each case at which only DuckDB or only quern stops to convert and that a listed difference lets stop, and each that DuckDB refuses as one lets it, with the rule that counted it (a name in the comment of listedStop or of listedRefusal in test/gen/case.go), and count them by the rule")
	if err := flags.Parse(args); err != nil {
		return o, false
	}
	// A flag after a word is not read, so the word is no value of -print.
	if flags.NArg() > 0 {
		hint := ""
		if flags.Arg(0) == string(printSQL) {
			hint = ": to print the SQL alone, give -print=sql"
		}
		fmt.Fprintf(stderr, "run: %q is no flag%s\n", flags.Arg(0), hint)
		return o, false
	}

	lines := o.classes || o.explain
	if lines && o.list == "" {
		fmt.Fprintln(stderr, "run: -classes and -explain print a line for each query of a list, so they go with -queries")
		return o, false
	}
	if o.list != "" {
		var made, reported []string
		stops := false
		flags.Visit(func(f *flag.Flag) {
			switch {
			case slices.Contains([]string{"seed", "from", "n", "print", "rules"}, f.Name):
				made = append(made, "-"+f.Name)
			case lines && (f.Name == "shrink" || f.Name == "stops"):
				reported = append(reported, "-"+f.Name)
			}
			stops = stops || f.Name == "stops"
		})
		if len(made) > 0 {
			fmt.Fprintf(stderr, "run: -queries checks a list and makes no cases, so %v has nothing to do\n", made)
			return o, false
		}
		if len(reported) > 0 {
			fmt.Fprintf(stderr, "run: -classes and -explain print a line for each query and no report, so %v has nothing to do\n", reported)
			return o, false
		}
		if !stops {
			o.plan.Stops = listStops
		}
	}
	return o, true
}

func run(args []string, stdout, stderr io.Writer) int {
	o, ok := parse(args, stderr)
	if !ok {
		return 2
	}
	plan, list := o.plan, o.list
	if o.show != printNothing {
		printPlan(stdout, plan, o.show)
		return 0
	}

	// TZ does not change the zone: DuckDB and quern are both given this one.
	engine, err := compare.QuernIn(plan.Zone)
	if err != nil {
		fmt.Fprintf(stderr, "run: no time zone %q: %v\n", plan.Zone, err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	start := time.Now()
	var queries []*gen.Query
	if list != "" {
		if queries, err = gen.ReadQueries(list); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	db, err := oracle.Find(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if o.classes || o.explain {
		failed, err := writeLines(ctx, db, engine, queries, plan.Zone, o.explain, stdout)
		switch {
		case err != nil:
			fmt.Fprintln(stderr, err)
			return 2
		case failed:
			return 1
		}
		return 0
	}
	var report *gen.Report
	if list != "" {
		report, err = gen.RunQueries(ctx, db, engine, queries, plan)
	} else {
		report, err = gen.Run(ctx, db, engine, plan)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if list != "" {
		fmt.Fprintf(stdout, "%d queries of %s, zone %s, in %s\n", len(queries), list, plan.Zone, time.Since(start).Round(time.Second))
	} else {
		fmt.Fprintf(stdout, "%d cases, seed %d, from %d, zone %s, in %s\n", plan.Count, plan.Seed, plan.From, plan.Zone, time.Since(start).Round(time.Second))
	}
	report.Write(stdout)
	if report.Failed() {
		return 1
	}
	return 0
}

// oneLine writes the SQL on one line: as it is, or as a JSON string if it has a
// line break, which a text of the SQL can hold. A text can hold \n too, as JSON,
// so the line break is not written as that alone. No SQL starts with ".
func oneLine(sql string) string {
	if !strings.ContainsAny(sql, "\r\n") {
		return sql
	}
	quoted, _ := jsontext.AppendQuote(nil, sql) // the SQL is valid UTF-8
	return string(quoted)
}

// printPlan writes the cases of the plan: each with its input and its SQL, or the
// SQL alone, so that the line of a case does not depend on its input.
func printPlan(w io.Writer, plan gen.Plan, what printing) {
	for i := plan.From; i < plan.From+plan.Count; i++ {
		c := gen.New(plan.Seed, i)
		if what == printSQL {
			fmt.Fprintln(w, oneLine(c.SQL()))
			continue
		}
		fmt.Fprintf(w, "-- case %d, %v %s\n%s%s\n", i, c.Differences(), c.Error, c.Input(), "\n"+c.SQL())
		if sql := c.DuckDB(); sql != c.SQL() {
			fmt.Fprintf(w, "-- in DuckDB\n%s\n", sql)
		}
	}
}
