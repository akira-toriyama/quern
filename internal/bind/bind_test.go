package bind

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/exec"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/parse"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

func field(name string, t value.Type) value.Field { return value.Field{Name: name, Type: t} }

// mixed is the type of a place where values of several types stand, with the
// keys of the objects among them.
func mixed(keys ...value.Field) value.Type { return value.Type{Kind: value.KindJSON, Fields: keys} }

func stdin(cols ...value.Field) Source { return Source{Name: "stdin", Columns: cols} }

// nullType is the type of a place that is null in every row, which DuckDB has as
// a "NULL" too (value.Type.NullInDuckDB). value.NullType is that of an object
// without a key in any row, and of what a list without an element in any row
// holds: DuckDB has those as a JSON.
var nullType = value.Type{NullInDuckDB: true}

// board is an input with a column of each shape that a name can lead through.
var board = stdin(
	field("id", value.VarcharType),
	field("lane", value.VarcharType),
	field("n", value.BigIntType),
	field("tags", value.ListOf(value.VarcharType)),
	field("facet", value.StructOf(
		field("workspace", value.VarcharType),
		field("tags", value.ListOf(value.VarcharType)),
		field("frame", value.StructOf(field("w", value.DoubleType))),
	)),
	field("steps", value.ListOf(value.StructOf(field("text", value.VarcharType), field("done", value.BooleanType)))),
	field("closed", nullType),
	field("meta", mixed(field("Owner", value.JSONType), field("at", mixed(field("x", value.JSONType))))),
)

// both is an input whose keys differ in case alone, at every level.
var both = stdin(
	field("id", value.BigIntType),
	field("ID", value.BigIntType),
	field("x", value.BigIntType),
	field("o", value.StructOf(field("k", value.BigIntType), field("K", value.VarcharType))),
	field("m", mixed(field("k", value.JSONType), field("K", value.JSONType))),
)

// nested is an input whose rows have a key with the name of the place that they
// are at.
var nested = stdin(
	field("id", value.BigIntType),
	field("tasks", value.StructOf(field("id", value.VarcharType), field("x", value.DateType))),
	field("n", value.BigIntType),
)

func bindSQL(t *testing.T, sql string, src Source) (*plan.Query, []diag.Warning, error) {
	t.Helper()
	q, err := parse.Parse(sql)
	if err != nil {
		t.Fatalf("Parse(%q): %v", sql, err)
	}
	return Bind(q, asInput(src), fn.Builtins())
}

// asInput returns src with the mark that package load puts on the type of each
// place of the input, also inside a list or an object (value.Type.Inferred), and
// with the Folded that quern gives Bind (folding).
func asInput(src Source) Source {
	cols := make([]value.Field, len(src.Columns))
	for i, c := range src.Columns {
		cols[i] = value.Field{Name: c.Name, Type: inferredType(c.Type)}
	}
	src.Columns = cols
	return folding(src)
}

// folding returns src with the Folded that quern gives Bind: the executor's, in
// the time zone of src.
func folding(src Source) Source {
	src.Folded = func(e plan.Expr) plan.Expr { return exec.Folded(e, src.Zone) }
	return src
}

func inferredType(t value.Type) value.Type {
	t.Inferred = true
	if t.Elem != nil {
		elem := inferredType(*t.Elem)
		t.Elem = &elem
	}
	if t.Key != nil {
		key := inferredType(*t.Key)
		t.Key = &key
	}
	if t.Fields != nil {
		fields := make([]value.Field, len(t.Fields))
		for i, f := range t.Fields {
			fields[i] = value.Field{Name: f.Name, Type: inferredType(f.Type)}
		}
		t.Fields = fields
	}
	return t
}

// dump prints a plan from the result to the input, one operator after the other:
// the items of the select list as name=expression:type, then what is done to the
// rows below them. A filter shows after also what it computes for each row that
// passes (plan.Filter.Also), and a select list what it computes for each row
// without a column for it (plan.Project.Also).
func dump(q *plan.Query) string {
	var out []string
	for node := q.Root; ; {
		switch n := node.(type) {
		case *plan.Scan:
			return strings.Join(out, " | ")
		case *plan.Project:
			var items []string
			for _, it := range n.Items {
				item := it.Name + "=" + dumpExpr(it.Expr)
				if _, isConst := it.Expr.(*plan.Const); !isConst {
					item += ":" + it.Expr.Type().String()
				}
				items = append(items, item)
			}
			text := strings.Join(items, ", ")
			for _, x := range n.Also {
				text += " also " + dumpExpr(x)
			}
			out = append(out, text)
			node = n.Input
		case *plan.Limit:
			count := "all"
			if n.HasCount {
				count = fmt.Sprint(n.Count)
			}
			out = append(out, fmt.Sprintf("limit %s offset %d", count, n.Offset))
			node = n.Input
		case *plan.Sort:
			var keys []string
			for _, k := range n.Keys {
				key := dumpExpr(k.Expr)
				if k.Desc {
					key += " desc"
				}
				if k.NullsFirst {
					key += " nulls first"
				}
				keys = append(keys, key)
			}
			out = append(out, "sort "+strings.Join(keys, ", "))
			node = n.Input
		case *plan.Filter:
			word := "where "
			if n.Having {
				word = "having "
			}
			text := word + dumpExpr(n.Cond)
			if n.Grouped != nil {
				text += " having " + dumpExpr(n.Grouped)
			}
			for _, x := range n.Also {
				text += " also " + dumpExpr(x)
			}
			out = append(out, text)
			node = n.Input
		case *plan.DistinctRows:
			var values, computed []string
			for _, x := range n.Values {
				values = append(values, dumpExpr(x))
			}
			for _, x := range n.Computed {
				computed = append(computed, dumpExpr(x))
			}
			text := "distinct " + strings.Join(values, ", ")
			if len(computed) > 0 {
				text += " computing " + strings.Join(computed, ", ")
			}
			out = append(out, text)
			node = n.Input
		case *plan.Unnest:
			var lists []string
			for i, list := range n.Lists {
				lists = append(lists, dumpExpr(list)+" as "+n.Names[i])
			}
			word := "unnest "
			switch {
			case n.Entries && n.Outer:
				word, lists = "left each ", []string{dumpExpr(n.Lists[0]) + " as " + strings.Join(n.Names, ", ")}
			case n.Entries:
				word, lists = "each ", []string{dumpExpr(n.Lists[0]) + " as " + strings.Join(n.Names, ", ")}
			case n.Outer:
				word = "left unnest "
			case !n.FromTable:
				word = "unnest beside "
			}
			out = append(out, word+strings.Join(lists, ", "))
			node = n.Input
		case *plan.Aggregate:
			var groups, calls []string
			for _, g := range n.Groups {
				groups = append(groups, dumpExpr(g))
			}
			for _, c := range n.Calls {
				calls = append(calls, dumpAggCall(c))
			}
			out = append(out, "group "+strings.Join(groups, ", ")+": "+strings.Join(calls, ", "))
			node = n.Input
		default:
			return fmt.Sprintf("%T", n)
		}
	}
}

// dumpAggCall prints an aggregate as name(distinct args order keys filter cond).
func dumpAggCall(c plan.AggCall) string {
	var b strings.Builder
	b.WriteString(c.Func.Name + "(")
	if c.Distinct {
		b.WriteString("distinct ")
	}
	for i, arg := range c.Args {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(dumpExpr(arg))
	}
	for i, k := range c.OrderBy {
		b.WriteString(map[bool]string{true: " order ", false: ", "}[i == 0] + dumpExpr(k.Expr))
		if k.Desc {
			b.WriteString(" desc")
		}
		if k.NullsFirst {
			b.WriteString(" nulls first")
		}
	}
	if c.Filter != nil {
		b.WriteString(" filter " + dumpExpr(c.Filter))
	}
	return b.String() + "):" + c.Impl.Result.String()
}

var compareText = map[plan.CompareOp]string{
	plan.Eq: "=", plan.Ne: "!=", plan.Lt: "<", plan.Le: "<=", plan.Gt: ">", plan.Ge: ">=",
	plan.Distinct: "is distinct from", plan.NotDistinct: "is not distinct from",
}

