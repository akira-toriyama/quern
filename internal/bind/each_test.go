package bind

import (
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
)

// wholeShop is the row of shop as one value, and shopRow its type.
const (
	wholeShop = "row(id#0, tags#1, steps#2, grid#3, meta#4, closed#5, none#6, mix#7, u#8)"
	shopRow   = `STRUCT(id VARCHAR, tags VARCHAR[], steps STRUCT("text" VARCHAR, tags VARCHAR[])[], grid BIGINT[][], meta STRUCT(labels VARCHAR[], k BIGINT), closed "NULL", "none" "NULL"[], mix JSON, u STRUCT(k BIGINT))`
)

func TestBind_JSONEach(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		want string
	}{
		{"the three columns", "select id, key, value, type from stdin, json_each(u)",
			"id=id#0:VARCHAR, key=key#9:VARCHAR, value=value#10:BIGINT, type=type#11:VARCHAR | each json_each(u#8) as key, value, type"},
		{"the table in front of a column, and the input in front of the object", "select d.key, D.value, d.type from stdin, json_each(stdin.u) as d",
			"key=key#9:VARCHAR, value=value#10:BIGINT, type=type#11:VARCHAR | each json_each(u#8) as key, value, type"},
		{"no alias: the table is json_each", "select json_each.key, JSON_EACH.value from stdin, json_each(u)",
			"key=key#9:VARCHAR, value=value#10:BIGINT | each json_each(u#8) as key, value, type"},
		{"the names after the alias rename the first columns", "select k, v, type, d.k from stdin, json_each(u) as d(k, v)",
			"k=k#9:VARCHAR, v=v#10:BIGINT, type=type#11:VARCHAR, k=k#9:VARCHAR | each json_each(u#8) as k, v, type"},
		{"LEFT JOIN", "select key from stdin left join json_each(u) on true", "key=key#9:VARCHAR | left each json_each(u#8) as key, value, type"},
		{"id is the column of the input", "select id, stdin.id from stdin, json_each(u)", "id=id#0:VARCHAR, id=id#0:VARCHAR | each json_each(u#8) as key, value, type"},

		{"values of several shapes are a JSON", "select value from stdin, json_each(meta)", "value=value#10:JSON | each json_each(meta#4) as key, value, type"},
		{"the elements of a list", "select key, value from stdin, json_each(tags)", "key=key#9:VARCHAR, value=value#10:VARCHAR | each json_each(tags#1) as key, value, type"},
		{"the objects of a list", "select value.text from stdin, json_each(steps)", "text=value#10.text#0:VARCHAR | each json_each(steps#2) as key, value, type"},
		{"a column that mixes types", "select value from stdin, json_each(mix)", "value=value#10:JSON | each json_each(mix#7) as key, value, type"},
		{"a column that is null in every row", "select value from stdin, json_each(closed)", `value=value#10:"NULL" | each json_each(closed#5) as key, value, type`},
		{"a text holds JSON", "select value from stdin, json_each(id)", "value=value#10:JSON | each json_each(id#0~>JSON) as key, value, type"},
		{"the whole row", "select key, value from stdin, json_each(stdin)", "key=key#9:VARCHAR, value=value#10:JSON | each json_each(" + wholeShop + ") as key, value, type"},

		{"one after another", "select j.value, k.value from stdin, json_each(meta) as j, json_each(j.value) as k",
			"value=value#10:JSON, value=value#13:JSON | each json_each(value#10) as key, value, type | each json_each(meta#4) as key, value, type"},
		{"after an UNNEST, whose column comes first", "select tag, key from stdin, unnest(tags) as t(tag), json_each(u)",
			"tag=tag#9:VARCHAR, key=key#10:VARCHAR | each json_each(u#8) as key, value, type | unnest tags#1 as tag"},
		{"before an UNNEST", "select tag, key from stdin, json_each(u), unnest(tags) as t(tag)",
			"tag=tag#12:VARCHAR, key=key#9:VARCHAR | unnest tags#1 as tag | each json_each(u#8) as key, value, type"},
		{"an unnest of the select list comes after its columns", "select key, unnest(tags) from stdin, json_each(u)",
			"key=key#9:VARCHAR, unnest(tags)=unnest(tags)#12:VARCHAR | unnest beside tags#1 as unnest(tags) | each json_each(u#8) as key, value, type"},

		{"the star has the columns of the input and then those of the json_each", "select * exclude (tags, steps, grid, meta, closed, none, mix) from stdin, json_each(u)",
			"id=id#0:VARCHAR, u=u#8:STRUCT(k BIGINT), key=key#9:VARCHAR, value=value#10:BIGINT, type=type#11:VARCHAR | each json_each(u#8) as key, value, type"},
		{"the star of a json_each", "select d.* from stdin, json_each(u) as d", "key=key#9:VARCHAR, value=value#10:BIGINT, type=type#11:VARCHAR | each json_each(u#8) as key, value, type"},
		{"EXCLUDE of a column of a json_each", "select d.* exclude (value) from stdin, json_each(u) as d", "key=key#9:VARCHAR, type=type#11:VARCHAR | each json_each(u#8) as key, value, type"},

		{"WHERE is over the rows of the json_each", "select id from stdin, json_each(u) where value > 1", "id=id#0:VARCHAR | where (value#10 > 1:BIGINT) | each json_each(u#8) as key, value, type"},
		{"GROUP BY the key", "select key, sum(value) as n from stdin, json_each(u) group by key order by n desc",
			`key=key#0:VARCHAR, n=sum("value")#1:HUGEINT | sort sum("value")#1 desc` + " | group key#9: sum(value#10):HUGEINT | each json_each(u#8) as key, value, type"},
		{"the row around a query inside an expression", "select (select count(*) from json_each(u)) as n from stdin", "n=(u#8):BIGINT"},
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

func TestBind_JSONEachErrors(t *testing.T) {
	names := func(names ...string) []string { return names }
	const columns = "json_each has the columns key, value and type. The key of an entry is key, and a json_each of value opens what is inside it"
	cases := []struct {
		sql        string
		kind       diag.Kind
		message    string
		candidates []string
	}{
		// DuckDB runs these: the row of its json_each has five more columns.
		{"select «d» from stdin, json_each(u) as d", diag.UnsupportedSyntax, "quern cannot use a whole row of json_each as one value (d) in this version: write its columns, key, value and type", nil},
		{"select d.«fullkey» from stdin, json_each(u) as d", diag.UnsupportedSyntax, "quern cannot say where a value is in the document (the column fullkey of json_each) in this version: " + columns, nil},
		{"select d.«ID» from stdin, json_each(u) as d", diag.UnsupportedSyntax, "quern cannot say where a value is in the document (the column id of json_each) in this version: " + columns, nil},
		{"select json_each.«json» from stdin, json_each(u)", diag.UnsupportedSyntax, "quern cannot say where a value is in the document (the column json of json_each) in this version: " + columns, nil},
		// Without the table too, where no key of the rows has the name. id is a key.
		{"select «fullkey» from stdin, json_each(u)", diag.UnsupportedSyntax, "quern cannot say where a value is in the document (the column fullkey of json_each) in this version: " + columns, nil},
		{"select id, «Atom» from stdin, json_each(u) as d", diag.UnsupportedSyntax, "quern cannot say where a value is in the document (the column atom of json_each) in this version: " + columns, nil},
		{"select «parent» from stdin, unnest(tags) as t(x)", diag.ColumnNotFound, "", nil},
		{"select id from stdin, json_each(u), «json_each(meta)»", diag.UnsupportedSyntax,
			"quern cannot read two tables of one name (json_each) in this version: give each json_each an alias of its own, as in json_each(deps) as d", nil},
		{"select id from stdin, json_each(u) as d, json_each(meta) as «D»", diag.UnsupportedSyntax,
			"quern cannot read two tables of one name (D) in this version: give each json_each an alias of its own, as in json_each(deps) as d", nil},
		{"select «json_each(u)» from stdin", diag.SQLSyntax, "", nil},

		// DuckDB stops at these too.
		{"select d.«nope» from stdin, json_each(u) as d", diag.ColumnNotFound, `the json_each d has no column "nope": its columns are key, value and type`, names("type")},
		{"select d.«keys» from stdin, json_each(u) as d", diag.ColumnNotFound, `the json_each d has no column "keys": its columns are key, value and type`, names("key", "type")},
		{"select key from stdin, json_each(u) as d(a)", diag.ColumnNotFound, "", nil},
		{"select id from stdin, «json_each(u) as d(a, A)»", diag.SQLSyntax, "the json_each d has two columns called A: give each column a name of its own", nil},
		{"select id from stdin, «json_each(u) as d(a, b, B)»", diag.SQLSyntax, "the json_each d has two columns called B: give each column a name of its own", nil},
		{"select id from stdin, json_each(«nope»)", diag.ColumnNotFound, "", nil},
		{"select id from stdin, json_each(«5»)", diag.TypeMismatch, "json_each does not take (INTEGER): write json_each(object), as in from stdin, json_each(deps)", nil},
		{"select id from stdin, json_each(«count(*)»)", diag.SQLSyntax, "", nil},
		{"select * exclude («d.id») from stdin, json_each(u) as d", diag.ColumnNotFound, "", nil},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			sql := unmarked(c.sql)
			_, _, err := bindSQL(t, sql, shop)
			if err == nil {
				t.Fatalf("Bind(%q) gives no error", sql)
			}
			if c.message == "" {
				if kind := kindOf(err); kind != c.kind {
					t.Fatalf("Bind(%q): the error is %s (%v), want %s", sql, kind, err, c.kind)
				}
				return
			}
			checkError(t, err, c.sql, c.kind, c.message, "", c.candidates)
		})
	}
}

