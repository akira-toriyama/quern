package gen

import (
	"encoding/json/jsontext"
	"fmt"
	goast "go/ast"
	"go/parser"
	"go/token"
	"io"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/parse"
	"github.com/akira-toriyama/quern/test/compare"
	"github.com/akira-toriyama/quern/test/oracle"
)

// quern reads every query, so none of them is `sql-syntax`. DuckDB says the same
// of them in the runs of the program.
func TestNew_QuernReadsTheSQL(t *testing.T) {
	for i := range 5000 {
		c := New(1, i)
		if _, err := parse.Parse(c.SQL()); err != nil {
			t.Fatalf("case %d: %v\n%s", i, err, c.SQL())
		}
	}
}

// quern stops with type-mismatch or sql-syntax only at a mistake that the generator
// made on purpose. It stopped at `coalesce(d, '-') = 'Z'` when the generator took the
// coalesce for a text and d was the alias of a date that the query calculates,
// which stays a date (D-022 in docs/duckdb-differences.md).
func TestNew_OnlyAMistakeStops(t *testing.T) {
	for i := range 6000 {
		c := New(7, i)
		if c.Error != "" {
			continue
		}
		if out, _ := compare.QuernWarnings(strings.NewReader(c.Input()), c.SQL()); out.Kind == string(diag.TypeMismatch) || out.Kind == string(diag.SQLSyntax) {
			t.Fatalf("case %d: %s\n%s\n%s", i, out.Stderr, c.Input(), c.SQL())
		}
	}
}

// An operand that only the form for DuckDB names apart stays: without the text,
// `coalesce({0}::varchar, {1+})` is no SQL.
func TestSmaller_KeepsTheOperandsOfTheFormForDuckDB(t *testing.T) {
	date, text, empty := leaf(scalar(kDate), "d"), leaf(scalar(kText), "'-'"), leaf(scalar(kText), "''")
	forDuckDB := func(n *node) []string {
		var out []string
		for _, less := range n.smaller() {
			out = append(out, less.sql(anyLevel, true))
		}
		return out
	}
	cases := []struct {
		n    *node
		want []string
	}{
		{call(scalar(kText), "coalesce({0+})", date, text).inDuckDB("D-022", "coalesce({0}::varchar, {1+})"), []string{"'-'"}},
		{call(scalar(kText), "coalesce({0+})", date, text, empty).inDuckDB("D-022", "coalesce({0}::varchar, {1+})"),
			[]string{"'-'", "''", "coalesce(d::varchar, '')", "coalesce(d::varchar, '-')"}},
		{call(scalar(kText), "coalesce({0+})", text, empty), []string{"'-'", "''", "coalesce('')", "coalesce('-')"}},
	}
	for _, c := range cases {
		if got := forDuckDB(c.n); !slices.Equal(got, c.want) {
			t.Errorf("the smaller forms of %s are %q, want %q", c.n.sql(anyLevel, false), got, c.want)
		}
	}
}

func TestNew_TheNumberGivesTheCase(t *testing.T) {
	for _, i := range []int{0, 7, 21, 4000} {
		a, b := New(3, i), New(3, i)
		if a.Input() != b.Input() || a.SQL() != b.SQL() || a.DuckDB() != b.DuckDB() {
			t.Errorf("case %d is not the same twice:\n%s\n%s", i, a.SQL(), b.SQL())
		}
	}
	if New(3, 1).SQL() == New(4, 1).SQL() {
		t.Error("another seed gives the same query")
	}
}

// A rule that nothing fits any more would go missing without a sign.
//
// A change of any rule changes the choices after it, so a form can be missing
// from the first n cases by chance. Only the forms that are missing are looked
// for further, up to most. The rarest forms come in at least 6 of the first 8,000
// cases of each of the seeds 1 to 5 (measured on 2027-01-01): a list after IN
// beside nulls in an aggregate or a key (inAFold), a date of D-022 in a lambda,
// and " for x, in ". A form that comes in 3 of 8,000 is missing from 24,000 cases
// once in 8,000 runs. A form that few inputs or queries fit goes first where it
// fits, so that it does not become rarer than that.
func TestNew_MakesEveryForm(t *testing.T) {
	const n, most = 8000, 24000
	made := map[string]int{}
	count := func(c *Case) {
		sql := strings.ToLower(c.SQL())
		for _, form := range slices.Concat(forms, groups, unnests, eaches, lambdas) {
			if strings.Contains(sql, form) {
				made[form]++
			}
		}
		for _, id := range c.Differences() {
			made[id]++
		}
		for _, form := range c.failures() {
			made["fails: "+form]++
		}
		if !c.query.where.all(func(n *node) bool { return !n.place || n.typ.kind != kNull }) {
			made["a condition that reads a column of nulls"]++
		}
		for _, form := range groupForms(c) {
			made[form]++
		}
		for _, form := range unnestForms(c) {
			made[form]++
		}
		for _, form := range subqueryForms(c) {
			made[form]++
		}
		for _, form := range pickForms(c) {
			made[form]++
		}
		made[c.Error]++
		made[fmt.Sprint("shape ", c.input.shape)]++
		for _, col := range c.input.columns() {
			made[fmt.Sprint("kind ", col.typ.kind)]++
		}
	}
	for i := range n {
		count(New(1, i))
	}
	want := slices.Concat(forms, groups, unnests, eaches, opensForms, subqueries, lambdas, picks, []string{
		"D-005", "D-009", "D-010", "D-013", "D-015", "D-020", "D-021", "D-022", "D-023", "D-024", "D-035", "D-042", "D-044", "D-045", "D-046", "D-047", "D-054",
		"column-not-found", "function-not-found", "type-mismatch", "zero-index", "sql-syntax",
		"shape 0", "shape 1", "shape 2",
		"fails: a constant", "fails: " + inTheListWithItsValue, "fails: beside a column of nulls",
		"fails: beside a place in a column of nulls", "fails: of a column", "fails: to_timestamp of a column", "fails: " + inAFold,
		"a condition that reads a column of nulls",
		"fails: " + unreadColumn, "fails: " + droppedRow, "fails: " + unreadWith, "fails: " + existsList,
		"planted: " + unreadColumn, "planted: " + droppedRow, "planted: " + unreadWith, "planted: " + existsList,
	})
	for k := kNull; k <= kMixed; k++ {
		want = append(want, fmt.Sprint("kind ", k))
	}
	missing := func() []string {
		return slices.DeleteFunc(slices.Clone(want), func(form string) bool { return made[form] > 0 })
	}
	for i := n; i < most && len(missing()) > 0; i++ {
		count(New(1, i))
	}
	for _, form := range missing() {
		t.Errorf("%q is in none of %d cases", form, most)
	}
	if testing.Verbose() {
		for _, form := range want {
			t.Logf("%5d %s", made[form], form)
		}
	}
}

// groups is the SQL of stage 2, and what groupForms finds.
var groups = []string{
	"count(*)", "count(distinct ", "sum(", "min(", "max(", "avg(", "list(", "string_agg(", "arg_max(", "arg_min(",
	"arg_max_null(", "arg_min_null(", "any_value(", "first(", "last(", "count_if(", "bool_or(", "bool_and(", "median(", " filter (where ",
	" group by ", " group by all", " having ", "select distinct ", " order by all",
	"an aggregate", "groups", "an aggregate with distinct", "an aggregate with order by",
	"an aggregate of a column that mixes types", "an aggregate of a column of nulls", "an aggregate of a key that some rows lack",
	"median of an element of a column of nulls",
	"a key that is an expression", "a key by its number", "a key by its alias",
	"a key of a column that mixes types", "a key of a column of nulls", "a key that some rows lack",
	"a column outside the groups", "a place in a column outside the groups", "a field of a column of nulls outside the groups",
	"group by all of constants alone", "a key below the other of and and or", "a having that is a key",
}

// groupForms are the forms of groups and aggregates in the case.
func groupForms(c *Case) []string {
	var out []string
	add := func(form string, ok bool) {
		if ok && !slices.Contains(out, form) {
			out = append(out, form)
		}
	}
	lacked := func(n *node) bool {
		return n.reads != "" && slices.ContainsFunc(c.input.rows, func(r value) bool {
			return !slices.ContainsFunc(r.members, func(m member) bool { return m.key == n.reads })
		})
	}
	q := c.query
	q.each(func(n *node) bool {
		if a := n.call; a != nil {
			add("an aggregate", true)
			add("an aggregate with distinct", a.distinct)
			add("an aggregate with order by", len(a.order) > 0)
			for _, arg := range a.args {
				add("an aggregate of a column that mixes types", arg.typ.kind == kMixed)
				add("an aggregate of a column of nulls", arg.place && arg.typ.kind == kNull)
				add("an aggregate of a key that some rows lack", lacked(arg))
				add("median of an element of a column of nulls", a.name == "median" && nullElement(arg))
			}
		}
		return true
	})
	add("groups", len(q.group) > 0)
	for _, k := range q.group {
		add("a key that is an expression", k.item < 0 && !q.groupAll)
		add("a key by its number", k.item >= 0 && !k.byAlias && !q.groupAll)
		add("a key by its alias", k.byAlias && !q.groupAll)
		add("a key of a column that mixes types", k.expr.typ.kind == kMixed)
		add("a key of a column of nulls", k.expr.place && k.expr.typ.kind == kNull)
		add("a key that some rows lack", lacked(k.expr))
	}
	add("a column outside the groups", q.grouped && c.Error == "sql-syntax" && c.bad != nil && c.bad.reads != "" && !c.bad.folds)
	outsidePlace := q.grouped && c.Error == "sql-syntax" && c.bad != nil && c.bad.place && len(c.bad.kids) == 1
	field := outsidePlace && c.bad.kids[0].typ.kind == kNull && strings.HasSuffix(c.bad.form, ".owner")
	add("a place in a column outside the groups", outsidePlace && !field)
	add("a field of a column of nulls outside the groups", field)
	add("group by all of constants alone", q.groupAll && len(q.group) == 0 && q.having == nil &&
		!slices.ContainsFunc(q.items, func(it item) bool { return it.expr.aggregated() }))
	isKey := func(n *node) bool { return slices.ContainsFunc(q.group, func(k groupKey) bool { return k.expr == n }) }
	q.each(func(n *node) bool {
		add("a key below the other of and and or", logic(n) && slices.ContainsFunc(n.kids, func(kid *node) bool {
			return logic(kid) && kid.form != n.form && isKey(kid)
		}))
		return true
	})
	add("a having that is a key", q.having != nil && logic(q.having) && isKey(q.having))
	return out
}

// forms is the SQL of stage 1.
var forms = []string{
	"select *", "* exclude (", "from stdin select", "from stdin as t", "from stdin.", ", from stdin",
	" = ", " == ", " != ", " <> ", " < ", " <= ", " > ", " >= ", " and ", " or ", "not ", " in (", " not in (", "contains('",
	" is null", " is not null", " isnull", " notnull", " is true", " is not true", " is false", " is not false",
	" is distinct from ", " is not distinct from ", " like ", " not like ", " ilike ", " not ilike ", " escape '",
	" = any(", "list_contains(", "len(", "coalesce(", "[1]", "[-1]", ".owner",
	"::date", "::timestamp", "::timestamptz", "::varchar", "::double", "::bigint", "::integer", "::hugeint", "::decimal(", "::numeric",
	"::boolean", "::time ", "::uuid", " as double)", " as int)", " as decimal(", " as bool)", " as time)", " as uuid)", " as datetime)",
	"date '", "time '", "timestamp '", "cast(", "try_cast(", " strptime(", "try_strptime(",
	"date_trunc(", "datetrunc(", "date_diff(", "datediff(", "date_part(", "datepart(", "strftime(", "to_timestamp(",
	"dayofmonth(", "nanosecond(", "yearweek(", "isodow(", "julian(", "timezone_minute(", "epoch_ns(", "last_day(", "monthname(",
	" order by ", " desc", " nulls first", " nulls last", " limit ", " offset ",
	"1 = 1", "1 = 2", "'a' = 'a'", "cast(null as boolean)",
	"->>'", "->>0", "->>-1", " ->> '$.", "->>'/", "'->>'$'", "->'$'->>'", "json_extract(", "to_json(",
}

func TestInfer(t *testing.T) {
	mixed := func(numeric, deep bool) *typ { return &typ{kind: kMixed, numeric: numeric, deep: deep} }
	cases := []struct {
		name   string
		values []value
		want   *typ
	}{
		{"only null", []value{null, null}, scalar(kNull)},
		{"whole numbers", []value{number("1"), null}, scalar(kInt)},
		{"both signs", []value{number("1"), number("-1")}, scalar(kHuge)},
		{"2^63", []value{number("9223372036854775808")}, scalar(kHuge)},
		{"a fraction", []value{number("1"), number("1.5")}, scalar(kDouble)},
		{"numbers in strings", []value{text("10"), text("007")}, &typ{kind: kText, numeric: true}},
		{"dates", []value{text("2026-12-14"), null}, scalar(kDate)},
		{"no such day", []value{text("2026-02-30")}, scalar(kText)},
		{"a date and a text", []value{text("2026-12-14"), text("soon")}, scalar(kText)},
		{"offsets", []value{text("2026-12-14T00:00:00Z"), text("2026-12-14T00:00:00+09:00")}, scalar(kStampTZ)},
		{"an offset in one row", []value{text("2026-12-14T00:00:00Z"), text("2026-12-14T00:00:00")}, scalar(kText)},
		{"empty lists", []value{list(), null}, &typ{kind: kList, elem: scalar(kNull)}},
		{"a mix", []value{number("1"), text("x")}, mixed(false, false)},
		{"a mix of numbers", []value{number("1"), text("10")}, mixed(true, false)},
		{"a mix with a list", []value{text("x"), list(text("y"))}, mixed(false, true)},
	}
	for _, c := range cases {
		if got := infer(c.values); !got.equal(c.want) {
			t.Errorf("%s: infer gives %+v, want %+v", c.name, got, c.want)
		}
	}
}