// dumpExpr prints a column as name#index, a field as .name#index (one that is
// looked up by its name has no index), and a constant as value:TYPE. A cast that
// the query wrote is x::TYPE, and one that the binder added is x~>TYPE. A query
// inside an expression is the values that it reads of the row, in parentheses,
// after "rows" where its select list computes nothing (unreadQuery).
func dumpExpr(e plan.Expr) string {
	not := func(negated bool) string {
		if negated {
			return "not "
		}
		return ""
	}
	mixed := func(mixed bool) string {
		if mixed {
			return " mixed"
		}
		return ""
	}
	list := func(es []plan.Expr) string {
		var parts []string
		for _, x := range es {
			parts = append(parts, dumpExpr(x))
		}
		return strings.Join(parts, ", ")
	}
	switch e := e.(type) {
	case *plan.Column:
		return fmt.Sprintf("%s#%d", e.Name, e.Index)
	case *plan.Field:
		if e.Index < 0 {
			return dumpExpr(e.X) + "." + e.Name
		}
		return fmt.Sprintf("%s.%s#%d", dumpExpr(e.X), e.Name, e.Index)
	case *plan.Element:
		return dumpExpr(e.X) + "[" + e.Index.(*plan.Const).Value.Text() + "]"
	case *plan.Const:
		switch {
		case e.Value.IsNull():
			return "null:" + e.Typ.String()
		case e.Typ.Kind == value.KindVarchar:
			return "'" + e.Value.Str() + "'"
		}
		return e.Value.Text() + ":" + e.Typ.String()
	case *plan.Cast:
		switch {
		case e.Try:
			return "try(" + dumpExpr(e.X) + "::" + e.To.String() + ")"
		case e.AsWritten:
			return dumpExpr(e.X) + "~>" + e.To.String() + " as written"
		case e.Implicit:
			return dumpExpr(e.X) + "~>" + e.To.String()
		}
		return dumpExpr(e.X) + "::" + e.To.String()
	case *plan.Compare:
		return "(" + dumpExpr(e.Left) + " " + compareText[e.Op] + " " + dumpExpr(e.Right) + mixed(e.Mixed) + ")"
	case *plan.Logic:
		op := " and "
		if e.Op == plan.Or {
			op = " or "
		}
		return "(" + dumpExpr(e.Left) + op + dumpExpr(e.Right) + ")"
	case *plan.Not:
		return "not " + dumpExpr(e.X)
	case *plan.IsNull:
		return "(" + dumpExpr(e.X) + " is " + not(e.Negated) + "null)"
	case *plan.IsBool:
		return fmt.Sprintf("(%s is %s%t)", dumpExpr(e.X), not(e.Negated), e.Value)
	case *plan.In:
		return "(" + dumpExpr(e.X) + " " + not(e.Negated) + "in (" + list(e.List) + ")" + mixed(e.Mixed) + ")"
	case *plan.EqualsAny:
		return "(" + dumpExpr(e.X) + " = any(" + dumpExpr(e.List) + ")" + mixed(e.Mixed) + ")"
	case *plan.Like:
		word := "like"
		if e.IgnoreCase {
			word = "ilike"
		}
		out := "(" + dumpExpr(e.X) + " " + not(e.Negated) + word + " " + dumpExpr(e.Pattern)
		if e.Escape != nil {
			out += " escape " + dumpExpr(e.Escape)
		}
		return out + ")"
	case *plan.Call:
		return e.Func.Name + "(" + list(e.Args) + ")"
	case *plan.Subquery:
		if e.Exists {
			return "exists (" + list(e.Outer) + ")"
		}
		if items := itemsOf(e.Root); !slices.ContainsFunc(items, func(it plan.Item) bool {
			c, ok := it.Expr.(*plan.Const)
			return !ok || !c.Value.IsNull()
		}) {
			return "rows(" + list(e.Outer) + ")"
		}
		return "(" + list(e.Outer) + ")"
	case *plan.Lambda:
		return "{" + dumpExpr(e.Body) + "}"
	case *plan.Param:
		// The element or its place, and how many lambdas out its lambda is.
		name := "elem"
		if e.Place {
			name = "place"
		}
		return name + strings.Repeat("^", e.Up)
	}
	return fmt.Sprintf("%T", e)
}

