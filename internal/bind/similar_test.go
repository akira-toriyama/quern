package bind

import (
	"errors"
	"slices"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// candidateCases are misspelled names and what DuckDB 2.0.1 lists as its
// "Candidate bindings" or "Candidate Entries". measured on 2026-12-23.
//
// The keys of an input are those of both a row and the object m in it, so that
// one list serves the columns and the fields.
var candidateCases = []struct {
	keys []string
	sql  string
	want []string
}{
	{similarKeys, "select priorty from stdin", []string{"priority", "prio", "pri", "repository", "id"}},
	// DuckDB lists none if the table is in front, and quern the same as without.
	{similarKeys, "select stdin.priorty from stdin", []string{"priority", "prio", "pri", "repository", "id"}},
	{similarKeys, "select id from stdin order by priorty", []string{"priority", "prio", "pri", "repository", "id"}},
	{similarKeys, "select ttile from stdin", []string{"title", "pri"}},
	{similarKeys, "select repo from stdin", []string{"repository", "prio", "priority", "created", "pri"}},
	{similarKeys, "select create_date from stdin", []string{"created", "updated", "repository"}},
	{similarKeys, "select p from stdin", []string{"pri", "prio", "priority", "updated", "repository"}},
	// The best one is there even if it is no match at all, and the first one in
	// the alphabet is the best of several that are not.
	{similarKeys, "select zzz from stdin", []string{"created"}},
	{similarKeys, "select \"é\" from stdin", []string{"created"}},
	// The name of a column is compared as it is written, and a field in lower
	// case.
	{similarKeys, "select PRIORTY from stdin", []string{"created"}},
	{similarKeys, "select LAN from stdin", []string{"Lane"}},
	{similarKeys, "select m.PRIORTY from stdin", []string{"priority", "prio", "pri", "repository", "id"}},
	{similarKeys, "select m.LAN from stdin", []string{"lanes", "Lane"}},
	{similarKeys, "select m.lan from stdin", []string{"lanes", "Lane"}},
	{similarKeys, "select m.TITL from stdin", []string{"title", "id", "repository", "pri", "prio"}},
	{similarKeys, "select m.zzz from stdin", []string{"created"}},
	{similarKeys, "select * exclude (PRIORTY) from stdin", []string{"priority", "prio", "pri", "repository", "id"}},
	{similarKeys, "select m.* exclude (LAN) from stdin", []string{"lanes", "Lane"}},

	{shortKeys, "select abx from stdin", []string{"ab", "abc", "abd", "abe", "abf"}},
	{shortKeys, "select ax from stdin", []string{"aa", "ab", "abc", "abd", "abe"}},
	{shortKeys, "select b from stdin", []string{"ba", "bb"}},
	{shortKeys, "select 日本人 from stdin", []string{"日本", "日本語"}},

	{longKeys, "select martha from stdin", []string{"marhta", "m", "at_last_seen", "seen_last_at", longKeys[6]}},
	{longKeys, "select dwayne from stdin", []string{"duane", "dixon", longKeys[6], "last_seen", "at_last_seen"}},
	{longKeys, "select dicksonx from stdin", []string{"dixon", "duane"}},
	{longKeys, "select last_seen_at from stdin", []string{"last_seen", "seen_last_at", "at_last_seen", longKeys[6], "marhta"}},
	{longKeys, "select updated_at_the_very_last_minute_of_the_day_and_then_some_more_text from stdin", []string{longKeys[6], "m", "at_last_seen", "marhta", "duane"}},
	{longKeys, "select a from stdin", []string{"marhta", "last_seen", "at_last_seen", longKeys[6]}},
}

var (
	similarKeys = []string{"priority", "prio", "pri", "title", "Lane", "lanes", "id", "updated", "created", "repository"}
	shortKeys   = []string{"日本", "日本語", "ab", "ba", "aa", "bb", "abc", "abd", "abe", "abf", "abg"}
	longKeys    = []string{"marhta", "duane", "dixon", "last_seen", "at_last_seen", "seen_last_at", "updated_at_the_very_last_second_of_the_day_and_then_some_other_text", "x"}
)

// input is the source for the keys of a case.
func input(keys []string) Source {
	cols := make([]value.Field, len(keys), len(keys)+1)
	for i, key := range keys {
		cols[i] = field(key, value.BigIntType)
	}
	return stdin(append(cols, field("m", value.StructOf(cols...)))...)
}

func TestCandidates(t *testing.T) {
	for _, c := range candidateCases {
		t.Run(c.sql, func(t *testing.T) {
			_, _, err := bindSQL(t, c.sql, input(c.keys))
			e, ok := errors.AsType[*diag.Error](err)
			if !ok {
				t.Fatalf("error %v is %T, want *diag.Error", err, err)
			}
			if !slices.Equal(e.Candidates, c.want) {
				t.Errorf("Candidates = %q, want %q", e.Candidates, c.want)
			}
		})
	}
}
