package parse

import (
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
)

func TestParse_Columns(t *testing.T) {
	type col struct {
		name   string
		quoted bool
		span   diag.Span
	}
	cases := []struct {
		name      string
		sql       string
		want      []col
		wantTable string
		wantSpan  diag.Span
	}{
		{
			name:      "two columns",
			sql:       "select id, lane from stdin",
			want:      []col{{name: "id", span: diag.Span{Offset: 7, Length: 2}}, {name: "lane", span: diag.Span{Offset: 11, Length: 4}}},
			wantTable: "stdin",
			wantSpan:  diag.Span{Offset: 0, Length: 26},
		},
		{
			name:      "keywords in any case, a semicolon and space around",
			sql:       "  SeLeCt id\n\tFROM stdin ;  ",
			want:      []col{{name: "id", span: diag.Span{Offset: 9, Length: 2}}},
			wantTable: "stdin",
			wantSpan:  diag.Span{Offset: 2, Length: 21},
		},
		{
			name: "quoted names keep spaces, quotes and keywords",
			sql:  `select "my col", "a""b", "from" from stdin`,
			want: []col{
				{name: "my col", quoted: true, span: diag.Span{Offset: 7, Length: 8}},
				{name: `a"b`, quoted: true, span: diag.Span{Offset: 17, Length: 6}},
				{name: "from", quoted: true, span: diag.Span{Offset: 25, Length: 6}},
			},
			wantTable: "stdin",
			wantSpan:  diag.Span{Offset: 0, Length: 42},
		},
		{
			name:      "a span counts bytes, not characters",
			sql:       "select 件名, id from stdin",
			want:      []col{{name: "件名", span: diag.Span{Offset: 7, Length: 6}}, {name: "id", span: diag.Span{Offset: 15, Length: 2}}},
			wantTable: "stdin",
			wantSpan:  diag.Span{Offset: 0, Length: 28},
		},
		{
			name:      "the case of a name is kept",
			sql:       "select ID from STDIN",
			want:      []col{{name: "ID", span: diag.Span{Offset: 7, Length: 2}}},
			wantTable: "STDIN",
			wantSpan:  diag.Span{Offset: 0, Length: 20},
		},
		{
			name:      "a keyword that is not reserved is a name",
			sql:       "select type, position from stdin",
			want:      []col{{name: "type", span: diag.Span{Offset: 7, Length: 4}}, {name: "position", span: diag.Span{Offset: 13, Length: 8}}},
			wantTable: "stdin",
			wantSpan:  diag.Span{Offset: 0, Length: 32},
		},
		{
			// Which tables exist is the binder's question.
			name:      "any table name parses",
			sql:       "select id from tasks",
			want:      []col{{name: "id", span: diag.Span{Offset: 7, Length: 2}}},
			wantTable: "tasks",
			wantSpan:  diag.Span{Offset: 0, Length: 20},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q, err := Parse(c.sql)
			if err != nil {
				t.Fatalf("Parse(%q): %v", c.sql, err)
			}
			if q.Text != c.sql {
				t.Errorf("Text = %q, want the SQL as given", q.Text)
			}
			if q.Span != c.wantSpan {
				t.Errorf("Span = %+v, want %+v", q.Span, c.wantSpan)
			}
			if q.From == nil || q.From.Name.Name != c.wantTable {
				t.Fatalf("From = %+v, want table %q", q.From, c.wantTable)
			}
			if len(q.Select) != len(c.want) {
				t.Fatalf("select list has %d items, want %d", len(q.Select), len(c.want))
			}
			for i, w := range c.want {
				ref, ok := q.Select[i].Expr.(*ast.ColumnRef)
				if !ok || len(ref.Path) != 1 {
					t.Fatalf("item %d = %#v, want a one-part column", i, q.Select[i].Expr)
				}
				got := ref.Path[0]
				if got.Name != w.name || got.Quoted != w.quoted || got.Span != w.span || ref.Pos() != w.span {
					t.Errorf("item %d = %+v (node span %+v), want %+v", i, got, ref.Pos(), w)
				}
			}
		})
	}
}

func TestParse_Star(t *testing.T) {
	q, err := Parse("select * from stdin")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(q.Select) != 1 {
		t.Fatalf("select list has %d items, want 1", len(q.Select))
	}
	star, ok := q.Select[0].Expr.(*ast.Star)
	if !ok {
		t.Fatalf("item = %#v, want a Star", q.Select[0].Expr)
	}
	if star.Table != nil || star.Span != (diag.Span{Offset: 7, Length: 1}) {
		t.Errorf("star = %+v, want an unqualified star at {7 1}", star)
	}
}