func TestBind(t *testing.T) {
	aliasColumn := stdin(field("alias", value.StructOf(field("a", value.DateType))), field("a", value.BigIntType))
	cases := []struct {
		name string
		src  Source
		sql  string
		want string
	}{
		{"columns in the order of the query", board, "select n, id from stdin", "n=n#2:BIGINT, id=id#0:VARCHAR"},
		{"another case has the spelling of the input", board, "select LANE from STDIN", "lane=lane#1:VARCHAR"},
		{"the same column twice", board, "select id, id from stdin", "id=id#0:VARCHAR, id=id#0:VARCHAR"},
		{"every column", both, "select * from stdin", "id=id#0:BIGINT, ID=ID#1:BIGINT, x=x#2:BIGINT, o=o#3:STRUCT(k BIGINT, K VARCHAR), m=m#4:JSON"},
		{"the same spelling goes first", both, "select ID, id from stdin", "ID=ID#1:BIGINT, id=id#0:BIGINT"},
		{"quotes change nothing", both, `select "ID", "X" from stdin`, "ID=ID#1:BIGINT, x=x#2:BIGINT"},
		{"only ASCII letters have a case", stdin(field("É", value.BigIntType), field("é", value.DateType)), `select "é" from stdin`, "é=é#1:DATE"},
		{"a column called user", stdin(field("User", value.VarcharType)), "select user from stdin", "User=User#0:VARCHAR"},
		{"a column called current_date", stdin(field("current_date", value.DateType)), "select current_date from stdin", "current_date=current_date#0:DATE"},

		{"the table in front of a column", board, "select stdin.id, STDIN.Lane from stdin", "id=id#0:VARCHAR, lane=lane#1:VARCHAR"},
		{"an alias of the table", board, "select t.id, T.facet.workspace from stdin as t", "id=id#0:VARCHAR, workspace=facet#4.workspace#0:VARCHAR"},
		{"the table goes before a column of its name", stdin(field("stdin", value.StructOf(field("id", value.DateType), field("x", value.DateType))), field("id", value.BigIntType)),
			"select stdin.id, stdin.x, stdin.stdin.id, stdin from stdin",
			"id=id#1:BIGINT, x=stdin#0.x#1:DATE, id=stdin#0.id#0:DATE, stdin=stdin#0:STRUCT(id DATE, x DATE)"},
		{"an alias gives the name of the table back to a column", stdin(field("stdin", value.StructOf(field("id", value.DateType))), field("id", value.BigIntType)),
			"select stdin.id, s.id from stdin as s", "id=stdin#0.id#0:DATE, id=id#1:BIGINT"},
		{"the names of a place", board, "select tasks.id, stdin.tasks.id, stdin.id, TASKS.facet.workspace from stdin.tasks where Tasks.n > 1 order by stdin.tasks.lane",
			"id=id#0:VARCHAR, id=id#0:VARCHAR, id=id#0:VARCHAR, workspace=facet#4.workspace#0:VARCHAR | sort lane#1 | where (n#2 > 1:BIGINT)"},
		{"the names of a deep place", board, "select items.id, stdin.data.items.id, stdin.id from stdin.data.items", "id=id#0:VARCHAR, id=id#0:VARCHAR, id=id#0:VARCHAR"},
		{"a column of a place goes before a field of a key with its name", nested, "select tasks.id, stdin.tasks.id, tasks.x, stdin.tasks.x, tasks.tasks.id as a, stdin.tasks.tasks.id as b from stdin.tasks",
			"id=id#0:BIGINT, id=id#0:BIGINT, x=tasks#1.x#1:DATE, x=tasks#1.x#1:DATE, a=tasks#1.id#0:VARCHAR, b=tasks#1.id#0:VARCHAR"},
		{"a key with the name of a place", nested, "select tasks, stdin.tasks as a from stdin", "tasks=tasks#1:STRUCT(id VARCHAR, x DATE), a=tasks#1:STRUCT(id VARCHAR, x DATE)"},
		{"the star of a place", nested, "select tasks.* exclude (tasks.id, stdin.tasks.tasks) from stdin.tasks", "n=n#2:BIGINT"},
		{"an alias of a place", nested, "select t.id, tasks.id from stdin.tasks as t", "id=id#0:BIGINT, id=tasks#1.id#0:VARCHAR"},
		{"an alias of the table that is a column", board, "select lane, lane.id from stdin as lane", "lane=lane#1:VARCHAR, id=id#0:VARCHAR"},

		{"a field has the spelling of the query", board, "select facet.workspace, Facet.WORKSPACE, facet.frame.w from stdin",
			"workspace=facet#4.workspace#0:VARCHAR, WORKSPACE=facet#4.workspace#0:VARCHAR, w=facet#4.frame#2.w#0:DOUBLE"},
		{"a field by its spelling", both, "select o.k, o.K, m.k, m.K from stdin", "k=o#3.k#0:BIGINT, K=o#3.K#1:VARCHAR, k=m#4.k:JSON, K=m#4.K:JSON"},
		{"a field of a mixed column", board, "select meta.owner, meta.at.X, meta.nope, meta.nope.deeper from stdin",
			"owner=meta#7.Owner:JSON, X=meta#7.at.x:JSON, nope=meta#7.nope:JSON, deeper=meta#7.nope.deeper:JSON"},
		{"a field of nothing but null", board, "select closed.at, closed.at.x, closed[1], closed[-1].x from stdin",
			`at=null:"NULL", x=null:"NULL", closed[1]=null:"NULL", (closed[-1]).x=null:"NULL"`},
		{"a place that no row has is read in each row", stdin(field("id", value.BigIntType), field("empty", value.NullType), field("refs", value.ListOf(value.NullType))),
			"select empty.gh, empty.gh.x, empty[1], refs[1].x, refs[1][2], empty[null] from stdin",
			`gh=empty#1.gh:"NULL", x=empty#1.gh.x:"NULL", empty[1]=empty#1[1]:"NULL", (refs[1]).x=refs#2[1].x:"NULL", refs[1][2]=refs#2[1][2]:"NULL", empty[NULL]=null:"NULL"`},
		{"a field after an expression", board, "select (facet).workspace, steps[1].text, steps[-1].DONE from stdin",
			"(facet).workspace=facet#4.workspace#0:VARCHAR, (steps[1]).\"text\"=steps#5[1].text#0:VARCHAR, (steps[-1]).DONE=steps#5[-1].done#1:BOOLEAN"},
		{"an element", board, "select tags[1], facet.tags[- 2], lane[1], meta[2], tags['3'], tags[1][1] from stdin",
			"tags[1]=tags#3[1]:VARCHAR, facet.tags[-2]=facet#4.tags#1[-2]:VARCHAR, lane[1]=lane#1[1]:VARCHAR, meta[2]=meta#7[2]:JSON, tags['3']=tags#3[3]:VARCHAR, tags[1][1]=tags#3[1][1]:VARCHAR"},
		{"an element of a mixed list", stdin(field("m", value.Type{Kind: value.KindJSON, Elem: new(mixed(field("Key", value.JSONType)))})),
			"select m[1].key from stdin", "(m[1]).\"key\"=m#0[1].Key:JSON"},
		{"a NULL index", board, "select tags[null], meta[null], lane[null] from stdin", `tags[NULL]=null:"NULL", meta[NULL]=null:JSON, lane[NULL]=null:VARCHAR`},

		{"the star of the table", both, "select stdin.* exclude (o, m) from stdin", "id=id#0:BIGINT, ID=ID#1:BIGINT, x=x#2:BIGINT"},
		{"the star of an alias", both, "select T.* exclude (t.O, m), x from stdin t", "id=id#0:BIGINT, ID=ID#1:BIGINT, x=x#2:BIGINT, x=x#2:BIGINT"},
		{"the star of a column", board, "select facet.* exclude (TAGS) from stdin", "workspace=facet#4.workspace#0:VARCHAR, frame=facet#4.frame#2:STRUCT(w DOUBLE)"},
		{"exclude one of two keys", both, "select * exclude (id, o, m), * exclude (ID, o, m) from stdin", "ID=ID#1:BIGINT, x=x#2:BIGINT, id=id#0:BIGINT, x=x#2:BIGINT"},
		{"exclude both keys", both, "select * exclude (id, ID, o, m) from stdin", "x=x#2:BIGINT"},
		{"exclude all of one star", both, "select * exclude (id, ID, x, o, m), x from stdin", "x=x#2:BIGINT"},

		{"an alias", board, `select id as key, facet.workspace "Work Space", tags[1] t from stdin`, "key=id#0:VARCHAR, Work Space=facet#4.workspace#0:VARCHAR, t=tags#3[1]:VARCHAR"},
		{"an alias of an earlier item", board, "select id as a, A, a as c, alias.a as d, tags as e, e[1] from stdin",
			"a=id#0:VARCHAR, A=id#0:VARCHAR, c=id#0:VARCHAR, d=id#0:VARCHAR, e=tags#3:VARCHAR[], e[1]=tags#3[1]:VARCHAR"},
		{"an alias by its spelling", board, "select id as a, lane as A, a as c, A as d from stdin", "a=id#0:VARCHAR, A=lane#1:VARCHAR, c=id#0:VARCHAR, d=lane#1:VARCHAR"},
		{"the last alias of a name", board, "select id as a, lane as a, n as A, a as c, alias.a as d from stdin",
			"a=id#0:VARCHAR, a=lane#1:VARCHAR, A=n#2:BIGINT, c=lane#1:VARCHAR, d=lane#1:VARCHAR"},
		{"the last alias in another case", board, "select id as Ab, lane as aB, ab as c from stdin", "Ab=id#0:VARCHAR, aB=lane#1:VARCHAR, c=lane#1:VARCHAR"},
		{"an earlier alias and a later one in another case", board, "select id as a, a as c, n as A from stdin", "a=id#0:VARCHAR, c=id#0:VARCHAR, A=n#2:BIGINT"},
		{"an alias by its spelling in where", board, "select lane as a, id as A from stdin where a = 'x' and A = 'y'",
			"a=lane#1:VARCHAR, A=id#0:VARCHAR | where ((lane#1 = 'x') and (id#0 = 'y'))"},
		{"an alias by its spelling inside an expression of order by", board, "select lane as a, id as A from stdin order by lower(a), lower(A)",
			"a=lane#1:VARCHAR, A=id#0:VARCHAR | sort lower(lane#1), lower(id#0)"},
		{"a column goes before an alias", board, "select id as n, N as x from stdin", "n=id#0:VARCHAR, x=n#2:BIGINT"},
		{"a column called alias goes before the word", stdin(field("alias", value.StructOf(field("a", value.DateType))), field("n", value.BigIntType)),
			"select n as a, alias.a as b from stdin order by alias.a, (alias).a", "a=n#1:BIGINT, b=alias#0.a#0:DATE | sort n#1, alias#0.a#0"},
		{"a column called main", stdin(field("main", value.StructOf(field("stdin", value.StructOf(field("k", value.DateType))))), field("id", value.BigIntType)),
			"select main.stdin.k, main.stdin from stdin", "k=main#0.stdin#0.k#0:DATE, stdin=main#0.stdin#0:STRUCT(k DATE)"},

		{"order by columns", board, "select id from stdin order by n desc, stdin.lane, facet.frame.w nulls first, tags[1] desc nulls last",
			"id=id#0:VARCHAR | sort n#2 desc, lane#1, facet#4.frame#2.w#0 nulls first, tags#3[1] desc"},
		{"order by a position", board, "select id, n as p from stdin order by 2, (01) desc, -(-2)", "id=id#0:VARCHAR, p=n#2:BIGINT | sort n#2, id#0 desc, n#2"},
		{"order by a position after a star", board, "select facet.*, n from stdin order by 3, 4 desc",
			"workspace=facet#4.workspace#0:VARCHAR, tags=facet#4.tags#1:VARCHAR[], frame=facet#4.frame#2:STRUCT(w DOUBLE), n=n#2:BIGINT | sort facet#4.frame#2, n#2 desc"},
		{"order by an alias", board, "select n as id, lane as p from stdin order by id, P, alias.p", "id=n#2:BIGINT, p=lane#1:VARCHAR | sort n#2, lane#1, lane#1"},
		{"order by a column of the result after the word alias", board, "select id from stdin order by alias.ID", "id=id#0:VARCHAR | sort id#0"},
		{"order by the column of the table and not its alias", board, "select n as id from stdin order by stdin.id", "id=n#2:BIGINT | sort id#0"},
		{"order by the last alias of a name", board, "select n as a, lane as a from stdin order by a", "a=n#2:BIGINT, a=lane#1:VARCHAR | sort lane#1"},
		{"order by a column in another case and not the alias before it", board, "select n as id, ID, alias.id as x from stdin order by id", "id=n#2:BIGINT, id=id#0:VARCHAR, x=id#0:VARCHAR | sort id#0"},
		{"order by an alias and not the column beside it", board, "select id, n as id from stdin order by id", "id=id#0:VARCHAR, id=n#2:BIGINT | sort n#2"},
		{"order by all", board, "select id, n from stdin order by all desc nulls first",
			"id=id#0:VARCHAR, n=n#2:BIGINT | sort id#0 desc nulls first, n#2 desc nulls first"},
		{"order by all of a star", board, "select * exclude (tags, facet, steps, closed, meta) from stdin order by all",
			"id=id#0:VARCHAR, lane=lane#1:VARCHAR, n=n#2:BIGINT | sort id#0, lane#1, n#2"},
		{"distinct", board, "select distinct lane, n > 1 from stdin",
			"lane=lane#1:VARCHAR, (n > 1)=(n#2 > 1:BIGINT):BOOLEAN | distinct lane#1, (n#2 > 1:BIGINT)"},
		{"distinct computes the keys of order by that are no items", board, "select distinct lane as l from stdin order by l, n desc limit 1",
			"limit 1 offset 0 | l=lane#1:VARCHAR | sort lane#1, n#2 desc | distinct lane#1 computing n#2"},
		{"order by a column that the result has twice", board, "select id, stdin.id, ID from stdin order by id, alias.ID", "id=id#0:VARCHAR, id=id#0:VARCHAR, id=id#0:VARCHAR | sort id#0, id#0"},
		{"a column twice in the result is not behind the word alias", aliasColumn, "select a, a from stdin order by alias.a, alias.A", "a=a#1:BIGINT, a=a#1:BIGINT | sort alias#0.a#0, alias#0.a#0"},
		{"a column of a star and once more is not behind the word alias", aliasColumn, "select *, a from stdin order by alias.a", "alias=alias#0:STRUCT(a DATE), a=a#1:BIGINT, a=a#1:BIGINT | sort alias#0.a#0"},
		{"an alias in another case than a column twice in the result", aliasColumn, "select a, a, alias as A from stdin order by alias.a", "a=a#1:BIGINT, a=a#1:BIGINT, A=alias#0:STRUCT(a DATE) | sort alias#0"},
		{"the column itself without the word alias", aliasColumn, "select a, a, alias as A from stdin order by a", "a=a#1:BIGINT, a=a#1:BIGINT, A=alias#0:STRUCT(a DATE) | sort a#1"},
		{"a column once in the result is behind the word alias", aliasColumn, "select a, a as b from stdin order by alias.a", "a=a#1:BIGINT, b=a#1:BIGINT | sort a#1"},
		{"inside an expression a column goes first", board, "select steps as tags, facet as f from stdin order by tags[1], (f).workspace",
			"tags=steps#5:STRUCT(\"text\" VARCHAR, done BOOLEAN)[], f=facet#4:STRUCT(workspace VARCHAR, tags VARCHAR[], frame STRUCT(w DOUBLE)) | sort tags#3[1], facet#4.workspace#0"},

		{"order by the same spelling in the result", board, "select n as ID, id from stdin order by id", "ID=n#2:BIGINT, id=id#0:VARCHAR | sort id#0"},
		{"order by an alias in another case", board, "select n as ID from stdin order by id", "ID=n#2:BIGINT | sort n#2"},
		{"order by the alias of a key", both, "select id as ID, x from stdin order by ID", "ID=id#0:BIGINT, x=x#2:BIGINT | sort id#0"},
		{"order by one key while the other is in the result", both, "select id from stdin order by ID", "id=id#0:BIGINT | sort ID#1"},

		{"limit", board, "select id from stdin limit 5", "id=id#0:VARCHAR | limit 5 offset 0"},
		// DuckDB computes the select list for the rows that OFFSET skips, unless
		// LIMIT is below 8192.
		{"offset", board, "select id from stdin offset 5 rows", "limit all offset 5 | id=id#0:VARCHAR"},
		{"offset and a limit of nothing", board, "select id from stdin limit null offset 5", "limit all offset 5 | id=id#0:VARCHAR"},
		{"limit and offset", board, "select id from stdin limit 8191 offset 5", "id=id#0:VARCHAR | limit 8191 offset 5"},
		{"offset and a large limit", board, "select id from stdin limit 8192 offset 5", "limit 8192 offset 5 | id=id#0:VARCHAR"},
		{"a large limit", board, "select id from stdin limit 8192", "id=id#0:VARCHAR | limit 8192 offset 0"},
		{"a large limit and an offset of 0", board, "select id from stdin limit 8192 offset 0", "id=id#0:VARCHAR | limit 8192 offset 0"},
		{"order by, limit and offset", board, "select id from stdin order by 1 limit 0 offset 2", "limit 0 offset 2 | id=id#0:VARCHAR | sort id#0"},
		{"limit of nothing", board, "select id from stdin limit null offset null", "id=id#0:VARCHAR"},
		{"limit all", board, "select id from stdin limit all", "id=id#0:VARCHAR"},
		{"a limit is converted to a number", board, "select id from stdin limit '3' offset ' 2 '", "id=id#0:VARCHAR | limit 3 offset 2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q, warnings, err := bindSQL(t, c.sql, c.src)
			if err != nil {
				t.Fatalf("Bind(%q): %v", c.sql, err)
			}
			if len(warnings) != 0 {
				t.Errorf("warnings = %+v, want none", warnings)
			}
			if q.SQL != c.sql {
				t.Errorf("SQL = %q, want %q", q.SQL, c.sql)
			}
			if got := dump(q); got != c.want {
				t.Errorf("Bind(%q)\n got %s\nwant %s", c.sql, got, c.want)
			}
		})
	}
}

