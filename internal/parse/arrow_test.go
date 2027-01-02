package parse

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
)

// The trees are those of DuckDB 2.0.1, which names the column of each
// expression by them: ((meta -> 'a') ->> 'b') (measured on 2027-01-01).
func TestParse_Arrows(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		want string
	}{
		{"the two arrows", "select meta -> 'owner', meta->>'owner' from stdin", "select (-> meta 'owner'), (->> meta 'owner') | from stdin"},
		{"a chain reads from the left", "select meta->'a'->'b'->>'c', meta->>'a'->'b' from stdin", "select (->> (-> (-> meta 'a') 'b') 'c'), (-> (->> meta 'a') 'b') | from stdin"},
		{"the place of an element, a path and a column as the key", "select tags->0, tags->>-1, meta->'$.a[0]', meta->k, meta->>stdin.k from stdin", "select (-> tags 0), (->> tags (neg 1)), (-> meta '$.a[0]'), (-> meta k), (->> meta stdin.k) | from stdin"},
		{"->> binds tighter than a comparison, IN, LIKE and a test", "select id from stdin where meta->>'a' = 'x' and meta->>'b' in ('y') and meta->>'c' like 'z%' and meta->>'d' is null and not meta->>'e' is distinct from 'f'",
			"select id | from stdin | where (and (and (and (and (= (->> meta 'a') 'x') (in (->> meta 'b') 'y')) (like (->> meta 'c') 'z%')) (null? (->> meta 'd'))) (not (distinct (->> meta 'e') 'f')))"},
		{"a chain that ends with ->> before a comparison", "select id from stdin where meta->'a'->>'b' = 'x' or 'y' = meta->'a'->>'c'", "select id | from stdin | where (or (= (->> (-> meta 'a') 'b') 'x') (= 'y' (->> (-> meta 'a') 'c')))"},
		{"the arrows bind looser than a cast, a field and an element", "select meta->'a'::varchar, meta.o->'a', tags[1]->>'b', (meta->'a')::varchar from stdin", "select (-> meta (cast varchar 'a')), (-> meta.o 'a'), (->> (index tags 1) 'b'), (cast varchar (-> meta 'a')) | from stdin"},
		{"before = ANY", "select id from stdin where meta->>'a' = any(tags)", "select id | from stdin | where (=any (->> meta 'a') tags)"},
		{"-> in parentheses before a test and a comparison", "select id from stdin where (meta->'a') is not null and (meta->'b') = 'x'", "select id | from stdin | where (and (not-null? (-> meta 'a')) (= (-> meta 'b') 'x'))"},
		{"-> at the end of an item, of an argument and of a clause", "select meta->'a' as a, to_json(meta)->'b' b, len(meta->'$.c[*]'), [x->'d' for x in tags if (x->'e') is null] from stdin order by meta->'f' desc nulls last limit 1",
			"select (-> meta 'a') as a, (-> (call to_json meta) 'b') as b, (call len (-> meta '$.c[*]')), (each x in tags if (null? (-> x 'e')): (-> x 'd')) | from stdin | order (-> meta 'f') desc nulls last | limit 1"},
		{"an arrow in a lambda", "select list_transform(tags, lambda x: x->>'a') from stdin", "select (call list_transform tags (lambda x: (->> x 'a'))) | from stdin"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q, err := Parse(c.sql)
			if err != nil {
				t.Fatalf("Parse(%q): %v", c.sql, err)
			}
			if got := dump(q); got != c.want {
				t.Errorf("Parse(%q)\n got %s\nwant %s", c.sql, got, c.want)
			}
		})
	}
}

// DuckDB 2.0.1 runs none of these queries: the last -> of a chain takes what
// follows its key into the key, which is then a BOOLEAN, and it has no lambda
// with an arrow (measured on 2027-01-01).
func TestParse_ArrowErrors(t *testing.T) {
	after := func(word string) string {
		return "-> takes all that follows as its right side, so DuckDB reads the " + word + " after it as a part of the key: write ->> to read a text, which takes the key alone, or put the -> and its key in parentheses"
	}
	checkErrors(t, diag.SQLSyntax, []errorCase{
		{"select id from stdin where meta«->»'a' = 'x'", after("="), "select id from stdin where meta->>'a' = 'x'"},
		{"select id from stdin where meta «->» key = 'x'", after("="), "select id from stdin where meta ->> key = 'x'"},
		{"select id from stdin where meta->'a'«->»'b' <> 'x' and done", after("<>"), "select id from stdin where meta->'a'->>'b' <> 'x' and done"},
		{"select id from stdin where meta->>'a'«->»'b' >= 1", after(">="), "select id from stdin where meta->>'a'->>'b' >= 1"},
		{"select id from stdin where meta«->»'a' in ('x')", after("in"), "select id from stdin where meta->>'a' in ('x')"},
		{"select id from stdin where meta«->»'a' not in ('x')", after("not"), "select id from stdin where meta->>'a' not in ('x')"},
		{"select id from stdin where meta«->»'a' LIKE 'x%'", after("LIKE"), "select id from stdin where meta->>'a' LIKE 'x%'"},
		{"select id from stdin where meta«->»'a' is distinct from 'x'", after("is"), "select id from stdin where meta->>'a' is distinct from 'x'"},
		{"select id from stdin where meta«->»'a' and done", after("and"), "select id from stdin where meta->>'a' and done"},
		{"select meta«->»'a' or done from stdin", after("or"), "select meta->>'a' or done from stdin"},
		{"select id from stdin where meta«->»'a' is null", after("is"), "select id from stdin where (meta->'a') is null"},
		{"select id from stdin where meta->'a'«->»'b' IS NOT NULL or done", after("IS"), "select id from stdin where (meta->'a'->'b') IS NOT NULL or done"},
		{"select id from stdin where done and meta.o«->»'a' notnull", after("notnull"), "select id from stdin where done and (meta.o->'a') notnull"},
		{"select list_sort(repos, x «->» x = 'x') from stdin", "-> reads a value in a JSON, as in meta -> 'owner', and a lambda starts with LAMBDA", ""},
		{"select x «->» x.a from stdin", "-> reads a value in a JSON, as in meta -> 'owner', and a lambda starts with LAMBDA", ""},
		{"select «->» 'a' from stdin", "expected a column or a value after `select`, found `->`", ""},
		{"select id from stdin where «->>» 'a' = 'x'", "expected a column or a value after `stdin where`, found `->>`", ""},
		{"select id from stdin where 'x' = any(tags) «->» 'a'", "-> reads a value in the JSON in front of it, as in meta -> 'owner', and no value that it can read stands in front of this one", ""},
		{"select id from stdin where 'x' = any(tags) «->>» 'a' = 'b'", "->> reads a value in the JSON in front of it, as in meta ->> 'owner', and no value that it can read stands in front of this one", ""},
	}, strings.HasPrefix)
}
