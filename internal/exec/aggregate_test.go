package exec

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// agg is a call of an aggregate over a row of cells, as the binder makes it.
func agg(name string, args ...plan.Expr) plan.AggCall {
	c := call(name, args...)
	return plan.AggCall{Func: c.Func, Impl: c.Impl, Args: c.Args}
}

// groupsOf is a plan.Aggregate over input, with a name for each of its columns.
func groupsOf(input plan.Node, groups []plan.Expr, calls ...plan.AggCall) *plan.Aggregate {
	n := &plan.Aggregate{Input: input, Groups: groups, Calls: calls}
	for i := range groups {
		n.Names = append(n.Names, "g"+string(rune('1'+i)))
	}
	for i := range calls {
		n.Names = append(n.Names, "a"+string(rune('1'+i)))
	}
	return n
}

// above is column i of an Aggregate, for the operators over it.
func above(n *plan.Aggregate, i int) *plan.Column {
	c := n.Columns()[i]
	return &plan.Column{Index: i, Name: c.Name, Typ: c.Type}
}

// all projects every column of an Aggregate.
func all(n plan.Node) *plan.Project {
	p := &plan.Project{Input: n}
	for i, c := range n.Columns() {
		p.Items = append(p.Items, plan.Item{Name: c.Name, Expr: &plan.Column{Index: i, Name: c.Name, Typ: c.Type}})
	}
	return p
}

// shown prints a result as text does, with each value in the form of show.
func shown(t *testing.T, table value.Table) string {
	t.Helper()
	var header []string
	for _, c := range table.Columns {
		header = append(header, c.Name+" "+c.Type.String())
	}
	lines := []string{strings.Join(header, " | ")}
	for _, row := range table.Rows {
		var vals []string
		for i, v := range row {
			vals = append(vals, show(t, v, table.Columns[i].Type))
		}
		lines = append(lines, strings.Join(vals, " | "))
	}
	return strings.Join(lines, "\n")
}