// A later error points at the entry of the select list, which is more than the
// expression when there are parentheses, and a warning quotes LIMIT and OFFSET.
func TestBind_Spans(t *testing.T) {
	sql := "select (id), facet.* exclude tags, (steps[1]).text as step from stdin order by ( n ) limit (2) offset 1 rows"
	q, _, err := bindSQL(t, sql, board)
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	var got []string
	at := func(s diag.Span) { got = append(got, textOf(sql, s)) }
	limit, isLimit := q.Root.(*plan.Limit)
	if !isLimit {
		t.Fatalf("the root is a %T, want the Limit", q.Root)
	}
	project, isProject := limit.Input.(*plan.Project)
	if !isProject {
		t.Fatalf("below the Limit is a %T, want the Project", limit.Input)
	}
	sort, isSort := project.Input.(*plan.Sort)
	if !isSort {
		t.Fatalf("below the Project is a %T, want the Sort", project.Input)
	}
	for _, it := range project.Items {
		at(it.Span)
		at(it.Expr.Pos())
	}
	at(limit.Span)
	at(sort.Keys[0].Expr.Pos())
	want := []string{
		"(id)", "id",
		"facet.* exclude tags", "facet.* exclude tags", "facet.* exclude tags", "facet.* exclude tags",
		"(steps[1]).text as step", "(steps[1]).text",
		"limit (2) offset 1 rows", "n",
	}
	if !slices.Equal(got, want) {
		t.Errorf("spans\n got %q\nwant %q", got, want)
	}
}

