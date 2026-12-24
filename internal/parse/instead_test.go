package parse

import "testing"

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
