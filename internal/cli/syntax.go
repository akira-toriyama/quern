package cli

import (
	"fmt"
	"strings"

	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/parse"
)

// This file is the part of the help that grows with the SQL: which SQL runs,
// the functions, and the forms that are easy to get wrong. Everything outside
// "Not yet" has to run in this build.

const sqlHelp = `SQL:
  This build runs a part of the SQL of DuckDB 2.0.1:

  select      columns, any value or condition below, *, t.*, * exclude (a, b); as gives a name;
              select distinct leaves out the rows that repeat. The name of the table is the row as
              one object: select t from stdin as t where t.n > 1
  from        stdin, stdin as t, or a place in the input: stdin.tasks, stdin.data.items; or the
              result of another query: from (select …) as t, also with names for its columns,
              as t(a, b)
  with        with ready as (select … from stdin where …) select … from ready: a query under a
              name, for the queries after it to read as a table
  unnest      a row for each element of a list: from stdin, unnest(tags) as t(tag), or in the select
              list, select id, unnest(tags). A row whose list is empty or NULL is left out, a warning
              counts it, and from stdin left join unnest(tags) as t(tag) on true keeps it, with a
              NULL. select unnest(tags) as tag, count(*) from stdin group by tag counts each element
  json_each   a row for each key of an object, with the columns key, value and type: from stdin,
              json_each(deps), or json_each(stdin) for the keys of the row itself. value has a type
              as a column has one, so it sorts and adds as a number, and value.owner reads inside
              it. type names what it is, as json_type does. A key that the row does not have gives
              no row. A row whose object is empty or NULL is left out, as by unnest, with the same
              warning, and from stdin left join json_each(deps) on true keeps it. A list gives a row
              for each element, with its place from 0 as the key
  where       a condition
  exists      exists (select 1 from unnest(tags) as t where t = 'web'): a query over the lists of the
              row around it, which reads its columns too. In the place of a value, it gives one value,
              or NULL without a row: (select s.text from unnest(steps) as s where s.done); a second
              row is the error too-many-rows
  lambda      list_filter(labels, lambda x: x.name = 'bug') keeps the elements of a list that the
              condition is true for, and list_transform(labels, lambda x: x.name) takes a value from
              each. lambda x, i: also names the place of the element, from 1. The lambda reads the
              columns of the row too. Give x a name that no column or table has, or x.name stops
  for … in    [x.name for x in labels if x.n > 1] is a list of a value from each element that the
              condition is true for, and from every element without the if. for x, i in also names
              the place of the element, from 1. x is the x of a lambda, with the same rule for x.name
  group by    any value, an alias, 2 for the second column, or all; having is a condition on the groups
  order by    any value, an alias, 2 for the second column, or all for every column; asc, desc;
              nulls first, nulls last
  limit       a number; offset 10 skips the first 10 rows

  Values      'text', 10, 1.5, true, null, date '2026-12-16', timestamp '2026-12-16 10:00:00'
  Nested      meta.owner, meta."a key", tags[1], tags[-1], items[1].name; a part of a list or of a
              text: tags[2:3], tags[2:], tags[:-2], title[1:5], counted from 1 with both ends in it
  JSON        meta->'owner' reads a key as a JSON, and meta->>'owner' as a text; tags->>0 is the first
              element and tags->>-1 the last; meta->>'$.a[0].b' follows a path. A JSON is printed,
              tested with is null, read again with ->, ->> and the json functions, opened with
              json_each, and made a text with ::varchar. Compare, sort and convert the text that ->>
              reads: meta->>'owner' = 'kim', (meta->>'n')::int. After the key of the last ->, a
              comparison needs parentheses: (meta->'owner') is null
  Compare     = <> < <= > >=, is distinct from, is not distinct from
  Test        in (1, 2), like, ilike, is null, is true, is false, each also with not;
              'web' = any(tags), 'web' in tags; and, or, not
  Convert     cast(x as double), x::double, and try_cast(x as double), which is NULL if x does not fit.
              The types: %s

  Aggregate   count(*), sum(n) and the others below make one row of all the rows, or of each group; also
              count(distinct lane), list(id order by due) and count(*) filter (where done)

  Not yet     a join of two tables, in (select …), a query inside a condition or a value that reads
              stdin, with recursive, case, + - * /, ||, between, distinct on, over, a list written as
              [1, 2].
`

const pitfallHelp = `Easy to get wrong:
  'web' = any(tags)                         the list has web
  list_contains(tags, 'web') is not true    the list does not have web, or is NULL
  lane is distinct from 'done'              lane is not done, or is NULL; <> drops the rows with a NULL
  order by due desc nulls first             without "nulls first", NULL is last, also with desc
  tags[1]                                   the first element; tags[0] is an error
  tags[1:2]                                 the first two elements: from 1, and with both ends
  meta->>'owner' = 'kim'                    ->> reads a text; -> reads a JSON, which is not compared
  tags->>0                                  the first element after an arrow, which counts from 0
  concat(id, ' ', title)                    joins texts, and leaves out a NULL
  lane <> 'done'                            not !=, because some shells and tools change the !
  More, with the input and the output of each: ` + docs + `examples.md
`

// sqlText is the part of the help about SQL. The types and the functions come
// from the code that reads them.
func sqlText() string {
	var b strings.Builder
	fmt.Fprintf(&b, sqlHelp, parse.CastTypes)
	b.WriteString("\nFunctions:\n")
	for _, g := range fn.Builtins().Groups() {
		width := 0
		for _, f := range g.Funcs {
			width = max(width, len(f.Usage))
		}
		for _, f := range g.Funcs {
			if f.Usage != "" {
				fmt.Fprintf(&b, "  %-*s  %s\n", width, f.Usage, f.Summary)
			}
		}
		if len(g.Funcs) > 0 {
			b.WriteString("\n")
		}
	}
	b.WriteString(pitfallHelp)
	return b.String()
}