func TestExecute_Aggregate(t *testing.T) {
	none := &plan.Filter{Input: cellsScan(), Cond: cmp(col("id"), plan.Eq, lit("r9"))}
	ordered := agg("list", col("id"))
	ordered.OrderBy = []plan.SortKey{{Expr: col("b"), Desc: true}, {Expr: col("n")}}
	nullsFirst := agg("list", col("id"))
	nullsFirst.OrderBy = []plan.SortKey{{Expr: col("n"), NullsFirst: true}}
	distinct := agg("count", col("b"))
	distinct.Distinct = true
	distinctList := agg("list", col("b"))
	distinctList.Distinct = true
	filtered := agg("count")
	filtered.Filter = col("b")
	filteredList := agg("list", col("id"))
	filteredList.Filter = cmp(col("n"), plan.Gt, lit(0))
	cases := []struct {
		name string
		root *plan.Aggregate
		want string
	}{
		{"all rows are one group", groupsOf(cellsScan(), nil, agg("count"), agg("count", col("n")), agg("sum", col("n")), agg("max", col("s"))),
			"a1 BIGINT | a2 BIGINT | a3 HUGEINT | a4 VARCHAR\n4 | 3 | 3 | É_%"},
		{"that group is there without a row", groupsOf(none, nil, agg("count"), agg("sum", col("n")), agg("list", col("id"))),
			"a1 BIGINT | a2 HUGEINT | a3 VARCHAR[]\n0 | NULL | NULL"},
		{"a group for each value, in the order of the input, NULL among them", groupsOf(cellsScan(), []plan.Expr{col("b")}, agg("count"), agg("list", col("id"))),
			"g1 BOOLEAN | a1 BIGINT | a2 VARCHAR[]\ntrue | 2 | [r1, r4]\nfalse | 1 | [r2]\nNULL | 1 | [r3]"},
		{"no rows make no group", groupsOf(none, []plan.Expr{col("b")}, agg("count")), "g1 BOOLEAN | a1 BIGINT"},
		{"a group of two values", groupsOf(cellsScan(), []plan.Expr{col("b"), cmp(col("n"), plan.Gt, lit(0))}, agg("count")),
			"g1 BOOLEAN | g2 BOOLEAN | a1 BIGINT\ntrue | true | 1\nfalse | true | 1\nNULL | NULL | 1\ntrue | false | 1"},
		{"a column of mixed types keeps a number and its text apart", groupsOf(cellsScan(), []plan.Expr{col("m")}, agg("count")),
			"g1 JSON | a1 BIGINT\n10 | 1\n\"10\" | 1\nNULL | 1\n9.5 | 1"},
		{"groups without an aggregate", groupsOf(cellsScan(), []plan.Expr{col("b")}), "g1 BOOLEAN\ntrue\nfalse\nNULL"},
		{"the rows of a call in an order of its own", groupsOf(cellsScan(), nil, ordered, nullsFirst, agg("list", col("id"))),
			"a1 VARCHAR[] | a2 VARCHAR[] | a3 VARCHAR[]\n[r4, r1, r2, r3] | [r3, r4, r1, r2] | [r1, r2, r3, r4]"},
		{"distinct takes a value once", groupsOf(cellsScan(), nil, distinct, distinctList, agg("count", col("b"))),
			"a1 BIGINT | a2 BOOLEAN[] | a3 BIGINT\n2 | [true, false, NULL] | 3"},
		{"filter leaves rows out of one call", groupsOf(cellsScan(), []plan.Expr{col("b")}, filtered, filteredList, agg("count")),
			"g1 BOOLEAN | a1 BIGINT | a2 VARCHAR[] | a3 BIGINT\ntrue | 2 | [r1] | 2\nfalse | 0 | [r2] | 1\nNULL | 0 | NULL | 1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Execute(&plan.Query{Root: all(c.root)}, cells, nil)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if got := shown(t, got.Table); got != c.want {
				t.Errorf("result:\n%s\nwant:\n%s", got, c.want)
			}
			if got.Matched != len(got.Table.Rows) {
				t.Errorf("Matched = %d, want the %d groups", got.Matched, len(got.Table.Rows))
			}
		})
	}
}