func TestParse_Errors(t *testing.T) {
	cases := []struct {
		name     string
		sql      string
		wantKind diag.Kind
		wantSpan diag.Span
		wantMsg  string
	}{
		{name: "empty", sql: "", wantKind: diag.SQLSyntax, wantSpan: diag.Span{}, wantMsg: "the query is empty"},
		{name: "only space", sql: "  \n", wantKind: diag.SQLSyntax, wantSpan: diag.Span{Length: 3}, wantMsg: "the query is empty"},
		{name: "only a semicolon", sql: ";", wantKind: diag.SQLSyntax, wantSpan: diag.Span{Length: 1}, wantMsg: "the query is empty"},
		{name: "unclosed quoted name", sql: `select "id from stdin`, wantKind: diag.SQLSyntax, wantSpan: diag.Span{Offset: 7, Length: 14}, wantMsg: "no closing"},

		{name: "where", sql: "select id from stdin where lane = 'ready'", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 21, Length: 5}, wantMsg: "WHERE is not supported yet"},
		{name: "order by", sql: "select id from stdin order by id", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 21, Length: 5}, wantMsg: "ORDER is not supported yet"},
		{name: "limit", sql: "select id from stdin limit 5", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 21, Length: 5}, wantMsg: "LIMIT is not supported yet"},
		{name: "group by", sql: "select lane from stdin group by lane", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 23, Length: 5}, wantMsg: "GROUP is not supported yet"},
		{name: "join", sql: "select id from stdin join other on true", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 21, Length: 4}, wantMsg: "JOIN is not supported yet"},
		{name: "column alias", sql: "select id as x from stdin", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 10, Length: 2}, wantMsg: "AS is not supported yet"},
		{name: "table alias", sql: "select id from stdin t", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 21, Length: 1}, wantMsg: "T is not supported yet"},
		{name: "function call", sql: "select count(*) from stdin", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 12, Length: 1}, wantMsg: `"(" is not supported yet`},
		{name: "qualified column", sql: "select stdin.id from stdin", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 12, Length: 1}, wantMsg: `"." is not supported yet`},
		{name: "number", sql: "select 1 from stdin", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 7, Length: 1}, wantMsg: `"1" is not supported yet`},
		{name: "star with more columns", sql: "select *, id from stdin", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 8, Length: 1}, wantMsg: `"," is not supported yet`},
		{name: "file as table", sql: "select id from 'a.json'", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 15, Length: 1}, wantMsg: `"'" is not supported yet`},
		{name: "with", sql: "with t as (select 1) select * from t", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 0, Length: 4}, wantMsg: "WITH is not supported yet"},
		{name: "insert", sql: "insert into t values (1)", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 0, Length: 6}, wantMsg: "INSERT is not supported yet"},
		{name: "second statement", sql: "select * from stdin; select * from stdin", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 21, Length: 6}, wantMsg: "SELECT is not supported yet"},
		{name: "no column", sql: "select from stdin", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 7, Length: 4}, wantMsg: "FROM is not supported yet"},
		{name: "a constant is not a column", sql: "select null from stdin", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 7, Length: 4}, wantMsg: "NULL is not supported yet"},
		{name: "a keyword of functions is not a column", sql: "select at from stdin", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 7, Length: 2}, wantMsg: "AT is not supported yet"},
		{name: "no from", sql: "select id", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 9}, wantMsg: "the query ends early"},
		{name: "no table", sql: "select id from", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 14}, wantMsg: "the query ends early"},
		{name: "a byte that is not UTF-8", sql: "select \xff from stdin", wantKind: diag.UnsupportedSyntax, wantSpan: diag.Span{Offset: 7, Length: 1}, wantMsg: "is not supported yet"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q, err := Parse(c.sql)
			if err == nil {
				t.Fatalf("Parse(%q) = %+v, want an error", c.sql, q)
			}
			de, ok := errors.AsType[*diag.Error](err)
			if !ok {
				t.Fatalf("error %v is %T, want *diag.Error", err, err)
			}
			if de.Kind != c.wantKind {
				t.Errorf("Kind = %q, want %q", de.Kind, c.wantKind)
			}
			if de.Span == nil || *de.Span != c.wantSpan {
				t.Errorf("Span = %+v, want %+v", de.Span, c.wantSpan)
			}
			if !strings.Contains(de.Message, c.wantMsg) {
				t.Errorf("Message = %q, want it to contain %q", de.Message, c.wantMsg)
			}
		})
	}
}
