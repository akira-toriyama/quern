package bind

import (
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// spanOf is the span of the first occurrence of word in sql.
func spanOf(t *testing.T, sql, word string) diag.Span {
	t.Helper()
	at := strings.Index(sql, word)
	if at < 0 {
		t.Fatalf("%q is not in %q", word, sql)
	}
	return diag.Span{Offset: at, Length: len(word)}
}

func name(t *testing.T, sql, word string) ast.Ident {
	t.Helper()
	return ast.Ident{Span: spanOf(t, sql, word), Name: word}
}

// selectFrom builds the tree of `select <columns> from <table>`, which sql
// must spell out, so that every span points into sql.
func selectFrom(t *testing.T, sql, table string, columns ...string) *ast.Query {
	t.Helper()
	q := &ast.Query{Text: sql, Span: diag.Span{Length: len(sql)}}
	for _, c := range columns {
		id := name(t, sql, c)
		q.Select = append(q.Select, ast.SelectItem{Span: id.Span, Expr: &ast.ColumnRef{Span: id.Span, Path: []ast.Ident{id}}})
	}
	from := spanOf(t, sql, "from "+table)
	tableSpan := diag.Span{Offset: from.Offset + len("from "), Length: len(table)}
	q.From = &ast.TableRef{Span: tableSpan, Name: ast.Ident{Span: tableSpan, Name: table}}
	return q
}

// selectFromPlace is the tree of `select id from <table>.<place>…`.
func selectFromPlace(t *testing.T, sql, table string, place ...string) *ast.Query {
	t.Helper()
	q := selectFrom(t, sql, table, "id")
	for _, part := range place {
		q.From.Place = append(q.From.Place, name(t, sql, part))
	}
	return q
}

func stdin(open bool, cols ...value.Field) Source {
	return Source{Name: "stdin", Columns: cols, Open: open}
}

var board = []value.Field{
	{Name: "id", Type: value.VarcharType},
	{Name: "lane", Type: value.VarcharType},
	{Name: "priority", Type: value.BigIntType},
}

// items prints the projection at the root of a plan as "name=index:TYPE".
func items(t *testing.T, q *plan.Query) string {
	t.Helper()
	project, ok := q.Root.(*plan.Project)
	if !ok {
		t.Fatalf("root is %T, want *plan.Project", q.Root)
	}
	if _, ok := project.Input.(*plan.Scan); !ok {
		t.Fatalf("the projection reads %T, want *plan.Scan", project.Input)
	}
	var parts []string
	for _, it := range project.Items {
		col, ok := it.Expr.(*plan.Column)
		if !ok {
			t.Fatalf("item %q is %T, want *plan.Column", it.Name, it.Expr)
		}
		parts = append(parts, it.Name+"="+string(rune('0'+col.Index))+":"+col.Type().String())
	}
	return strings.Join(parts, " ")
}

func TestBind_Columns(t *testing.T) {
	cases := []struct {
		name    string
		sql     string
		table   string
		columns []string
		src     Source
		want    string
	}{
		{
			name: "columns in the order the query lists them",
			sql:  "select priority, id from stdin", table: "stdin", columns: []string{"priority", "id"},
			src:  stdin(false, board...),
			want: "priority=2:BIGINT id=0:VARCHAR",
		},
		{
			name: "a name matches without regard to case and comes out as the input spells it",
			sql:  "select LANE from STDIN", table: "STDIN", columns: []string{"LANE"},
			src:  stdin(false, board...),
			want: "lane=1:VARCHAR",
		},
		{
			name: "the spelling as written wins over another case",
			sql:  "select X from stdin", table: "stdin", columns: []string{"X"},
			src:  stdin(false, value.Field{Name: "x", Type: value.BigIntType}, value.Field{Name: "X", Type: value.VarcharType}),
			want: "X=1:VARCHAR",
		},
		{
			name: "the same column twice",
			sql:  "select id, id from stdin", table: "stdin", columns: []string{"id", "id"},
			src:  stdin(false, board...),
			want: "id=0:VARCHAR id=0:VARCHAR",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q, warnings, err := Bind(selectFrom(t, c.sql, c.table, c.columns...), c.src, fn.Builtins())
			if err != nil {
				t.Fatalf("Bind: %v", err)
			}
			if len(warnings) != 0 {
				t.Errorf("warnings = %+v, want none", warnings)
			}
			if q.SQL != c.sql {
				t.Errorf("SQL = %q, want %q", q.SQL, c.sql)
			}
			if got := items(t, q); got != c.want {
				t.Errorf("items = %s, want %s", got, c.want)
			}
		})
	}
}

