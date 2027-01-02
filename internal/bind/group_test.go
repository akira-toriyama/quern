package bind

import (
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// The plan of a query that groups: the operators from the top, as dump prints
// them. A column above the Aggregate is one of its groups or of its calls, by
// its place among them.
func TestBind_Groups(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		want string
	}{
		{"an aggregate alone makes one group", "select count(*) from stdin",
			"count_star()=count_star()#0:BIGINT | group : count():BIGINT"},
		{"count() is count(*)", "select count(), COUNT(*) from stdin",
			"count_star()=count_star()#0:BIGINT, count_star()=count_star()#0:BIGINT | group : count():BIGINT"},
		{"the groups go before the calls", "select sum(n), lane from stdin group by lane",
			"sum(n)=sum(n)#1:HUGEINT, lane=lane#0:VARCHAR | group lane#1: sum(n#2):HUGEINT"},
		{"a group that the select list leaves out", "select count(n) as c from stdin group by lane, id",
			"c=count(n)#2:BIGINT | group lane#1, id#0: count(n#2):BIGINT"},
		{"the same call is computed once", "select max(n), max(N) > 1, max(stdin.n) from stdin having max(n) > 2 order by max(n)",
			`max(n)=max(n)#0:BIGINT, (max(N) > 1)=(max(N)#0 > 1:BIGINT):BOOLEAN, max("stdin".n)=max("stdin".n)#0:BIGINT | sort max(n)#0 | having (max(n)#0 > 2:BIGINT) | group : max(n#2):BIGINT`},
		{"calls that differ", "select count(n), count(distinct n), count(n) filter (where n > 1), count(n order by id) from stdin",
			`count(n)=count(n)#0:BIGINT, count(DISTINCT n)=count(DISTINCT n)#1:BIGINT, count(n) FILTER (WHERE (n > 1))=count(n) FILTER (WHERE (n > 1))#2:BIGINT, count(n ORDER BY id)=count(n ORDER BY id)#3:BIGINT | group : count(n#2):BIGINT, count(distinct n#2):BIGINT, count(n#2 filter (n#2 > 1:BIGINT)):BIGINT, count(n#2 order id#0):BIGINT`},
		{"the order inside a call", "select list(id order by n desc, lane nulls first, 1) from stdin",
			"list(id ORDER BY n DESC, lane NULLS FIRST, 1)=list(id ORDER BY n DESC, lane NULLS FIRST, 1)#0:VARCHAR[] | group : list(id#0 order n#2 desc, lane#1 nulls first):VARCHAR[]"},
		// DuckDB takes the first of the rows that rank last (fn.Impl.Reversed).
		{"last takes its rows the other way round", "select last(id order by n desc, lane nulls first), first(id order by n) from stdin",
			`"last"(id ORDER BY n DESC, lane NULLS FIRST)="last"(id ORDER BY n DESC, lane NULLS FIRST)#0:VARCHAR, "first"(id ORDER BY n)="first"(id ORDER BY n)#1:VARCHAR | group : last(id#0 order n#2 nulls first, lane#1 desc):VARCHAR, first(id#0 order n#2):VARCHAR`},
		{"an expression of a group", "select upper(lane), count(*) from stdin group by lane",
			"upper(lane)=upper(lane#0):VARCHAR, count_star()=count_star()#1:BIGINT | group lane#1: count():BIGINT"},
		{"a group that is an expression", "select upper(lane), lower(UPPER(stdin.lane)) is null from stdin group by upper(LANE)",
			`upper(lane)=upper(lane)#0:VARCHAR, (lower(upper("stdin".lane)) IS NULL)=(lower(upper("stdin".lane)#0) is null):BOOLEAN | group upper(lane#1): `},
		{"a group by its position", "select lane, n > 1 as big, count(*) from stdin group by 2, 1",
			"lane=lane#1:VARCHAR, big=(n > 1)#0:BOOLEAN, count_star()=count_star()#2:BIGINT | group (n#2 > 1:BIGINT), lane#1: count():BIGINT"},
		{"a position with two minus signs", "select lane, count(*) from stdin group by -(-1)",
			"lane=lane#0:VARCHAR, count_star()=count_star()#1:BIGINT | group lane#1: count():BIGINT"},
		{"a number too large for a position is a constant", "select count(*) from stdin group by -99999999999999999999",
			"count_star()=count_star()#1:BIGINT | group -99999999999999999999:HUGEINT: count():BIGINT"},
		{"a group by its alias", "select n > 1 as big from stdin group by big",
			"big=(n > 1)#0:BOOLEAN | group (n#2 > 1:BIGINT): "},
		{"a column goes before an alias of its name", "select upper(lane) as lane, id as n from stdin group by lane, id",
			"lane=upper(lane#0):VARCHAR, n=id#1:VARCHAR | group lane#1, id#0: "},
		{"a constant is a group", "select count(*) from stdin group by 'x'",
			"count_star()=count_star()#1:BIGINT | group 'x': count():BIGINT"},
		{"a field of a group", "select facet.workspace, facet.frame.w from stdin group by facet",
			"workspace=facet#0.workspace#0:VARCHAR, w=facet#0.frame#2.w#0:DOUBLE | group facet#4: "},
		{"a group that is a field", "select facet.frame.w, count(*) from stdin group by facet.frame",
			"w=frame#0.w#0:DOUBLE, count_star()=count_star()#1:BIGINT | group facet#4.frame#2: count():BIGINT"},
		{"group by all", "select lane, upper(id), count(*), 1, max(n) > 1 from stdin group by all",
			"lane=lane#0:VARCHAR, upper(id)=upper(id)#1:VARCHAR, count_star()=count_star()#2:BIGINT, 1=1:INTEGER, (max(n) > 1)=(max(n)#3 > 1:BIGINT):BOOLEAN | group lane#1, upper(id#0): count():BIGINT, max(n#2):BIGINT"},
		{"group by all with no group", "select count(*) from stdin group by all",
			"count_star()=count_star()#0:BIGINT | group : count():BIGINT"},
		{"group by all with a star", "select * exclude (tags, facet, steps, closed, meta), count(*) from stdin group by all",
			"id=id#0:VARCHAR, lane=lane#1:VARCHAR, n=n#2:BIGINT, count_star()=count_star()#3:BIGINT | group id#0, lane#1, n#2: count():BIGINT"},
		{"having on a group by all adds the group", "select count(*) from stdin group by all having lane = 'a' and count(*) > 1",
			"count_star()=count_star()#1:BIGINT | having (count_star()#1 > 1:BIGINT) | group lane#1: count():BIGINT | having (lane#1 = 'a')"},
		{"where and having", "select lane from stdin where n > 1 group by lane having count(*) > 2",
			"lane=lane#0:VARCHAR | having (count_star()#1 > 2:BIGINT) | group lane#1: count():BIGINT | where (n#2 > 1:BIGINT)"},
		{"a side of having that reads only groups is tested before", "select lane from stdin where n > 1 group by lane, id having lane = 'a' and count(*) > 2 and id > lane",
			"lane=lane#0:VARCHAR | having (count_star()#2 > 2:BIGINT) | group lane#1, id#0: count():BIGINT | where (n#2 > 1:BIGINT) having ((lane#1 = 'a') and (id#0 > lane#1))"},
		{"such a side without a where", "select lane from stdin group by lane having lane = 'a'",
			"lane=lane#0:VARCHAR | group lane#1:  | having (lane#1 = 'a')"},
		{"an or is one side", "select lane from stdin group by lane having lane = 'a' or count(*) > 2",
			"lane=lane#0:VARCHAR | having ((lane#0 = 'a') or (count_star()#1 > 2:BIGINT)) | group lane#1: count():BIGINT"},
		{"a side without a group stays above", "select lane from stdin group by lane having 1 = 1 and lane = 'a'",
			"lane=lane#0:VARCHAR | having (1:INTEGER = 1:INTEGER) | group lane#1:  | having (lane#1 = 'a')"},
		{"the sides that are no comparison go first", "select lane from stdin group by lane having count(*) > 1 and starts_with(max(id), 'a') and not max(n) < 2 and max(id) is not null",
			"lane=lane#0:VARCHAR | having (((starts_with(max(id)#2, 'a') and (max(id)#2 is not null)) and (count_star()#1 > 1:BIGINT)) and not (max(n)#3 < 2:BIGINT)) | group lane#1: count():BIGINT, max(id#0):VARCHAR, max(n#2):BIGINT"},
		{"having names an alias", "select lane, count(*) as c from stdin group by lane having c > 1",
			"lane=lane#0:VARCHAR, c=count_star()#1:BIGINT | having (count_star()#1 > 1:BIGINT) | group lane#1: count():BIGINT"},
		{"having names a group before an alias", "select count(*) as lane from stdin group by lane having lane = 'a'",
			"lane=count_star()#1:BIGINT | group lane#1: count():BIGINT | having (lane#1 = 'a')"},
		{"order by an aggregate and limit", "select lane from stdin group by lane order by count(*) desc, lane limit 2",
			"limit 2 offset 0 | lane=lane#0:VARCHAR | sort count_star()#1 desc, lane#0 | group lane#1: count():BIGINT"},
		{"order by an alias of an aggregate", "select lane, sum(n) as s from stdin group by lane order by s",
			"lane=lane#0:VARCHAR, s=sum(n)#1:HUGEINT | sort sum(n)#1 | group lane#1: sum(n#2):HUGEINT"},
		{"order by a column of the result in another case reads its group", "select id from stdin where n > 1 group by lane, id order by ID",
			"id=id#1:VARCHAR | sort id#1 | group lane#1, id#0:  | where (n#2 > 1:BIGINT)"},
		{"a group that is a field is named as the query writes it", "select facet.WORKSPACE, count(*) from stdin group by facet.WORKSPACE",
			"WORKSPACE=workspace#0:VARCHAR, count_star()=count_star()#1:BIGINT | group facet#4.workspace#0: count():BIGINT"},
		{"distinct groups", "select distinct count(*) as c from stdin group by lane order by c",
			"c=count_star()#1:BIGINT | sort count_star()#1 | distinct count_star()#1 | group lane#1: count():BIGINT"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q, warnings, err := bindSQL(t, c.sql, board)
			if err != nil {
				t.Fatalf("Bind(%q): %v", c.sql, err)
			}
			if len(warnings) != 0 {
				t.Errorf("warnings = %+v, want none", warnings)
			}
			if got := dump(q); got != c.want {
				t.Errorf("Bind(%q)\n got %s\nwant %s", c.sql, got, c.want)
			}
		})
	}
}

