package bind

import "github.com/akira-toriyama/quern/internal/hint"

// similar returns the names that name was probably meant to be, the best first
// (hint.Names).
func similar(names []string, name string) []string { return hint.Names(names, name) }

// lower lowers ASCII letters only, as DuckDB does.
func lower(s string) string { return hint.Lower(s) }