// The table in the place of a value is its row as one value: an object with a
// key for each column.
func TestBind_WholeRow(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		want string
	}{
		{"the input", "select stdin from stdin", "stdin=" + wholeShop + ":" + shopRow},
		{"in another case", "select STDIN from stdin", "STDIN=" + wholeShop + ":" + shopRow},
		{"an alias of the table", "select s, s.id from stdin as s", "s=" + wholeShop + ":" + shopRow + ", id=id#0:VARCHAR"},
		{"an alias of the select list goes after it", "select id as s, S from stdin as s", "s=id#0:VARCHAR, S=" + wholeShop + ":" + shopRow},
		{"a key of the row", "select (s).id, (s).meta.k from stdin as s", `(s).id=` + wholeShop + `.id#0:VARCHAR, ((s).meta).k=` + wholeShop + `.meta#4.k#1:BIGINT`},
		{"in WHERE and ORDER BY", "select id from stdin where stdin is not null order by stdin", "id=id#0:VARCHAR | sort " + wholeShop + " | where (" + wholeShop + " is not null)"},
		{"an argument of a function of JSON", "select json_keys(stdin) from stdin", `json_keys("stdin")=json_keys(` + wholeShop + "):VARCHAR[]"},
		{"a group", "select stdin, count(*) from stdin group by stdin", "stdin=stdin#0:" + shopRow + ", count_star()=count_star()#1:BIGINT | group " + wholeShop + ": count():BIGINT"},
		{"a group of GROUP BY ALL", "select stdin, count(*) from stdin group by all", "stdin=stdin#0:" + shopRow + ", count_star()=count_star()#1:BIGINT | group " + wholeShop + ": count():BIGINT"},
		{"in an aggregate", "select any_value(stdin) from stdin", `any_value("stdin")=any_value("stdin")#0:` + shopRow + " | group : any_value(" + wholeShop + "):" + shopRow},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q, _, err := bindSQL(t, c.sql, shop)
			if err != nil {
				t.Fatalf("Bind(%q): %v", c.sql, err)
			}
			if got := dump(q); got != c.want {
				t.Errorf("Bind(%q)\n got %s\nwant %s", c.sql, got, c.want)
			}
		})
	}
}

