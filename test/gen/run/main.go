// Command run makes queries with package gen and checks them on quern and on
// DuckDB, or checks the queries of a list. The package says what the numbers mean.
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

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var plan gen.Plan
	flags.Uint64Var(&plan.Seed, "seed", 1, "the seed of the cases")
	flags.IntVar(&plan.From, "from", 0, "the number of the first case")
	flags.IntVar(&plan.Count, "n", 5000, "how many cases to make")
	flags.IntVar(&plan.Shrink, "shrink", 10, "how many failures to make smaller and print (of a list: to print, with those cut among the same keys)")
	flags.IntVar(&plan.Stops, "stops", 0, "how many cases that stop in quern alone to print")
	flags.StringVar(&plan.Zone, "zone", oracle.Zone, "the time zone of the cases, such as UTC or America/New_York")
	show := printNothing
	flags.Var(&show, "print", "print the cases and run nothing; -print=sql prints the SQL of each case on a line of its own")
	list := flags.String("queries", "", "check the queries of this list instead of making cases")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	// A flag after a word is not read, so the word is no value of -print.
	if flags.NArg() > 0 {
		hint := ""
		if flags.Arg(0) == string(printSQL) {
			hint = ": to print the SQL alone, give -print=sql"
		}
		fmt.Fprintf(stderr, "run: %q is no flag%s\n", flags.Arg(0), hint)
		return 2
	}

	if *list != "" {
		var made []string
		flags.Visit(func(f *flag.Flag) {
			if slices.Contains([]string{"seed", "from", "n", "print", "zone"}, f.Name) {
				made = append(made, "-"+f.Name)
			}
		})
		if len(made) > 0 {
			fmt.Fprintf(stderr, "run: -queries checks a list and makes no cases, so %v has nothing to do\n", made)
			return 2
		}
	}

	if show != printNothing {
		printPlan(stdout, plan, show)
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
	if *list != "" {
		if queries, err = gen.ReadQueries(*list); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	db, err := oracle.Find(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	var report *gen.Report
	if *list != "" {
		report, err = gen.RunQueries(ctx, db, compare.QuernWarnings, queries, plan.Shrink, plan.Stops)
	} else {
		report, err = gen.Run(ctx, db, engine, plan)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if *list != "" {
		fmt.Fprintf(stdout, "%d queries of %s, in %s\n", len(queries), *list, time.Since(start).Round(time.Second))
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
