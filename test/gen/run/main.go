// Command run makes queries with package gen and checks them on quern and on
// DuckDB. The package says what the numbers mean.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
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
	flag.IntVar(&plan.Shrink, "shrink", 10, "how many failures to make smaller and print")
	show := flag.Bool("print", false, "print the cases and run nothing")
	flag.Parse()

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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	start := time.Now()
	db, err := oracle.Find(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	report, err := gen.Run(ctx, db, compare.QuernWarnings, plan)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	fmt.Printf("%d cases, seed %d, from %d, in %s\n", plan.Count, plan.Seed, plan.From, time.Since(start).Round(time.Second))
	report.Write(os.Stdout)
	if report.Failed() {
		return 1
	}
	return 0
}
