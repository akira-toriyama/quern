// Command quern reads JSON from standard input and queries it with SQL.
//
// The query engine is package quern (the repository root) and the packages
// under internal/; internal/cli is the command line around it. main only maps
// the CLI's resolved exit code to the process.
package main

import (
	"os"

	"github.com/akira-toriyama/quern/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