// An input without rows says nothing about its columns: the names bind, and
// the caller is told that nothing checked them.
func TestBind_OpenSourceTakesNamesOnTrust(t *testing.T) {
	cases := []struct {
		name, sql, want string
	}{
		{"columns", "select id, stdin.lane, ID, id, stdin.Id from stdin", `id=id#0:"NULL", lane=lane#1:"NULL", ID=ID#2:"NULL", id=id#0:"NULL", Id=Id#3:"NULL"`},
		{"star", "select * exclude (nope) from stdin", ""},
		{"places in a column", "select facet.workspace, tags[1], nope.*, a.b.c from stdin", `workspace=null:"NULL", tags[1]=null:"NULL", c=null:"NULL"`},
		{"aliases", "select b as a, a as b, alias.a from stdin order by a, n, 1", `a=b#0:"NULL", b=b#0:"NULL", a=b#0:"NULL" | sort b#0, n#1, b#0`},
		{"user", "select user from stdin", `user=user#0:"NULL"`},
		{"a key with the name of its place", "select tasks, tasks.id, stdin.tasks as a from stdin.tasks where tasks is null",
			`tasks=tasks#0:"NULL", id=id#1:"NULL", a=tasks#0:"NULL" | where (tasks#0 is null)`},
		{"a column with the name of the alias", "select lane, lane.id from stdin as lane where len(lane) > 0",
			`lane=lane#0:"NULL", id=id#1:"NULL" | where (len(lane#0) > 0:BIGINT)`},
		{"a column with the name of the source", "select stdin from stdin", `stdin=stdin#0:"NULL"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := Source{Name: "stdin", Open: true, Columns: make([]value.Field, 0, 8)}
			q, warnings, err := bindSQL(t, c.sql, src)
			if err != nil {
				t.Fatalf("Bind(%q): %v", c.sql, err)
			}
			if got := dump(q); got != c.want {
				t.Errorf("Bind(%q)\n got %s\nwant %s", c.sql, got, c.want)
			}
			if len(warnings) != 1 || warnings[0].Kind != diag.ColumnsUnchecked {
				t.Errorf("warnings = %+v, want one %s", warnings, diag.ColumnsUnchecked)
			}
			if spare := src.Columns[:1][0]; spare.Name != "" {
				t.Errorf("Bind wrote to the caller's columns: %+v", spare)
			}
		})
	}
}

// checkError compares err with what a case wants. sql has the text that the
// error points at between « and ».
func checkError(t *testing.T, err error, sql string, kind diag.Kind, message, hint string, candidates []string) {
	t.Helper()
	e, ok := errors.AsType[*diag.Error](err)
	if !ok {
		t.Fatalf("%s: error %v is %T, want *diag.Error", sql, err, err)
	}
	if e.Kind != kind {
		t.Errorf("%s: Kind = %q, want %q", sql, e.Kind, kind)
	}
	if e.Message != message {
		t.Errorf("%s: Message\n got %s\nwant %s", sql, e.Message, message)
	}
	if e.Hint != hint {
		t.Errorf("%s: Hint\n got %s\nwant %s", sql, e.Hint, hint)
	}
	if !slices.Equal(e.Candidates, candidates) {
		t.Errorf("%s: Candidates = %q, want %q", sql, e.Candidates, candidates)
	}
	if e.Span == nil {
		t.Fatalf("%s: the error has no span", sql)
	}
	plain := unmarked(sql)
	if got := plain[:e.Span.Offset] + "«" + textOf(plain, *e.Span) + "»" + plain[e.Span.End():]; got != sql {
		t.Errorf("the error points at\n     %s\nwant %s", got, sql)
	}
}

func unmarked(sql string) string { return strings.NewReplacer("«", "", "»", "").Replace(sql) }

func TestBind_Errors(t *testing.T) {
	names := func(names ...string) []string { return names }
	allColumns := "the columns that differ from it only in case"
	cases := []struct {
		src        Source
		sql        string
		kind       diag.Kind
		message    string
		hint       string
		candidates []string
	}{
		{board, "«select id»", diag.UnsupportedSyntax, "quern cannot run a query without FROM in this version: the input is the table stdin", "select id from stdin", nil},
		{board, "«select id where n = 1»;", diag.UnsupportedSyntax, "quern cannot run a query without FROM in this version: the input is the table stdin", "select id from stdin where n = 1;", nil},
		{board, "select id from «tasks»", diag.TableNotFound, `table "tasks" not found: the input is the table stdin`, "select id from stdin", names("stdin")},
		{board, "select id from «tasks».items", diag.TableNotFound, `table "tasks" not found: the input is the table stdin`, "select id from stdin.items", names("stdin")},
		{board, "select id from «memory.main.stdin»", diag.UnsupportedSyntax, "quern cannot read a schema in front of the table in this version: it has one table, stdin", "select id from stdin", nil},
		{board, "select «Current_Date» from stdin", diag.UnsupportedSyntax, "quern cannot tell the time (current_date) in this version: write the day itself, as in due < '2026-12-31'", "", nil},
		{board, "select «main.stdin».id from stdin", diag.UnsupportedSyntax, "quern cannot read a schema in front of the table in this version: it has one table, stdin", "select stdin.id from stdin", nil},
		{Source{Name: "stdin", Columns: []value.Field{field("main", value.StructOf(field("stdin", value.StructOf(field("id", value.DateType)))))}, Names: []string{"id", "main"}},
			"select «main.stdin».id from stdin", diag.UnsupportedSyntax, "quern cannot read a schema in front of the table in this version: it has one table, stdin", "select stdin.id from stdin", nil},
		{board, "select id, «memory.main.stdin».facet.workspace from stdin", diag.UnsupportedSyntax, "quern cannot read a schema in front of the table in this version: it has one table, stdin", "select id, stdin.facet.workspace from stdin", nil},

		{board, "select id, «lnae» from stdin", diag.ColumnNotFound, `stdin has no column "lnae". Its keys are: id, lane, n, tags, facet, steps, closed, meta`, "", names("lane", "n", "facet", "closed", "meta")},
		{board, "select stdin.«lnae».x from stdin", diag.ColumnNotFound, `stdin has no column "lnae". Its keys are: id, lane, n, tags, facet, steps, closed, meta`, "", names("lane", "n", "facet", "closed", "meta")},
		{board, "select t.«lnae» from stdin t", diag.ColumnNotFound, `stdin has no column "lnae". Its keys are: id, lane, n, tags, facet, steps, closed, meta`, "", names("lane", "n", "facet", "closed", "meta")},
		{board, "select «user» from stdin", diag.ColumnNotFound, `stdin has no column "user". Its keys are: id, lane, n, tags, facet, steps, closed, meta`, "", names("steps", "closed", "lane", "meta")},
		{board, "select id from stdin order by «lnae»", diag.ColumnNotFound, `stdin has no column "lnae". Its keys are: id, lane, n, tags, facet, steps, closed, meta`, "", names("lane", "n", "facet", "closed", "meta")},
		{board, "select «facte».workspace from stdin", diag.ColumnNotFound, `stdin has no column "facte". Its keys are: id, lane, n, tags, facet, steps, closed, meta`, "", names("facet", "lane", "closed")},
		{board, "select «stdn».id from stdin", diag.ColumnNotFound, `"stdn" is neither a column nor the table: this query calls it stdin`, "select stdin.id from stdin", names("stdin")},
		{board, "select «stdin».id from stdin as \"a b\"", diag.TableNotFound, `table "stdin" not found: this query calls it "a b"`, `select "a b".id from stdin as "a b"`, names("a b")},
		{board, "select «tasks».id from stdin.tasks as t", diag.TableNotFound, `table "tasks" not found: this query calls it t`, "select t.id from stdin.tasks as t", names("t")},
		{board, "select «stdin.data.items».id from stdin.data.items t", diag.TableNotFound, `table "stdin.data.items" not found: this query calls it t`, "select t.id from stdin.data.items t", names("t")},
		{board, "select «stdin».id from stdin.tasks t", diag.TableNotFound, `table "stdin" not found: this query calls it t`, "select t.id from stdin.tasks t", names("t")},
		{board, "select «tasks».* from stdin.tasks t", diag.TableNotFound, `table "tasks" not found: this query calls it t`, "select t.* from stdin.tasks t", names("t")},
		{board, "select stdin.tasks.«idd» from stdin.tasks", diag.ColumnNotFound, `stdin.tasks has no column "idd". Its keys are: id, lane, n, tags, facet, steps, closed, meta`, "", names("id")},
		{board, "select «task».id from stdin.tasks", diag.ColumnNotFound, `"task" is neither a column nor the table: this query calls it stdin.tasks`, "select stdin.tasks.id from stdin.tasks", names("stdin.tasks")},
		{board, "select «data».items.id from stdin.data.items", diag.ColumnNotFound, `stdin.data.items has no column "data". Its keys are: id, lane, n, tags, facet, steps, closed, meta`, "", names("meta", "id", "lane", "tags")},
		{board, "select «main».t.id from stdin as t", diag.ColumnNotFound, `stdin has no column "main". Its keys are: id, lane, n, tags, facet, steps, closed, meta`, "", names("lane", "meta", "tags")},
		{board, "select facet.«wrkspace» from stdin", diag.ColumnNotFound, `no object in facet has the key "wrkspace". Its keys are: workspace, tags, frame`, "", names("workspace", "frame")},
		{board, "select steps[1].«txet» from stdin", diag.ColumnNotFound, `no object in steps[1] has the key "txet". Its keys are: text, done`, "", names("text", "done")},
		{board, "select «y» as x, id as y from stdin", diag.ColumnNotFound, `stdin has no column "y". Its keys are: id, lane, n, tags, facet, steps, closed, meta. Only the items after the one with the alias "y" can use that alias`, "", names("closed")},
		{board, "select «y» as y from stdin", diag.ColumnNotFound, `stdin has no column "y". Its keys are: id, lane, n, tags, facet, steps, closed, meta. Only the items after the one with the alias "y" can use that alias`, "", names("closed")},
		{board, "select id as y, «y» as z, n as y from stdin", diag.ColumnNotFound, `"y" means the last alias of that name, which only the items after it can use, and there is no column of that name: give that alias another name`, "", names("closed")},
		{board, "select id as y, «y» as y from stdin", diag.ColumnNotFound, `"y" means the last alias of that name, which only the items after it can use, and there is no column of that name: give that alias another name`, "", names("closed")},
		{board, "select id as Y, «y» as z, n as y from stdin", diag.ColumnNotFound, `"y" means the last alias of that name, which only the items after it can use, and there is no column of that name: give that alias another name`, "", names("closed")},
		{board, "select alias.«y», id as y from stdin", diag.ColumnNotFound, `stdin has no column "y". Its keys are: id, lane, n, tags, facet, steps, closed, meta. Only the items after the one with the alias "y" can use that alias`, "", names("closed")},
		{board, "select facet.workspace from stdin order by «workspace»", diag.ColumnNotFound, `stdin has no column "workspace". It is inside: facet.workspace`, "select facet.workspace from stdin order by facet.workspace", nil},
		{board, "select id, id from stdin order by «alias».id", diag.ColumnNotFound, `"alias" is neither a column nor the table: this query calls it stdin`, "select id, id from stdin order by stdin.id", names("stdin")},
		{board, "select *, id from stdin order by «alias».ID", diag.ColumnNotFound, `"alias" is neither a column nor the table: this query calls it stdin`, "select *, id from stdin order by stdin.ID", names("stdin")},

		{both, "select «Id» from stdin", diag.ColumnNotFound, `"Id" could be any of ` + allColumns + ` ("id", "ID"): use the spelling of one of them`, "", names("id", "ID")},
		{both, "select stdin.«Id» from stdin", diag.ColumnNotFound, `"Id" could be any of ` + allColumns + ` ("id", "ID"): use the spelling of one of them`, "", names("id", "ID")},
		{both, "select * exclude («Id») from stdin", diag.ColumnNotFound, `"Id" could be any of ` + allColumns + ` ("id", "ID"): use the spelling of one of them`, "", names("id", "ID")},
		{stdin(field("o", value.StructOf(field("ab", value.DateType), field("AB", value.DateType)))), "select o.«Ab» from stdin", diag.ColumnNotFound, `"Ab" could be any of the keys of o that differ from it only in case ("ab", "AB"): use the spelling of one of them`, "", names("ab", "AB")},
		{stdin(field("o", mixed(field("ab", value.JSONType), field("AB", value.JSONType)))), "select o.«Ab» from stdin", diag.ColumnNotFound, `"Ab" could be any of the keys of o that differ from it only in case ("ab", "AB"): use the spelling of one of them`, "", names("ab", "AB")},
		{board, "select n as Key, id as KEY from stdin order by «key»", diag.ColumnNotFound, `"key" could be any of the columns of the result that differ from it only in case ("Key", "KEY"): use the spelling of one of them`, "", names("Key", "KEY")},
		{board, "select * exclude («ID_1») from stdin", diag.ColumnNotFound, "EXCLUDE names ID_1, which is not in the *. Its columns are: id, lane, n, tags, facet, steps, closed, meta", "", names("id")},
		{board, "select * exclude («nope.id») from stdin", diag.ColumnNotFound, "EXCLUDE names nope.id, which is not in the *. Its columns are: id, lane, n, tags, facet, steps, closed, meta", "", names("id")},
		{board, "select * exclude («stdin.id») from stdin as t", diag.ColumnNotFound, "EXCLUDE names stdin.id, which is not in the *. Its columns are: id, lane, n, tags, facet, steps, closed, meta", "", names("id")},
		{board, "select facet.* exclude («WRKSPACE») from stdin", diag.ColumnNotFound, "EXCLUDE names WRKSPACE, which is not in the *. Its columns are: workspace, tags, frame", "", names("workspace", "frame")},
		{board, "select * exclude (id, «stdin.id») from stdin", diag.SQLSyntax, "EXCLUDE names the column id twice: name it once", "", nil},
		{board, "select * exclude (id, «Id») from stdin", diag.SQLSyntax, "EXCLUDE names the column id twice: name it once", "", nil},
		{board, "select * exclude («main.stdin».id) from stdin", diag.UnsupportedSyntax, "quern cannot read a schema in front of the table in this version: it has one table, stdin", "select * exclude (stdin.id) from stdin", nil},
		{board, "select facet.* exclude («stdin.tags») from stdin", diag.UnsupportedSyntax, "quern cannot read a dotted name in the EXCLUDE of facet.* in this version: write the last name alone", "select facet.* exclude (tags) from stdin", nil},
		{board, "select «facet.* exclude (workspace, tags, frame)» from stdin", diag.SQLSyntax, "the result has no columns, because EXCLUDE leaves out every one: take a column out of EXCLUDE", "", nil},
		{board, "select «nope».* from stdin", diag.ColumnNotFound, `stdin has no column "nope". Its keys are: id, lane, n, tags, facet, steps, closed, meta`, "", names("n", "closed", "lane")},
		{board, "select «lane».* from stdin", diag.TypeMismatch, "lane is a text, and only an object has fields that .* can list: write lane by itself", "", nil},
		{board, "select «closed».* from stdin", diag.TypeMismatch, "closed is a NULL, and only an object has fields that .* can list: write closed by itself", "", nil},
		{board, "select «meta».* from stdin", diag.UnsupportedSyntax, "quern cannot list the keys of meta with .*, because it is not an object in every row, in this version: write the keys one by one, as in meta.id", "", nil},

		{board, "select lane.«x» from stdin", diag.TypeMismatch, "lane is a text, and only an object has fields: write lane by itself", "", nil},
		{board, "select steps.«text» from stdin", diag.TypeMismatch, "steps is a list, and a list has no fields: steps[1] is its first element", "", nil},
		{board, "select n[«1»] from stdin", diag.TypeMismatch, "n is a BIGINT, and only a list has a position [n]: write n by itself", "", nil},
		{board, "select facet[«1»] from stdin", diag.TypeMismatch, "facet is an object, and only a list has a position [n]: a key of the object is after a dot, as in facet.workspace", "", nil},
		{board, "select tags[«1.5»] from stdin", diag.TypeMismatch, "1.5 is no position in a list: [n] takes a whole number, and the first element is [1]", "", nil},
		{board, "select tags[«true»] from stdin", diag.TypeMismatch, "true is no position in a list: [n] takes a whole number, and the first element is [1]", "", nil},
		{board, "select tags[«99999999999999999999»] from stdin", diag.TypeMismatch, "99999999999999999999 is no position in a list: [n] takes a whole number, and the first element is [1]", "", nil},
		{board, "select tags[«'x'»] from stdin", diag.Conversion, "'x' is no position in a list: [n] takes a whole number, and the first element is [1]", "", nil},
		{board, "select tags[«n»] from stdin", diag.UnsupportedSyntax, "quern cannot calculate the position of an element in this version: write a number, as in tags[1]", "", nil},
		{board, "select (facet)[ «'work space'» ] from stdin", diag.UnsupportedSyntax, "quern cannot read a key in brackets in this version: write it after a dot, as in meta.owner", `select (facet)."work space" from stdin`, nil},
		{board, "select meta[«'Owner'»] from stdin", diag.UnsupportedSyntax, "quern cannot read a key in brackets in this version: write it after a dot, as in meta.owner", `select meta.Owner from stdin`, nil},
		{board, "select «coalesce(facet, 1, meta)» from stdin", diag.TypeMismatch, "coalesce cannot mix STRUCT(workspace VARCHAR, tags VARCHAR[], frame STRUCT(w DOUBLE)) and INTEGER: an object mixes only with another object. to_json makes a JSON of any value, and a JSON mixes with another one", "select coalesce(to_json(facet), to_json(1), to_json(meta)) from stdin", nil},
		{board, "select facet.tags[«0»] from stdin", diag.ZeroIndex, "facet.tags[0] is no element: a list starts at [1], and [-1] is the last element", "select facet.tags[1] from stdin", nil},
		{board, "select meta[«-0»] from stdin", diag.ZeroIndex, "meta[0] is no element: a list starts at [1], and [-1] is the last element", "select meta[1] from stdin", nil},
		{board, "select lane[«0»] from stdin", diag.ZeroIndex, "lane[0] is no character: a text starts at [1], and [-1] is the last character", "select lane[1] from stdin", nil},
		{board, "select closed[«0»] from stdin", diag.ZeroIndex, "closed[0] is no element: a list starts at [1], and [-1] is the last element", "select closed[1] from stdin", nil},

		{board, "select id, n from stdin order by «3»", diag.ColumnNotFound, "ORDER BY 3 names no column: the result has 2, counted from 1", "", nil},
		{board, "select id from stdin order by «0»", diag.ColumnNotFound, "ORDER BY 0 names no column: the result has 1, counted from 1", "select id from stdin order by 1", nil},
		{board, "select id from stdin order by «-1»", diag.ColumnNotFound, "ORDER BY -1 names no column: the result has 1, counted from 1 and not from the end", "select id from stdin order by 1", nil},
		{board, "select id, n from stdin order by «-(2)»", diag.ColumnNotFound, "ORDER BY -2 names no column: the result has 2, counted from 1 and not from the end", "select id, n from stdin order by 1", nil},
		{board, "select id from stdin order by «-2»", diag.ColumnNotFound, "ORDER BY -2 names no column: the result has 1, counted from 1 and not from the end", "", nil},
		{board, "select id from stdin order by «'id'»", diag.SQLSyntax, "ORDER BY 'id' does nothing: it takes a name, or the number of a column of the result", "", nil},
		{board, "select id from stdin order by «1.0»", diag.SQLSyntax, "ORDER BY 1.0 does nothing: it takes a name, or the number of a column of the result", "", nil},
		{board, "select id from stdin order by «null»", diag.SQLSyntax, "ORDER BY null does nothing: it takes a name, or the number of a column of the result", "", nil},
		{board, "select id from stdin order by «99999999999999999999»", diag.SQLSyntax, "ORDER BY 99999999999999999999 does nothing: it takes a name, or the number of a column of the result", "", nil},
		{board, "select id from stdin limit «-1»", diag.SQLSyntax, "LIMIT cannot be negative: write 0 or more", "", nil},
		{board, "select id from stdin offset «'-1'»", diag.SQLSyntax, "OFFSET cannot be negative: write 0 or more", "", nil},
		{board, "select id from stdin limit «n»", diag.SQLSyntax, "LIMIT takes a number of rows and cannot read a column: write the number itself, as in limit 10", "", nil},
		{board, "select id from stdin limit «n = 1»", diag.UnsupportedSyntax, "quern cannot calculate a number for LIMIT in this version: write the number itself, as in limit 10", "", nil},
		{board, "select id from stdin limit «'x'»", diag.Conversion, "the string 'x' cannot be converted to BIGINT", "", nil},
		{board, "select id from stdin offset «99999999999999999999»", diag.Conversion, "the HUGEINT value 99999999999999999999 cannot be converted to BIGINT", "", nil},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			q, _, err := bindSQL(t, unmarked(c.sql), c.src)
			if err == nil {
				t.Fatalf("Bind = %s, want an error", dump(q))
			}
			checkError(t, err, c.sql, c.kind, c.message, c.hint, c.candidates)
		})
	}
}

// The columns that the query does not read are not loaded, and are still what a
// misspelled name is compared with.
func TestBind_CandidatesFromColumnsThatAreNotLoaded(t *testing.T) {
	src := stdin(field("id", value.BigIntType))
	src.Names = []string{"title", "id", "priority"}
	_, _, err := bindSQL(t, "select id, priorty from stdin", src)
	checkError(t, err, "select id, «priorty» from stdin", diag.ColumnNotFound, `stdin has no column "priorty". Its keys are: title, id, priority`, "", []string{"priority", "id"})
}

func TestPlaceNotFound(t *testing.T) {
	cases := []struct {
		sql        string
		depth      int
		keys       []string
		message    string
		candidates []string
	}{
		{"select id from stdin.«TAKS»", 0, []string{"total", "tasks"}, `stdin has no key "TAKS". Its keys are: total, tasks`, []string{"tasks"}},
		{"select id from Stdin.data.«itms».x", 1, []string{"items"}, `Stdin.data has no key "itms". Its only key is items`, []string{"items"}},
		{"select id from stdin.a.«b»", 1, nil, `stdin.a is no object in any row, so it has no key "b". If it is a list, one run opens it and the next run opens b: quern --json "select b from stdin.a" < input.json | quern "select id from stdin.b"`, nil},
		{"select id from stdin.«Tasks»", 0, []string{"tasks", "TASKS", "x"}, `"Tasks" could be any of the keys of stdin that differ from it only in case ("tasks", "TASKS"): use the spelling of one of them`, []string{"tasks", "TASKS"}},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			q, err := parse.Parse(unmarked(c.sql))
			if err != nil {
				t.Fatal(err)
			}
			checkError(t, PlaceNotFound(q, c.depth, c.keys), c.sql, diag.ColumnNotFound, c.message, "", c.candidates)
		})
	}
}

// later is a node of the syntax tree that this package does not know.
type later struct{ ast.Expr }

func TestReads(t *testing.T) {
	all := []string(nil)
	cases := []struct {
		sql  string
		want []string
	}{
		{"select id, lane from stdin", []string{"id", "lane"}},
		{"select stdin.id, facet.tags[n], (steps[1]).text from stdin", []string{"stdin", "id", "facet", "tags", "n", "steps"}},
		{"select id as x from stdin where a = b or not c is null order by x, d.e.f desc limit g", []string{"id", "x", "d", "e", "a", "b", "c", "g"}},
		{"select a in (b, 1), c in 'x', d = any(e), f like g escape h, i is true, -j::date, coalesce(k, l) from stdin offset m",
			[]string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m"}},
		{"select tasks.id, stdin.tasks.n.m, stdin.x from stdin.tasks", []string{"tasks", "id", "stdin", "tasks", "n", "stdin", "x"}},
		{"select items.id, stdin.data.items.n from stdin.data.items", []string{"items", "id", "stdin", "data", "n"}},
		{"select stdin.tasks.id from stdin", []string{"stdin", "tasks"}},
		{"select tasks.id from stdin.tasks t", []string{"tasks", "id"}},
		{"select id, Tasks.* from stdin.tasks", all},
		{"select stdin.tasks from stdin.tasks", all},
		{"select tasks.* from stdin.tasks t", []string{"tasks"}},
		{"select f like 'x' from stdin", []string{"f"}},
		{"select 1, 'a' from stdin", []string{}},
		{"select facet.* exclude (tags) from stdin", []string{"facet"}},
		{"select * exclude (big) from stdin", all},
		{"select id, STDIN.* from stdin", all},
		{"select id, t.* from stdin as t", all},
		{"select stdin.* from stdin as t", []string{"stdin"}},
		{"select stdin from stdin", all},
		{"select coalesce(id, T) from stdin as t", all},
		{"select id from stdin order by stdin", all},
		{"select a, count(b) from stdin group by a, c having max(d) > e order by min(f)", []string{"a", "b", "f", "a", "c", "d", "e"}},
		{"select list(a order by b desc) filter (where c > d) from stdin group by all", []string{"a", "b", "c", "d"}},
		{"select count(*) from stdin", []string{}},
		{"select distinct a, b from stdin order by all", []string{"a", "b"}},
		// A name after FOR is read as a column of that name would be, as the
		// parameter of a lambda is: in some parts of a query it is that column.
		{"select [x.k for x, i in l if y > i], list_filter(m, lambda z: z = w) from stdin", []string{"x", "k", "l", "y", "i", "m", "z", "w"}},
		{"select [x for x in l] from stdin", []string{"x", "l"}},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			q, err := parse.Parse(c.sql)
			if err != nil {
				t.Fatal(err)
			}
			got := Reads(q, "stdin")
			if !slices.Equal(got, c.want) || (got == nil) != (c.want == nil) {
				t.Errorf("Reads = %#v, want %#v", got, c.want)
			}
		})
	}

	t.Run("a node that is not known", func(t *testing.T) {
		q, err := parse.Parse("select not id from stdin")
		if err != nil {
			t.Fatal(err)
		}
		q.Select[0].Expr.(*ast.Unary).X = later{}
		if got := Reads(q, "stdin"); got != nil {
			t.Errorf("Reads = %#v, want nil: every column", got)
		}
	})
}

func TestUnread(t *testing.T) {
	cases := []struct {
		sql  string
		want []string
	}{
		{"select * exclude (big, stdin.Large) from stdin", []string{"big", "Large"}},
		{"select t.* exclude (big, t.large) from stdin as t", []string{"big", "large"}},
		{"select id, stdin.* exclude (big) from stdin where id > 1", []string{"big"}},
		{"select tasks.* exclude (big, tasks.large, stdin.tasks.id) from stdin.tasks", []string{"big", "large", "id"}},
		{"select * exclude (big, id) from stdin.tasks where stdin.tasks.big > 1", []string{"id"}},
		{"select * exclude (big, large), * exclude (large, id) from stdin", []string{"large"}},
		{"select * exclude (big), * from stdin", nil},
		{"select * exclude (big) from stdin where BIG is null", nil},
		{"select * exclude (big) from stdin order by stdin.big.n", nil},
		{"select * exclude (big), len(big) as n from stdin", nil},
		{"select * exclude (big), stdin from stdin", nil},
		{"select facet.* exclude (big) from stdin", nil},
		{"select * exclude (main.stdin.big) from stdin", nil},
		{"select * from stdin", nil},
		{"select id from stdin", nil},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			q, err := parse.Parse(c.sql)
			if err != nil {
				t.Fatal(err)
			}
			if got := Unread(q, "stdin"); !slices.Equal(got, c.want) {
				t.Errorf("Unread = %#v, want %#v", got, c.want)
			}
		})
	}
}

// A column that Unread names is not loaded, and EXCLUDE still finds it.
func TestBind_ExcludeOfAColumnThatIsNotLoaded(t *testing.T) {
	src := stdin(field("ID", value.BigIntType), field("n", value.BigIntType))
	src.Names = []string{"id", "ID", "n", "big"}
	q, _, err := bindSQL(t, "select * exclude (id, BIG) from stdin", src)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, col := range q.Root.Columns() {
		got = append(got, col.Name)
	}
	if want := []string{"ID", "n"}; !slices.Equal(got, want) {
		t.Errorf("columns = %q, want %q", got, want)
	}
	const wrong = "select * exclude (big, «bigg») from stdin"
	_, _, err = bindSQL(t, unmarked(wrong), src)
	checkError(t, err, wrong, diag.ColumnNotFound, "EXCLUDE names bigg, which is not in the *. Its columns are: id, ID, n, big", "", []string{"big", "id"})
}

// Every hint is a query that has no two columns of one name.
func TestDuplicateColumn(t *testing.T) {
	object := value.StructOf(field("value", value.BigIntType), field("a b", value.BigIntType))
	src := stdin(field("id", value.VarcharType), field("ID", value.VarcharType), field("n", value.BigIntType), field("before", object), field("after", object))
	cases := []struct {
		// sql has « and » around the column that the error is about.
		sql, name, hint string
	}{
		{"select before.value, «after.value» from stdin", "value", "select before.value as before_value, after.value as after_value from stdin"},
		{"select id,\n  «id» from stdin where n = 1", "id", "select id, id as id_2 from stdin where n = 1"},
		{"select id, «stdin.id» from stdin", "id", "select id, stdin.id as stdin_id from stdin"},
		{"select n as x, «id» as x, id as x_2 from stdin limit 1", "x", "select n as x_3, id as x, id as x_2 from stdin limit 1"},
		{"select lower(id), «lower(id)» from stdin", `"lower(id)"`, `select lower(id), lower(id) as "lower(id)_2" from stdin`},
		{"select id, «* exclude (ID)» from stdin", "id", "select id as id_2, * exclude (ID) from stdin"},
		{"select * exclude (before), «id» from stdin order by n", "id", "select * exclude (before), id as id_2 from stdin order by n"},
		{"select before.*, «after.* exclude (\"a b\")» from stdin", "value", "select before.*, after.\"value\" as after_value from stdin"},
		{"select before.* exclude (\"a b\"), «after.*» from stdin", "value", "select before.* exclude (\"a b\"), after.* exclude (\"value\"), after.\"value\" as after_value from stdin"},
		{"select * exclude (id, ID, before), «* exclude (id, after)» from stdin", "n", "select * exclude (id, ID, before), * exclude (id, after, n), n as n_2 from stdin"},
		// ORDER BY id means the alias, and 3 the third column.
		{"select n as id, «* exclude (ID)» from stdin order by id", "id", "select n as id, * exclude (ID, id), id as id_2 from stdin order by id"},
		{"select before.* exclude (\"a b\"), «after.*» from stdin order by 3", "value", "select before.* exclude (\"a b\"), after.\"value\" as after_value, after.\"a b\" from stdin order by 3"},
		{"select n as x, «id» as x from stdin where x = 'a'", "x", "select n as x_2, id as x from stdin where x = 'a'"},
		// id_2 is a name of the query already, so it is not the new one.
		{"select id, «id», n > 1 as id_2 from stdin order by id_2", "id", "select id, id as id_3, n > 1 as id_2 from stdin order by id_2"},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			sql := unmarked(c.sql)
			duplicate := func(sql string) error {
				q, err := parse.Parse(sql)
				if err != nil {
					t.Fatalf("%s: %v", sql, err)
				}
				bound, _, err := Bind(q, folding(src), fn.Builtins())
				if err != nil {
					t.Fatalf("%s: %v", sql, err)
				}
				return DuplicateColumn(q, bound)
			}
			checkError(t, duplicate(sql), c.sql, diag.DuplicateColumn,
				"--json cannot write two columns named "+c.name+": a JSON object keeps one value for each name, and most readers keep only the last", c.hint, nil)
			if err := duplicate(c.hint); err != nil {
				t.Errorf("the hint has the error too: %v", err)
			}
		})
	}
	q, err := parse.Parse("select id, ID, before.value from stdin order by id limit 1")
	if err != nil {
		t.Fatal(err)
	}
	bound, _, err := Bind(q, folding(src), fn.Builtins())
	if err != nil {
		t.Fatal(err)
	}
	if err := DuplicateColumn(q, bound); err != nil {
		t.Errorf("error = %v for names that differ in case, want none", err)
	}
}
