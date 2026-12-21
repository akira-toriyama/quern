// Command quern reads JSON from standard input and queries it with SQL.
//
// All logic lives in internal/{cli,version}; main only maps the CLI's resolved
// exit code to the process.
package main

import (
	"os"

	"github.com/akira-toriyama/quern/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