// The type of a group and of an aggregate is the type of its column above the
// Aggregate.
func TestBind_GroupColumns(t *testing.T) {
	q, _, err := bindSQL(t, "select lane, sum(n), list(tags), count(*) from stdin group by lane", board)
	if err != nil {
		t.Fatal(err)
	}
	want := []value.Field{
		field("lane", value.VarcharType), field("sum(n)", value.HugeIntType),
		field("list(tags)", value.ListOf(value.ListOf(value.VarcharType))), field("count_star()", value.BigIntType),
	}
	got := q.Root.Columns()
	if len(got) != len(want) {
		t.Fatalf("Columns() = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].Name != want[i].Name || !got[i].Type.Equal(want[i].Type) {
			t.Errorf("column %d = %s %s, want %s %s", i, got[i].Name, got[i].Type, want[i].Name, want[i].Type)
		}
	}
}

// A field of a column that is null in every row is NULL, and the query that
// groups must still group by it or by a part of it, as by the field of an
// object or by closed[1]: DuckDB 2.0.1 stops at each of these. The error names
// the column, and points at the whole field.
func TestBind_FieldOfNullOutsideAnAggregate(t *testing.T) {
	const notGrouped = "the query does not group by closed, so it has no single value for a group: add it to GROUP BY, or take one of its values with any_value(closed)"
	const oneRow = "the query makes one row out of all, with an aggregate, and closed has no single value for it: take one of its values with any_value(closed), or add GROUP BY closed for a row for each of them"
	errs := []struct{ sql, message string }{
		{"select list(id), «closed.owner» from stdin", oneRow},
		{"select count(*), «closed.owner» from stdin group by id", notGrouped},
		{"select «closed.owner.at» as x from stdin having x > 1", oneRow},
		{"select count(*) from stdin group by id having «closed.owner» is null", notGrouped},
		{"select count(*) from stdin order by «closed.owner»", oneRow},
		{"select «stdin.closed.owner», count(*) from stdin group by id", notGrouped},
		{"select «elem.owner» as flag, flag like 'A%' as x1 from stdin left join unnest(closed) as u(elem) on true having x1",
			"the query makes one row out of all, with an aggregate, and elem has no single value for it: take one of its values with any_value(elem), or add GROUP BY elem for a row for each of them"},
		// Another field, and the same in another case (TestBind_FieldInAnotherCase),
		// are not the group.
		{"select «closed.other», count(*) from stdin group by closed.owner", notGrouped},
		{"select «closed.OWNER» is null, count(*) from stdin group by closed.owner is null", notGrouped},
		{"select count(*) from stdin group by closed.owner having «closed.other» is null", notGrouped},
	}
	for _, c := range errs {
		t.Run(c.sql, func(t *testing.T) {
			q, _, err := bindSQL(t, unmarked(c.sql), board)
			if err == nil {
				t.Fatalf("Bind = %s, want an error", dump(q))
			}
			checkError(t, err, c.sql, diag.SQLSyntax, c.message, "", nil)
		})
	}
	runs := []string{
		"select closed.owner, count(*) from stdin group by closed",
		"select closed.owner, count(*) from stdin group by closed.owner",
		"select closed.owner, count(*) from stdin group by stdin.closed.owner",
		"select stdin.closed.owner, count(*) from stdin group by closed.owner",
		"select closed.owner.at, count(*) from stdin group by closed.owner",
		"select closed.owner as c, count(*) from stdin group by c",
		"select closed.owner, count(*) from stdin group by 1",
		"select closed.owner, count(*) from stdin group by all",
		"select closed.owner is null, count(*) from stdin group by stdin.closed.owner is null",
		"select count(*) from stdin group by closed.owner having stdin.closed.owner is null",
		"select count(*) from stdin group by all having closed.owner is null",
		"select any_value(closed.owner), count(closed.owner) from stdin",
		"select elem.owner, count(*) from stdin left join unnest(closed) as u(elem) on true group by elem",
		// The field of an element that is null in every row is no place: x.k of
		// the key is that of the key in the list comprehension, whose x is
		// another element.
		"select [list_filter(closed.owner, lambda x: x.k is null) for x in list_filter(closed.owner, lambda x: x.k is null)], count(*) from stdin group by list_filter(closed.owner, lambda x: x.k is null)",
	}
	for _, sql := range runs {
		t.Run(sql, func(t *testing.T) {
			if _, _, err := bindSQL(t, sql, board); err != nil {
				t.Errorf("Bind(%q): %v", sql, err)
			}
		})
	}
}