// The first element of a list in a column that mixes types has the type of its
// values, and that of any JSON in an operand that holds no values, as an alias.
// Without the check, seed 3134 makes such a case (52586) of 100,000: `select size
// "条件" from stdin where false = any(list_filter("条件", lambda x: x.count[1] in
// (0)))`, where x.count[1] is 'it's'. The generator converts it to DOUBLE for
// DuckDB (asNumber), and DuckDB refuses the query.
func TestExpand_TheFirstOfAList(t *testing.T) {
	lists := &typ{kind: kMixed, deep: true}
	for _, tc := range []struct {
		name   string
		values []value
		want   *typ
	}{
		{"a text", []value{list(text("10")), list(text("it's")), number("5")}, &typ{kind: kMixed}},
		{"numbers", []value{list(text("10")), list(number("1"), text("x")), null}, &typ{kind: kMixed, numeric: true}},
		{"a list", []value{list(list(text("x"))), list(number("1"))}, &typ{kind: kMixed, numeric: true, deep: true}},
		{"no values", nil, &typ{kind: kMixed, deep: true}},
	} {
		var out []operand
		(&maker{}).expand(operand{node: leaf(lists, "a"), values: tc.values}, 1, &out)
		at := slices.IndexFunc(out, func(o operand) bool { return o.node.form == "{0}[1]" })
		if at < 0 {
			t.Fatalf("%s: no [1] among %d places", tc.name, len(out))
		}
		if got := out[at].node.typ; !got.equal(tc.want) {
			t.Errorf("%s: [1] has the type %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// In a mix, quern keeps the spelling of a number and DuckDB does not, so a text
// test of 2.50 would look like a bug of quern.
func TestNew_AMixHasNoNumberThatDuckDBSpellsAnew(t *testing.T) {
	anew := regexp.MustCompile(`(^|[:,\[])(2\.50|1e3)($|[,}\]])`)
	mixes := 0
	for i := range 6000 {
		in := New(1, i*perInput).input
		g := &maker{r: rand.New(rand.NewPCG(1, 1)), in: in, cols: in.columns(), table: "stdin"}
		for _, o := range g.places() {
			if o.kind() != kMixed {
				continue
			}
			mixes++
			for _, v := range o.values {
				if anew.MatchString(v.json()) {
					t.Fatalf("%s is %s in\n%s", o.node.sql(anyLevel, false), v.json(), in.json())
				}
			}
		}
	}
	if mixes == 0 {
		t.Error("no input has a mix")
	}
}

func result(rows ...string) *compare.Output {
	return compare.Read("id\n"+strings.Join(append(rows, ""), "\n"), "", 0)
}

func stop(kind string) *compare.Output {
	return &compare.Output{Kind: kind, Stderr: "why\n"}
}

// caseOf is a case with one column id, and the condition if there is one.
func caseOf(where *node) *Case {
	in := &input{rows: []value{
		object(member{"id", number("1")}, member{"n", number("5")}),
		object(member{"id", number("2")}, member{"n", null}),
		object(member{"id", number("3")}, member{"n", number("7")}),
	}}
	id := leaf(scalar(kInt), "id")
	id.reads = "id"
	return &Case{input: in, query: &query{items: []item{{expr: id}}, where: where}}
}

func TestJudge(t *testing.T) {
	plain := caseOf(nil)
	listed := caseOf(nil)
	listed.input.shape, listed.input.place = nested, []string{"tasks"}
	mistake := caseOf(nil)
	mistake.Error = "column-not-found"
	stopped := caseOf(nil)
	stopped.Error, stopped.stops = "type-mismatch", "D-020"

	bad := func(form string) *node {
		n := leaf(scalar(kBool), "cast('zz' as date) is null")
		n.fails = form
		return n
	}
	fails := caseOf(bad("a constant"))
	failsInAnd := caseOf(op(andLevel, scalar(kBool), "{0} and {1}", []int{andLevel}, bad("a constant"), leaf(scalar(kBool), "id > 1")))
	failsInIn := caseOf(bad(inTheListWithItsValue))
	failsInAFold := caseOf(bad(inAFold))
	converts := &oracle.Result{Err: "Conversion Error: invalid date field format"}
	// A query of WITH that no query reads, with a conversion that fails, which
	// neither has to compute, and one beside a constant that fails.
	unread := caseOf(nil)
	unread.query.with = []*withQuery{{name: "base", query: &query{items: []item{{expr: bad(unreadWith), alias: "p"}}}}}
	unreadAndMore := caseOf(bad("a constant"))
	unreadAndMore.query.with = unread.query.with

	// An aggregate with a lambda in it in the body of another one, which DuckDB
	// refuses with an internal error (D-056), and that beside a constant that
	// fails.
	inBody := func() item {
		list := &typ{kind: kList, elem: scalar(kInt)}
		marks := leaf(list, "marks")
		inner := call(list, "list_filter({0}, lambda y: {1})", marks, leaf(scalar(kBool), "y > 1"))
		inner.picks = &lambdaPick{}
		sum := call(scalar(kInt), "sum(len({0}))", inner)
		sum.folds = true
		outer := call(list, "list_filter({0}, lambda x: {1})", marks, op(comparisonLevel, scalar(kBool), "{0} > 1", []int{memberLevel}, sum))
		outer.picks = &lambdaPick{}
		return item{expr: outer, alias: "k"}
	}
	pickInPick := caseOf(nil)
	pickInPick.query.items = append(pickInPick.query.items, inBody())
	pickInPickFails := caseOf(bad("a constant"))
	pickInPickFails.query.items = append(pickInPickFails.query.items, inBody())
	internal := &oracle.Result{Err: "INTERNAL Error: BoundReferenceExpression should not be used here yet!\n\nStack Trace:\n\n0 duckdb"}

	right := &oracle.Result{Columns: []oracle.Column{{Name: "id", Type: "BIGINT"}}}
	for _, n := range []string{"1", "2"} {
		right.Rows = append(right.Rows, []jsontext.Value{jsontext.Value(n)})
	}
	refused := &oracle.Result{Err: "Binder Error: no"}

	cases := []struct {
		name  string
		c     *Case
		right *oracle.Result
		got   *compare.Output
		want  Class
	}{
		{"the same rows", plain, right, result("1", "2"), Same},
		{"another order without ORDER BY", plain, right, result("2", "1"), Same},
		{"a row less", plain, right, result("1"), ToFix},
		{"a listed difference", listed, right, result("1", "2"), Listed},
		{"a wrong row beside a listed difference", listed, right, result("1", "3"), ToFix},
		{"not supported", plain, right, stop("unsupported-syntax"), Unsupported},
		{"an error of quern alone", plain, right, stop("sql-syntax"), ToFix},
		{"a panic", plain, right, &compare.Output{Broken: "it panics"}, ToFix},
		{"SQL that DuckDB refuses", plain, refused, result("1", "2"), Mistake},
		{"SQL that DuckDB refuses and quern does not support", plain, refused, stop("unsupported-syntax"), Mistake},
		{"both refuse", mistake, refused, stop("column-not-found"), Same},
		{"both refuse, for another reason", mistake, refused, stop("internal"), ToFix},
		{"only DuckDB refuses", mistake, refused, result("1", "2"), ToFix},
		{"a mistake that DuckDB does not see", mistake, right, stop("column-not-found"), Mistake},
		{"a listed stop", stopped, right, stop("type-mismatch"), Listed},
		{"a listed stop that is missing", stopped, right, result("1", "2"), ToFix},
		{"both stop to convert", fails, converts, stop("conversion"), Same},
		{"neither stops to convert", fails, right, result("1", "2"), Same},
		{"neither stops to convert, with a wrong row", fails, right, result("1"), ToFix},
		{"only DuckDB stops to convert", fails, converts, result("1", "2"), ToFix},
		{"only DuckDB stops to convert in a side of an AND", failsInAnd, converts, result("1", "2"), Listed},
		{"only quern stops to convert", fails, right, stop("conversion"), QuernStops},
		{"only quern stops to convert, in a side of an AND", failsInAnd, right, stop("conversion"), QuernStops},
		{"only quern stops to convert in a list with its value", failsInIn, right, stop("conversion"), Listed},
		{"only DuckDB stops to convert in a list with its value", failsInIn, converts, result("1", "2"), ToFix},
		{"only DuckDB stops to convert in a list in a fold", failsInAFold, converts, result("1", "2"), Listed},
		{"only quern stops to convert in a list in a fold", failsInAFold, right, stop("conversion"), QuernStops},
		{"quern stops for another reason than to convert", fails, right, stop("type-mismatch"), ToFix},
		{"quern does not support a query with a conversion", fails, converts, stop("unsupported-syntax"), Unsupported},
		{"quern stops for another reason, and DuckDB to convert", fails, converts, stop("type-mismatch"), Mistake},
		{"DuckDB refuses a query with a conversion", fails, refused, stop("conversion"), Mistake},
		{"a conversion that does not fail stops quern", plain, right, stop("conversion"), ToFix},
		{"a conversion that does not fail stops DuckDB", plain, converts, stop("conversion"), Mistake},
		{"neither computes a conversion that it need not", unread, right, result("1", "2"), Same},
		{"only quern computes a conversion that it need not", unread, right, stop("conversion"), ToFix},
		{"only DuckDB computes a conversion that it need not", unread, converts, result("1", "2"), ToFix},
		{"both compute a conversion that they need not", unread, converts, stop("conversion"), Same},
		{"only quern stops beside another conversion", unreadAndMore, right, stop("conversion"), QuernStops},
		{"DuckDB refuses a listed form that quern runs", pickInPick, internal, result("1", "2"), Listed},
		{"DuckDB refuses a listed form that quern does not support", pickInPick, internal, stop("unsupported-syntax"), Unsupported},
		{"DuckDB refuses a listed form at which quern stops", pickInPick, internal, stop("sql-syntax"), ToFix},
		{"DuckDB refuses a listed form, and quern converts where nothing fails", pickInPick, internal, stop("conversion"), ToFix},
		{"DuckDB refuses a listed form at which quern panics", pickInPick, internal, &compare.Output{Broken: "it panics"}, ToFix},
		{"DuckDB refuses a listed form for another reason", pickInPick, refused, result("1", "2"), Mistake},
		{"DuckDB runs a listed form that it refuses elsewhere", pickInPick, right, result("1", "2"), Same},
		{"DuckDB refuses a listed form, and quern stops to convert", pickInPickFails, internal, stop("conversion"), Listed},
		{"DuckDB refuses a listed form beside a conversion that quern does not compute", pickInPickFails, internal, result("1", "2"), Listed},
		{"DuckDB stops to convert before it refuses a listed form", pickInPickFails, converts, stop("conversion"), Same},
		{"DuckDB refuses another form with the same error", plain, internal, result("1", "2"), Mistake},
	}
	for _, c := range cases {
		v := judge(c.c.expect(), c.right, c.got)
		if v.Class != c.want {
			t.Errorf("%s: %s (%s), want %s", c.name, v.Class, v.Problem, c.want)
		}
		if (v.Problem != "") != (v.Class == ToFix || v.Class == Mistake || v.Class == Unsupported) {
			t.Errorf("%s: %s with the problem %q", c.name, v.Class, v.Problem)
		}
	}

	// A stop of one of the two that a listed difference lets has the rule of
	// listedStop that found it, which -rules prints, and so has a query that
	// DuckDB refuses as one lets it, with the rule of listedRefusal.
	for _, c := range []struct {
		name       string
		c          *Case
		right      *oracle.Result
		got        *compare.Output
		stop, rule string
		refused    bool
	}{
		{"only DuckDB stops to convert in a side of an AND", failsInAnd, converts, result("1", "2"), "D-029", "andText", false},
		{"only quern stops to convert in a list with its value", failsInIn, right, stop("conversion"), "D-038", "inTheListWithItsValue", false},
		{"only DuckDB stops to convert in a list in a fold", failsInAFold, converts, result("1", "2"), "D-049", "inAFold", false},
		{"only DuckDB stops to convert", fails, converts, result("1", "2"), "", "", false},
		{"only quern stops to convert", fails, right, stop("conversion"), "", "", false},
		{"DuckDB refuses a listed form that quern runs", pickInPick, internal, result("1", "2"), "D-056", "foldOfAPickInAPick", true},
		{"DuckDB refuses a listed form, and quern stops to convert", pickInPickFails, internal, stop("conversion"), "D-056", "foldOfAPickInAPick", true},
		{"DuckDB refuses a listed form at which quern stops", pickInPick, internal, stop("sql-syntax"), "", "", false},
		{"DuckDB runs a listed form that it refuses elsewhere", pickInPick, right, result("1", "2"), "", "", false},
	} {
		if v := judge(c.c.expect(), c.right, c.got); v.Stop != c.stop || v.Rule != c.rule || v.Refused != c.refused {
			t.Errorf("%s: listed as %q by %q, refused %v, want %q by %q, refused %v", c.name, v.Stop, v.Rule, v.Refused, c.stop, c.rule, c.refused)
		}
	}
}

// The rule of each refusal that listedRefusal returns is named in its comment, in
// parentheses, as -rules says, and is no rule of listedStop. Its difference is
// one of refusals, which a list can name.
func TestListedRefusal_RulesAreInItsComment(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "case.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, decl := range file.Decls {
		f, ok := decl.(*goast.FuncDecl)
		if !ok {
			continue
		}
		doc := strings.Join(strings.Fields(f.Doc.Text()), " ")
		goast.Inspect(f.Body, func(n goast.Node) bool {
			lit, ok := n.(*goast.CompositeLit)
			if !ok {
				return true
			}
			if id, ok := lit.Type.(*goast.Ident); !ok || id.Name != "refusal" {
				return true
			}
			fields := map[string]string{}
			for _, e := range lit.Elts {
				kv := e.(*goast.KeyValueExpr)
				if value, ok := kv.Value.(*goast.BasicLit); ok {
					fields[kv.Key.(*goast.Ident).Name], _ = strconv.Unquote(value.Value)
				}
			}
			found++
			if f.Name.Name != "listedRefusal" {
				t.Errorf("%s makes the refusal %q, which the comment of listedRefusal has to name", f.Name.Name, fields)
			}
			if rule := fields["rule"]; rule == "" || !strings.Contains(doc, "("+rule+")") {
				t.Errorf("the comment of listedRefusal does not name the rule (%s)", rule)
			}
			if _, ok := refusals[fields["diff"]]; !ok {
				t.Errorf("listedRefusal returns %s, which refusals does not have", fields["diff"])
			}
			return true
		})
	}
	if found != len(refusals) {
		t.Errorf("listedRefusal returns %d refusals, and refusals has %d", found, len(refusals))
	}
}

// Each rule that listedStop returns is named in its comment, in parentheses, as
// -rules says.
func TestListedStop_RulesAreInItsComment(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "case.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	var rules []string
	for _, decl := range file.Decls {
		f, ok := decl.(*goast.FuncDecl)
		if !ok || f.Name.Name != "listedStop" {
			continue
		}
		doc := f.Doc.Text()
		goast.Inspect(f.Body, func(n goast.Node) bool {
			r, ok := n.(*goast.ReturnStmt)
			if !ok || len(r.Results) != 2 {
				return true
			}
			lit, ok := r.Results[1].(*goast.BasicLit)
			if !ok {
				t.Errorf("listedStop returns a rule that is no string: %T", r.Results[1])
				return true
			}
			rule, _ := strconv.Unquote(lit.Value)
			if rule == "" {
				return true
			}
			rules = append(rules, rule)
			if !strings.Contains(strings.Join(strings.Fields(doc), " "), "("+rule+")") {
				t.Errorf("the comment of listedStop does not name the rule (%s)", rule)
			}
			return true
		})
	}
	if len(rules) < 10 {
		t.Errorf("listedStop returns the rules %q, want each of its cases", rules)
	}
	if len(slices.Compact(slices.Sorted(slices.Values(rules)))) != len(rules) {
		t.Errorf("two cases of listedStop return the same rule: %q", rules)
	}
}

func TestReport_ProblemsOfOneCount(t *testing.T) {
	r, b := Report{Problems: map[string]int{"c": 1, "b": 1, "a": 1, "d": 2}}, strings.Builder{}
	if r.Write(&b); !strings.HasSuffix(b.String(), "      2 x d\n      1 x a\n      1 x b\n      1 x c\n") {
		t.Errorf("problems of one count are not in the order of their text, which a map does not settle:\n%s", b.String())
	}
}

// answers is an engine that knows the result of some queries.
type answers map[string]*compare.Output

func (a answers) run(_ io.Reader, sql string) (*compare.Output, []quern.Warning) {
	if out := a[sql]; out != nil {
		return out, nil
	}
	return stop("unsupported-syntax"), nil
}

func condition() *node {
	n := leaf(scalar(kInt), "n")
	n.reads = "n"
	return op(comparisonLevel, scalar(kBool), "{0} > {1}", []int{memberLevel}, n, leaf(scalar(kInt), "6"))
}

func TestPartition(t *testing.T) {
	c := caseOf(condition())
	right := answers{
		"select id from stdin":                         result("1", "2", "3"),
		"select id from stdin where n > 6":             result("3"),
		"select id from stdin where not n > 6":         result("1"),
		"select id from stdin where (n > 6) is null":   result("2"),
		"select id from stdin where n > 6 is null":     result("2"),
		"select id from stdin where not (n > 6)":       result("1"),
		"select id from stdin where not n > 6 limit 1": result("1"),
	}
	if problem, ran := Partition(right.run, c); problem != "" || !ran {
		t.Errorf("the right results: %q, ran %v", problem, ran)
	}
	right["select id from stdin where not n > 6"] = result("1", "2")
	if problem, _ := Partition(right.run, c); !strings.Contains(problem, "are not the whole") {
		t.Errorf("NOT of a NULL keeps the row, and Partition says %q", problem)
	}
	delete(right, "select id from stdin where not n > 6")
	if problem, ran := Partition(right.run, c); problem != "" || ran {
		t.Errorf("a query that quern does not run: %q, ran %v", problem, ran)
	}
	if _, ran := Partition(right.run, caseOf(nil)); ran {
		t.Error("a query without WHERE has no parts")
	}
}

func TestDropped(t *testing.T) {
	const sql = "select id from stdin where n > 6"
	cases := []struct {
		name    string
		warning quern.Warning
		want    string
	}{
		{"right", quern.Warning{Rows: 1, Hint: "coalesce(n, 9) > 6"}, ""},
		{"a wrong number", quern.Warning{Rows: 2, Hint: "coalesce(n, 9) > 6"}, "counts 2 rows, and its query has 1 more"},
		{"no hint", quern.Warning{Rows: 1}, "does not say what to change"},
		{"a hint that does not run", quern.Warning{Rows: 1, Hint: "n >"}, "does not run"},
	}
	for _, c := range cases {
		engine := func(in io.Reader, asked string) (*compare.Output, []quern.Warning) {
			w := c.warning
			w.Kind = diag.RowsDroppedByNull
			w.Span = &diag.Span{Offset: strings.Index(sql, "n > 6"), Length: len("n > 6")}
			known := answers{sql: result("3"), "select id from stdin where coalesce(n, 9) > 6": result("2", "3")}
			out, _ := known.run(in, asked)
			return out, []quern.Warning{{Kind: diag.NoRowsMatched}, w}
		}
		limited := caseOf(condition()).with(func(q *query) { q.limit = "1" })
		problem, checked := Dropped(engine, limited)
		if checked != 1 || (problem == "") != (c.want == "") || !strings.Contains(problem, c.want) {
			t.Errorf("%s: %q after %d warnings, want %q", c.name, problem, checked, c.want)
		}
	}
}

// A warning about the WHERE of a query in FROM or of WITH is checked on that
// query alone, without its LIMIT, after the queries of WITH before it: the WHERE
// around it drops rows too. A query with DISTINCT is left out.
func TestDropped_AQueryInAQuery(t *testing.T) {
	inner := func() *query {
		q := caseOf(condition()).query
		q.limit = "1"
		return q
	}
	key := leaf(scalar(kInt), "id")
	key.reads = "id"
	outer := op(comparisonLevel, scalar(kBool), "{0} <> {1}", []int{memberLevel}, key, leaf(scalar(kInt), "3"))
	inFrom := caseOf(outer)
	inFrom.query.source = &fromQuery{query: inner(), alias: "sub"}
	first := &withQuery{name: "a", query: inner()}
	second := &withQuery{name: "b", query: inner()}
	second.query.source, second.query.where = &fromQuery{with: first}, condition()
	ofWith := caseOf(outer)
	ofWith.query.with = []*withQuery{first, second}
	ofWith.query.source = &fromQuery{with: second}
	read := &withQuery{name: "a", query: inner()}
	overWith := caseOf(outer)
	overWith.query.with = []*withQuery{read}
	overWith.query.source = &fromQuery{query: inner(), alias: "sub"}
	overWith.query.source.query.source = &fromQuery{with: read}
	distinct := caseOf(outer)
	distinct.query.source = &fromQuery{query: inner(), alias: "sub"}
	distinct.query.source.query.distinct = true
	for _, tc := range []struct {
		name  string
		c     *Case
		sql   string
		alone map[string]*compare.Output
		rows  int
		want  string
	}{
		{
			"a query in FROM", inFrom, "select id from (select id from stdin where n > 6) as sub where id <> 3",
			map[string]*compare.Output{
				"select id from stdin where n > 6":              result("3"),
				"select id from stdin where coalesce(n, 9) > 6": result("2", "3"),
			}, 1, "",
		},
		{
			"a wrong number", inFrom, "select id from (select id from stdin where n > 6) as sub where id <> 3",
			map[string]*compare.Output{
				"select id from stdin where n > 6":              result("3"),
				"select id from stdin where coalesce(n, 9) > 6": result("2", "3"),
			}, 2, "counts 2 rows, and its query has 1 more",
		},
		{
			"a query of WITH that reads another one", ofWith,
			"with a as (select id from stdin where n > 6), b as (select id from a where n > 6) select id from b where id <> 3",
			map[string]*compare.Output{
				"with a as (select id from stdin where n > 6) select id from a where n > 6":              result("3"),
				"with a as (select id from stdin where n > 6) select id from a where coalesce(n, 9) > 6": result("2", "3"),
			}, 1, "",
		},
		{
			"a query in FROM that reads a query of WITH", overWith,
			"with a as (select id from stdin where n > 6) select id from (select id from a where n > 6) as sub where id <> 3",
			map[string]*compare.Output{
				"with a as (select id from stdin where n > 6) select id from a where n > 6":              result("3"),
				"with a as (select id from stdin where n > 6) select id from a where coalesce(n, 9) > 6": result("2", "3"),
			}, 1, "",
		},
		{"a query with DISTINCT", distinct, "select id from (select distinct id from stdin where n > 6) as sub where id <> 3", nil, 1, ""},
	} {
		// The warning is about the last `n > 6` of the SQL.
		at := strings.LastIndex(tc.sql, "n > 6")
		engine := func(in io.Reader, asked string) (*compare.Output, []quern.Warning) {
			if asked == tc.sql {
				w := quern.Warning{Kind: diag.RowsDroppedByNull, Rows: tc.rows, Hint: "coalesce(n, 9) > 6", Span: &diag.Span{Offset: at, Length: len("n > 6")}}
				return result(), []quern.Warning{w}
			}
			return answers(tc.alone).run(in, asked)
		}
		if got := tc.c.with(func(q *query) { *q = *q.unlimited() }).SQL(); got != tc.sql {
			t.Fatalf("%s: the SQL is %s", tc.name, got)
		}
		checked := 1
		if tc.c.query.source.readOrNil().distinct {
			checked = 0
		}
		if problem, n := Dropped(engine, tc.c); n != checked || (problem == "") != (tc.want == "") || !strings.Contains(problem, tc.want) {
			t.Errorf("%s: %q after %d warnings, want %q after %d", tc.name, problem, n, tc.want, checked)
		}
	}
}

// What is left after shrinking has the problem, a small input and nothing
// besides it. The query still fits the types of its input, which can take three
// rows: an object whose keys are data has the type of each key in another row
// (keyedOf). A pick that reads the problem inside another pick stays as long as
// it is.
func TestShrink(t *testing.T) {
	found := 0
	for i := 0; found < 20; i++ {
		c := New(1, i)
		fails := func(c *Case) bool { return strings.Contains(c.SQL(), " like ") }
		if !fails(c) || c.Error != "" {
			continue
		}
		found++
		small, err := shrink(c, func(cases []*Case) (int, error) { return slices.IndexFunc(cases, fails), nil })
		if err != nil {
			t.Fatal(err)
		}
		if !fails(small) || len(small.input.rows) > 3 || len(small.query.items) != 1 || len(small.SQL()) > 200 {
			t.Errorf("case %d became\n%s\n%s", i, small.Input(), small.SQL())
		}
		for _, col := range small.input.columns() {
			at := slices.IndexFunc(c.input.columns(), func(d column) bool { return d.name == col.name })
			if was := c.input.columns()[at]; !was.typ.equal(col.typ) {
				t.Errorf("case %d: the type of %s changed", i, col.name)
			}
		}
	}
}

// The mistake that quern has to stop at stays in the query.
func TestShrink_KeepsTheMistake(t *testing.T) {
	for i := range 1000 {
		c := New(1, i)
		if c.Error == "" {
			continue
		}
		small, err := shrink(c, func([]*Case) (int, error) { return 0, nil })
		if err != nil {
			t.Fatal(err)
		}
		if !small.query.has(c.bad) {
			t.Fatalf("case %d lost its mistake: %s", i, small.SQL())
		}
	}
}

// A smaller case whose rows DuckDB may cut anywhere would fail without a bug.
func TestSmaller_LimitCutsTheSameRows(t *testing.T) {
	seen := 0
	for i := 0; seen < 20; i++ {
		c := New(1, i)
		if !c.with(func(q *query) { q.order = nil }).query.unsettled() {
			continue
		}
		seen++
		for _, d := range smaller(c) {
			if d.query.unsettled() {
				t.Fatalf("case %d: %s\nbecame %s", i, c.SQL(), d.SQL())
			}
		}
	}
}

// A key of ORDER BY that names an item by its alias or its number stands for the
// expression of an item of the smaller case too. Seed 5 made a case (59211) of
// 100,000 whose shrinking took away `"end" as steps` and kept `order by steps`
// in the form for DuckDB of "end": the key then named the column steps in quern.
func TestSmaller_KeysStandForAnItem(t *testing.T) {
	seen := 0
	for i := 0; seen < 50; i++ {
		c := New(1, i)
		if !slices.ContainsFunc(c.query.order, func(o order) bool { return o.expr != o.value }) {
			continue
		}
		seen++
		for _, d := range smaller(c) {
			for _, o := range d.query.order {
				if o.expr != o.value && !slices.ContainsFunc(d.query.items, func(it item) bool { return it.standsFor(o) }) {
					t.Fatalf("case %d: %s\nbecame %s, whose key %s stands for no item", i, c.SQL(), d.SQL(), o.expr.sql(anyLevel, false))
				}
			}
		}
	}
}

func TestJoinsAKey(t *testing.T) {
	truth := scalar(kBool)
	x, y, z := leaf(truth, "x"), leaf(truth, "y"), leaf(truth, "z")
	key := op(orLevel, truth, "{0} or {1}", []int{orLevel, orLevel + 1}, x, y)
	inParentheses := *key
	inParentheses.extra = true
	or := func(a, b *node) *node { return op(orLevel, truth, "{0} or {1}", []int{orLevel, orLevel + 1}, a, b) }
	and := func(a, b *node) *node { return op(andLevel, truth, "{0} and {1}", []int{andLevel, andLevel + 1}, a, b) }
	g := &maker{keys: []operand{{node: key}}}
	cases := []struct {
		n    *node
		want bool
	}{
		{or(key, z), true},
		{or(z, key), true},
		{or(&inParentheses, z), true},
		{and(or(key, z), z), true},
		{and(key, z), false},
		{and(z, &inParentheses), false},
		{or(x, y), false},
		{or(or(x, y), z), true},
		{or(x, z), false},
	}
	for _, c := range cases {
		if got := g.joinsAKey(c.n); got != c.want {
			t.Errorf("joinsAKey(%s) = %v, want %v", c.n.sql(anyLevel, false), got, c.want)
		}
	}
}

func TestAsksAnAlias(t *testing.T) {
	list := &typ{kind: kList, elem: scalar(kText)}
	column := func(form, key string) *node {
		n := leaf(list, form)
		n.reads, n.place = key, true
		return n
	}
	upper, lower, qualified, other := column("MARKS", "marks"), column("marks", "marks"), column("t.marks", "marks"), column("tags", "tags")
	in := func(x, l *node) *node {
		return op(anyOfLevel, scalar(kBool), "{0} = any({1})", []int{signLevel, anyLevel}, x, l)
	}
	web := leaf(scalar(kText), "'web'")
	first := op(primaryLevel, scalar(kText), "{0}[1]", []int{primaryLevel}, upper)
	folded := call(scalar(kBool), "bool_or({0})", in(web, lower))
	folded.folds = true
	cases := []struct {
		n      *node
		items  []*node
		isItem bool
		want   bool
	}{
		{in(web, lower), []*node{upper}, true, true},
		{in(web, upper), []*node{upper}, false, true},
		{call(scalar(kBool), "not {0}", in(web, lower)), []*node{upper}, true, true},
		{upper, []*node{in(web, lower)}, true, true},
		{upper, []*node{in(web, lower)}, false, false},
		{in(web, lower), []*node{lower}, true, false},
		{in(web, lower), []*node{qualified}, true, false},
		{in(web, other), []*node{upper}, true, false},
		{in(first, other), []*node{upper}, true, false},
		{folded, []*node{upper}, true, false},
	}
	for _, c := range cases {
		var items []item
		for _, n := range c.items {
			items = append(items, item{expr: n})
		}
		if got := asksAnAlias(c.n, items, c.isItem); got != c.want {
			t.Errorf("asksAnAlias(%s, %d items, %v) = %v, want %v", c.n.sql(anyLevel, false), len(items), c.isItem, got, c.want)
		}
	}
	if asksAnAlias(in(web, upper), []item{{expr: upper, alias: "k"}}, false) {
		t.Error("asksAnAlias counts an item of MARKS with an alias")
	}
}

func TestAsksTheUnnested(t *testing.T) {
	list := &typ{kind: kList, elem: scalar(kText)}
	column := func(form, key string) *node {
		n := leaf(list, form)
		n.reads, n.place = key, true
		return n
	}
	tags, upper, other := column("tags", "tags"), column("TAGS", "tags"), column("other", "other")
	in := func(x, l *node) *node {
		return op(anyOfLevel, scalar(kBool), "{0} = any({1})", []int{signLevel, anyLevel}, x, l)
	}
	web := leaf(scalar(kText), "'web'")
	first := op(primaryLevel, scalar(kText), "{0}[1]", []int{primaryLevel}, tags)
	slice := op(primaryLevel, list, "{0}[1:2]", []int{primaryLevel}, tags)
	folded := call(scalar(kBool), "bool_or({0})", in(web, tags))
	folded.folds = true
	transformed := call(list, "{0}", tags).inDuckDB("D-013", "list_transform({0}, lambda x: x->>'$')")
	cases := []struct {
		n        *node
		unnested *node
		want     bool
	}{
		{in(web, tags), tags, true},
		{in(web, upper), tags, true},
		{call(scalar(kBool), "not {0}", in(web, tags)), tags, true},
		{in(web, other), tags, false},
		{in(first, other), tags, false},
		{in(web, slice), tags, false},
		{in(web, transformed), tags, false},
		{folded, tags, false},
		{call(scalar(kBool), "list_contains({0}, {1})", tags, web), tags, false},
		{in(web, tags), nil, false},
	}
	for _, c := range cases {
		g := &maker{unnested: c.unnested}
		if got := g.asksTheUnnested(c.n); got != c.want {
			t.Errorf("asksTheUnnested(%s) beside a group by of an unnest = %v, want %v", c.n.sql(anyLevel, true), got, c.want)
		}
	}
}

// No `= any(l)` outside an aggregate is in a query that groups by unnest(l) of the
// select list: DuckDB compares with the element of the group alone there. Without
// asksTheUnnested, seed 23 makes three such cases of 100,000, as
// `select 0.3 = any(port) as k, … group by port, 1`.
func TestNew_NoAnyOverTheListOfTheGroupedUnnest(t *testing.T) {
	grouped := 0
	for _, seed := range []uint64{23} {
		for i := range 100000 {
			c := New(seed, i)
			q := c.query
			at := slices.IndexFunc(q.group, func(k groupKey) bool { return k.expr.opens })
			if at < 0 || !strings.HasPrefix(q.group[at].expr.form, "unnest(") {
				continue
			}
			grouped++
			g := &maker{unnested: q.group[at].expr.kids[0]}
			exprs := []*node{q.having}
			for _, it := range q.items {
				if !it.star {
					exprs = append(exprs, it.expr)
				}
			}
			for _, o := range q.order {
				exprs = append(exprs, o.expr)
			}
			for _, n := range exprs {
				if n != nil && g.asksTheUnnested(n) {
					t.Fatalf("seed %d, case %d: %s", seed, i, c.SQL())
				}
			}
		}
	}
	if grouped == 0 {
		t.Fatal("no case groups by an unnest")
	}
}

// The list of `= any(…)` holds no aggregate that reads no column in the form for
// DuckDB, which DuckDB computes in the query that it makes of the list, for each
// row. Without foldsNoColumn, seed 7277 makes such a case (76056) of 100,000:
// `select 3 = any(min(date_trunc('epoch', unnest))) … left join unnest(due.owner)
// on true`, which is `3 = any(min(null))` for DuckDB (D-010).
func TestNew_NoAnyOfAnAggregateOfNoColumn(t *testing.T) {
	asked := 0
	for i := range 100000 {
		c := New(7277, i)
		c.query.each(func(n *node) bool {
			if at := strings.Index(n.form, "= any({"); at >= 0 {
				asked++
				if n.kids[n.form[at+7]-'0'].foldsNoColumn() {
					t.Fatalf("case %d: %s\nin DuckDB: %s", i, c.SQL(), c.DuckDB())
				}
			}
			return true
		})
	}
	if asked == 0 {
		t.Fatal("no case has = any(…)")
	}
}

// The list of `= any(…)` holds no aggregate with a lambda or a list comprehension
// in it in the body of another one (D-056), which DuckDB refuses there with
// "column … must appear in the GROUP BY clause". Without foldsAPickInAPick, seed
// 11 makes such a case (10684) of 100,000: `'web' =
// any(list_transform(arg_max(list_filter(size.owner, lambda x: …), …), lambda x:
// arg_max(list_filter(size.owner, lambda x: coalesce(x.owner[1], …) …), …) is
// null …))`.
func TestNew_NoAnyOfAFoldOfAPickInAPick(t *testing.T) {
	asked := 0
	for i := range 100000 {
		c := New(11, i)
		c.query.each(func(n *node) bool {
			if at := strings.Index(n.form, "= any({"); at >= 0 {
				asked++
				if n.kids[n.form[at+7]-'0'].foldsAPickInAPick() {
					t.Fatalf("case %d: %s", i, c.SQL())
				}
			}
			return true
		})
	}
	if asked == 0 {
		t.Fatal("no case has = any(…)")
	}
}

// No date_diff of TIMESTAMPTZs counts the hours or the minutes from the start of
// the era or of a millennium, or to it: in Asia/Tokyo and America/New_York, that
// is before the clocks of today, which came with a change by minutes and seconds,
// and quern counts the hour and the minute that start at such a change (D-054).
// The start is in the date_diff or, by node.old, behind an alias or a column of a
// query in FROM. A start of a millennium can be in 2000, which is after the
// change, and counts too: the generator does not know the values. Without the
// check of the millennium, case 77567 of seed 41 counts the minutes from the
// year 1000: `select … datediff('minute', date_trunc('millennium',
// cast('1999-12-31' as date)), to_timestamp(n)) …`, which is one more than in
// DuckDB in Asia/Tokyo.
func TestNew_NoHoursOrMinutesFromBeforeTheClocksOfToday(t *testing.T) {
	word := func(unit *node) string { return strings.ToLower(strings.Trim(unit.form, "'")) }
	start := func(n *node) bool {
		return n.old || (strings.HasPrefix(n.form, "date_trunc(") || strings.HasPrefix(n.form, "datetrunc(")) &&
			(word(n.kids[0]) == "era" || slices.Contains(unitNamed("millennium").words, word(n.kids[0])))
	}
	counted := 0
	for i := range 100000 {
		c := New(41, i)
		c.query.each(func(n *node) bool {
			if !strings.HasPrefix(n.form, "date_diff(") && !strings.HasPrefix(n.form, "datediff(") || len(n.kids) != 3 {
				return true
			}
			a, b := n.kids[1], n.kids[2]
			if a.typ.kind != kStampTZ && b.typ.kind != kStampTZ || a.all(func(m *node) bool { return !start(m) }) && b.all(func(m *node) bool { return !start(m) }) {
				return true
			}
			counted++
			if u := word(n.kids[0]); slices.Contains(unitNamed("hour").words, u) || slices.Contains(unitNamed("minute").words, u) {
				t.Fatalf("case %d: %s", i, c.SQL())
			}
			return true
		})
	}
	if counted == 0 {
		t.Fatal("no date_diff of TIMESTAMPTZs counts from such a start")
	}
}

// No select list has an alias with the name of a column beside an item that is
// that column, in any case: DuckDB reads one or the other in ORDER BY by their
// order and their spelling (columnNamed). Without the check, seed 5 makes such a
// case (59211) of 100,000: `select id as "条件", "end" as steps, STEPS from stdin
// … order by steps, id limit 2`, where DuckDB orders by the column.
func TestNew_NoAliasBesideItsColumn(t *testing.T) {
	hidden := 0
	for i := range 100000 {
		c := New(5, i)
		for _, q := range append(c.query.allInner(), c.query) {
			for _, it := range q.items {
				if it.star || it.alias == "" || !slices.ContainsFunc(c.input.columns(), func(col column) bool { return col.name == it.alias }) {
					continue
				}
				hidden++
				if slices.ContainsFunc(q.items, func(o item) bool { return !o.star && o.alias == "" && columnNamed(o.expr, it.alias) }) {
					t.Fatalf("case %d: %s", i, c.SQL())
				}
			}
		}
	}
	if hidden == 0 {
		t.Fatal("no alias has the name of a column")
	}
}

// A query with groups has no * in its select list, which reads the columns
// outside the groups. Without the check, seed 20270105 makes such a case (98686)
// of 100,000, whose rules of the select list made no item: `select
// unnest(done.owner) as elem_k, * from stdin group by unnest(done.owner),
// done.owner`.
func TestNew_NoStarWithGroups(t *testing.T) {
	grouped := 0
	for i := range 100000 {
		c := New(20270105, i)
		for _, q := range append(c.query.allInner(), c.query) {
			if !q.grouped || q.groupAll {
				continue
			}
			grouped++
			if slices.ContainsFunc(q.items, func(it item) bool { return it.star }) {
				t.Fatalf("case %d: %s", i, c.SQL())
			}
		}
	}
	if grouped == 0 {
		t.Fatal("no case has groups")
	}
}

// No HAVING beside GROUP BY ALL holds a `= any(…)` whose list reads a column
// outside an aggregate, which DuckDB refuses. Without the check, seed 99 makes such
// a case (66446) of 100,000: `select string_agg(to_timestamp(1e9)) is_late from
// stdin group by all having 3 = any(user[-1])`.
func TestNew_NoAnyOfAColumnInHavingBesideGroupByAll(t *testing.T) {
	having := 0
	for i := range 100000 {
		c := New(99, i)
		q := c.query
		if !q.groupAll || q.having == nil {
			continue
		}
		having++
		if q.having.asksAColumn() {
			t.Fatalf("case %d: %s\nin DuckDB: %s", i, c.SQL(), c.DuckDB())
		}
	}
	if having == 0 {
		t.Fatal("no case has HAVING beside GROUP BY ALL")
	}
}

// No list after IN without parentheses starts with a parenthesis, which makes
// IN of a list of values. Without the check, seed 2 makes such a case (19276) of
// 100,000, with the element of a lambda in HAVING: `having list_contains([… for
// x in list_transform(…, lambda x: (X)[9] in (X))], '2026-12-14')`, which
// compares a number with a list, and stops quern alone (D-020).
func TestNew_NoParenthesisAfterABareIn(t *testing.T) {
	bare := 0
	for i := range 20000 {
		c := New(2, i)
		c.query.each(func(n *node) bool {
			if !strings.HasSuffix(n.form, " in {1}") {
				return true
			}
			bare++
			for _, duck := range []bool{false, true} {
				if l := n.kids[1].sql(anyLevel, duck); strings.HasPrefix(l, "(") {
					t.Fatalf("case %d: the list %s follows IN: %s\nin DuckDB: %s", i, l, c.SQL(), c.DuckDB())
				}
			}
			return true
		})
	}
	if bare == 0 {
		t.Fatal("no case has IN without parentheses")
	}
	x := leaf(&typ{kind: kList, elem: scalar(kDouble)}, "(x)")
	for form, want := range map[string]bool{"{0} in {1}": false, "list_contains({1}, {0})": true} {
		if got := searchable(operand{node: x}, form); got != want {
			t.Errorf("searchable(%s, %q) = %v, want %v", x.form, form, got, want)
		}
	}
}

// Some bodies of a lambda or a list comprehension hold an aggregate with another
// one in it, at which DuckDB 2.0.1 stops with an internal error, whatever names
// they give, and which quern runs (D-056). Seed 7 makes three such cases of
// 100,000, as 63249: `list_filter(…, lambda x: arg_min(id,
// list_transform("日本", lambda x: x)[2]) is not null)`. No body holds an
// aggregate whose form for DuckDB alone has a lambda: DuckDB would stop at it in
// the same way, where the SQL of quern has no such aggregate.
func TestNew_AggregateWithAPickInAPick(t *testing.T) {
	found := 0
	for i := range 100000 {
		c := New(7, i)
		c.query.each(func(n *node) bool {
			// The first operand of a pick is the list, which is outside the body.
			if n.picks != nil && slices.ContainsFunc(n.kids[1:], (*node).foldsALambdaOfDuckDB) {
				t.Fatalf("case %d: %s\nin DuckDB: %s", i, c.SQL(), c.DuckDB())
			}
			return true
		})
		r := c.listedRefusal()
		if r == nil {
			continue
		}
		found++
		if r.diff != "D-056" || r.rule != "foldOfAPickInAPick" || r.says != refusals["D-056"] {
			t.Errorf("case %d: listedRefusal = %+v", i, r)
		}
	}
	if found == 0 {
		t.Fatal("no case has an aggregate with a lambda in it in the body of another one")
	}
}

// foldsAPickInAPick finds an aggregate with a lambda or a list comprehension in
// it in the body of another one, and not in the list that the other one reads,
// nor an aggregate without one in such a body.
func TestFoldsAPickInAPick(t *testing.T) {
	list := &typ{kind: kList, elem: scalar(kInt)}
	marks := leaf(list, "marks")
	marks.reads = "marks"
	pick := func(of, body *node) *node {
		n := call(list, "list_filter({0}, lambda x: {1})", of, body)
		n.picks = &lambdaPick{}
		return n
	}
	fold := func(form string, of *node) *node {
		n := call(scalar(kInt), form, of)
		n.folds = true
		return n
	}
	more := func(n *node) *node { return op(comparisonLevel, scalar(kBool), "{0} > 1", []int{memberLevel}, n) }
	inner := pick(marks, leaf(scalar(kBool), "x > 1"))
	for _, tc := range []struct {
		name string
		n    *node
		want bool
	}{
		{"an aggregate with a lambda in the body", pick(fold("max({0})", marks), more(fold("sum(len({0}))", inner))), true},
		{"an aggregate without a lambda in the body", pick(fold("max({0})", marks), more(fold("sum(len({0}))", marks))), false},
		{"an aggregate with a lambda in the list", pick(fold("list(len({0}))", inner), leaf(scalar(kBool), "x > 1")), false},
		{"a lambda in the body without an aggregate", pick(marks, more(call(scalar(kInt), "len({0})", inner))), false},
		{"an aggregate with a lambda outside a lambda", more(fold("sum(len({0}))", inner)), false},
	} {
		c := caseOf(nil)
		c.query.items = append(c.query.items, item{expr: tc.n, alias: "k"})
		if got := c.query.foldsAPickInAPick(); got != tc.want {
			t.Errorf("%s: foldsAPickInAPick = %v for %s, want %v", tc.name, got, c.SQL(), tc.want)
		}
		if got := c.listedRefusal() != nil; got != tc.want {
			t.Errorf("%s: listedRefusal finds %v for %s, want %v", tc.name, got, c.SQL(), tc.want)
		}
	}
	// A query of WITH that no query reads counts for none: DuckDB does not bind
	// it, and runs the query.
	unread := caseOf(nil)
	form := pick(fold("max({0})", marks), more(fold("sum(len({0}))", inner)))
	unread.query.with = []*withQuery{{name: "base", query: &query{items: []item{{expr: form, alias: "k"}}}}}
	if r := unread.listedRefusal(); r != nil {
		t.Errorf("a query of WITH that no query reads: listedRefusal = %+v for %s", r, unread.SQL())
	}
}

func TestAsksAColumn(t *testing.T) {
	list := &typ{kind: kList, elem: scalar(kInt)}
	marks := leaf(list, "marks")
	marks.reads, marks.place = "marks", true
	in := func(x, l *node) *node {
		return op(anyOfLevel, scalar(kBool), "{0} = any({1})", []int{signLevel, anyLevel}, x, l)
	}
	three := leaf(scalar(kInt), "3")
	last := op(primaryLevel, list, "{0}[-1]", []int{primaryLevel}, marks)
	biggest := call(list, "max({0})", marks)
	biggest.folds = true
	folded := call(scalar(kBool), "bool_or({0})", in(three, marks))
	folded.folds = true
	id := leaf(scalar(kInt), "id")
	id.reads = "id"
	cases := []struct {
		n    *node
		want bool
	}{
		{in(three, marks), true},
		{in(three, last), true},
		{call(scalar(kBool), "not {0}", in(three, last)), true},
		{in(id, leaf(list, "[1, 3]")), false},
		{in(three, biggest), false},
		{folded, false},
		{op(comparisonLevel, scalar(kBool), "{0} = 3", []int{memberLevel}, id), false},
	}
	for _, c := range cases {
		if got := c.n.asksAColumn(); got != c.want {
			t.Errorf("asksAColumn(%s) = %v, want %v", c.n.sql(anyLevel, false), got, c.want)
		}
	}
}

func TestFoldsNoColumn(t *testing.T) {
	nc := leaf(scalar(kNull), "nc")
	nc.reads, nc.place = "nc", true
	trunc := call(scalar(kNull), "date_trunc('epoch', {0})", nc).inDuckDB("D-010", "null")
	fold := func(form string, kids ...*node) *node {
		n := call(scalar(kNull), form, kids...)
		n.folds = true
		return n
	}
	for _, tc := range []struct {
		name string
		n    *node
		want bool
	}{
		{"an aggregate of the word null for DuckDB", fold("min({0})", trunc), true},
		{"count(*)", call(scalar(kList), "string_split({0}::varchar, ',')", fold("count(*)")), true},
		{"max(null) for DuckDB", call(scalar(kNull), "date_trunc('day', {0})", fold("max({0})", nc)).inDuckDB("D-010", "max(null)"), true},
		{"an aggregate of a column", fold("min({0})", nc), false},
		{"null for DuckDB", trunc, false},
		{"no aggregate", nc, false},
	} {
		if got := tc.n.foldsNoColumn(); got != tc.want {
			t.Errorf("%s: foldsNoColumn() = %v for %s, want %v", tc.name, got, tc.n.sql(anyLevel, true), tc.want)
		}
	}
}

// The median of a place that no row has, as tags[1] of lists that are empty in
// every row, is the NULL of the place in quern, which fits every function, and
// DuckDB is given the place as the word null, whose median is a DOUBLE there. So
// DuckDB computes its max, which is that NULL too: seed 41 made `coalesce("Total",
// 1) not in (1, '2.5', "Total")` of such a median, and quern stopped at the '2.5'
// that the generator took for one beside a DOUBLE (D-020). The median of a column
// of nulls is a DOUBLE in both, and so is that of a list comprehension of one, with
// the word null in its condition or not: seed 20270109 made `quarter(median([… for
// x, i in "ID" if date_trunc('doy', "ID") in (…)]))`, which the generator gave
// DuckDB as a NULL of the type of quarter, and at which quern stopped (case 21701
// of the generator of quern#165).
func TestNullWord_MakesTheMedianMaxForDuckDB(t *testing.T) {
	nc := leaf(scalar(kNull), "nc")
	nc.reads, nc.place = "nc", true
	tags := leaf(&typ{kind: kList, elem: scalar(kNull)}, "tags")
	tags.reads, tags.place = "tags", true
	first := op(primaryLevel, scalar(kNull), "{0}[1]", []int{primaryLevel}, tags).inDuckDB("D-009", "null")
	first.place = true
	lane := leaf(&typ{kind: kStruct}, "lane")
	lane.reads, lane.place = "lane", true
	owner := op(primaryLevel, scalar(kNull), "{0}.owner", []int{primaryLevel}, lane).inDuckDB("D-010", "null")
	owner.place = true
	filtered := call(scalar(kNull), "list_filter({0}, lambda x: true)", owner)
	trunc := call(scalar(kNull), "date_trunc('doy', {0})", nc).inDuckDB("D-010", "null")
	picked := func(list *node) *node {
		cond := op(comparisonLevel, scalar(kBool), "{0} in (2.5)", []int{memberLevel}, trunc)
		n := op(primaryLevel, scalar(kNull), "[{1} for x in {0} if {2}]", []int{primaryLevel, anyLevel}, list, leaf(scalar(kNull), "x"), cond)
		n.picks = &lambdaPick{form: comprehension, list: list, element: "x", cond: true}
		return n
	}
	// The median of an element of this is the NULL of the date_trunc in quern:
	// `coalesce(…, 2)` of it is 2 there and of its max in DuckDB, and 2.0 of its
	// median in DuckDB (measured).
	x := leaf(scalar(kNull), "x")
	x.reads = "x"
	each := op(primaryLevel, tags.typ, "[{1} for x in {0}]", []int{primaryLevel, anyLevel},
		call(tags.typ, "{0}", tags).inDuckDB("D-009", "list_transform({0}, lambda e: null)"),
		call(scalar(kNull), "date_trunc('doy', {0})", x).inDuckDB("D-010", "null"))
	each.picks = &lambdaPick{form: comprehension, list: tags, element: "x"}
	for _, tc := range []struct {
		name, id string
		n        *node
	}{
		{"an element of lists that are empty in every row", "D-009", first},
		{"a list function of a key of objects without keys", "D-010", filtered},
		{"a column of nulls", "", nc},
		{"a field of a column of nulls", "", op(primaryLevel, scalar(kNull), "{0}.owner", []int{primaryLevel}, nc)},
		{"a function of a column of nulls that DuckDB is given as the word", "D-010", trunc},
		{"a list comprehension of a column of nulls, with the word in its condition", "", picked(nc)},
		{"a list comprehension of an element of lists that are empty in every row", "D-009", picked(first)},
		{"an element of a list comprehension of lists that are empty in every row", "D-010", op(primaryLevel, scalar(kNull), "{0}[1]", []int{primaryLevel}, each)},
	} {
		if got := nullWord(tc.n); got != tc.id {
			t.Errorf("%s: nullWord(%s) = %q, want %q", tc.name, tc.n.sql(anyLevel, false), got, tc.id)
		}
	}
	median := (&aggCall{name: "median", args: []*node{filtered}, typ: filtered.typ, mixed: -1, asMax: "D-010"}).build().node
	if got, want := median.sql(anyLevel, true), "max(list_filter(null, lambda x: true))"; got != want {
		t.Errorf("DuckDB is given %s, want %s", got, want)
	}
	if got, want := median.sql(anyLevel, false), "median(list_filter(lane.owner, lambda x: true))"; got != want {
		t.Errorf("quern is given %s, want %s", got, want)
	}
	if median.diff != "D-010" || median.typ.kind != kNull {
		t.Errorf("the median is listed as %q, of the kind %v, want D-010 and the kind of a NULL", median.diff, median.typ.kind)
	}
}

// The select list of EXISTS reads no place that the names of its query hide, as
// the column unnest of `from unnest(steps) as e` hides that of an unnest of FROM
// without a name. Both programs refused unnest.unnest.tags there.
func TestUnconverted_ReadsWhatTheQueryOfExistsSees(t *testing.T) {
	place := func(column string) operand {
		n := leaf(scalar(kText), column+".tags")
		n.reads, n.place = column, true
		return operand{node: n, values: []value{text("5")}, column: column}
	}
	g := &maker{r: rand.New(rand.NewPCG(1, 1)), scope: []operand{place("unnest"), place("e"), place("user")}}
	reads := func(lq *listQuery) map[string]int {
		read := map[string]int{}
		form := existsList
		if lq == nil {
			form = unreadColumn
		}
		for range 200 {
			g.unconverted(form, lq).all(func(n *node) bool {
				if n.reads != "" {
					read[n.reads]++
				}
				return true
			})
		}
		return read
	}
	if read := reads(&listQuery{column: "e"}); len(read) > 0 {
		t.Errorf("the select list of EXISTS over a column e reads %v, want none", read)
	}
	if read := reads(&listQuery{column: "f"}); read["e"] == 0 || len(read) > 1 {
		t.Errorf("the select list of EXISTS over a column f reads %v, want e", read)
	}
	if read := reads(nil); read["unnest"] == 0 || read["e"] == 0 || len(read) > 2 {
		t.Errorf("a column that the outer query does not read reads %v, want unnest and e", read)
	}
}

// Only DuckDB stops at a conversion in a side of WHERE that it computes before the
// last unnest of FROM (D-049), at one in a side of HAVING that it computes before
// unnest([]) after the last unnest of a list (D-010), and at one beside an AND of
// HAVING or between WHERE and HAVING (D-029). The forms only close to those stay
// to fix.
func TestListedStop_OnlyDuckDBStops(t *testing.T) {
	truth := scalar(kBool)
	place := func(form, key string, k kind) *node {
		n := leaf(scalar(k), form)
		n.reads, n.place = key, true
		return n
	}
	id, tags, elem, part := place("id", "id", kText), place("tags", "tags", kList), place("elem", "elem", kText), place("part", "part", kText)
	tags.typ = &typ{kind: kList, elem: scalar(kText)}
	nc := place("nc", "nc", kNull)
	bad := func(of *node) *node {
		cast := op(primaryLevel, scalar(kNull), "{0}::bigint", []int{primaryLevel}, of)
		n := op(testLevel, truth, "{0} is null", []int{testLevel}, cast)
		n.fails = "of a column"
		return n
	}
	is := func(of *node) *node {
		return op(comparisonLevel, truth, "{0} = 'a'", []int{memberLevel}, of)
	}
	and := func(a, b *node) *node { return op(andLevel, truth, "{0} and {1}", []int{andLevel, notLevel}, a, b) }
	or := func(a, b *node) *node { return op(orLevel, truth, "{0} or {1}", []int{orLevel, andLevel}, a, b) }
	count := call(scalar(kInt), "count(*)")
	count.folds = true
	many := op(comparisonLevel, truth, "{0} > 1", []int{memberLevel}, count)
	biggest := call(scalar(kText), "max({0})", id)
	biggest.folds = true
	flag, ok := leaf(truth, "flag"), leaf(truth, "ok")
	flag.alias, ok.alias = true, true
	not := func(x *node) *node { return op(notLevel, truth, "not {0}", []int{notLevel}, x) }
	unnest := &opened{call: call(scalar(kText), "unnest({0})", tags), elem: elem, table: "u", column: "elem"}
	before := &opened{call: call(scalar(kText), "unnest({0})", tags), elem: part, table: "w", column: "part"}
	empty := &opened{call: call(scalar(kNull), "unnest({0})", nc).inDuckDB("D-010", "unnest([])"), elem: elem, table: "u", column: "elem"}
	left := *empty
	left.join = leftJoin
	leftList := *before
	leftList.join = leftJoin
	// nulls is an unnest whose elements DuckDB is given as NULLs (D-009), and
	// owner and first are a field and an element of its column.
	piece := place("piece", "piece", kNull)
	nulls := &opened{call: call(scalar(kNull), "unnest({0})", tags).inDuckDB("D-009", "unnest(list_transform({0}, lambda e: null))"), elem: piece, table: "v", column: "piece"}
	owner := op(primaryLevel, scalar(kNull), "{0}.owner", []int{primaryLevel}, piece)
	first := op(primaryLevel, scalar(kText), "{0}[1]", []int{primaryLevel}, piece)
	owner.place, first.place = true, true
	constant := op(testLevel, truth, "{0} is null", []int{testLevel}, leaf(scalar(kDate), "cast('zz' as date)"))
	constant.fails = "a constant"
	// An aggregate of a value, and a side of HAVING that reads the key id, the
	// aggregate and the constant that fails, as `id = 'a' or (min(elem[1]) is null
	// and cast('zz' as date) is null)`. Of a field or an element of the column of
	// unnest([]), DuckDB computes min and max as the constant NULL.
	aggregate := func(name string, x *node) *node {
		n := call(x.typ, name+"({0})", x)
		n.folds, n.call = true, &aggCall{name: name, args: []*node{x}, mixed: -1}
		return n
	}
	aside := func(aggr *node) *node {
		return or(is(id), and(op(testLevel, truth, "{0} is null", []int{testLevel}, aggr), constant))
	}
	elemFirst := op(primaryLevel, scalar(kText), "{0}[1]", []int{primaryLevel}, elem)
	elemOwner := op(primaryLevel, scalar(kNull), "{0}.owner", []int{primaryLevel}, elem)
	partFirst := op(primaryLevel, scalar(kText), "{0}[1]", []int{primaryLevel}, part)
	elemFirst.place, elemOwner.place, partFirst.place = true, true, true
	elemOwnerFirst := op(primaryLevel, scalar(kText), "{0}[1]", []int{primaryLevel}, elemOwner)
	elemOwnerFirst.place = true
	parsed := call(scalar(kStamp), "try_strptime({0}, '%Y-%m-%d')", elemFirst)
	elemOrA := call(scalar(kText), "coalesce({0+})", elemFirst, leaf(scalar(kText), "'a'"))
	elemIsNull := op(testLevel, truth, "{0} is null", []int{testLevel}, elemFirst)
	e := place("e", "e", kText)
	// exists is a query inside an expression over the list with the WHERE.
	exists := func(list, where *node) *node {
		lq := &listQuery{unnest: call(scalar(kText), "unnest({0})", list), alias: " as e", column: "e", where: where}
		if list.typ.kind == kNull {
			lq.unnest.inDuckDB("D-010", "unnest([])")
		}
		var kids []*node
		n := call(truth, "exists "+lq.write("1", false, "", &kids), kids...)
		n.subquery = lq
		return n
	}

	cases := []struct {
		name  string
		where *node
		// having is HAVING beside GROUP BY id, if items is not nil.
		having *node
		items  []item
		from   []*opened
		want   string
	}{
		{"WHERE reads the input beside an unnest", bad(id), nil, nil, []*opened{unnest}, "D-049"},
		{"a side of an AND reads the input", and(is(elem), bad(id)), nil, nil, []*opened{unnest}, "D-029"},
		{"WHERE reads an element", bad(elem), nil, nil, []*opened{unnest}, ""},
		{"an OR reads an element too", or(bad(id), is(elem)), nil, nil, []*opened{unnest}, ""},
		{"WHERE reads the element of an unnest before the last", or(bad(part), is(id)), nil, nil, []*opened{before, unnest}, "D-049"},
		{"WHERE reads the element of the last unnest", or(bad(id), is(part)), nil, nil, []*opened{unnest, before}, ""},
		{"WHERE reads the element of unnest([])", or(bad(id), is(elem)), nil, nil, []*opened{empty}, "D-049"},
		{"WHERE reads a field of the element of an unnest of NULLs", or(bad(id), is(owner)), nil, nil, []*opened{nulls}, "D-049"},
		{"WHERE reads an element of the element of an unnest of NULLs", or(bad(id), is(first)), nil, nil, []*opened{nulls}, "D-049"},
		{"WHERE reads the element of an unnest of NULLs", or(bad(id), is(piece)), nil, nil, []*opened{nulls}, ""},
		{"a constant beside a query over unnest([]) that reads no column", or(constant, exists(nc, is(e))), nil, nil, nil, "D-010"},
		{"a constant beside a query over unnest([]) and an unnest of a list", or(constant, exists(nc, nil)), nil, nil, []*opened{unnest}, "D-010"},
		{"a constant beside a query over unnest([]) that reads the row", or(constant, exists(nc, is(id))), nil, nil, nil, ""},
		{"a constant beside a query over a list", or(constant, exists(tags, is(e))), nil, nil, nil, ""},
		{"a column beside a query over unnest([])", or(bad(id), exists(nc, is(e))), nil, nil, nil, ""},
		{"a constant alone", constant, nil, nil, nil, ""},
		{"a query inside an expression beside a side without a column", or(leaf(truth, "1 = 1"), exists(tags, bad(id))), nil, nil, nil, "D-049"},
		{"a query inside an expression beside an OR with a side without a column", or(exists(tags, bad(id)), or(is(id), leaf(truth, "true"))), nil, nil, nil, "D-049"},
		{"a query inside an expression beside a side that reads a column", or(is(id), exists(tags, bad(id))), nil, nil, nil, ""},
		{"WHERE without an unnest", bad(id), nil, nil, nil, ""},
		{"WHERE beside a left join of unnest([])", bad(id), nil, nil, []*opened{&left}, ""},
		{"HAVING reads a key beside unnest([])", nil, bad(id), []item{{expr: id}}, []*opened{empty}, "D-010"},
		{"HAVING reads an item of a key beside unnest([])", nil, flag, []item{{expr: bad(id), alias: "flag"}}, []*opened{empty}, "D-010"},
		{"HAVING reads a key beside an unnest of a list", nil, bad(id), []item{{expr: id}}, []*opened{unnest}, ""},
		{"HAVING reads a key beside unnest([]) after an unnest of a list", nil, bad(id), []item{{expr: id}}, []*opened{before, empty}, "D-010"},
		{"HAVING reads a key beside unnest([]) after a left join of a list", nil, bad(id), []item{{expr: id}}, []*opened{&leftList, empty}, "D-010"},
		{"HAVING reads a key beside unnest([]) after a left join of unnest([])", nil, bad(id), []item{{expr: id}}, []*opened{&left, empty}, "D-010"},
		{"HAVING reads a key beside unnest([]) before a left join of unnest([])", nil, bad(id), []item{{expr: id}}, []*opened{empty, &left}, "D-010"},
		{"HAVING reads a key beside unnest([]) before an unnest of a list", nil, bad(id), []item{{expr: id}}, []*opened{empty, before}, ""},
		{"HAVING reads a key beside unnest([]) before a left join of a list", nil, bad(id), []item{{expr: id}}, []*opened{empty, &leftList}, ""},
		{"HAVING reads a key beside unnest([]) between two unnests of a list", nil, bad(id), []item{{expr: id}}, []*opened{before, empty, unnest}, ""},
		{"HAVING reads a key beside an unnest of a list between two unnest([])", nil, bad(id), []item{{expr: id}}, []*opened{empty, before, empty}, ""},
		{"HAVING reads a key beside a left join of a list between two unnest([])", nil, bad(id), []item{{expr: id}}, []*opened{empty, &leftList, empty}, ""},
		{"HAVING reads a key beside a left join of unnest([])", nil, bad(id), []item{{expr: id}}, []*opened{&left}, ""},
		{"HAVING reads an aggregate beside unnest([])", nil, bad(biggest), []item{{expr: id}}, []*opened{empty}, ""},
		{"HAVING reads min of an element of unnest([])", nil, aside(aggregate("min", elemFirst)), []item{{expr: id}}, []*opened{empty}, "D-010"},
		{"HAVING reads max of a field of unnest([])", nil, aside(aggregate("max", elemOwner)), []item{{expr: id}}, []*opened{empty}, "D-010"},
		{"HAVING reads min of an element of a field of unnest([])", nil, aside(aggregate("min", elemOwnerFirst)), []item{{expr: id}}, []*opened{empty}, "D-010"},
		{"HAVING reads min of a call of an element of unnest([])", nil, aside(aggregate("min", parsed)), []item{{expr: id}}, []*opened{before, empty}, "D-010"},
		{"HAVING reads an item of min of an element of unnest([])", nil, flag, []item{{expr: id}, {expr: aside(aggregate("min", elemFirst)), alias: "flag"}}, []*opened{empty}, "D-010"},
		{"HAVING reads min of the column of unnest([])", nil, aside(aggregate("min", elem)), []item{{expr: id}}, []*opened{empty}, ""},
		{"HAVING reads min of coalesce of an element of unnest([])", nil, aside(aggregate("min", elemOrA)), []item{{expr: id}}, []*opened{empty}, ""},
		{"HAVING reads min of a condition of an element of unnest([])", nil, aside(aggregate("min", elemIsNull)), []item{{expr: id}}, []*opened{empty}, ""},
		{"HAVING reads count of an element of unnest([])", nil, aside(aggregate("count", elemFirst)), []item{{expr: id}}, []*opened{empty}, ""},
		{"HAVING reads min of an element of an unnest of a list", nil, aside(aggregate("min", partFirst)), []item{{expr: id}}, []*opened{before, empty}, ""},
		{"HAVING reads min of an element of unnest([]) beside a left join of it", nil, aside(aggregate("min", elemFirst)), []item{{expr: id}}, []*opened{&left}, ""},
		{"HAVING reads a key beside a WHERE", is(id), bad(id), []item{{expr: id}}, nil, "D-029"},
		{"WHERE beside a HAVING that reads a key", bad(id), is(id), []item{{expr: id}}, nil, "D-029"},
		{"an AND of HAVING", nil, and(many, bad(id)), []item{{expr: id}}, nil, "D-029"},
		{"HAVING reads an item that is an AND", nil, flag, []item{{expr: and(many, bad(id)), alias: "flag"}}, nil, "D-029"},
		{"HAVING reads an item that reads an AND by its alias", nil, flag, []item{{expr: and(many, bad(id)), alias: "ok"}, {expr: ok, alias: "flag"}}, nil, "D-029"},
		{"HAVING reads an item that is an AND below NOT", nil, flag, []item{{expr: not(and(many, bad(id))), alias: "flag"}}, nil, ""},
		// Seed 20270112 made `k = 0.25 or flag` of `'a' in ('zz'::date::varchar, 'a')
		// and k == 2.5 as flag` (4863).
		{"HAVING reads keys and an AND below an OR", nil, or(is(id), and(bad(id), is(id))), []item{{expr: id}}, nil, "D-029"},
		{"HAVING reads a key and an item that is an AND below an OR", nil, or(is(id), flag), []item{{expr: id}, {expr: and(bad(id), is(id)), alias: "flag"}}, nil, "D-029"},
		{"HAVING reads an aggregate and an AND below an OR", nil, or(many, and(bad(id), is(id))), []item{{expr: id}}, nil, ""},
		{"HAVING reads keys and an OR", nil, or(is(id), bad(id)), []item{{expr: id}}, nil, ""},
		{"WHERE beside a HAVING of an aggregate", bad(id), many, []item{{expr: id}}, nil, ""},
		{"a query inside an expression reads the row", exists(tags, bad(id)), nil, nil, nil, ""},
		{"a query inside an expression reads an element", exists(tags, bad(e)), nil, nil, nil, ""},
		{"an AND inside a query inside an expression", exists(tags, and(is(e), bad(id))), nil, nil, nil, "D-029"},
		{"a query inside an expression over unnest([]) reads the row", exists(nc, bad(id)), nil, nil, nil, "D-010"},
		{"a query inside an expression over unnest([]) reads an element", exists(nc, or(bad(e), is(id))), nil, nil, nil, "D-010"},
	}
	for _, tc := range cases {
		c := caseOf(tc.where)
		q := c.query
		if tc.items != nil {
			q.items, q.grouped, q.having = tc.items, true, tc.having
			q.group = []groupKey{{expr: id, item: -1}}
		}
		q.from = tc.from
		if got, _ := c.listedStop(false); got != tc.want {
			t.Errorf("%s: listedStop(false) = %q for %s, want %q", tc.name, got, c.SQL(), tc.want)
		}
		// A field or an element of the column of an unnest of NULLs is a place
		// that no row has, which quern reads in each row (readsTheEmpty).
		if got, rule := c.listedStop(true); got != "" && rule != "readsTheEmpty" {
			t.Errorf("%s: listedStop(true) = %q by %q for %s, want none", tc.name, got, rule, c.SQL())
		}
	}
	// The select list without groups: a query inside an expression beside an AND
	// that a side without a column may decide, and a conversion that the select
	// list holds twice by an alias (D-049).
	isLate := leaf(truth, "is_late")
	isLate.alias = true
	for _, tc := range []struct {
		name  string
		items []item
		want  string
	}{
		{"a query inside an expression beside 1 = 2 and", []item{{expr: and(leaf(truth, "1 = 2"), exists(tags, bad(id))), alias: "r"}}, "D-049"},
		{"a query inside an expression beside an AND that reads a column", []item{{expr: and(is(id), exists(tags, bad(id))), alias: "r"}}, ""},
		{"a query inside an expression beside 1 = 1 or, before another OR", []item{{expr: or(leaf(truth, "1 = 1"), exists(tags, bad(id))), alias: "r"}, {expr: or(is(id), is(id)), alias: "s"}}, "D-049"},
		{"an alias read twice", []item{{expr: bad(id), alias: "is_late"}, {expr: or(isLate, not(isLate)), alias: "r"}}, "D-049"},
		{"an alias read once", []item{{expr: bad(id), alias: "is_late"}, {expr: not(isLate), alias: "r"}}, "D-049"},
		{"an alias alone", []item{{expr: bad(id), alias: "is_late"}, {expr: isLate, alias: "r"}}, ""},
		{"a conversion once", []item{{expr: bad(id), alias: "is_late"}, {expr: id}}, ""},
	} {
		c := caseOf(nil)
		c.query.items = append(c.query.items, tc.items...)
		if got, _ := c.listedStop(false); got != tc.want {
			t.Errorf("%s: listedStop(false) = %q for %s, want %q", tc.name, got, c.SQL(), tc.want)
		}
		if got, _ := c.listedStop(true); got != "" {
			t.Errorf("%s: listedStop(true) = %q for %s, want none", tc.name, got, c.SQL())
		}
	}
	// A key of ORDER BY that is an alias alone reads what DuckDB computed for the
	// item. One that reads the alias in an expression computes the conversion again.
	failing := bad(id)
	for _, tc := range []struct {
		key  order
		want string
	}{
		{order{expr: isLate, value: failing}, ""},
		{order{expr: not(isLate), value: not(isLate)}, "D-049"},
	} {
		c := caseOf(nil)
		c.query.items = append(c.query.items, item{expr: failing, alias: "is_late"})
		c.query.order = []order{tc.key}
		if got, _ := c.listedStop(false); got != tc.want {
			t.Errorf("listedStop(false) = %q for %s, want %q", got, c.SQL(), tc.want)
		}
	}
	// A conversion in the select list of a query in FROM, which DuckDB may
	// compute for rows that the outer query does not need: beside `= any(…)` in
	// the outer WHERE (D-049), not beside a WHERE that DuckDB takes into the query
	// in FROM, and as D-023 over nested input.
	hidden := leaf(scalar(kDate), "cast('zz' as date)")
	hidden.fails = unreadColumn
	anyOf := leaf(truth, "'a' = any(tags)")
	for _, tc := range []struct {
		name   string
		where  *node
		nested bool
		want   string
	}{
		{"beside = any in the outer WHERE", anyOf, false, "D-049"},
		{"beside a WHERE that DuckDB takes into the query in FROM", is(id), false, ""},
		{"beside = any over nested input", anyOf, true, "D-023"},
	} {
		c := caseOf(tc.where)
		c.query.source = &fromQuery{query: &query{items: []item{{star: true}, {expr: hidden, alias: "p"}}}, alias: "t", hidden: "p"}
		if tc.nested {
			c.input.shape, c.input.place = nested, []string{"tasks"}
		}
		if got, _ := c.listedStop(false); got != tc.want {
			t.Errorf("a column of a query in FROM %s: listedStop(false) = %q for %s, want %q", tc.name, got, c.SQL(), tc.want)
		}
		if got, _ := c.listedStop(true); got != "" {
			t.Errorf("a column of a query in FROM %s: listedStop(true) = %q for %s, want none", tc.name, got, c.SQL())
		}
	}
	// A conversion in a list after IN beside a place of nulls, in a query with a
	// query inside an expression that DuckDB is given as unnest([]) and that
	// reads no column of the row: DuckDB computes the list (D-010). It computes
	// none beside such a query that reads the row, or one over a list, or one in
	// another query than the IN.
	field := op(primaryLevel, scalar(kNull), "{0}.owner", []int{primaryLevel}, nc)
	field.place = true
	inNulls := op(memberLevel, truth, "{0} in ({1}, 'a')", []int{anyOfLevel, anyLevel}, field, leaf(scalar(kText), "cast('zz' as date)::varchar"))
	inNulls.fails = besidePlaceOfNulls
	for _, tc := range []struct {
		name  string
		asked *node
		inner bool
		want  string
	}{
		{"beside a query over unnest([])", exists(nc, nil), false, "D-010"},
		{"beside a query over unnest([]) that reads an element", exists(nc, is(e)), false, "D-010"},
		{"beside a query over unnest([]) that reads the row", exists(nc, is(id)), false, ""},
		{"beside a query over a list", exists(tags, nil), false, ""},
		{"in a query in FROM, beside a query over unnest([]) outside it", exists(nc, nil), true, ""},
	} {
		c := caseOf(inNulls)
		c.query.items = append(c.query.items, item{expr: tc.asked, alias: "x1"})
		if tc.inner {
			c = caseOf(nil)
			c.query.items = append(c.query.items, item{expr: tc.asked, alias: "x1"})
			c.query.source = &fromQuery{query: &query{items: []item{{star: true}}, where: inNulls}, alias: "t"}
		}
		if got, _ := c.listedStop(false); got != tc.want {
			t.Errorf("a list after IN beside nulls %s: listedStop(false) = %q for %s, want %q", tc.name, got, c.SQL(), tc.want)
		}
	}
	// A query of WITH that no query reads, with all of D-029, D-010 and D-023
	// in it, counts for none: neither computes it.
	unread := caseOf(bad(id))
	unread.input.shape, unread.input.place = nested, []string{"tasks"}
	unread.query.with = []*withQuery{{name: "base", query: &query{items: []item{{expr: bad(id), alias: "p"}}, where: and(is(id), exists(nc, bad(id)))}}}
	if got, _ := unread.listedStop(false); got != "" {
		t.Errorf("a query of WITH that no query reads: listedStop(false) = %q for %s, want none", got, unread.SQL())
	}
	// Nor does D-038 in it, and another form for DuckDB there changes no answer.
	same := op(memberLevel, truth, "'a' in ({0}, 'a')", []int{anyLevel}, leaf(scalar(kText), "cast('zz' as date)::varchar"))
	same.fails = inTheListWithItsValue
	other := leaf(truth, "nc = 'a'").inDuckDB("D-010", "null")
	unread = caseOf(bad(id))
	unread.query.with = []*withQuery{{name: "base", query: &query{items: []item{{expr: id}}, where: and(same, other)}}}
	if got, _ := unread.listedStop(true); got != "" {
		t.Errorf("a query of WITH that no query reads: listedStop(true) = %q for %s, want none", got, unread.SQL())
	}
	if got := unread.Differences(); len(got) > 0 {
		t.Errorf("a query of WITH that no query reads: Differences() = %v for %s, want none", got, unread.SQL())
	}
	read := caseOf(and(same, other))
	if got, _ := read.listedStop(true); got != "D-038" {
		t.Errorf("listedStop(true) = %q for %s, want D-038", got, read.SQL())
	}
	if got := read.Differences(); !slices.Equal(got, []string{"D-010"}) {
		t.Errorf("Differences() = %v for %s, want [D-010]", got, read.SQL())
	}
}

// Only quern stops in a query that reads a place that no row has: DuckDB is
// given it as the word null, as unnest([]) or as NULLs, and decides a condition
// on it before it reads a row (D-009). Seed 1 makes such a case (6449) of
// 100,000: `… base as (select … from (…) src where 'zz'::date = date
// '2026-12-16') select distinct id as "条件" from base where 1 = 2 and 1 = 2 or
// date_part('yearweek', steps.owner) = 'true' …`, where steps is an object
// without keys in every row. DuckDB is given `null = 'true'` there, and does not
// compute base. A place of a column of nulls is none: quern has it as the
// constant NULL, as DuckDB does.
func TestListedStop_ReadsTheEmpty(t *testing.T) {
	truth := scalar(kBool)
	place := func(form, key string, k kind) *node {
		n := leaf(scalar(k), form)
		n.reads, n.place = key, true
		return n
	}
	in := func(of *node, form string) *node {
		n := op(primaryLevel, scalar(kNull), "{0}"+form, []int{primaryLevel}, of)
		n.place = true
		return n
	}
	is := func(of *node) *node { return op(comparisonLevel, truth, "{0} = 'a'", []int{memberLevel}, of) }
	id, nc := place("id", "id", kInt), place("nc", "nc", kNull)
	steps, tags := place("steps", "steps", kStruct), place("tags", "tags", kList)
	steps.typ = &typ{kind: kStruct}
	tags.typ = &typ{kind: kList, elem: scalar(kNull)}
	key, first := in(steps, ".owner").inDuckDB("D-009", "null"), in(tags, "[1]").inDuckDB("D-009", "null")
	constant := op(testLevel, truth, "{0} is null", []int{testLevel}, leaf(scalar(kDate), "cast('zz' as date)"))
	constant.fails = "a constant"
	// unnest opens the list with the names of the table and the column.
	unnest := func(list *node, diff, duck, table, column string) *opened {
		n := call(scalar(kNull), "unnest({0})", list)
		if diff != "" {
			n.inDuckDB(diff, duck)
		}
		return &opened{call: n, elem: place(column, column, kNull), table: table, column: column, join: leftJoin}
	}
	nulls := unnest(tags, "D-009", "unnest(list_transform({0}, lambda e: null))", "v", "piece")
	empty := unnest(key, "D-009", "unnest([])", "u", "elem")
	ofNulls := unnest(nc, "D-010", "unnest([])", "w", "part")
	plain := unnest(place("labels", "labels", kList), "", "", "unnest", "unnest")
	plain.elem.typ = scalar(kText)
	// exists is a query inside an expression over the list, whose column is e,
	// or unnest without a name.
	exists := func(list *node, duck, column string, where *node) *node {
		lq := &listQuery{unnest: call(scalar(kNull), "unnest({0})", list), column: column, where: where}
		if column == "e" {
			lq.alias = " as e"
		}
		if duck != "" {
			lq.unnest.inDuckDB("D-009", duck)
		}
		var kids []*node
		n := call(truth, "exists "+lq.write("1", false, "", &kids), kids...)
		n.subquery = lq
		return n
	}
	or := func(a, b *node) *node { return op(orLevel, truth, "{0} or {1}", []int{orLevel, andLevel}, a, b) }
	for _, tc := range []struct {
		name  string
		where *node
		from  []*opened
		want  string
	}{
		{"a key of an object without keys", or(is(id), is(key)), nil, "D-009"},
		{"an element of a list without elements", is(first), nil, "D-009"},
		{"a function of such a place", is(call(scalar(kNull), "date_trunc('day', {0})", key).inDuckDB("D-009", "null")), nil, "D-009"},
		{"an unnest of such a place", nil, []*opened{empty}, "D-009"},
		{"a field of the column of unnest([])", is(in(empty.elem, ".owner")), []*opened{plain, empty}, "D-009"},
		{"an element of the column of an unnest of NULLs", is(in(nulls.elem, "[1]")), []*opened{nulls}, "D-009"},
		{"the column of an unnest of NULLs", is(nulls.elem), []*opened{nulls}, ""},
		{"a field of the column of an unnest of a column of nulls", is(in(ofNulls.elem, ".owner")), []*opened{ofNulls}, ""},
		{"a field of a column of nulls", is(in(nc, ".owner")), nil, ""},
		{"a field of the column of a query over a list without elements", exists(tags, "unnest(list_transform({0}, lambda e: null))", "e", is(in(place("e", "e", kNull), ".owner"))), nil, "D-009"},
		{"a field of the column of a query over a list, with the name of such a column", exists(place("labels", "labels", kList), "", "unnest", is(in(place("unnest", "unnest", kNull), ".owner"))), []*opened{unnest(tags, "D-009", "unnest(list_transform({0}, lambda e: null))", "unnest", "unnest")}, ""},
		{"nothing of the kind", is(id), []*opened{plain}, ""},
	} {
		c := caseOf(tc.where)
		base := &withQuery{name: "base", query: &query{items: []item{{star: true}}, where: constant}}
		c.query.from, c.query.with, c.query.source = tc.from, []*withQuery{base}, &fromQuery{with: base}
		diff, rule := c.listedStop(true)
		if tc.want != "" && (diff != tc.want || rule != "readsTheEmpty") || tc.want == "" && rule == "readsTheEmpty" {
			t.Errorf("%s: listedStop(true) = %q by %q for %s, want %q", tc.name, diff, rule, c.SQL(), tc.want)
		}
		if got, _ := c.listedStop(false); got == "D-009" {
			t.Errorf("%s: listedStop(false) = %q for %s, want no D-009: only a stop of quern alone counts", tc.name, got, c.SQL())
		}
	}
	// A query of WITH that no query reads counts for none: neither computes it.
	unread := caseOf(nil)
	unread.query.with = []*withQuery{{name: "base", query: &query{items: []item{{expr: id}}, where: op(andLevel, truth, "{0} and {1}", []int{andLevel, notLevel}, is(key), constant)}}}
	if got, _ := unread.listedStop(true); got != "" {
		t.Errorf("a query of WITH that no query reads: listedStop(true) = %q for %s, want none", got, unread.SQL())
	}
}

// Only DuckDB stops at a conversion beside a place in a column of nulls, outside
// WHERE of a query with groups, DISTINCT, ORDER BY or LIMIT, where FROM ends in
// outer joins of unnest([]) after an unnest that DuckDB is given as it is, and no
// unnest follows a comma. It is D-009 or D-010, as the first of those unnest([])
// is. Seed 1228 makes such a case (57607) of 100,000: `… from stdin join
// unnest(updated.due) as v(part) on true left join unnest(stdin.marks.owner) as
// w(elem) on true group by "order".done = cast('2026-02-30' as date)::varchar`.
// The forms only close to those stay to fix.
func TestListedStop_BesideNullsAfterTheEmpty(t *testing.T) {
	truth := scalar(kBool)
	place := func(form, key string, k kind) *node {
		n := leaf(scalar(k), form)
		n.reads, n.place = key, true
		return n
	}
	id, tags, nc, o := place("id", "id", kText), place("tags", "tags", kList), place("nc", "nc", kNull), place(`"order"`, "order", kStruct)
	tags.typ = &typ{kind: kList, elem: scalar(kText)}
	done := op(primaryLevel, scalar(kNull), "{0}.done", []int{primaryLevel}, o)
	done.place = true
	day := leaf(scalar(kDate), "cast('2026-02-30' as date)")
	beside := func(of *node, form string) *node {
		n := op(comparisonLevel, truth, "{0} = {1}", []int{memberLevel}, of, op(primaryLevel, scalar(kText), "{0}::varchar", []int{primaryLevel}, day))
		n.fails = form
		return n
	}
	ofPlace, ofColumn := beside(done, besidePlaceOfNulls), beside(nc, besideNulls)
	constant := op(testLevel, truth, "{0} is null", []int{testLevel}, day)
	constant.fails = "a constant"
	count := call(scalar(kInt), "count(*)")
	count.folds = true
	countIf := call(scalar(kHuge), "count_if({0})", ofPlace)
	countIf.folds = true
	isA := op(comparisonLevel, truth, "{0} = 'a'", []int{memberLevel}, id)
	or := op(orLevel, truth, "{0} or {1}", []int{orLevel, andLevel}, isA, ofPlace)

	list := func(j joinForm) *opened {
		return &opened{call: call(scalar(kText), "unnest({0})", tags), elem: place("elem", "elem", kText), table: "u", column: "elem", join: j}
	}
	empty := func(j joinForm, diff string) *opened {
		return &opened{call: call(scalar(kNull), "unnest({0})", nc).inDuckDB(diff, "unnest([])"), elem: place("part", "part", kNull), table: "w", column: "part", join: j}
	}
	nulls := &opened{call: call(scalar(kNull), "unnest({0})", tags).inDuckDB("D-009", "unnest(list_transform({0}, lambda e: null))"), elem: place("piece", "piece", kNull), table: "v", column: "piece", join: leftJoin}
	ends := []*opened{list(joinOnTrue), empty(leftJoin, "D-010")}

	byKey := func(key *node) *query {
		return &query{items: []item{{expr: count, alias: "c"}}, grouped: true, group: []groupKey{{expr: key, item: -1}}}
	}
	cases := []struct {
		name string
		q    *query
		from []*opened
		want string
	}{
		{"a key after a join and a left join of unnest([])", byKey(ofPlace), ends, "D-010"},
		{"a key after a cross join and a left outer join of unnest([])", byKey(ofPlace), []*opened{list(crossJoin), empty(leftOuterJoin, "D-009")}, "D-009"},
		{"a key after two left joins", byKey(ofPlace), []*opened{list(leftJoin), empty(leftJoin, "D-010")}, "D-010"},
		{"a key after a left join of an unnest of NULLs", byKey(ofPlace), []*opened{nulls, empty(leftJoin, "D-010")}, "D-010"},
		{"a key before two left joins of unnest([])", byKey(ofPlace), []*opened{list(joinOnTrue), empty(leftJoin, "D-010"), empty(leftJoin, "D-009")}, "D-010"},
		{"a key after unnest([]), a list and unnest([])", byKey(ofPlace), []*opened{empty(leftJoin, "D-009"), list(joinOnTrue), empty(leftJoin, "D-010")}, "D-010"},
		{"an aggregate", &query{items: []item{{expr: countIf, alias: "c"}}, grouped: true}, ends, "D-010"},
		{"an item with ORDER BY", &query{items: []item{{expr: ofPlace, alias: "r"}, {expr: id}}, order: []order{{expr: id, value: id}}}, ends, "D-010"},
		{"an item with LIMIT", &query{items: []item{{expr: ofPlace, alias: "r"}}, limit: "1"}, ends, "D-010"},
		{"an item with DISTINCT", &query{items: []item{{expr: ofPlace, alias: "r"}}, distinct: true}, ends, "D-010"},
		{"an item alone", &query{items: []item{{expr: ofPlace, alias: "r"}}}, ends, ""},
		{"WHERE with ORDER BY", &query{items: []item{{expr: id}}, where: or, order: []order{{expr: id, value: id}}}, []*opened{list(leftJoin), empty(leftJoin, "D-010")}, ""},
		{"a key beside a column of nulls", byKey(ofColumn), ends, ""},
		{"a key with a constant", byKey(constant), ends, ""},
		{"a key after a comma and a left join of unnest([])", byKey(ofPlace), []*opened{list(comma), empty(leftJoin, "D-010")}, ""},
		{"a key after a comma before the lists", byKey(ofPlace), []*opened{list(joinOnTrue), list(comma), empty(leftJoin, "D-010")}, ""},
		{"a key after a left join of unnest([]) alone", byKey(ofPlace), []*opened{empty(leftJoin, "D-010")}, ""},
		{"a key after a join of unnest([])", byKey(ofPlace), []*opened{list(joinOnTrue), empty(joinOnTrue, "D-010")}, ""},
		{"a key before a list after unnest([])", byKey(ofPlace), []*opened{list(joinOnTrue), empty(leftJoin, "D-010"), list(joinOnTrue)}, ""},
		{"a key after a list alone", byKey(ofPlace), []*opened{list(joinOnTrue)}, ""},
		{"a key without an unnest", byKey(ofPlace), nil, ""},
	}
	for _, tc := range cases {
		c := caseOf(nil)
		c.query, tc.q.from = tc.q, tc.from
		diff, rule := c.listedStop(false)
		if tc.want != "" && (diff != tc.want || rule != "besideNullsAfterTheEmpty") || tc.want == "" && rule == "besideNullsAfterTheEmpty" {
			t.Errorf("%s: listedStop(false) = %q by %q for %s, want %q", tc.name, diff, rule, c.SQL(), tc.want)
		}
		if got, _ := c.listedStop(true); got != "" {
			t.Errorf("%s: listedStop(true) = %q for %s, want none", tc.name, got, c.SQL())
		}
	}
}

// Only DuckDB stops at a conversion beside an AND in the WHERE of a query in FROM,
// also of one in the FROM of another (D-029). Seed 99 makes such a case (8681) of
// 100,000: `select amt from (select labels as amt from (select labels from stdin
// where meta[1]::bigint is null and 3 = any(DUE)) as sub) as sub`. A query
// without a WHERE counts for no AND, and an AND counts for no WHERE of a query
// that holds neither: such a case stays to fix.
func TestListedStop_AnAndInAQueryInAQuery(t *testing.T) {
	truth := scalar(kBool)
	id := leaf(scalar(kText), "id")
	id.reads, id.place = "id", true
	bad := func() *node {
		cast := op(primaryLevel, scalar(kNull), "{0}::bigint", []int{primaryLevel}, id)
		n := op(testLevel, truth, "{0} is null", []int{testLevel}, cast)
		n.fails = "of a column"
		return n
	}
	is := op(comparisonLevel, truth, "{0} = 'a'", []int{memberLevel}, id)
	and := op(andLevel, truth, "{0} and {1}", []int{andLevel, notLevel}, is, bad())
	// over is a query in FROM with the WHERE and the items, over the query inside
	// it if that is not nil.
	over := func(inside *query, where *node, items ...item) *query {
		q := &query{items: append([]item{{star: true}}, items...), where: where}
		if inside != nil {
			q.source = &fromQuery{query: inside, alias: "sub"}
		}
		return q
	}
	for _, tc := range []struct {
		name  string
		inner *query
		want  string
	}{
		{"an AND in the WHERE of a query in FROM", over(nil, and), "D-029"},
		{"an AND in the WHERE of a query in a query in FROM", over(over(nil, and), nil), "D-029"},
		{"an AND in the WHERE of a query in a query in FROM with a WHERE", over(over(nil, and), bad()), "D-029"},
		{"a WHERE without an AND in a query in a query in FROM", over(over(nil, bad()), nil), ""},
		{"an AND in the select list of a query in a query in FROM", over(over(nil, nil, item{expr: and, alias: "ok"}), bad()), "D-029"},
		{"an AND in a query in a query in FROM without a WHERE", over(over(nil, nil, item{expr: and, alias: "ok"}), nil), ""},
		{"an AND in a query in FROM without a WHERE over a WHERE without one", over(over(nil, bad()), nil, item{expr: and, alias: "ok"}), ""},
	} {
		c := caseOf(nil)
		c.query.source = &fromQuery{query: tc.inner, alias: "sub"}
		if got, _ := c.listedStop(false); got != tc.want {
			t.Errorf("%s: listedStop(false) = %q for %s, want %q", tc.name, got, c.SQL(), tc.want)
		}
		if got, _ := c.listedStop(true); got != "" {
			t.Errorf("%s: listedStop(true) = %q for %s, want none", tc.name, got, c.SQL())
		}
	}
}

// Failing names a form that a program may compute before one in a query of WITH
// that no query reads, which neither computes, also where both are forms that
// neither has to compute, and whatever the form there.
func TestFailing_LastInAQueryOfWithThatNoQueryReads(t *testing.T) {
	conversion := func(form string) *node {
		n := leaf(scalar(kDate), "cast('zz' as date)")
		n.fails = form
		return n
	}
	for _, tc := range []struct {
		name   string
		unread *node
		read   *node
		want   string
	}{
		{"a column that the outer query does not read", conversion(unreadWith), conversion(unreadColumn), unreadColumn},
		{"a constant in a query of WITH that no query reads", conversion("a constant"), conversion(unreadColumn), unreadColumn},
		{"nothing else", conversion(unreadWith), nil, unreadWith},
	} {
		c := caseOf(nil)
		c.query.with = []*withQuery{{name: "src", query: &query{items: []item{{expr: tc.unread, alias: "p"}}}}}
		if tc.read != nil {
			c.query.source = &fromQuery{query: &query{items: []item{{star: true}, {expr: tc.read, alias: "p"}}}, alias: "t", hidden: "p"}
		}
		if got := c.Failing(); got != tc.want {
			t.Errorf("%s: Failing() = %q for %s, want %q", tc.name, got, c.SQL(), tc.want)
		}
	}
}

// Only DuckDB stops at a conversion in a side of HAVING that reads other keys
// alone, in a query that groups by an unnest of the select list (D-049), and at
// one in a side that DuckDB makes of `not (a or b)`, there and beside unnest([])
// (D-010) and beside a WHERE (D-029). A NOT whose OR converts outside the keys
// stays one side, and so does a NOT of an AND: such a query stays to fix. So
// does one beside a WHERE whose side converts nothing: quern computes the WHERE
// for every row there.
func TestListedStop_HavingSides(t *testing.T) {
	truth := scalar(kBool)
	place := func(form, key string, k kind) *node {
		n := leaf(scalar(k), form)
		n.reads, n.place = key, true
		return n
	}
	id, s, tags, nc := place("id", "id", kInt), place("s", "s", kText), place("tags", "tags", kList), place("nc", "nc", kNull)
	tags.typ = &typ{kind: kList, elem: scalar(kText)}
	bad := func(of *node) *node {
		cast := op(primaryLevel, scalar(kNull), "{0}::bigint", []int{primaryLevel}, of)
		n := op(testLevel, truth, "{0} is null", []int{testLevel}, cast)
		n.fails = "of a column"
		return n
	}
	zz := op(comparisonLevel, truth, "'zz'::date = date '2026-12-16'", nil)
	zz.fails = "a constant"
	week := op(comparisonLevel, truth, "weekofyear(date '2026-12-16') = 53", nil)
	is := func(of *node) *node { return op(comparisonLevel, truth, "{0} = 'a'", []int{memberLevel}, of) }
	and := func(a, b *node) *node { return op(andLevel, truth, "{0} and {1}", []int{andLevel, notLevel}, a, b) }
	or := func(a, b *node) *node { return op(orLevel, truth, "{0} or {1}", []int{orLevel, andLevel}, a, b) }
	not := func(n *node) *node { return op(notLevel, truth, "not {0}", []int{notLevel}, n) }
	alias := func(form string) *node {
		n := leaf(truth, form)
		n.reads, n.alias = form, true
		return n
	}
	count := call(scalar(kInt), "count(*)")
	count.folds = true
	many := op(comparisonLevel, truth, "{0} > 1", []int{memberLevel}, count)
	opens := call(scalar(kText), "unnest({0})", tags)
	opens.opens = true
	empty := &opened{call: call(scalar(kNull), "unnest({0})", nc).inDuckDB("D-010", "unnest([])"), elem: place("elem", "elem", kText), table: "u", column: "elem"}
	key := bad(s)
	// tag is the unnest that GROUP BY names, flag the item of key, and other an
	// item that converts and is no key.
	items := []item{{expr: opens, alias: "tag"}, {expr: key, alias: "flag"}, {expr: bad(id), alias: "other"}}
	tag, flag, otherItem := alias("tag"), alias("flag"), alias("other")
	byTag := groupKey{expr: opens, item: 0, byAlias: true}
	byKey := groupKey{expr: key, item: -1}
	byS := groupKey{expr: s, item: -1}

	cases := []struct {
		name   string
		where  *node
		having *node
		group  []groupKey
		from   []*opened
		want   string
	}{
		{"HAVING is a key beside an unnest of the select list", nil, bad(s), []groupKey{byTag, byKey}, nil, "D-049"},
		{"HAVING reads the alias of a key", nil, flag, []groupKey{byKey, byTag}, nil, "D-049"},
		{"an OR of HAVING reads a key and a constant", nil, or(zz, is(s)), []groupKey{byTag, byS}, nil, "D-049"},
		{"an OR of HAVING reads a key and the unnest", nil, or(bad(s), is(tag)), []groupKey{byTag, byKey}, nil, ""},
		{"HAVING reads a constant alone", nil, zz, []groupKey{byTag, byS}, nil, ""},
		{"HAVING reads an aggregate", nil, or(many, bad(s)), []groupKey{byTag, byKey}, nil, ""},
		{"HAVING is a key without an unnest of the select list", nil, bad(s), []groupKey{byKey}, nil, ""},
		{"not (a or b) whose b is a key", nil, not(or(many, bad(s))), []groupKey{byTag, byKey}, nil, "D-049"},
		{"not (a or b) whose b reads the alias of a key", nil, not(or(many, flag)), []groupKey{byTag, byKey}, nil, "D-049"},
		{"not (a or (b or c))", nil, not(or(many, or(is(s), flag))), []groupKey{byTag, byKey}, nil, "D-049"},
		{"not (not (a and b))", nil, not(not(and(many, flag))), []groupKey{byTag, byKey}, nil, "D-049"},
		{"not (a or b) whose b converts outside the keys", nil, not(or(many, bad(s))), []groupKey{byTag, byS}, nil, ""},
		{"not (a or b) whose b reads an item that is no key", nil, not(or(many, and(is(s), otherItem))), []groupKey{byTag, byS}, nil, ""},
		{"not (a and b)", nil, not(and(many, bad(s))), []groupKey{byTag, byKey}, nil, ""},
		{"not (a or b) beside unnest([])", nil, not(or(many, flag)), []groupKey{byKey}, []*opened{empty}, "D-010"},
		{"not (a or b) that converts outside the keys beside unnest([])", nil, not(or(many, bad(s))), []groupKey{byS}, []*opened{empty}, ""},
		{"a constant or a key and an aggregate beside unnest([])", nil, or(week, and(flag, many)), []groupKey{byKey}, []*opened{empty}, "D-010"},
		{"a key and an aggregate or a constant beside unnest([])", nil, or(and(many, bad(s)), week), []groupKey{byKey}, []*opened{empty}, "D-010"},
		{"a constant or a key and an aggregate beside an unnest of the select list", nil, or(week, and(flag, many)), []groupKey{byTag, byKey}, nil, "D-049"},
		{"a constant or a key and an aggregate beside a WHERE", is(s), or(week, and(many, bad(s))), []groupKey{byKey}, nil, "D-029"},
		{"a constant or not (a or b) beside unnest([])", nil, or(week, not(or(many, flag))), []groupKey{byKey}, []*opened{empty}, "D-010"},
		{"a constant that fails or a key and an aggregate beside unnest([])", nil, or(zz, and(flag, many)), []groupKey{byKey}, []*opened{empty}, ""},
		{"two constants or a key and an aggregate beside unnest([])", nil, or(week, or(week, and(flag, many))), []groupKey{byKey}, []*opened{empty}, ""},
		{"an aggregate or a key and an aggregate beside unnest([])", nil, or(many, and(flag, many)), []groupKey{byKey}, []*opened{empty}, ""},
		{"a constant or a key and an aggregate whose key converts nothing beside unnest([])", nil, or(week, and(is(s), many)), []groupKey{byS}, []*opened{empty}, ""},
		{"not (a or b) beside a WHERE", is(s), not(or(many, bad(s))), []groupKey{byKey}, nil, "D-029"},
		{"not (a or b) whose b converts nothing beside a WHERE", is(s), not(or(many, is(s))), []groupKey{byS}, nil, ""},
		{"not (a and b) beside a WHERE", is(s), not(and(many, bad(s))), []groupKey{byKey}, nil, ""},
	}
	for _, tc := range cases {
		c := caseOf(tc.where)
		q := c.query
		q.items, q.grouped, q.group, q.having, q.from = items, true, tc.group, tc.having, tc.from
		if got, _ := c.listedStop(false); got != tc.want {
			t.Errorf("%s: listedStop(false) = %q for %s, want %q", tc.name, got, c.SQL(), tc.want)
		}
	}
}

// unnests is the SQL of stage 3 that opens a list, and opensForms what unnestForms
// finds.
var unnests = []string{
	"unnest(", "unlist(", ", unnest(", " cross join unnest(", " join unnest(", " inner join unnest(", " left join unnest(",
	" left outer join unnest(", "lateral unnest(", " on true", ") as u(", ") u(", ") as elem", "[2:3]", "[2:]", "[:-2]", "[1:2]", "[-2:]",
}

// eaches is the SQL of stage 3 that opens an object: json_each in FROM, with the
// joins and the aliases of an unnest there, and the columns that it names itself.
var eaches = []string{
	", json_each(", " cross join json_each(", " join json_each(", " inner join json_each(", " left join json_each(",
	" left outer join json_each(", "lateral json_each(", ") as je(jk, jv, jt)", ") kv(name_2, val_2, type_2)", ") as kv ", "json_each.value",
}

var opensForms = []string{
	"an unnest in from", "an unnest in the select list", "a group by of an unnest", "an unnest after another of a place inside it",
	"an unnest of a list of objects", "an unnest of a list of lists", "an unnest of a list that mixes types", "an unnest of a column of nulls",
	"an unnest of lists that are empty in every row", "an unnest of lists with a null", "an unnest of a column that some rows lack",
	"two unnests in the select list", "a field of an unnest in the select list", "an unnest of a slice", "a table of unnest without an alias",
	"in with a list", "a text after in without parentheses", "a slice of a text", "a warning about unnest that is checked",
}

// lambdas is the SQL of stage 3 that picks from a list, and picks what pickForms
// finds.
var lambdas = []string{
	"list_filter(", "list_transform(", "lambda x: ", "lambda x, i: ", "lambda x, : ", "lambda y", "lambda x: x", "lambda x: x.",
	"[x for x in ", " for x in ", " for x, i in ", " for 'x' in ", " for x, in ", " for y in ", " if ",
	"len(list_filter(", "list_contains(list_transform(", "= any(list_filter(", " in [",
}

var picks = []string{
	"a lambda over a list of objects", "a lambda over a list of lists", "a lambda over a list that mixes types",
	"a lambda over a column of nulls", "a lambda over lists that are empty in every row", "a lambda over lists with a null",
	"a lambda over a slice", "a lambda inside another", "a lambda over another", "a comprehension with if",
	"a comprehension without if", "the place of an element", "a parameter in capitals", "a lambda that reads the row",
	"a lambda in the select list", "a lambda in WHERE", "a lambda in ORDER BY", "a lambda in a query in FROM",
	"a lambda in a query inside an expression", "a lambda in the WHERE of a query with groups",
	"a lambda in a key of GROUP BY", "a lambda in an aggregate", "a lambda in HAVING", "a date of D-022 in a lambda",
}

// pickForms are the forms of stage 3 that pick from a list in the case.
func pickForms(c *Case) []string {
	var out []string
	add := func(form string, ok bool) {
		if ok && !slices.Contains(out, form) {
			out = append(out, form)
		}
	}
	picks := func(n *node) bool { return !n.all(func(m *node) bool { return m.picks == nil }) }
	q := c.query
	q.each(func(n *node) bool {
		p := n.picks
		if p == nil {
			if n.subquery != nil {
				add("a lambda in a query inside an expression", picks(n.subquery.where))
			}
			add("a lambda in an aggregate", n.folds && picks(n))
			add("a date of D-022 in a lambda", n.diff == "D-022" && strings.Contains(n.form, "lambda x:"))
			return true
		}
		t := p.list.typ
		add("a lambda over a list of objects", t.kind == kList && t.elem.kind == kStruct)
		add("a lambda over a list of lists", t.kind == kList && t.elem.kind == kList)
		add("a lambda over a list that mixes types", t.kind == kList && t.elem.kind == kMixed)
		add("a lambda over a column of nulls", t.kind == kNull && p.list.reads != "")
		add("a lambda over lists that are empty in every row", t.kind == kList && t.elem.kind == kNull)
		add("a lambda over lists with a null", p.holes)
		add("a lambda over a slice", strings.HasPrefix(p.list.form, "{0}[") && strings.Contains(p.list.form, ":"))
		add("a lambda inside another", p.inner)
		add("a lambda over another", p.chained)
		add("a comprehension with if", p.cond)
		add("a comprehension without if", p.form == comprehension && !p.cond)
		add("the place of an element", p.place != "")
		add("a parameter in capitals", strings.Contains(c.SQL(), " X") || strings.Contains(c.SQL(), "(X"))
		add("a lambda that reads the row", !n.kids[1].all(func(m *node) bool {
			return m.reads == "" || slices.Contains(elementNames, m.reads) || slices.Contains(placeNames, m.reads)
		}))
		return true
	})
	for _, it := range q.items {
		add("a lambda in the select list", !it.star && picks(it.expr))
	}
	add("a lambda in WHERE", q.where != nil && picks(q.where))
	add("a lambda in the WHERE of a query with groups", q.grouped && q.where != nil && picks(q.where))
	add("a lambda in HAVING", q.having != nil && picks(q.having))
	for _, k := range q.group {
		add("a lambda in a key of GROUP BY", k.item < 0 && picks(k.expr) || k.item >= 0 && picks(q.items[k.item].expr))
	}
	for _, o := range q.order {
		add("a lambda in ORDER BY", picks(o.expr))
	}
	for _, inner := range q.allInner() {
		inner.own(func(n *node) bool {
			add("a lambda in a query in FROM", n.picks != nil)
			return true
		})
	}
	return out
}

// subqueries are the forms of stage 3 that put a query in a query, and what
// subqueryForms finds.
var subqueries = []string{
	"a query in FROM", "a query in FROM without AS", "a query in FROM without an alias", "a query in FROM named stdin",
	"new names of the columns", "a query of WITH", "a query of WITH over another", "a query of WITH named stdin",
	"a query of WITH that no query reads", "not materialized", "a query in FROM in a query in FROM",
	"an inner query with ORDER BY", "an inner query with LIMIT", "an inner query with OFFSET", "an inner query with DISTINCT",
	"an inner query with *", "an inner query with * exclude", "an inner query with an alias of the outer one",
	"the name of another column", "a column that the inner query calculates", "a guard in the outer WHERE",
	"exists", "a query in the place of a value", "a query inside an expression of an inner query",
	"a query inside an expression inside another", "a column of the row in a query inside an expression",
	"unnest as the column", "from first in a query inside an expression",
	"a conversion in a query in FROM or of WITH that DuckDB may compute",
}

// subqueryForms are the forms of stage 3 that put a query in a query in the case.
func subqueryForms(c *Case) []string {
	var out []string
	add := func(form string, ok bool) {
		if ok && !slices.Contains(out, form) {
			out = append(out, form)
		}
	}
	q := c.query
	sql := c.SQL()
	if c.planted() != "" {
		add("planted: "+c.planted(), true)
	}
	if s := q.source; s != nil {
		add("a query in FROM", s.query != nil)
		add("a query in FROM without AS", s.query != nil && s.alias != "" && s.bare)
		add("a query in FROM without an alias", s.query != nil && s.alias == "")
		add("a query in FROM named stdin", s.query != nil && s.alias == "stdin")
		add("a query of WITH", s.with != nil)
		add("a query of WITH named stdin", s.with != nil && s.with.name == "stdin")
		add("new names of the columns", len(s.columns) > 0 || slices.ContainsFunc(q.with, func(w *withQuery) bool { return len(w.columns) > 0 }))
		add("a query in FROM in a query in FROM", s.query != nil && s.query.source != nil)
	}
	add("a query of WITH over another", slices.ContainsFunc(q.with, func(w *withQuery) bool { return w.query.source != nil }))
	add("a query of WITH that no query reads", slices.ContainsFunc(q.with, func(w *withQuery) bool { return !q.readsWith(w) }))
	add("not materialized", slices.ContainsFunc(q.with, func(w *withQuery) bool { return w.notMaterialized }))
	for _, inner := range q.allInner() {
		add("an inner query with ORDER BY", len(inner.order) > 0)
		add("an inner query with LIMIT", inner.limit != "")
		add("an inner query with OFFSET", inner.offset != "")
		add("an inner query with DISTINCT", inner.distinct)
		add("an inner query with an alias of the outer one", inner.table != "" && inner.table == q.table)
		add("an inner query with an alias of the outer one", inner.table != "" && q.source != nil && inner.table == q.source.alias)
		for _, it := range inner.items {
			add("an inner query with *", it.star && len(it.exclude) == 0)
			add("an inner query with * exclude", it.star && len(it.exclude) > 0)
			add("the name of another column", !it.star && it.alias != "" && slices.ContainsFunc(c.input.columns(), func(col column) bool { return col.name == it.alias }))
			add("a column that the inner query calculates", !it.star && !it.expr.place && it.expr.fails == "" && it.alias != "")
		}
		add("a query inside an expression of an inner query", strings.Contains(c.write(inner, false), " from unnest("))
	}
	add("a guard in the outer WHERE", q.source != nil && c.planted() == droppedRow)
	add("a conversion in a query in FROM or of WITH that DuckDB may compute", q.computesInner() && q.innerFails())
	q.each(func(n *node) bool {
		if n.subquery != nil {
			add("exists", strings.HasPrefix(n.form, "exists "))
			add("a query in the place of a value", strings.HasPrefix(n.form, "("))
			add("a query inside an expression inside another", slices.ContainsFunc(n.kids, func(k *node) bool {
				return !k.all(func(m *node) bool { return m.subquery == nil })
			}))
			lq := n.subquery
			add("a column of the row in a query inside an expression", lq.readsTheRow())
			add("from first in a query inside an expression", strings.Contains(n.form, "(from "))
		}
		return true
	})
	add("unnest as the column", strings.Contains(sql, "where unnest") || strings.Contains(sql, "(unnest)"))
	return out
}

// unnestForms are the forms of stage 3 that open a list in the case.
func unnestForms(c *Case) []string {
	var out []string
	add := func(form string, ok bool) {
		if ok && !slices.Contains(out, form) {
			out = append(out, form)
		}
	}
	q := c.query
	opensList := func(n *node) {
		list := n.kids[0]
		add("an unnest of a list of objects", list.typ.kind == kList && list.typ.elem.kind == kStruct)
		add("an unnest of a list of lists", list.typ.kind == kList && list.typ.elem.kind == kList)
		add("an unnest of a list that mixes types", list.typ.kind == kList && list.typ.elem.kind == kMixed)
		add("an unnest of a column of nulls", list.typ.kind == kNull && list.reads != "")
		add("an unnest of lists that are empty in every row", list.typ.kind == kList && list.typ.elem.kind == kNull)
		add("an unnest of a slice", strings.Contains(list.form, ":"))
		if list.reads == "" {
			return
		}
		for _, row := range c.input.rows {
			at := slices.IndexFunc(row.members, func(m member) bool { return m.key == list.reads })
			add("an unnest of a column that some rows lack", at < 0)
			add("an unnest of lists with a null", at >= 0 && slices.ContainsFunc(row.members[at].value.list, value.isNull))
		}
	}
	for i, u := range q.from {
		if u.elem == nil {
			continue
		}
		add("an unnest in from", true)
		add("a table of unnest without an alias", u.alias == noAlias)
		opensList(u.call)
		for _, earlier := range q.from[:i] {
			add("an unnest after another of a place inside it", earlier.elem != nil && !u.call.all(func(n *node) bool { return n.reads != earlier.column }))
		}
	}
	opened := 0
	for _, it := range q.items {
		if it.star || !it.expr.opened() {
			continue
		}
		opened++
		add("an unnest in the select list", true)
		add("a field of an unnest in the select list", !it.expr.opens)
		it.expr.all(func(n *node) bool {
			if n.opens {
				opensList(n)
			}
			return true
		})
	}
	add("two unnests in the select list", opened > 1)
	add("a group by of an unnest", slices.ContainsFunc(q.group, func(k groupKey) bool { return k.expr.opened() }))
	q.each(func(n *node) bool {
		add("in with a list", strings.HasSuffix(n.form, " in {1}"))
		add("a text after in without parentheses", strings.HasPrefix(n.form, "'ready' ") && strings.HasSuffix(n.form, "in {0}"))
		add("a slice of a text", strings.Contains(n.form, "{0}[") && strings.Contains(n.form, ":") && n.typ.kind == kText)
		return true
	})
	if _, checked := Unnested(compare.QuernWarnings, c); checked > 0 {
		add("a warning about unnest that is checked", true)
	}
	return out
}

// A lambda or a list comprehension over a list that is a constant for DuckDB is a
// constant too, unless its body reads the row: GROUP BY ALL leaves such a key out
// in DuckDB, which then has one group. Seed 31 made such a case (46764) of
// 100,000, `group by all` beside `len(list_filter(title.owner, lambda x: …))`,
// where title is an object without keys in every row (D-009).
func TestFixed_APick(t *testing.T) {
	list := &typ{kind: kList, elem: scalar(kText)}
	place := func(form string) *node {
		n := leaf(list, form)
		n.reads, n.place = form, true
		return n
	}
	null := place("title.owner").inDuckDB("D-009", "null")
	element := func(name string) *node {
		n := leaf(scalar(kText), name)
		n.reads = name
		return n
	}
	is := func(x *node) *node { return op(comparisonLevel, scalar(kBool), "{0} = 'a'", []int{memberLevel}, x) }
	filter := func(l, cond *node, element, at string) *node {
		n := call(list, "list_filter({0}, lambda "+element+": {1})", l, cond)
		n.picks = &lambdaPick{form: filterForm, list: l, element: element, place: at}
		return n
	}
	for _, tc := range []struct {
		name string
		n    *node
		want bool
	}{
		{"a lambda over a constant that reads its element", filter(null, is(element("x")), "x", ""), true},
		{"a lambda over a constant that reads its place", filter(null, is(element("i")), "x", "i"), true},
		{"a lambda over a constant that reads the row", filter(null, is(place("tags")), "x", ""), false},
		{"a lambda over a column", filter(place("tags"), is(element("x")), "x", ""), false},
		{"a lambda in a lambda over a constant", filter(null, call(scalar(kBool), "len({0}) > 0", filter(null, is(element("x")), "y", "")), "x", ""), true},
		{"a lambda that reads the element of another one", filter(null, is(element("y")), "x", ""), false},
	} {
		if got := tc.n.fixed(); got != tc.want {
			t.Errorf("%s: fixed() = %v for %s, want %v", tc.name, got, tc.n.sql(anyLevel, true), tc.want)
		}
	}
}

// A list after IN beside a value that is null in every row has no number in
// quotes beside a number without them: DuckDB stops at `null in ('10', 2.5)`.
// Seed 31 made such a case (18707) of 100,000.
func TestUnquotedBeside(t *testing.T) {
	forms := func(list []*node) string {
		var out []string
		for _, n := range list {
			out = append(out, n.form)
		}
		return strings.Join(out, ", ")
	}
	for _, tc := range []struct{ list, want string }{
		{"'10', 2.5", "10, 2.5"},
		{"'2.5', 10, '-1'", "2.5, 10, -1"},
		{"'10', 1e1", "10, 1e1"},
		{"'10', '2.5'", "'10', '2.5'"},
		{"'10'", "'10'"},
		{"'a', 2.5", "'a', 2.5"},
		{"'true', true", "'true', true"},
	} {
		var list []*node
		for _, form := range strings.Split(tc.list, ", ") {
			list = append(list, leaf(scalar(kText), form))
		}
		if got := forms(unquotedBeside(list)); got != tc.want {
			t.Errorf("unquotedBeside(%s) = %s, want %s", tc.list, got, tc.want)
		}
	}
}

// The list of `= any(…)` in a query with groups has no lambda whose body reads a
// key that holds a lambda that gives its element the same name: DuckDB refuses
// it. Seed 20261231 made such a case (27878) of 100,000.
func TestShadowsAKey(t *testing.T) {
	list := &typ{kind: kList, elem: scalar(kText)}
	m, l := leaf(list, "m"), leaf(list, "l")
	m.reads, m.place, l.reads, l.place = "m", true, "l", true
	element := func(name string) *node {
		n := leaf(scalar(kText), name)
		n.reads = name
		return n
	}
	over := func(element string, value *node) *node {
		n := op(primaryLevel, list, "[{1} for "+element+" in {0}]", []int{primaryLevel, anyLevel}, m, value)
		n.picks = &lambdaPick{form: comprehension, list: m, element: element}
		return n
	}
	filter := func(element string, cond *node) *node {
		n := call(list, "list_filter({0}, lambda "+element+": {1})", l, cond)
		n.picks = &lambdaPick{form: filterForm, list: l, element: element}
		return n
	}
	key := over("x", element("x"))
	notNull := func(x *node) *node { return op(testLevel, scalar(kBool), "{0} is not null", []int{testLevel}, x) }
	g := &maker{keys: []operand{{node: key}}}
	for _, tc := range []struct {
		name string
		n    *node
		want bool
	}{
		{"the key in a lambda of the same name", filter("x", notNull(key)), true},
		{"the key in a lambda of another name", filter("y", notNull(key)), false},
		{"the key outside a lambda", key, false},
		{"the key again in a lambda of the same name", filter("x", notNull(over("x", element("x")))), true},
		{"another comprehension in a lambda of the same name", filter("x", notNull(over("x", notNull(element("x"))))), false},
	} {
		if got := g.shadowsAKey(tc.n); got != tc.want {
			t.Errorf("%s: shadowsAKey(%s) = %v, want %v", tc.name, tc.n.sql(anyLevel, false), got, tc.want)
		}
	}
}

// HAVING reads no alias of an item that reads the alias of an item with a lambda:
// DuckDB binds both again there. Seed 20261231 made such a case (84243) of
// 100,000.
func TestAliasesAPick_ThroughAnAlias(t *testing.T) {
	list := &typ{kind: kList, elem: scalar(kText)}
	m := leaf(list, "m")
	m.reads, m.place = "m", true
	x := leaf(scalar(kText), "x")
	x.reads = "x"
	pick := op(primaryLevel, list, "[{1} for x in {0}]", []int{primaryLevel, anyLevel}, m, x)
	pick.picks = &lambdaPick{form: comprehension, list: m, element: "x"}
	alias := func(name string) *node {
		n := leaf(scalar(kText), name)
		n.alias = true
		return n
	}
	items := []item{
		{expr: pick, alias: "flag"},
		{expr: call(scalar(kBool), "len({0}) > 0", alias("flag")), alias: "x1"},
		{expr: m, alias: "plain"},
		{expr: call(scalar(kBool), "len({0}) > 0", alias("plain")), alias: "x2"},
	}
	for _, tc := range []struct {
		name string
		want bool
	}{{"flag", true}, {"x1", true}, {"plain", false}, {"x2", false}} {
		if got := aliasesAPick(alias(tc.name), items); got != tc.want {
			t.Errorf("aliasesAPick(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A conversion in a list after IN beside nulls in an aggregate is D-049, also
// beside an AND: the rules of D-029 look for an AND, and not for the conversion.
func TestListedStop_InAFoldBeforeAnAnd(t *testing.T) {
	id := leaf(scalar(kInt), "id")
	id.reads, id.place = "id", true
	is := op(comparisonLevel, scalar(kBool), "{0} = 1", []int{memberLevel}, id)
	and := op(andLevel, scalar(kBool), "{0} and {1}", []int{andLevel, notLevel}, is, is)
	in := op(memberLevel, scalar(kBool), "null in ({0})", []int{anyLevel}, leaf(scalar(kDate), "cast('zz' as date)"))
	in.fails = inAFold
	counted := call(scalar(kInt), "count_if({0})", in)
	counted.folds = true
	c := caseOf(and)
	c.query.items = []item{{expr: counted, alias: "n"}}
	c.query.grouped = true
	if diff, rule := c.listedStop(false); diff != "D-049" || rule != "inAFold" {
		t.Errorf("listedStop(false) = %q by %q for %s, want D-049 by inAFold", diff, rule, c.SQL())
	}
}

// Only DuckDB stops at a conversion in the WHERE of a query inside an item of a
// query in FROM, before another item with a query inside (D-049).
func TestListedStop_InnerAskedBefore(t *testing.T) {
	truth := scalar(kBool)
	id := leaf(scalar(kText), "id")
	id.reads, id.place = "id", true
	tags := leaf(&typ{kind: kList, elem: scalar(kText)}, "tags")
	tags.reads, tags.place = "tags", true
	e := leaf(scalar(kText), "e")
	e.reads, e.place = "e", true
	bad := op(testLevel, truth, "{0} is null", []int{testLevel}, op(primaryLevel, scalar(kNull), "{0}::bigint", []int{primaryLevel}, e))
	bad.fails = "of a column"
	asked := func(where *node) *node {
		lq := &listQuery{unnest: call(scalar(kText), "unnest({0})", tags), alias: " as s(e)", column: "e", where: where}
		var kids []*node
		n := call(scalar(kText), lq.write("e", false, "", &kids), kids...)
		n.subquery = lq
		return n
	}
	for _, tc := range []struct {
		name  string
		items []item
		want  string
	}{
		{"before another one", []item{{star: true}, {expr: asked(bad), alias: "n"}, {expr: asked(nil), alias: "m"}}, "D-049"},
		{"before two others", []item{{star: true}, {expr: asked(bad), alias: "n"}, {expr: id, alias: "k"}, {expr: asked(nil), alias: "m"}}, "D-049"},
		{"after another one", []item{{star: true}, {expr: asked(nil), alias: "m"}, {expr: asked(bad), alias: "n"}}, ""},
		{"alone", []item{{star: true}, {expr: asked(bad), alias: "n"}}, ""},
	} {
		c := caseOf(nil)
		c.query.source = &fromQuery{query: &query{items: tc.items}, alias: "a"}
		diff, rule := c.listedStop(false)
		if tc.want != "" && (diff != tc.want || rule != "innerAskedBefore") || tc.want == "" && rule == "innerAskedBefore" {
			t.Errorf("%s: listedStop(false) = %q by %q for %s, want %q", tc.name, diff, rule, c.SQL(), tc.want)
		}
	}
}

// A field of the column of an unnest of FROM that DuckDB is given as unnest([])
// reads no row in a query inside an expression: DuckDB computes the list after
// IN beside nulls once there. The column itself, and an element of it, read the
// row. Seed 1231 made such a case of 100,000, with elem.owner. The element and
// the place that a lambda names read no row either, and a column of the row in
// the lambda does: seed 1 made a case of 100,000 with `lambda x: x.owner[1] =
// 'done'`, which DuckDB computed once.
func TestReadsTheRowBut(t *testing.T) {
	elem := leaf(scalar(kNull), "elem")
	elem.reads, elem.place = "elem", true
	nc := leaf(scalar(kNull), "nc")
	nc.reads, nc.place = "nc", true
	named := func(name string) *node {
		n := leaf(scalar(kNull), name)
		n.reads, n.place = strings.ToLower(strings.Trim(name, "()")), true
		return n
	}
	lambda := func(body *node) *node {
		return op(primaryLevel, scalar(kNull), "list_filter({0}, lambda x, i: {1})", []int{primaryLevel, anyLevel}, named("unnest"), body)
	}
	at := func(form string, of *node) *node {
		n := op(primaryLevel, scalar(kNull), "{0}"+form, []int{primaryLevel}, of)
		n.place = true
		return n
	}
	is := func(x *node) *node { return op(testLevel, scalar(kBool), "{0} is null", []int{testLevel}, x) }
	empty := &opened{call: call(scalar(kNull), "unnest({0})", nc).inDuckDB("D-010", "unnest([])"), elem: elem, table: "w", column: "elem", join: leftJoin}
	list := &opened{call: call(scalar(kNull), "unnest({0})", nc), elem: elem, table: "w", column: "elem", join: leftJoin}
	for _, tc := range []struct {
		name  string
		where *node
		from  *opened
		want  bool
	}{
		{"a field", is(at(".owner", elem)), empty, false},
		{"a field of a field", is(at(".owner", at(".owner", elem))), empty, false},
		{"an element of a field", is(at("[1]", at(".owner", elem))), empty, false},
		{"the column", is(elem), empty, true},
		{"an element", is(at("[1]", elem)), empty, true},
		{"a field of an unnest of a list", is(at(".owner", elem)), list, true},
		{"the element of a lambda", is(lambda(is(at("[1]", at(".owner", named("x")))))), list, false},
		{"the element of a lambda in HAVING", is(lambda(is(at(".owner", named("(X)"))))), list, false},
		{"the place of a lambda", is(lambda(is(named("i")))), list, false},
		{"a column of the row in a lambda", is(lambda(is(named("id")))), list, true},
		{"a field of a column of nulls", is(at(".owner", nc)), list, false},
		{"an element of a field of a column of nulls", is(at("[1]", at(".owner", nc))), list, false},
		{"a column of nulls", is(nc), list, true},
		{"an element of a column of nulls", is(at("[1]", nc)), list, true},
		{"a field of an element of a column of nulls", is(at(".owner", at("[1]", nc))), list, true},
	} {
		q := &query{from: []*opened{tc.from}}
		if got := q.readsTheRowBut(&listQuery{where: tc.where}); got != tc.want {
			t.Errorf("%s: readsTheRowBut(%s) = %v, want %v", tc.name, tc.where.sql(anyLevel, false), got, tc.want)
		}
	}
}

// A conversion that fails in the WHERE of a query in FROM or of WITH is D-029
// when DuckDB alone stops, beside a side of the WHERE of a query around it, or
// of its HAVING on keys, that comes into the inner query: measured with DuckDB
// 2.0.1 over [{"id":1,"v":"2026-01-02","ok":true,"tags":["a"]},
// {"id":2,"v":"web","ok":false,"tags":["b"]}], as `select id from (select id,
// ok from stdin where v::date > '2025-01-01') as t where ok::double = 1`. The
// rule finds none of the forms in which both stop there, but a query inside an
// expression in another side of the inner AND, which innerAnd counts before it
// (see sideIntoInner).
func TestSideIntoInner(t *testing.T) {
	truth := scalar(kBool)
	column := func(name string) *node {
		n := leaf(truth, name)
		n.reads = name
		return n
	}
	ok := column("ok")
	fails := func() *node {
		n := leaf(truth, "v::date > '2025-01-01'")
		n.fails = "of a column"
		return n
	}
	side := func() *node { return op(comparisonLevel, truth, "{0}::double = 1", []int{primaryLevel}, ok) }
	anyOf := func() *node { return leaf(truth, "'a' = any(tags)") }
	inside := func() *node {
		n := leaf(truth, "exists (select 1 from unnest(tags) as e where e = 'a')")
		n.subquery = &listQuery{}
		return n
	}
	lambda := func() *node {
		n := leaf(truth, "len(list_filter(tags, lambda x: x = 'a')) > 0")
		n.picks = &lambdaPick{}
		return n
	}
	and := func(a, b *node) *node { return op(andLevel, truth, "{0} and {1}", []int{andLevel}, a, b) }
	or := func(a, b *node) *node { return op(orLevel, truth, "{0} or {1}", []int{orLevel, andLevel}, a, b) }
	count := call(scalar(kInt), "count(*)")
	count.folds = true
	many := op(comparisonLevel, truth, "{0} > 5", []int{memberLevel}, count)
	opens := leaf(scalar(kText), "unnest(tags)")
	opens.opens = true
	tags := leaf(&typ{kind: kList, elem: scalar(kText)}, "tags")
	tags.reads = "tags"

	// read is a query over the query in, and the innermost one has the WHERE.
	star := func(where *node) *query { return &query{items: []item{{star: true}}, where: where} }
	read := func(q, in *query) *query {
		q.source = &fromQuery{query: in, alias: "t"}
		return q
	}
	grouped := func(having *node, keys ...*node) *query {
		q := &query{items: []item{{expr: count, alias: "c"}}, grouped: true, having: having}
		for _, k := range keys {
			q.group = append(q.group, groupKey{expr: k, item: -1})
		}
		return q
	}
	with := func(q *query, change func(*query)) *query {
		change(q)
		return q
	}
	for _, tc := range []struct {
		name string
		q    *query
		want bool
	}{
		{"a WHERE around the query", read(star(side()), star(fails())), true},
		{"a WHERE around a query around the query", read(star(side()), read(star(nil), star(fails()))), true},
		{"a WHERE of a query between, below a query without one", read(star(nil), read(star(side()), star(fails()))), true},
		{"a HAVING on a key", read(grouped(side(), ok), star(fails())), true},
		{"a HAVING on a key beside one on an aggregate", read(grouped(and(side(), many), ok), star(fails())), true},
		{"a side beside = any in the outer WHERE", read(star(and(side(), anyOf())), star(fails())), true},
		{"a side beside a lambda in the outer WHERE", read(star(and(lambda(), side())), star(fails())), true},
		{"a side of a query between beside = any", read(star(nil), read(star(and(side(), anyOf())), star(fails()))), true},
		{"an inner WHERE with = any beside the conversion", read(star(side()), star(or(fails(), anyOf()))), true},
		{"an inner WHERE with a query inside beside the conversion", read(star(side()), star(or(fails(), inside()))), true},
		{"an outer query with ORDER BY and DISTINCT", read(with(star(side()), func(q *query) { q.distinct, q.order = true, []order{{expr: ok, value: ok}} }), star(fails())), true},
		{"an outer query with LIMIT", read(with(star(side()), func(q *query) { q.limit = "5" }), star(fails())), true},
		{"an inner query with DISTINCT and ORDER BY", read(star(side()), with(star(fails()), func(q *query) { q.distinct, q.order = true, []order{{expr: ok, value: ok}} })), true},

		{"no WHERE around the query", read(star(nil), star(fails())), false},
		{"no conversion in the inner WHERE", read(star(side()), star(ok)), false},
		{"the conversion in the outer WHERE", read(star(fails()), star(side())), false},
		{"no query in FROM", star(and(side(), fails())), false},
		{"a HAVING on an aggregate", read(grouped(many, ok), star(fails())), false},
		{"a HAVING on a key in a query that groups by an unnest", read(grouped(side(), opens, ok), star(fails())), false},
		{"= any alone in the outer WHERE", read(star(anyOf()), star(fails())), false},
		{"a lambda alone in the outer WHERE", read(star(lambda()), star(fails())), false},
		{"a query inside the outer WHERE", read(star(and(side(), inside())), star(fails())), false},
		{"an unnest in the FROM of the outer query", read(with(star(side()), func(q *query) {
			q.from = []*opened{{call: call(scalar(kText), "unnest({0})", tags), elem: leaf(scalar(kText), "elem"), table: "u", column: "elem", join: comma}}
		}), star(fails())), false},
		{"an inner query with LIMIT", read(star(side()), with(star(fails()), func(q *query) { q.limit = "5" })), false},
		{"an inner query with OFFSET", read(star(side()), with(star(fails()), func(q *query) { q.offset = "0" })), false},
		{"a query between with LIMIT", read(star(side()), read(with(star(nil), func(q *query) { q.limit = "5" }), star(fails()))), false},
		{"a query between whose WHERE is = any", read(star(side()), read(star(anyOf()), star(fails()))), false},
		{"a query between whose WHERE has a query inside", read(star(side()), read(star(and(side(), inside())), star(fails()))), false},
		{"an inner select list with a query inside", read(star(side()), with(star(fails()), func(q *query) { q.items = append(q.items, item{expr: inside(), alias: "n"}) })), false},
		{"an inner ORDER BY with a query inside", read(star(side()), with(star(fails()), func(q *query) { q.order = []order{{expr: inside(), value: inside()}} })), false},
		{"an inner WHERE with = any and a query inside", read(star(side()), star(or(or(fails(), inside()), anyOf()))), false},
	} {
		c := caseOf(nil)
		c.query = tc.q
		if got := tc.q.sideIntoInner(); got != tc.want {
			t.Errorf("%s: sideIntoInner = %v for %s, want %v", tc.name, got, c.SQL(), tc.want)
		}
	}

	// listedStop names the rule where no rule before it does: with no AND in the
	// query, and only where DuckDB alone stops.
	c := caseOf(nil)
	c.query = read(star(side()), star(fails()))
	if diff, rule := c.listedStop(false); diff != "D-029" || rule != "sideIntoInner" {
		t.Errorf("listedStop(false) = %q by %q for %s, want D-029 by sideIntoInner", diff, rule, c.SQL())
	}
	if diff, rule := c.listedStop(true); diff != "" {
		t.Errorf("listedStop(true) = %q by %q for %s, want none", diff, rule, c.SQL())
	}
	// A query of WITH that no query reads counts for none.
	unread := caseOf(side())
	unread.query.with = []*withQuery{{name: "base", query: star(fails())}}
	if diff, rule := unread.listedStop(false); diff != "" {
		t.Errorf("a query of WITH that no query reads: listedStop(false) = %q by %q for %s, want none", diff, rule, unread.SQL())
	}
}

// An expect of a list names any difference by which listedStop lets one of the
// two stop alone.
func TestStopsAlone_HasWhatListedStopFinds(t *testing.T) {
	found := 0
	for i := range 20000 {
		c := New(1, i)
		for _, quern := range []bool{true, false} {
			if diff, rule := c.listedStop(quern); diff != "" {
				found++
				if !slices.Contains(stopsAlone[quern], diff) {
					t.Errorf("case %d: listedStop(%v) = %s by %s, which stopsAlone does not have", i, quern, diff, rule)
				}
			}
		}
	}
	if found == 0 {
		t.Fatal("listedStop finds no difference")
	}
}
