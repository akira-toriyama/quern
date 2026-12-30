package bind

import (
	"slices"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/parse"
	"github.com/akira-toriyama/quern/internal/value"
)

// shop is an input with lists of texts, of objects and of lists, and with
// columns that have the names that an UNNEST gets below.
var shop = stdin(
	field("id", value.VarcharType),
	field("tags", value.ListOf(value.VarcharType)),
	field("steps", value.ListOf(value.StructOf(field("text", value.VarcharType), field("tags", value.ListOf(value.VarcharType))))),
	field("grid", value.ListOf(value.ListOf(value.BigIntType))),
	field("meta", value.StructOf(field("labels", value.ListOf(value.VarcharType)), field("k", value.BigIntType))),
	field("closed", value.NullType),
	field("none", value.ListOf(value.NullType)),
	field("mix", mixed()),
	field("u", value.StructOf(field("k", value.BigIntType))),
)

func TestBind_Unnest(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		want string
	}{
		{"a table and a column", "select id, tag from stdin, unnest(tags) as t(tag)", "id=id#0:VARCHAR, tag=tag#9:VARCHAR | unnest tags#1 as tag"},
		{"the table in front of the column, and the input in front of the list", "select T.Tag from stdin, unnest(stdin.tags) as t(tag)", "tag=tag#9:VARCHAR | unnest tags#1 as tag"},
		{"an alias alone is the table and the column", "select tag, tag.tag, tag.unnest, unnest from stdin, unnest(tags) as tag",
			"tag=tag#9:VARCHAR, tag=tag#9:VARCHAR, unnest=unnest#9:VARCHAR, unnest=unnest#9:VARCHAR | unnest tags#1 as tag"},
		{"no alias", "select unnest, unnest.unnest from stdin, unnest(tags)", "unnest=unnest#9:VARCHAR, unnest=unnest#9:VARCHAR | unnest tags#1 as unnest"},
		{"only the first of the column names counts", "select b from stdin, unnest(tags) as a(b, c)", "b=b#9:VARCHAR | unnest tags#1 as b"},
		{"LEFT JOIN", "select tag from stdin left join unnest(tags) as t(tag) on true", "tag=tag#9:VARCHAR | left unnest tags#1 as tag"},
		{"a field of an element", "select step.text, s.step.tags[1] from stdin, unnest(steps) as s(step)",
			"text=step#9.text#0:VARCHAR, s.step.tags[1]=step#9.tags#1[1]:VARCHAR | unnest steps#2 as step"},
		{"a field of an element after an alias alone", "select s.text, s.unnest.text, s.s.text from stdin, unnest(steps) as s",
			"text=s#9.text#0:VARCHAR, text=unnest#9.text#0:VARCHAR, text=s#9.text#0:VARCHAR | unnest steps#2 as s"},
		{"a list in an element", "select tag from stdin, unnest(steps) as s, unnest(s.tags) as t(tag)",
			"tag=tag#10:VARCHAR | unnest s#9.tags#1 as tag | unnest steps#2 as s"},
		{"a list of lists", "select x from stdin, unnest(grid) as g(line) left join unnest(line) as l(x) on true",
			"x=x#10:BIGINT | left unnest line#9 as x | unnest grid#3 as line"},
		{"a list in an object", "select label from stdin, unnest(meta.labels) as l(label)", "label=label#9:VARCHAR | unnest meta#4.labels#0 as label"},
		{"a column that is null in every row", "select x from stdin, unnest(closed) as c(x)", `x=x#9:"NULL" | unnest closed#5 as x`},
		{"a list that is empty in every row", "select x from stdin, unnest(none) as c(x)", `x=x#9:"NULL" | unnest none#6 as x`},
		{"a column with the name of the table", "select u, u.k, u.x from stdin, unnest(tags) as u(x)", "u=u#8:STRUCT(k BIGINT), k=u#8.k#0:BIGINT, x=x#9:VARCHAR | unnest tags#1 as x"},

		{"the star has the columns of the input and then those of the UNNESTs", "select * from stdin, unnest(tags) as t(tag), unnest(grid) as line",
			`id=id#0:VARCHAR, tags=tags#1:VARCHAR[], steps=steps#2:STRUCT("text" VARCHAR, tags VARCHAR[])[], grid=grid#3:BIGINT[][], meta=meta#4:STRUCT(labels VARCHAR[], k BIGINT), closed=closed#5:"NULL", none=none#6:"NULL"[], mix=mix#7:JSON, u=u#8:STRUCT(k BIGINT), tag=tag#9:VARCHAR, line=line#10:BIGINT[] | unnest grid#3 as line | unnest tags#1 as tag`},
		{"the star of an UNNEST and of the input", "select t.*, stdin.* exclude (tags, steps, grid, meta, closed, none, mix, u) from stdin, unnest(tags) as t(tag)",
			"tag=tag#9:VARCHAR, id=id#0:VARCHAR | unnest tags#1 as tag"},
		{"the star of an alias alone is its column", "select s.* from stdin, unnest(steps) as s", `s=s#9:STRUCT("text" VARCHAR, tags VARCHAR[]) | unnest steps#2 as s`},
		{"the star of an element", "select step.* from stdin, unnest(steps) as s(step)", "text=step#9.text#0:VARCHAR, tags=step#9.tags#1:VARCHAR[] | unnest steps#2 as step"},
		{"EXCLUDE of the column of an UNNEST", "select * exclude (tags, steps, grid, meta, closed, none, mix, u, t.tag) from stdin, unnest(tags) as t(tag)",
			"id=id#0:VARCHAR | unnest tags#1 as tag"},

		{"WHERE is over the rows of the UNNEST", "select id from stdin, unnest(tags) as t(tag) where tag = 'web'", "id=id#0:VARCHAR | where (tag#9 = 'web') | unnest tags#1 as tag"},
		{"GROUP BY the element", "select tag, count(*) as n from stdin, unnest(tags) as t(tag) group by tag order by n desc",
			"tag=tag#0:VARCHAR, n=count_star()#1:BIGINT | sort count_star()#1 desc | group tag#9: count():BIGINT | unnest tags#1 as tag"},
		{"an aggregate of the elements", "select id, max(x) from stdin, unnest(grid) as g(line), unnest(line) as l(x) group by all",
			"id=id#0:VARCHAR, max(x)=max(x)#1:BIGINT | group id#0: max(x#10):BIGINT | unnest line#9 as x | unnest grid#3 as line"},
		{"DISTINCT, ORDER BY and LIMIT", "select distinct tag from stdin, unnest(tags) as t(tag) order by tag limit 3",
			"limit 3 offset 0 | tag=tag#9:VARCHAR | sort tag#9 | distinct tag#9 | unnest tags#1 as tag"},

		{"the select list", "select id, unnest(tags) from stdin", "id=id#0:VARCHAR, unnest(tags)=unnest(tags)#9:VARCHAR | unnest beside tags#1 as unnest(tags)"},
		{"the select list, side by side", "select unnest(tags) as tag, unlist(grid) as line from stdin",
			"tag=unnest(tags)#9:VARCHAR, line=unlist(grid)#10:BIGINT[] | unnest beside tags#1 as unnest(tags), grid#3 as unlist(grid)"},
		{"the select list inside an expression", "select upper(unnest(tags)) as tag, unnest(steps).text from stdin",
			`tag=upper(unnest(tags)#9):VARCHAR, (unnest(steps))."text"=unnest(steps)#10.text#0:VARCHAR | unnest beside tags#1 as unnest(tags), steps#2 as unnest(steps)`},
		{"the select list is above WHERE and below the rest", "select distinct unnest(tags) as tag from stdin where id = 'a' order by tag limit 2",
			"limit 2 offset 0 | tag=unnest(tags)#9:VARCHAR | sort unnest(tags)#9 | distinct unnest(tags)#9 | unnest beside tags#1 as unnest(tags) | where (id#0 = 'a')"},
		{"the alias of a call in a later item and in ORDER BY", "select unnest(tags) as tag, len(tag) as n from stdin order by len(tag), 1",
			"tag=unnest(tags)#9:VARCHAR, n=len(unnest(tags)#9):BIGINT | sort len(unnest(tags)#9), unnest(tags)#9 | unnest beside tags#1 as unnest(tags)"},
		{"the select list after the UNNESTs of FROM", "select tag, unnest(grid) from stdin, unnest(tags) as t(tag)",
			"tag=tag#9:VARCHAR, unnest(grid)=unnest(grid)#10:BIGINT[] | unnest beside grid#3 as unnest(grid) | unnest tags#1 as tag"},
		{"the select list reads an UNNEST of FROM", "select unnest(line) as x from stdin, unnest(grid) as g(line)",
			"x=unnest(line)#10:BIGINT | unnest beside line#9 as unnest(line) | unnest grid#3 as line"},
		{"the select list of a column that is null in every row", "select unnest(closed), unnest(null) from stdin",
			`unnest(closed)=unnest(closed)#9:"NULL", unnest(NULL)=unnest(NULL)#10:"NULL" | unnest beside closed#5 as unnest(closed), null:"NULL" as unnest(NULL)`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q, warnings, err := bindSQL(t, c.sql, shop)
			if err != nil {
				t.Fatalf("Bind(%q): %v", c.sql, err)
			}
			if got := dump(q); got != c.want {
				t.Errorf("Bind(%q)\n got %s\nwant %s", c.sql, got, c.want)
			}
			if len(warnings) != 0 {
				t.Errorf("warnings = %+v, want none", warnings)
			}
		})
	}
}

