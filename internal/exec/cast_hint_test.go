package exec_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
)

// castRows has a t and a v that are no number in row 2, and an o.v that is none
// in row 3.
const castRows = `[
{"lane":"a","t":"1","v":"3","o":{"v":"7"}},
{"lane":"b","t":"x","v":"y","o":{"v":"8"}},
{"lane":"a","t":"2","v":"5","o":{"v":"z"}}
]`

// The hint of an error that a value does not convert corrects each cast of the
// same value, and also what the query wrote again as a group or as an aggregate
// that the hint changes: where only the cast changed, the query of the hint would
// no longer group by what it reads above the groups, and would stop. The query of
// the hint runs.
func TestCastHint_correctsWhatTheQueryWroteAgain(t *testing.T) {
	for _, c := range []struct{ sql, hint string }{
		// What the query groups by, in the select list, ORDER BY and HAVING.
		{"select t::int as k, count(*) as c from stdin group by t::int",
			"select try_cast(t as integer) as k, count(*) as c from stdin group by try_cast(t as integer)"},
		{"select count(*) as c from stdin group by t::int order by t::int",
			"select count(*) as c from stdin group by try_cast(t as integer) order by try_cast(t as integer)"},
		{"select count(*) as c from stdin group by t::int having t::int > 0",
			"select count(*) as c from stdin group by try_cast(t as integer) having try_cast(t as integer) > 0"},
		{"select count(*) as c from stdin group by t::int having count(*) > 0 and t::int is not null",
			"select count(*) as c from stdin group by try_cast(t as integer) having count(*) > 0 and try_cast(t as integer) is not null"},
		{"select stdin.t::int as k from stdin group by t::int",
			"select try_cast(t as integer) as k from stdin group by try_cast(t as integer)"},
		{"select cast(t as int) as k from stdin group by t::int",
			"select try_cast(t as integer) as k from stdin group by try_cast(t as integer)"},
		{"select lane, t = 1 as one from stdin group by lane, t = 1",
			"select lane, try_cast(t as integer) = 1 as one from stdin group by lane, try_cast(t as integer) = 1"},
		// A group that the select list has the place of: the number, the alias and
		// ALL. An alias reads the select list.
		{"select t::int as k from stdin group by 1",
			"select try_cast(t as integer) as k from stdin group by 1"},
		{"select t::int as k from stdin group by k order by t::int",
			"select try_cast(t as integer) as k from stdin group by k order by try_cast(t as integer)"},
		{"select t::int, count(*) as c from stdin group by all order by t::int",
			"select try_cast(t as integer), count(*) as c from stdin group by all order by try_cast(t as integer)"},
		{"select t::int as k from stdin group by t::int order by k",
			"select try_cast(t as integer) as k from stdin group by try_cast(t as integer) order by k"},
		{"select t::int as k from stdin group by t::int having k > 0",
			"select try_cast(t as integer) as k from stdin group by try_cast(t as integer) having k > 0"},
		// An aggregate, in ORDER BY and HAVING.
		{"select lane, max(v::int) as m from stdin group by lane order by max(v::int)",
			"select lane, max(try_cast(v as integer)) as m from stdin group by lane order by max(try_cast(v as integer))"},
		{"select lane from stdin group by lane having max(v::int) > 0 order by max(v::int) desc",
			"select lane from stdin group by lane having max(try_cast(v as integer)) > 0 order by max(try_cast(v as integer)) desc"},
		{"select lane, max(v::int) filter (where lane = 'a') as m from stdin group by lane order by max(v::int) filter (where lane = 'a')",
			"select lane, max(try_cast(v as integer)) filter (where lane = 'a') as m from stdin group by lane order by max(try_cast(v as integer)) filter (where lane = 'a')"},
		{"select distinct t::int as k from stdin order by t::int",
			"select distinct try_cast(t as integer) as k from stdin order by try_cast(t as integer)"},
		// One column, named in two ways, below the groups and above them.
		{"select v::int as a, stdin.v::int as b from stdin",
			"select try_cast(v as integer) as a, try_cast(stdin.v as integer) as b from stdin"},
		{"select stdin.t::int as k from stdin where t::int > 0 group by t",
			"select try_cast(stdin.t as integer) as k from stdin where try_cast(t as integer) > 0 group by t"},
		{"select t from stdin where t::int > 0 group by t order by stdin.t::int",
			"select t from stdin where try_cast(t as integer) > 0 group by t order by try_cast(stdin.t as integer)"},
		{"select o.v::int as k from stdin where stdin.o.v::int > 0 group by o.v",
			"select try_cast(o.v as integer) as k from stdin where try_cast(stdin.o.v as integer) > 0 group by o.v"},
		// Another column, which converts, stays.
		{"select o.v::int as k, v::int as w from stdin where lane = 'a' group by o.v, v",
			"select try_cast(o.v as integer) as k, v::int as w from stdin where lane = 'a' group by o.v, v"},
		// A column of a query in FROM is its name in the outer query.
		{"select s.k from (select t::int as k from stdin) as s group by s.k",
			"select s.k from (select try_cast(t as integer) as k from stdin) as s group by s.k"},
		{"select s.k::int as n from (select upper(t) as k from stdin) as s group by s.k::int order by s.k::int",
			"select try_cast(s.k as integer) as n from (select upper(t) as k from stdin) as s group by try_cast(s.k as integer) order by try_cast(s.k as integer)"},
		{"select k, c from (select t::int as k, count(*) as c from stdin group by t::int) as s",
			"select k, c from (select try_cast(t as integer) as k, count(*) as c from stdin group by try_cast(t as integer)) as s"},
		// A column that a query in FROM computes, named in two ways, below the groups
		// and above them.
		{"select s.k::int as a, k::int as b from (select upper(t) as k from stdin) as s",
			"select try_cast(s.k as integer) as a, try_cast(k as integer) as b from (select upper(t) as k from stdin) as s"},
		{"select s.k::int as a from (select upper(t) as k from stdin) as s where k::int > 0",
			"select try_cast(s.k as integer) as a from (select upper(t) as k from stdin) as s where try_cast(k as integer) > 0"},
		{"select s.k::int as a, count(*) as c from (select upper(t) as k from stdin) as s group by s.k having k::int > 0",
			"select try_cast(s.k as integer) as a, count(*) as c from (select upper(t) as k from stdin) as s group by s.k having try_cast(k as integer) > 0"},
		{"select s.f.v::int as a, f.v::int as b from (select o as f from stdin) as s",
			"select try_cast(s.f.v as integer) as a, try_cast(f.v as integer) as b from (select o as f from stdin) as s"},
	} {
		_, err := quern.Run(strings.NewReader(castRows), c.sql, quern.Options{})
		failed, ok := errors.AsType[*quern.Error](err)
		if !ok || failed.Kind != diag.Conversion {
			t.Errorf("%s: %v, want an error that a value does not convert", c.sql, err)
			continue
		}
		if failed.Hint != c.hint {
			t.Errorf("%s\n got hint %s\nwant hint %s", c.sql, failed.Hint, c.hint)
		}
		if _, err := quern.Run(strings.NewReader(castRows), failed.Hint, quern.Options{}); err != nil {
			t.Errorf("%s\n    the hint stops: %s: %v", c.sql, failed.Hint, err)
		}
	}
}