func TestBind_StarIsEveryColumnInInputOrder(t *testing.T) {
	sql := "select * from stdin"
	q := selectFrom(t, sql, "stdin")
	star := spanOf(t, sql, "*")
	q.Select = []ast.SelectItem{{Span: star, Expr: &ast.Star{Span: star}}}

	bound, _, err := Bind(q, stdin(false, board...), fn.Builtins())
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	if got, want := items(t, bound), "id=0:VARCHAR lane=1:VARCHAR priority=2:BIGINT"; got != want {
		t.Errorf("items = %s, want %s", got, want)
	}
}

// A later error points at the entry of the select list, which is more than the
// expression when there are parentheses.
func TestBind_ItemsKeepTheSpanOfTheirEntry(t *testing.T) {
	sql := "select (id), * from stdin"
	q := selectFrom(t, sql, "stdin", "id")
	entry, star := spanOf(t, sql, "(id)"), spanOf(t, sql, "*")
	q.Select[0].Span = entry
	q.Select = append(q.Select, ast.SelectItem{Span: star, Expr: &ast.Star{Span: star}})

	bound, _, err := Bind(q, stdin(false, board...), fn.Builtins())
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	for i, it := range bound.Root.(*plan.Project).Items {
		want := star
		if i == 0 {
			want = entry
		}
		if it.Span != want {
			t.Errorf("item %d has the span %+v, want %+v", i, it.Span, want)
		}
	}
}

// An input without rows says nothing about its columns: the names bind, and
// the caller is told that nothing checked them.
func TestBind_OpenSourceTakesNamesOnTrust(t *testing.T) {
	sql := "select id, lane from stdin"
	src := stdin(true)
	q, warnings, err := Bind(selectFrom(t, sql, "stdin", "id", "lane"), src, fn.Builtins())
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	if got, want := items(t, q), `id=0:"NULL" lane=1:"NULL"`; got != want {
		t.Errorf("items = %s, want %s", got, want)
	}
	if len(warnings) != 1 || warnings[0].Kind != diag.ColumnsUnchecked {
		t.Fatalf("warnings = %+v, want one %s", warnings, diag.ColumnsUnchecked)
	}
	if len(src.Columns) != 0 {
		t.Errorf("Bind changed the caller's columns: %+v", src.Columns)
	}
}