// Over an input without rows the scan gets its columns while the query is
// bound, and the columns of an unnest come after all of them.
func TestBind_UnnestOverAnOpenSource(t *testing.T) {
	cases := []struct {
		name, sql, want string
	}{
		{"FROM", "select id, tag, late from stdin, unnest(tags) as t(tag) where tag = other",
			`id=id#1:"NULL", tag=tag#4:"NULL", late=late#2:"NULL" | where (tag#4 = other#3) | unnest tags#0 as tag`},
		{"a list in an element, and the select list", "select unnest(more) as m, x.k, late from stdin, unnest(a) as x, unnest(x.b) as y order by m, y",
			`m=unnest(more)#5:"NULL", k=null:"NULL", late=late#2:"NULL" | sort unnest(more)#5, y#4 | unnest beside more#1 as unnest(more) | unnest null:"NULL" as y | unnest a#0 as x`},
		{"the star", "select *, t.* from stdin, unnest(tags) as t(tag)", `tags=tags#0:"NULL", tag=tag#1:"NULL", tag=tag#1:"NULL" | unnest tags#0 as tag`},
		{"a group", "select tag, count(*) from stdin, unnest(tags) as t(tag) where late group by tag",
			`tag=tag#0:"NULL", count_star()=count_star()#1:BIGINT | group tag#2: count():BIGINT | where late#1~>BOOLEAN | unnest tags#0 as tag`},
		{"a column behind the name of the table", "select t, t.k from stdin, unnest(tags) as t(tag)", `t=t#1:"NULL", k=null:"NULL" | unnest tags#0 as tag`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := Source{Name: "stdin", Open: true}
			q, _, err := bindSQL(t, c.sql, src)
			if err != nil {
				t.Fatalf("Bind(%q): %v", c.sql, err)
			}
			if got := dump(q); got != c.want {
				t.Errorf("Bind(%q)\n got %s\nwant %s", c.sql, got, c.want)
			}
		})
	}
}

