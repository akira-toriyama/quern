package exec

import "github.com/akira-toriyama/quern/internal/diag"

// empty reports which condition matched nothing, when no row passed
// (diag.NoRowsMatched). That is not the same as a result without rows: count(*)
// gives one row for no input, and LIMIT 0 none for all of it.
//
// This build reports nothing.
func empty(*facts) []diag.Warning { return nil }
