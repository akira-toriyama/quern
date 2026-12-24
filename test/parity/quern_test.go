//go:build parity

package parity

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/akira-toriyama/quern/test/compare"
	"github.com/akira-toriyama/quern/test/oracle"
)

func runQuern(ctx context.Context, bin, inputFile, schemaFile, zone, sql string) (*compare.Output, error) {
	input, err := os.Open(inputFile)
	if err != nil {
		return nil, err
	}
	defer input.Close()

	args := []string{sql}
	if schemaFile != "" {
		args = []string{"--schema", schemaFile, sql}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = input
	if zone == "" {
		zone = oracle.Zone
	}
	cmd.Env = append(os.Environ(), "TZ="+zone)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	exit := 0
	if err != nil {
		failed, ok := errors.AsType[*exec.ExitError](err)
		if !ok || !failed.Exited() {
			return nil, fmt.Errorf("run quern: %w\n%s", err, stderr.String())
		}
		exit = failed.ExitCode()
	}
	return compare.Read(stdout.String(), stderr.String(), exit), nil
}

// text is the result in the form of compare.TableText.
func (t *table) text() string {
	rows := make([][]string, len(t.Rows))
	for i, row := range t.Rows {
		rows[i] = compare.Cells(row, nil)
	}
	return compare.TableText(t.Columns, rows)
}