// What is above an Aggregate runs on its groups: HAVING, ORDER BY and LIMIT.
func TestExecute_AboveAnAggregate(t *testing.T) {
	groups := groupsOf(cellsScan(), []plan.Expr{col("b")}, agg("count"), agg("max", col("n")))
	having := &plan.Filter{Input: groups, Cond: cmp(above(groups, 1), plan.Gt, lit(1)), Having: true}
	sorted := &plan.Sort{Input: groups, Keys: []plan.SortKey{{Expr: above(groups, 2), Desc: true, NullsFirst: true}}}
	cases := []struct {
		name string
		root plan.Node
		want string
	}{
		{"having", all(having), "g1 BOOLEAN | a1 BIGINT | a2 BIGINT\ntrue | 2 | 1"},
		{"order by", all(sorted), "g1 BOOLEAN | a1 BIGINT | a2 BIGINT\nNULL | 1 | NULL\nfalse | 1 | 2\ntrue | 2 | 1"},
		{"limit", all(&plan.Limit{Input: sorted, Count: 1, HasCount: true, Offset: 1}), "g1 BOOLEAN | a1 BIGINT | a2 BIGINT\nfalse | 1 | 2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Execute(&plan.Query{Root: c.root}, cells, nil)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if got := shown(t, got.Table); got != c.want {
				t.Errorf("result:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

// DuckDB tests the sides of a HAVING one after another and stops at the first
// that is false, so a side that would fail is not computed for that group. In a
// WHERE, a row that one side drops does not fail in the other, in either order
// (D-029).
func TestExecute_HavingStopsAtTheFirstFalseSide(t *testing.T) {
	groups := groupsOf(cellsScan(), []plan.Expr{col("b")}, agg("count"), agg("max", col("s")))
	few := cmp(above(groups, 1), plan.Gt, lit(5))
	fails := cmp(cast(above(groups, 2), value.BigIntType), plan.Gt, lit(0))
	run := func(cond plan.Expr) error {
		_, err := Execute(&plan.Query{Root: all(&plan.Filter{Input: groups, Cond: cond, Having: true})}, cells, nil)
		return err
	}
	if err := run(and(few, fails)); err != nil {
		t.Errorf("false and an error: %v, want no error", err)
	}
	err := run(and(fails, few))
	if err == nil {
		t.Fatal("an error and false: no error")
	}
	if de, ok := errors.AsType[*diag.Error](err); !ok || de.Kind != diag.Conversion {
		t.Errorf("an error and false: %v, want a conversion error", err)
	}
	if strings.Contains(err.Error(), "of the input") {
		t.Errorf("the error names a row of the input, and a group is not one: %v", err)
	}
}

// The sides of a HAVING that read only groups are tested on the rows, with the
// WHERE: a row that either drops does not fail in the other, nor in an
// aggregate.
func TestExecute_HavingOnTheRows(t *testing.T) {
	isNumber := cmp(col("id"), plan.Eq, lit("r1"))
	big := cmp(cast(col("x"), value.BigIntType), plan.Gt, lit(1))
	sum := agg("sum", cast(col("x"), value.BigIntType))
	cases := []struct {
		name   string
		filter *plan.Filter
		want   string
	}{
		{"with a where", &plan.Filter{Input: cellsScan(), Cond: big, Grouped: isNumber}, "g1 VARCHAR | a1 HUGEINT\nr1 | 7"},
		{"with a where on the other side", &plan.Filter{Input: cellsScan(), Cond: isNumber, Grouped: big}, "g1 VARCHAR | a1 HUGEINT\nr1 | 7"},
		{"without a where", &plan.Filter{Input: cellsScan(), Cond: isNumber, Having: true}, "g1 VARCHAR | a1 HUGEINT\nr1 | 7"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Execute(&plan.Query{Root: all(groupsOf(c.filter, []plan.Expr{col("id")}, sum))}, cells, nil)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if got := shown(t, got.Table); got != c.want {
				t.Errorf("result:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

// An argument of an aggregate is computed for every row, also for one that its
// FILTER leaves out, and the error names the row.
func TestExecute_AggregateErrors(t *testing.T) {
	sum := agg("sum", cast(col("x"), value.BigIntType))
	sum.Filter = cmp(col("id"), plan.Eq, lit("r1"))
	byCast := groupsOf(cellsScan(), []plan.Expr{cast(col("x"), value.BigIntType)})
	cases := []struct {
		name string
		root *plan.Aggregate
		want string
	}{
		{"an argument", groupsOf(cellsScan(), nil, sum), "row 2 of the input: "},
		{"a group", byCast, "row 2 of the input: "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Execute(&plan.Query{Root: all(c.root)}, cells, nil)
			if err == nil || !strings.HasPrefix(err.Error(), c.want) {
				t.Errorf("error = %v, want it to start with %q", err, c.want)
			}
		})
	}
}

// The notice about a WHERE that no row meets counts the WHERE alone, and not the
// sides of HAVING that are tested with it. If the WHERE keeps a row and those sides
// drop it, the notice is about them.
func TestExecute_NoRowsMatchedCountsTheWhereAlone(t *testing.T) {
	sql := spans("select id from stdin where n > 1 group by id having id = 'zz'")
	where := cmp(col("n"), plan.Gt, lit(1))
	where.Span = sql.at("n > 1")
	none := cmp(col("n"), plan.Gt, lit(9))
	none.Span = sql.at("n > 1")
	having := cmp(col("id"), plan.Eq, lit("zz"))
	having.Span = sql.at("id = 'zz'")
	for name, c := range map[string]struct {
		where plan.Expr
		want  string
	}{
		"the where keeps a row, and having drops it": {where, "id = 'zz'"},
		"the where keeps no row":                     {none, "n > 1"},
	} {
		t.Run(name, func(t *testing.T) {
			filter := &plan.Filter{Input: cellsScan(), Cond: c.where, Grouped: having}
			got, err := Execute(&plan.Query{SQL: string(sql), Root: all(groupsOf(filter, []plan.Expr{col("id")}))}, cells, nil)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if len(got.Table.Rows) != 0 {
				t.Errorf("the result has %d rows, want none", len(got.Table.Rows))
			}
			if len(got.Warnings) != 1 {
				t.Fatalf("warnings = %+v, want 1", got.Warnings)
			}
			if w := got.Warnings[0]; w.Kind != diag.NoRowsMatched || w.Span == nil || string(sql)[w.Span.Offset:w.Span.End()] != c.want {
				t.Errorf("warning = %+v, want %s about %s", w, diag.NoRowsMatched, c.want)
			}
		})
	}
}

// In a query without GROUP BY, DuckDB adds a DOUBLE that reads no column as the
// value times the rows of each block of 2,048 that reach the call: sum does, and
// avg, which is sum / count there (aggCall.repeats). It adds the value once for
// each row with GROUP BY, ORDER BY in the call, and in avg with FILTER, which
// gives other last digits. Each expectation is what DuckDB 2.0.1 answered for the
// SQL in sql, over the 5,000 rows {"id": i, "g": i % 3}, with z for
// 625.720304108054::double, with one thread: with more, DuckDB answers
// 1043075.7469481261 for the WHERE and the LIMIT of the query in FROM
// (keepsBlocks).
func TestExecute_AConstantInBlocks(t *testing.T) {
	in := value.Table{Columns: []value.Field{{Name: "id", Type: value.BigIntType}, {Name: "g", Type: value.BigIntType}}}
	for i := range 5000 {
		in.Rows = append(in.Rows, []value.Value{value.BigInt(int64(i)), value.BigInt(int64(i % 3))})
	}
	scan := &plan.Scan{Table: "stdin", Cols: in.Columns}
	id := &plan.Column{Index: 0, Name: "id", Typ: value.BigIntType}
	g := &plan.Column{Index: 1, Name: "g", Typ: value.BigIntType}
	z := lit(value.Double(625.720304108054), value.DoubleType)
	first := cmp(g, plan.Eq, lit(0))
	filtered := func(name string) plan.AggCall {
		c := agg(name, z)
		c.Filter = first
		return c
	}
	ordered := agg("sum", z)
	ordered.OrderBy = []plan.SortKey{{Expr: id}}
	// over is a query in FROM whose select list is z alone.
	over := func(rows plan.Node) *plan.Scan {
		cols := []value.Field{{Name: "x", Type: value.DoubleType}}
		return &plan.Scan{Table: "t", Cols: cols, From: &plan.Project{Input: rows, Items: []plan.Item{{Name: "x", Expr: z}}}}
	}
	x := &plan.Column{Index: 0, Name: "x", Typ: value.DoubleType}
	cut := func(rows plan.Node, n int64) *plan.Limit { return &plan.Limit{Input: rows, Count: n, HasCount: true} }
	sorted := &plan.Sort{Input: scan, Keys: []plan.SortKey{{Expr: id, Desc: true}}}
	cases := []struct {
		name, sql string
		root      *plan.Aggregate
		want      string
	}{
		{"blocks of 2,048, 2,048 and 904 rows", "select sum(z), avg(z) from stdin",
			groupsOf(scan, nil, agg("sum", z), agg("avg", z)),
			"a1 DOUBLE | a2 DOUBLE\n3128601.52054027 | 625.720304108054"},
		{"where keeps 683, 683 and 301 of them", "select sum(z), avg(z) from stdin where g = 0",
			groupsOf(&plan.Filter{Input: scan, Cond: first}, nil, agg("sum", z), agg("avg", z)),
			"a1 DOUBLE | a2 DOUBLE\n1043075.746948126 | 625.7203041080539"},
		{"so does filter, and avg with filter adds the value for each row",
			"select sum(z) filter (where g = 0), avg(z) filter (where g = 0) from stdin",
			groupsOf(scan, nil, filtered("sum"), filtered("avg")),
			"a1 DOUBLE | a2 DOUBLE\n1043075.746948126 | 625.7203041080795"},
		{"order by in the call, and distinct", "select sum(z order by id), sum(distinct z) from stdin",
			groupsOf(scan, nil, ordered, func() plan.AggCall { c := agg("sum", z); c.Distinct = true; return c }()),
			"a1 DOUBLE | a2 DOUBLE\n3128601.5205404907 | 625.720304108054"},
		{"group by", "select g, sum(z) from stdin group by g",
			groupsOf(scan, []plan.Expr{g}, agg("sum", z)),
			"g1 BIGINT | a1 DOUBLE\n0 | 1043075.7469481685\n1 | 1043075.7469481685\n2 | 1042450.0266440604"},
		{"a column of a query in FROM that is z, through its limit", "select sum(x) from (select z as x from stdin limit 4000) as t",
			groupsOf(over(cut(scan, 4000)), nil, agg("sum", x)),
			"a1 DOUBLE\n2502881.216432216"},
		{"in the blocks of the rows of the FROM of that query", "select sum(x) from (select z as x from stdin where g = 0 limit 3000) as t",
			groupsOf(over(cut(&plan.Filter{Input: scan, Cond: first}, 3000)), nil, agg("sum", x)),
			"a1 DOUBLE\n1043075.746948126"},
		{"but not through its order by", "select sum(x) from (select z as x from stdin order by id desc limit 4000) as t",
			groupsOf(over(cut(sorted, 4000)), nil, agg("sum", x)),
			"a1 DOUBLE\n2502881.216432266"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Execute(&plan.Query{Root: all(c.root)}, in, nil)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if got := shown(t, got.Table); got != c.want {
				t.Errorf("%s:\n%s\nwant:\n%s", c.sql, got, c.want)
			}
		})
	}
}

// Where every key of GROUP BY is a constant, DuckDB takes each block of 2,048
// rows as one group at once, and adds a DOUBLE that reads no column as it does
// without GROUP BY, but one row at a time with FILTER and where it keeps the keys
// in a perfect hash table, as it does a whole number or a text of one byte
// (compiler.constantKeys). The input and z are those of
// TestExecute_AConstantInBlocks, and each expectation is what DuckDB 2.0.1
// answered with one thread, for each aggregate in a query of its own: with two,
// DuckDB adds the two halves of a block of 128 rows or more on their own (D-050
// in docs/duckdb-differences.md).
func TestExecute_AConstantInBlocksOverConstantKeys(t *testing.T) {
	in := value.Table{Columns: []value.Field{{Name: "id", Type: value.BigIntType}, {Name: "g", Type: value.BigIntType}}}
	for i := range 5000 {
		in.Rows = append(in.Rows, []value.Value{value.BigInt(int64(i)), value.BigInt(int64(i % 3))})
	}
	scan := &plan.Scan{Table: "stdin", Cols: in.Columns}
	g := &plan.Column{Index: 1, Name: "g", Typ: value.BigIntType}
	z := lit(value.Double(625.720304108054), value.DoubleType)
	first := cmp(g, plan.Eq, lit(0))
	filtered := func(name string) plan.AggCall {
		c := agg(name, z)
		c.Filter = first
		return c
	}
	// over is a query in FROM whose select list is z and k.
	over := func(k plan.Expr) *plan.Scan {
		cols := []value.Field{{Name: "x", Type: value.DoubleType}, {Name: "k", Type: k.Type()}}
		return &plan.Scan{Table: "t", Cols: cols, From: &plan.Project{Input: scan, Items: []plan.Item{{Name: "x", Expr: z}, {Name: "k", Expr: k}}}}
	}
	x := &plan.Column{Index: 0, Name: "x", Typ: value.DoubleType}
	k := func(t value.Type) *plan.Column { return &plan.Column{Index: 1, Name: "k", Typ: t} }
	null, b := lit(nil), lit("b")
	const (
		atOnce   = "3128601.52054027"
		eachRow  = "3128601.5205404907"
		kept     = "1043075.746948126"
		keptEach = "1043075.7469481685"
	)
	cases := []struct {
		name, sql string
		root      *plan.Aggregate
		want      string
	}{
		{"null", "select sum(z) from stdin group by null",
			groupsOf(scan, []plan.Expr{null}, agg("sum", z)), atOnce},
		{"avg", "select avg(z) from stdin group by null",
			groupsOf(scan, []plan.Expr{null}, agg("avg", z)), "625.720304108054"},
		{"a condition that TRUE decides", "select sum(z) from stdin group by g is null or true",
			groupsOf(scan, []plan.Expr{or(&plan.IsNull{X: g}, lit(true))}, agg("sum", z)), atOnce},
		{"in the rows that where keeps", "select sum(z) from stdin where g = 0 group by null",
			groupsOf(&plan.Filter{Input: scan, Cond: first}, []plan.Expr{null}, agg("sum", z)), kept},
		{"but with filter one row at a time", "select sum(z) filter (where g = 0) from stdin group by null",
			groupsOf(scan, []plan.Expr{null}, filtered("sum")), keptEach},
		{"so does avg with filter", "select avg(z) filter (where g = 0) from stdin group by null",
			groupsOf(scan, []plan.Expr{null}, filtered("avg")), "625.7203041080795"},
		{"a text of one byte is hashed perfectly", "select sum(z) from stdin group by 'b'",
			groupsOf(scan, []plan.Expr{b}, agg("sum", z)), eachRow},
		{"unless a NULL is beside it", "select sum(z) from stdin group by null, 'b'",
			groupsOf(scan, []plan.Expr{null, b}, agg("sum", z)), atOnce},
		{"a constant column of a query in FROM", "select sum(x) from (select z as x, null as k from stdin) as t group by k",
			groupsOf(over(null), []plan.Expr{k(value.NullType)}, agg("sum", x)), atOnce},
		{"that is a text of one byte", "select sum(x) from (select z as x, 'b' as k from stdin) as t group by k",
			groupsOf(over(b), []plan.Expr{k(value.VarcharType)}, agg("sum", x)), eachRow},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Execute(&plan.Query{Root: all(c.root)}, in, nil)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			rows := got.Table.Rows
			if len(rows) != 1 {
				t.Fatalf("%s: %d rows, want 1", c.sql, len(rows))
			}
			if got := strconv.FormatFloat(rows[0][len(rows[0])-1].Float64(), 'f', -1, 64); got != c.want {
				t.Errorf("%s = %s, want %s", c.sql, got, c.want)
			}
		})
	}
}

// Which constant keys DuckDB keeps in a perfect hash table, where it adds the
// rows one at a time, as DuckDB 2.0.1 answered for six rows of
// sum(0.3::double): 1.8 where it does, 1.7999999999999998 where it adds them at
// once.
func TestPerfectlyHashed(t *testing.T) {
	dec := func(width uint8) value.Type { return value.DecimalOf(width, 1) }
	cases := []struct {
		name string
		keys []value.Type
		vals []value.Value
		want bool
	}{
		{"an integer", []value.Type{value.IntegerType}, []value.Value{value.Integer(5)}, true},
		{"a HUGEINT", []value.Type{value.HugeIntType}, []value.Value{value.HugeInt(0, 5)}, true},
		{"a DECIMAL of 18 digits", []value.Type{dec(18)}, []value.Value{value.Decimal(0, 15, 1)}, true},
		{"one of 19", []value.Type{dec(19)}, []value.Value{value.Decimal(0, 15, 1)}, false},
		{"a date", []value.Type{value.DateType}, []value.Value{value.Date(20454)}, true},
		{"a text of one byte", []value.Type{value.VarcharType}, []value.Value{value.Varchar("b")}, true},
		{"of none", []value.Type{value.VarcharType}, []value.Value{value.Varchar("")}, false},
		{"of two", []value.Type{value.VarcharType}, []value.Value{value.Varchar("é")}, false},
		{"a NULL of an integer", []value.Type{value.IntegerType}, []value.Value{value.Null}, false},
		{"a BOOLEAN", []value.Type{value.BooleanType}, []value.Value{value.Boolean(true)}, false},
		{"a DOUBLE", []value.Type{value.DoubleType}, []value.Value{value.Double(2.5)}, false},
		{"an integer beside a BOOLEAN", []value.Type{value.IntegerType, value.BooleanType}, []value.Value{value.Integer(5), value.Boolean(true)}, false},
		{"six integers", slices.Repeat([]value.Type{value.IntegerType}, 6), slices.Repeat([]value.Value{value.Integer(5)}, 6), true},
		{"seven", slices.Repeat([]value.Type{value.IntegerType}, 7), slices.Repeat([]value.Value{value.Integer(5)}, 7), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			keys := make([]plan.Expr, len(c.keys))
			for i, typ := range c.keys {
				keys[i] = &plan.Const{Value: c.vals[i], Typ: typ}
			}
			if got := perfectlyHashed(keys, c.vals); got != c.want {
				t.Errorf("perfectlyHashed = %v, want %v", got, c.want)
			}
		})
	}
}

// DuckDB unnests each block of 2,048 rows of the input on its own, and starts a
// new block of the rows that it makes with the next one (run.unnestBlocks). Each
// expectation is what DuckDB 2.0.1 answered for the SQL in sql, over the 5,000
// rows {"id": i, "tags": t} with t [4], [1, 2, 3] and [] for i % 3 of 0, 1 and
// 2, with z for 625.720304108054::double. Counted through the 6,668 rows as one,
// the sum would end in 9045 and the average in 054.
func TestExecute_AConstantInBlocksOfAnUnnest(t *testing.T) {
	in := value.Table{Columns: []value.Field{{Name: "id", Type: value.BigIntType}, {Name: "tags", Type: value.ListOf(value.BigIntType)}}}
	lists := [][]value.Value{{value.BigInt(4)}, {value.BigInt(1), value.BigInt(2), value.BigInt(3)}, nil}
	for i := range 5000 {
		in.Rows = append(in.Rows, []value.Value{value.BigInt(int64(i)), value.List(lists[i%3])})
	}
	scan := &plan.Scan{Table: "stdin", Cols: in.Columns}
	z := lit(value.Double(625.720304108054), value.DoubleType)
	elems := fromUnnest(scan, 1, "u", false)
	over := &plan.Scan{Table: "q", Cols: []value.Field{{Name: "x", Type: value.DoubleType}},
		From: &plan.Project{Input: elems, Items: []plan.Item{{Name: "x", Expr: z}}}}
	x := &plan.Column{Index: 0, Name: "x", Typ: value.DoubleType}
	cases := []struct {
		name, sql string
		root      *plan.Aggregate
		want      string
	}{
		{"blocks of 2,048 and 684, 2,048 and 681, and 1,207 rows", "select sum(z), avg(z) from stdin, unnest(tags) as u(v)",
			groupsOf(elems, nil, agg("sum", z), agg("avg", z)),
			"a1 DOUBLE | a2 DOUBLE\n4172302.987792504 | 625.7203041080539"},
		{"through a query in FROM", "select sum(x) from (select z as x from stdin, unnest(tags) as u(v)) as q",
			groupsOf(over, nil, agg("sum", x)),
			"a1 DOUBLE\n4172302.987792504"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Execute(&plan.Query{Root: all(c.root)}, in, nil)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if got := shown(t, got.Table); got != c.want {
				t.Errorf("%s:\n%s\nwant:\n%s", c.sql, got, c.want)
			}
		})
	}
}