// A field of the element of a lambda or of a list comprehension in a group is no
// place of a row of the input: it is the same as the field of the group if it is
// written the same, in any case, also where a lambda around it gives its own
// element the same name. DuckDB 2.0.1 runs each of these. Another field of the
// element is not the group, and its list then has no value for a group.
func TestBind_FieldOfAnElementInAGroup(t *testing.T) {
	runs := []string{
		"select list_transform(steps, lambda x: [x.text for x in closed.owner.owner]) from stdin group by [x.text for x in closed.owner.owner], steps",
		"select list_transform(steps, lambda x: [x.text for x in steps]) from stdin group by [x.text for x in steps], steps",
		"select list_transform(steps, lambda x: [x.TEXT for x in steps]) from stdin group by [x.text for x in steps], steps",
		"select list_transform(steps, lambda x: [X.text for X in steps]) from stdin group by [x.text for x in steps], steps",
		"select list_transform(steps, lambda x: [x.text for x in steps if x.done]) from stdin group by [x.text for x in steps if x.done], steps",
		"select list_transform(steps, lambda x: list_transform(steps, lambda x: x.text)) from stdin group by list_transform(steps, lambda x: x.text), steps",
		"select list_transform(steps, lambda y: [x.text for x in steps]) from stdin group by [x.text for x in steps], steps",
		"select [x.TEXT for x in steps], count(*) from stdin group by [x.text for x in steps]",
	}
	for _, sql := range runs {
		t.Run(sql, func(t *testing.T) {
			if _, _, err := bindSQL(t, sql, board); err != nil {
				t.Errorf("Bind(%q): %v", sql, err)
			}
		})
	}
	errs := []struct{ sql, column string }{
		{"select list_transform(tags, lambda x: [x.done for x in «steps»]) from stdin group by [x.text for x in steps], tags", "steps"},
		{"select list_transform(steps, lambda x: [x.text for x in «closed.owner.other»]) from stdin group by [x.text for x in closed.owner.owner], steps", "closed"},
	}
	for _, c := range errs {
		t.Run(c.sql, func(t *testing.T) {
			q, _, err := bindSQL(t, unmarked(c.sql), board)
			if err == nil {
				t.Fatalf("Bind = %s, want an error", dump(q))
			}
			checkError(t, err, c.sql, diag.SQLSyntax, "the query does not group by "+c.column+", so it has no single value for a group: add it to GROUP BY, or take one of its values with any_value("+c.column+")", "", nil)
		})
	}
}

