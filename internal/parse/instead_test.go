package parse

import (
	"strings"
	"testing"
)

// The operand after the operator is missing or is none, so there is nothing to
// suggest. The error is still that of the operator.
func TestParse_OperatorWithoutItsOperand(t *testing.T) {
	for _, sql := range []string{
		"select a ~", "select a ~ ", "select a !~ from stdin", "select a ^@ )", "select a || ", "select a ->> ", "select a -> , b",
		"select a -", "select a - from stdin", "select x-", "select a <> all", "select a <> all(", "select a similar", "select a in ",
		"select [x for", "select [x for x in", "select trim(both", "select substring(a from", "select count(distinct",
		"with", "with x", "with x as", "with x as (", "with x as (select unnest(a) as b from stdin)", "select * from (select", "select * from stdin, unnest(",
		"select * from stdin, unnest(a) as", "select a from stdin union", "select a from stdin union all", "select a from stdin group", "select distinct", "fetch", "select a from stdin fetch", "select e'\\", "(select",
	} {
		if _, err := Parse(sql); err == nil {
			t.Errorf("Parse(%q) gives no error", sql)
		}
	}
}

// A suggestion is read again, and its own error can have a suggestion. This has to
// end, and soon.
func TestParse_SuggestionsInSuggestions(t *testing.T) {
	many := strings.Repeat("'a' not in b and ", 40)
	for _, sql := range []string{
		"select distinct a from stdin where count(*) > 1",
		"select distinct a from stdin where a = 'b' and count(*) > 1 group by a",
		"select a from stdin where " + many + "c",
		"select distinct a || b from stdin where " + many + "count(*) > 1",
		"select " + strings.Repeat("(", 30) + "a" + strings.Repeat(" between 0 and 1)", 30) + " from stdin",
	} {
		if _, err := Parse(sql); err == nil {
			t.Errorf("Parse(%q) gives no error", sql)
		}
	}
}
