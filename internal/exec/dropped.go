package exec

import "github.com/akira-toriyama/quern/internal/diag"

// dropped reports the rows that the condition lost because it was NULL for them
// (diag.RowsDroppedByNull), and what a test for NULL did not tell apart.
//
// This build reports nothing.
func dropped(*facts) []diag.Warning { return nil }