// DuckDB 2.0.1 compares the fields of a column as the query writes them, and the
// names of columns in any case: a field in another case is not the group, also
// where it reads the same key, and the field of a name in parentheses is the
// same as the name with a dot. The error writes the field as the group does.
func TestBind_FieldInAnotherCase(t *testing.T) {
	notGrouped := func(column, was, is string) string {
		return "the query does not group by " + column + ", so it has no single value for a group: add it to GROUP BY, or take one of its values with any_value(" + column +
			"). A field is the same as a group only in the same case: write " + was + " as " + is + ", which the query groups by"
	}
	errs := []struct {
		src                Source
		sql, message, hint string
	}{
		{board, "select «facet.WORKSPACE», count(*) from stdin group by facet.workspace",
			notGrouped("facet", "facet.WORKSPACE", "facet.workspace"), "select facet.workspace, count(*) from stdin group by facet.workspace"},
		{board, "select «facet.workspace», count(*) from stdin group by facet.WORKSPACE",
			notGrouped("facet", "facet.workspace", "facet.WORKSPACE"), "select facet.WORKSPACE, count(*) from stdin group by facet.WORKSPACE"},
		{board, "select «stdin.facet.Workspace», count(*) from stdin group by (facet).workspace",
			notGrouped("facet", "stdin.facet.Workspace", "stdin.facet.workspace"), "select stdin.facet.workspace, count(*) from stdin group by (facet).workspace"},
		{board, `select «facet."WORKSPACE"», count(*) from stdin group by facet.workspace`,
			notGrouped("facet", `facet."WORKSPACE"`, "facet.workspace"), "select facet.workspace, count(*) from stdin group by facet.workspace"},
		// Each name of the field that differs, and only the part that the query
		// groups by.
		{board, "select «facet.FRAME.W», count(*) from stdin group by facet.frame.w",
			notGrouped("facet", "facet.FRAME.W", "facet.frame.w"), "select facet.frame.w, count(*) from stdin group by facet.frame.w"},
		{board, "select «facet.FRAME.W», count(*) from stdin group by facet.frame",
			notGrouped("facet", "facet.FRAME", "facet.frame"), "select facet.frame.W, count(*) from stdin group by facet.frame"},
		{board, "select count(*) from stdin group by facet.workspace having «facet.Workspace» = 'a'",
			notGrouped("facet", "facet.Workspace", "facet.workspace"), "select count(*) from stdin group by facet.workspace having facet.workspace = 'a'"},
		{board, "select count(*) from stdin group by facet.workspace order by «facet.Workspace»",
			notGrouped("facet", "facet.Workspace", "facet.workspace"), "select count(*) from stdin group by facet.workspace order by facet.workspace"},
		{board, "select «meta.owner», count(*) from stdin group by meta.Owner",
			notGrouped("meta", "meta.owner", "meta.Owner"), "select meta.Owner, count(*) from stdin group by meta.Owner"},
		{board, "select «closed.OWNER», count(*) from stdin group by closed.owner",
			notGrouped("closed", "closed.OWNER", "closed.owner"), "select closed.owner, count(*) from stdin group by closed.owner"},
		{board, "select facet.workspace, count(*) from stdin group by all order by «facet.WORKSPACE»",
			"GROUP BY ALL groups by the items of the select list, and facet is not one of them, so it has no single value for a group: add it to the select list, or take one of its values with any_value(facet). A field is the same as a group only in the same case: write facet.WORKSPACE as facet.workspace, which the query groups by",
			"select facet.workspace, count(*) from stdin group by all order by facet.workspace"},
		// Nothing to write otherwise: the keys k and K are two, the fields of a *
		// have no name in the query, and the group is no field.
		{both, "select «o.K», count(*) from stdin group by o.k",
			"the query does not group by o, so it has no single value for a group: add it to GROUP BY, or take one of its values with any_value(o)", ""},
		{both, "select «m.K», count(*) from stdin group by m.k",
			"the query does not group by m, so it has no single value for a group: add it to GROUP BY, or take one of its values with any_value(m)", ""},
		{board, "select «facet.*» from stdin group by facet.WORKSPACE, facet.tags, facet.frame",
			"the query does not group by facet, so it has no single value for a group: add it to GROUP BY, or take one of its values with any_value(facet)", ""},
		{board, "select lower(«facet.WORKSPACE»), count(*) from stdin group by lower(facet.workspace)",
			"the query does not group by facet, so it has no single value for a group: add it to GROUP BY, or take one of its values with any_value(facet)", ""},
		{board, "select («facet»).WORKSPACE, count(*) from stdin group by (facet).workspace",
			"the query does not group by facet, so it has no single value for a group: add it to GROUP BY, or take one of its values with any_value(facet)", ""},
	}
	for _, c := range errs {
		t.Run(c.sql, func(t *testing.T) {
			q, _, err := bindSQL(t, unmarked(c.sql), c.src)
			if err == nil {
				t.Fatalf("Bind = %s, want an error", dump(q))
			}
			checkError(t, err, c.sql, diag.SQLSyntax, c.message, c.hint, nil)
		})
	}
	runs := []string{
		"select FACET.workspace, count(*) from stdin group by facet.workspace",
		"select facet.WORKSPACE, count(*) from stdin group by facet",
		"select facet.frame.W, count(*) from stdin group by facet.frame",
		`select facet."workspace", count(*) from stdin group by facet.workspace`,
		"select facet.*, count(*) from stdin group by facet.workspace, facet.tags, facet.frame",
		"select (facet).workspace, count(*) from stdin group by facet.workspace",
		"select facet.workspace, count(*) from stdin group by (facet).workspace",
		"select (stdin.facet).workspace, count(*) from stdin group by stdin.facet.workspace",
		"select ((facet).frame).w, (facet.frame).w, (facet).frame.w, count(*) from stdin group by facet.frame.w",
		"select (facet).frame.w, count(*) from stdin group by facet.frame",
		"select lower((facet).workspace), count(*) from stdin group by lower(facet.workspace)",
		"select count(*) from stdin group by facet.workspace having (facet).workspace = 'a' order by (facet).workspace",
		"select facet.workspace, (facet).workspace, count(*) from stdin group by all",
		"select facet.WORKSPACE, facet.workspace, count(*) from stdin group by all",
		"select (meta).Owner, count(*) from stdin group by meta.Owner",
		"select (closed).owner, count(*) from stdin group by closed.owner",
		"select closed.owner, count(*) from stdin group by (closed).owner",
	}
	for _, sql := range runs {
		t.Run(sql, func(t *testing.T) {
			if _, _, err := bindSQL(t, sql, board); err != nil {
				t.Errorf("Bind(%q): %v", sql, err)
			}
		})
	}
}