// A column of the name of the table goes before the row, as in DuckDB.
func TestBind_WholeRowBehindAColumnOfItsName(t *testing.T) {
	q, _, err := bindSQL(t, "select u, u.k from stdin as u", shop)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := dump(q), "u=u#8:STRUCT(k BIGINT), k=u#8.k#0:BIGINT"; got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
}

func TestBind_WholeRowErrors(t *testing.T) {
	cases := []struct {
		sql     string
		kind    diag.Kind
		message string
	}{
		{"select «stdin», count(*) from stdin", diag.SQLSyntax,
			"the query makes one row out of all, with an aggregate, and stdin has no single value for it: take one of its values with any_value(stdin), or add GROUP BY stdin for a row for each of them"},
		{"select «s», count(*) from stdin as s group by s.id", diag.SQLSyntax,
			"the query does not group by s, so it has no single value for a group: add it to GROUP BY, or take one of its values with any_value(s)"},
		{"select «stdin» from stdin as s", diag.ColumnNotFound, ""},
		{"select «t» from (select id, id from stdin) as t", diag.DuplicateColumn,
			"quern cannot make one object of a row with two columns named id (t): an object keeps one value for each name. Give one of them another name in the query that t reads"},
		{"with t as (select id, closed as id from stdin) select json_keys(«t») from t", diag.DuplicateColumn, ""},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			sql := unmarked(c.sql)
			_, _, err := bindSQL(t, sql, shop)
			if err == nil {
				t.Fatalf("Bind(%q) gives no error", sql)
			}
			if c.message == "" {
				if kind := kindOf(err); kind != c.kind {
					t.Fatalf("Bind(%q): the error is %s (%v), want %s", sql, kind, err, c.kind)
				}
				return
			}
			checkError(t, err, c.sql, c.kind, c.message, "", nil)
		})
	}
}