func TestBind_Errors(t *testing.T) {
	const base = "select id from stdin"
	lit := func(sql, text string) *ast.Literal {
		return &ast.Literal{Span: spanOf(t, sql, text), Kind: ast.LiteralNumber, Text: text}
	}
	cases := []struct {
		name     string
		sql      string
		query    func(sql string) *ast.Query
		wantKind diag.Kind
		wantAt   string // the text the error's span must cover
		wantMsg  string
		wantHint string
		wantCand []string
	}{
		{
			name:     "a column the input does not have",
			sql:      "select id, priorty from stdin",
			query:    func(sql string) *ast.Query { return selectFrom(t, sql, "stdin", "id", "priorty") },
			wantKind: diag.ColumnNotFound, wantAt: "priorty", wantMsg: `column "priorty" not found in stdin`,
		},
		{
			name:     "a table that is not the input",
			sql:      "select id from tasks",
			query:    func(sql string) *ast.Query { return selectFrom(t, sql, "tasks", "id") },
			wantKind: diag.TableNotFound, wantAt: "tasks", wantMsg: `table "tasks" not found`,
			wantHint: "select id from stdin", wantCand: []string{"stdin"},
		},
		{
			name:     "a place in a table that is not the input",
			sql:      "select id from tasks.items",
			query:    func(sql string) *ast.Query { return selectFromPlace(t, sql, "tasks", "items") },
			wantKind: diag.TableNotFound, wantAt: "tasks", wantMsg: `table "tasks" not found`,
			wantHint: "select id from stdin.items", wantCand: []string{"stdin"},
		},
		{
			name:     "a place in the input",
			sql:      "select id from STDIN.data.items",
			query:    func(sql string) *ast.Query { return selectFromPlace(t, sql, "STDIN", "data", "items") },
			wantKind: diag.UnsupportedSyntax, wantAt: "STDIN.data.items", wantMsg: "a place in the input (STDIN.data.items) is not supported yet",
		},
		{
			name:     "the input with the schema of DuckDB",
			sql:      "select id from memory.main.stdin",
			query:    func(sql string) *ast.Query { return selectFromPlace(t, sql, "memory", "main", "stdin") },
			wantKind: diag.UnsupportedSyntax, wantAt: "memory.main.stdin", wantMsg: "a schema in front of the table is not supported yet",
			wantHint: "select id from stdin",
		},
		{
			name: "star without a column",
			sql:  "select * exclude id from stdin",
			query: func(sql string) *ast.Query {
				q := selectFrom(t, sql, "stdin", "id")
				span := spanOf(t, sql, "* exclude id")
				q.Select = []ast.SelectItem{{Span: span, Expr: &ast.Star{Span: span, Exclude: []*ast.ColumnRef{q.Select[0].Expr.(*ast.ColumnRef)}}}}
				return q
			},
			wantKind: diag.UnsupportedSyntax, wantAt: "* exclude id", wantMsg: "* EXCLUDE is not supported yet",
		},
		{
			name: "no FROM",
			sql:  "select id",
			query: func(sql string) *ast.Query {
				q := selectFrom(t, sql+" from stdin", "stdin", "id")
				q.Text, q.Span, q.From = sql, diag.Span{Length: len(sql)}, nil
				return q
			},
			wantKind: diag.UnsupportedSyntax, wantAt: "select id", wantMsg: "the query has no FROM: the input is the table stdin",
			wantHint: "select id from stdin",
		},
		{
			name: "no FROM before a WHERE",
			sql:  "select id where 1;",
			query: func(sql string) *ast.Query {
				id := name(t, sql, "id")
				return &ast.Query{
					Text:   sql,
					Span:   spanOf(t, sql, "select id where 1"),
					Select: []ast.SelectItem{{Span: id.Span, Expr: &ast.ColumnRef{Span: id.Span, Path: []ast.Ident{id}}}},
					Where:  lit(sql, "1"),
				}
			},
			wantKind: diag.UnsupportedSyntax, wantAt: "select id where 1", wantMsg: "the query has no FROM: the input is the table stdin",
			wantHint: "select id from stdin where 1;",
		},
		{
			name: "table alias",
			sql:  base + " t",
			query: func(sql string) *ast.Query {
				q := selectFrom(t, sql, "stdin", "id")
				alias := ast.Ident{Span: diag.Span{Offset: len(sql) - 1, Length: 1}, Name: "t"}
				q.From.Alias = &alias
				return q
			},
			wantKind: diag.UnsupportedSyntax, wantAt: "t", wantMsg: "a table alias is not supported yet",
		},
		{
			name: "where",
			sql:  base + " where 1",
			query: func(sql string) *ast.Query {
				q := selectFrom(t, sql, "stdin", "id")
				q.Where = lit(sql, "1")
				return q
			},
			wantKind: diag.UnsupportedSyntax, wantAt: "1", wantMsg: "WHERE is not supported yet",
		},
		{
			name: "order by",
			sql:  base + " order by 1",
			query: func(sql string) *ast.Query {
				q := selectFrom(t, sql, "stdin", "id")
				q.OrderBy = []ast.OrderItem{{Span: spanOf(t, sql, "1"), Expr: lit(sql, "1")}}
				return q
			},
			wantKind: diag.UnsupportedSyntax, wantAt: "1", wantMsg: "ORDER BY is not supported yet",
		},
		{
			name: "limit",
			sql:  base + " limit 5",
			query: func(sql string) *ast.Query {
				q := selectFrom(t, sql, "stdin", "id")
				q.Limit = lit(sql, "5")
				return q
			},
			wantKind: diag.UnsupportedSyntax, wantAt: "5", wantMsg: "LIMIT is not supported yet",
		},
		{
			name: "offset",
			sql:  base + " offset 5",
			query: func(sql string) *ast.Query {
				q := selectFrom(t, sql, "stdin", "id")
				q.Offset = lit(sql, "5")
				return q
			},
			wantKind: diag.UnsupportedSyntax, wantAt: "5", wantMsg: "OFFSET is not supported yet",
		},
		{
			name: "column alias",
			sql:  "select id as key from stdin",
			query: func(sql string) *ast.Query {
				q := selectFrom(t, sql, "stdin", "id")
				alias := name(t, sql, "key")
				q.Select[0].Alias = &alias
				return q
			},
			wantKind: diag.UnsupportedSyntax, wantAt: "key", wantMsg: "a column alias is not supported yet",
		},
		{
			name: "star with a table name",
			sql:  "select stdin.* from stdin",
			query: func(sql string) *ast.Query {
				q := selectFrom(t, sql, "stdin")
				table := name(t, sql, "stdin")
				span := spanOf(t, sql, "stdin.*")
				q.Select = []ast.SelectItem{{Span: span, Expr: &ast.Star{Span: span, Table: &table}}}
				return q
			},
			wantKind: diag.UnsupportedSyntax, wantAt: "stdin.*", wantMsg: "a * with a table name is not supported yet",
		},
		{
			name: "a name with a dot",
			sql:  "select stdin.id from stdin",
			query: func(sql string) *ast.Query {
				q := selectFrom(t, sql, "stdin")
				span := spanOf(t, sql, "stdin.id")
				ref := &ast.ColumnRef{Span: span, Path: []ast.Ident{name(t, sql, "stdin"), name(t, sql, "id")}}
				q.Select = []ast.SelectItem{{Span: span, Expr: ref}}
				return q
			},
			wantKind: diag.UnsupportedSyntax, wantAt: "stdin.id", wantMsg: "a name with a dot is not supported yet",
		},
		{
			name: "an expression in the select list",
			sql:  "select 42 from stdin",
			query: func(sql string) *ast.Query {
				q := selectFrom(t, sql, "stdin")
				q.Select = []ast.SelectItem{{Span: spanOf(t, sql, "42"), Expr: lit(sql, "42")}}
				return q
			},
			wantKind: diag.UnsupportedSyntax, wantAt: "42", wantMsg: "an expression other than a column name is not supported yet",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q, _, err := Bind(c.query(c.sql), stdin(false, board...), fn.Builtins())
			if err == nil {
				t.Fatalf("Bind = %+v, want an error", q)
			}
			de, ok := errors.AsType[*diag.Error](err)
			if !ok {
				t.Fatalf("error %v is %T, want *diag.Error", err, err)
			}
			if de.Kind != c.wantKind {
				t.Errorf("Kind = %q, want %q", de.Kind, c.wantKind)
			}
			if de.Message != c.wantMsg && !strings.HasPrefix(de.Message, c.wantMsg) {
				t.Errorf("Message = %q, want it to start with %q", de.Message, c.wantMsg)
			}
			if de.Span == nil {
				t.Fatalf("the error has no span")
			}
			if got := c.sql[de.Span.Offset:de.Span.End()]; got != c.wantAt {
				t.Errorf("the span covers %q, want %q", got, c.wantAt)
			}
			if de.Hint != c.wantHint {
				t.Errorf("Hint = %q, want %q", de.Hint, c.wantHint)
			}
			if strings.Join(de.Candidates, ",") != strings.Join(c.wantCand, ",") {
				t.Errorf("Candidates = %q, want %q", de.Candidates, c.wantCand)
			}
		})
	}
}
