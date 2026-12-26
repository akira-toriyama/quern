// Command run makes queries with package gen and checks them on quern and on
// DuckDB, or checks the queries of a list. The package says what the numbers mean.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"time"

	"github.com/akira-toriyama/quern/test/compare"
	"github.com/akira-toriyama/quern/test/gen"
	"github.com/akira-toriyama/quern/test/oracle"
)

func main() { os.Exit(run()) }

func run() int {
	var plan gen.Plan
	flag.Uint64Var(&plan.Seed, "seed", 1, "the seed of the cases")
	flag.IntVar(&plan.From, "from", 0, "the number of the first case")
	flag.IntVar(&plan.Count, "n", 5000, "how many cases to make")
	flag.IntVar(&plan.Shrink, "shrink", 10, "how many failures to make smaller and print (of a list: to print)")
	flag.IntVar(&plan.Stops, "stops", 0, "how many cases that stop in quern alone to print")
	flag.StringVar(&plan.Zone, "zone", oracle.Zone, "the time zone of the cases, such as UTC or America/New_York")
	show := flag.Bool("print", false, "print the cases and run nothing")
	list := flag.String("queries", "", "check the queries of this list instead of making cases")
	flag.Parse()

	if *list != "" {
		var made []string
		flag.Visit(func(f *flag.Flag) {
			if slices.Contains([]string{"seed", "from", "n", "print", "zone"}, f.Name) {
				made = append(made, "-"+f.Name)
			}
		})
		if len(made) > 0 {
			fmt.Fprintf(os.Stderr, "run: -queries checks a list and makes no cases, so %v has nothing to do\n", made)
			return 2
		}
	}

	if *show {
		for i := plan.From; i < plan.From+plan.Count; i++ {
			c := gen.New(plan.Seed, i)
			fmt.Printf("-- case %d, %v %s\n%s%s\n", i, c.Differences(), c.Error, c.Input(), "\n"+c.SQL())
			if sql := c.DuckDB(); sql != c.SQL() {
				fmt.Printf("-- in DuckDB\n%s\n", sql)
			}
		}
		return 0
	}

	// TZ does not change the zone: DuckDB and quern are both given this one.
	engine, err := compare.QuernIn(plan.Zone)
	if err != nil {
		fmt.Fprintf(os.Stderr, "run: no time zone %q: %v\n", plan.Zone, err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	start := time.Now()
	var queries []*gen.Query
	if *list != "" {
		if queries, err = gen.ReadQueries(*list); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
	}
	db, err := oracle.Find(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	var report *gen.Report
	if *list != "" {
		report, err = gen.RunQueries(ctx, db, compare.QuernWarnings, queries, plan.Shrink, plan.Stops)
	} else {
		report, err = gen.Run(ctx, db, engine, plan)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if *list != "" {
		fmt.Printf("%d queries of %s, in %s\n", len(queries), *list, time.Since(start).Round(time.Second))
	} else {
		fmt.Printf("%d cases, seed %d, from %d, zone %s, in %s\n", plan.Count, plan.Seed, plan.From, plan.Zone, time.Since(start).Round(time.Second))
	}
	report.Write(os.Stdout)
	if report.Failed() {
		return 1
	}
	return 0
}