func TestBind_UnnestErrors(t *testing.T) {
	names := func(names ...string) []string { return names }
	const inFrom = "open the list in FROM, as in from stdin, unnest(tags) as t(tag)"
	cases := []struct {
		sql        string
		kind       diag.Kind
		message    string
		candidates []string
	}{
		// DuckDB runs these.
		{"select «t» from stdin, unnest(tags) as t(tag)", diag.UnsupportedSyntax, "quern cannot use a whole row as one value (t) in this version: write its column, tag", nil},
		{"select id from stdin, unnest(tags) as t(a), unnest(grid) as «T»(b)", diag.UnsupportedSyntax, "quern cannot read two tables of one name (T) in this version: give each UNNEST an alias of its own, as in unnest(tags) as t(tag)", nil},
		{"select id from stdin, unnest(tags), «unnest(grid)»", diag.UnsupportedSyntax, "quern cannot read two tables of one name (unnest) in this version: give each UNNEST an alias of its own, as in unnest(tags) as t(tag)", nil},
		{"select id from stdin, unnest(tags) as «stdin»", diag.UnsupportedSyntax, "quern cannot read two tables of one name (stdin) in this version: give each UNNEST an alias of its own, as in unnest(tags) as t(tag)", nil},
		{"select x from stdin, unnest(«unnest(grid)») as t(x)", diag.UnsupportedSyntax,
			"quern cannot open a list inside the list of an UNNEST of FROM in this version: open the outer list first, and after it the list that each of its elements is, as in from stdin, unnest(lists) as o(list), unnest(list) as t(x)", nil},
		{"select «unnest(list(id))» from stdin", diag.UnsupportedSyntax,
			"quern cannot open a list that an aggregate makes (UNNEST) in this version: " + inFrom + ", and aggregate tag. For anything else, use jq or DuckDB", nil},
		{"select «unnest(tags)» as tag from stdin group by tags", diag.UnsupportedSyntax,
			"quern cannot open a list after the query groups (UNNEST) in this version: group by the unnest, as in select unnest(tags) as tag, count(*) from stdin group by tag, or " + inFrom + ", and group by tag. For anything else, use jq or DuckDB", nil},
		// DuckDB: "UNNEST not supported here". The group is not there below the Aggregate.
		{"select unnest(tags) as tag, count(*) from stdin where «tag» = 'a' group by tag", diag.SQLSyntax, "tag is the alias of an unnest of the select list, which makes its rows after WHERE is computed: " + inFrom + ", and name tag here", nil},
		{"select unnest(tags) as tag, max(«tag») from stdin group by tag", diag.SQLSyntax, "tag is the alias of an unnest of the select list, and an aggregate cannot hold an unnest: " + inFrom + ", and name tag here", nil},
		{"select unnest(tags) as tag, count(*) filter (where «tag» = 'a') from stdin group by tag", diag.SQLSyntax, "tag is the alias of an unnest of the select list, and an aggregate cannot hold an unnest: " + inFrom + ", and name tag here", nil},
		{"select unnest(«tags») as tag from stdin group by id", diag.SQLSyntax,
			"the query does not group by tags, so it has no single value for a group. An unnest opens it, and quern cannot open a list after the query groups, or one that any_value(tags) makes: group by the unnest, as in select unnest(tags) as tag, count(*) from stdin group by tag, or " + inFrom + ", and group by tag", nil},
		{"select unnest(«tags») as tag, count(*) from stdin", diag.SQLSyntax,
			"the query makes one row out of all, with an aggregate, and tags has no single value for it. An unnest opens it, and quern cannot open a list after the query groups, or one that any_value(tags) makes: group by the unnest, as in select unnest(tags) as tag, count(*) from stdin group by tag, or " + inFrom + ", and group by tag", nil},
		{"select id from stdin order by «unnest(tags)»", diag.UnsupportedSyntax,
			"quern cannot open a list outside the select list and FROM (UNNEST) in this version: make it an item of the select list with an alias, and name the alias here, or " + inFrom, nil},
		{"select unnest(«meta») from stdin", diag.UnsupportedSyntax, "quern cannot spread the keys of an object over columns with unnest in this version: write meta.* for a column of each key", nil},

		// DuckDB refuses these too.
		{"select «tags» from stdin, unnest(grid) as tags", diag.ColumnNotFound, `"tags" could be a column of stdin or of tags: write the table in front of it, as in stdin.tags`, names("stdin.tags", "tags.tags")},
		{"select «x» from stdin, unnest(tags) as a(x), unnest(grid) as b(x)", diag.ColumnNotFound, `"x" could be a column of a or of b: write the table in front of it, as in a.x`, names("a.x", "b.x")},
		{"select «unnest» from stdin, unnest(tags) as a, unnest(grid) as b", diag.ColumnNotFound, `"unnest" could be a column of a or of b: write the table in front of it, as in a.unnest`, names("a.unnest", "b.unnest")},
		{"select t.«unnest» from stdin, unnest(tags) as t(tag)", diag.ColumnNotFound, `the UNNEST t has no column "unnest": its column is tag`, names("tag")},
		{"select t.«id» from stdin, unnest(tags) as t(tag)", diag.ColumnNotFound, `the UNNEST t has no column "id": its column is tag`, names("tag")},
		// A misspelled name is compared with the columns of the UNNESTs too.
		{"select id from stdin, unnest(tags) as u(t) where «tt» = 'x'", diag.ColumnNotFound, `stdin has no column "tt". Its keys are: id, tags, steps, grid, meta, closed, none, mix, u. The UNNEST u has the column t`, names("t", "meta", "tags", "steps")},
		{"select id from stdin, unnest(«s».text) as t(tag), unnest(steps) as s", diag.ColumnNotFound, `stdin has no column "s". Its keys are: id, tags, steps, grid, meta, closed, none, mix, u`, names("steps")},
		{"select tags as t, x from stdin, unnest(«t») as l(x)", diag.ColumnNotFound, `stdin has no column "t". Its keys are: id, tags, steps, grid, meta, closed, none, mix, u`, names("tags", "steps")},
		{"select x from stdin, unnest(«id») as t(x)", diag.TypeMismatch, "unnest makes rows of the elements of a list, and id is a text: string_split(id, ',') makes a list of a text", nil},
		{"select x from stdin, unnest(«meta.k») as t(x)", diag.TypeMismatch, "unnest makes rows of the elements of a list, and meta.k is a BIGINT", nil},
		{"select x from stdin, unnest(«meta») as t(x)", diag.TypeMismatch, "unnest in FROM makes rows of the elements of a list, and meta is an object: meta.* in the select list is a column for each of its keys", nil},
		{"select x from stdin, unnest(«mix») as t(x)", diag.TypeMismatch, "unnest makes rows of the elements of a list, and mix is a list in some rows and another value in others: jq opens such a value", nil},
		{"select unnest(«mix») from stdin", diag.TypeMismatch, "unnest makes rows of the elements of a list, and mix is a list in some rows and another value in others: jq opens such a value", nil},
		{"select unnest(«len(tags)») from stdin", diag.TypeMismatch, "unnest makes rows of the elements of a list, and len(tags) is a BIGINT", nil},
		{"select x from stdin, unnest(«list(id)») as t(x)", diag.SQLSyntax, "an aggregate (list) cannot stand here: it goes in the select list, HAVING or ORDER BY", nil},
		{"select id from stdin where «unnest(tags)» = 'web'", diag.SQLSyntax, "WHERE is tested for each row, before unnest makes rows of a list, so it cannot hold an unnest: " + inFrom + ", and test tag in WHERE", nil},
		{"select unnest(tags) as tag from stdin where «tag» = 'web'", diag.SQLSyntax,
			"tag is the alias of an unnest of the select list, which makes its rows after WHERE is computed: " + inFrom + ", and name tag here", nil},
		{"select count(«unnest(tags)») from stdin", diag.SQLSyntax, "an aggregate cannot hold an unnest: " + inFrom + ", and the aggregate then reads tag", nil},
		{"select unnest(«unnest(grid)») from stdin", diag.SQLSyntax,
			"an unnest cannot hold another one: open the outer list in FROM, and after it the list that each of its elements is, as in from stdin, unnest(lists) as o(list), unnest(list) as t(x)", nil},
		{"select unnest(grid) as line, unnest(«line») from stdin", diag.SQLSyntax,
			"line is the alias of an unnest of the select list, which makes its rows after the list of another unnest is computed: " + inFrom + ", and name tag here", nil},
		{"select unnest(tags, «grid») from stdin", diag.SQLSyntax, "unnest takes one list: write one unnest for each list, which then stand side by side", nil},
		{"select «unnest()» from stdin", diag.SQLSyntax, "unnest takes a list and nothing else, as in unnest(tags)", nil},
		{"select «unnest(distinct tags)» from stdin", diag.SQLSyntax, "unnest takes a list and nothing else, as in unnest(tags)", nil},
		{"select * exclude (tag, «t.tag») from stdin, unnest(tags) as t(tag)", diag.SQLSyntax, "EXCLUDE names the column tag twice: name it once", nil},
		{"select * exclude («t.id») from stdin, unnest(tags) as t(tag)", diag.ColumnNotFound,
			"EXCLUDE names t.id, which is not in the *. Its columns are: id, tags, steps, grid, meta, closed, none, mix, u, tag", names("id")},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			sql := unmarked(c.sql)
			_, _, err := bindSQL(t, sql, shop)
			if err == nil {
				t.Fatalf("Bind(%q) gives no error", sql)
			}
			checkError(t, err, c.sql, c.kind, c.message, "", c.candidates)
		})
	}
}

func TestReads_Unnest(t *testing.T) {
	all := []string(nil)
	for _, c := range []struct {
		sql  string
		want []string
	}{
		{"select id, tag from stdin, unnest(tags) as t(tag)", []string{"tags", "id", "tag"}},
		{"select t.tag from stdin, unnest(stdin.meta.labels) as t(tag) where tag = 'x'", []string{"stdin", "meta", "t", "tag", "tag"}},
		{"select tag from stdin, unnest(steps) as s, unnest(s.tags) as t(tag)", []string{"steps", "s", "tags", "tag"}},
		{"select t.* from stdin, unnest(tags) as t(tag)", []string{"tags", "t"}},
		{"select id, unnest(tags) from stdin", []string{"id", "tags"}},
		{"select * from stdin, unnest(tags) as t(tag)", all},
	} {
		q, err := parse.Parse(c.sql)
		if err != nil {
			t.Fatal(err)
		}
		if got := Reads(q, "stdin"); !slices.Equal(got, c.want) || (got == nil) != (c.want == nil) {
			t.Errorf("Reads(%q) = %#v, want %#v", c.sql, got, c.want)
		}
	}
}
