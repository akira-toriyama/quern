package exec

import "github.com/akira-toriyama/quern/internal/diag"

// compared reports the comparisons and the sort keys that worked on something
// else than the query meant: dates or numbers compared as text
// (diag.ComparedAsText), and values that were rounded first.
//
// This build reports nothing.
func compared(*facts) []diag.Warning { return nil }
