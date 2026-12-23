package bind

import (
	"cmp"
	"slices"
	"strings"
)

// DuckDB suggests at most five names, and none below the threshold but the best
// one (StringUtil::TopNStrings in src/common/string_util.cpp, 2.0.1).
const (
	maxSimilar    = 5
	minSimilarity = 0.5
)

// similar returns the names that name was probably meant to be, the best first,
// as DuckDB 2.0.1 chooses and orders them. There is always one if names has any.
//
// DuckDB compares the name of a column as it is written, and that of a field or
// of a column after EXCLUDE in lower case. The caller does the same. For a column
// with its table in front, DuckDB counts edits instead. quern does not, so that
// the table in front changes no suggestion.
func similar(names []string, name string) []string {
	type scored struct {
		name  string
		score float64
	}
	all := make([]scored, len(names))
	for i, n := range names {
		all[i] = scored{n, similarity(n, name)}
	}
	slices.SortStableFunc(all, func(a, b scored) int {
		return cmp.Or(cmp.Compare(b.score, a.score), strings.Compare(lower(a.name), lower(b.name)))
	})
	var best []string
	for i, s := range all[:min(len(all), maxSimilar)] {
		if i > 0 && s.score < minSimilarity {
			break
		}
		best = append(best, s.name)
	}
	return best
}

// lower lowers ASCII letters only, as DuckDB does.
func lower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

// similarity is the Jaro-Winkler similarity of a and b, from 0 to 1. It works on
// bytes, and it follows the library that DuckDB uses (third_party/jaro_winkler)
// where definitions vary: only a score above 0.7 gets the bonus for a common
// prefix, and half a transposition is dropped.
func similarity(a, b string) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	if len(a) == 1 && len(b) == 1 {
		if a == b {
			return 1
		}
		return 0
	}
	// Two bytes match if they are equal and not further apart than reach. Each
	// byte of b takes the first one of a that is still free.
	reach := max(len(a), len(b))/2 - 1
	taken := make([]bool, len(a))
	var fromB []byte
	for j := range len(b) {
		for i := max(0, j-reach); i < min(len(a), j+reach+1); i++ {
			if !taken[i] && a[i] == b[j] {
				taken[i] = true
				fromB = append(fromB, b[j])
				break
			}
		}
	}
	if len(fromB) == 0 {
		return 0
	}
	moved, at := 0, 0
	for i, isTaken := range taken {
		if isTaken {
			if a[i] != fromB[at] {
				moved++
			}
			at++
		}
	}
	same := float64(len(fromB))
	score := (same/float64(len(a)) + same/float64(len(b)) + (same-float64(moved/2))/same) / 3
	if score > 0.7 {
		prefix := 0
		for prefix < min(len(a), len(b), 4) && a[prefix] == b[prefix] {
			prefix++
		}
		// The conversion keeps the compiler from fusing the product into the sum,
		// so that every platform rounds alike.
		score += float64(float64(prefix) * 0.1 * (1 - score))
	}
	return score
}
