package main

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/akira-toriyama/quern/test/slt"
)

// usage is what a query needs, read from the tree that DuckDB's own parser gives
// for it (json_serialize_sql).
type usage struct {
	// stage is the highest stage of docs/design.md, "The range of SQL", that the
	// query needs.
	stage int
	// gaps are the things that the query uses, that quern is documented to have,
	// and that docs/design.md puts in no stage.
	gaps []string
	// outside is the first thing found that is not in the range at all, or "".
	outside string
	// tables are the places that name a table, in the order of the text.
	tables []tableName
	// withoutFrom says that the outermost query has no FROM, and bare that it has
	// nothing but a select list.
	withoutFrom, bare bool
	// limited and ordered say that the query has a LIMIT anywhere, and that the
	// outermost one has an ORDER BY.
	limited, ordered bool
	// qualifiers are the names in front of a dot or a star, and the names that
	// stand alone and could be a table, in lower case.
	qualifiers map[string]bool
}

// tableName is a place in the SQL that names a table which is not a WITH.
type tableName struct {
	// path is the name with its schema, if the query gives one.
	path []string
	// at and length are where the name is in the SQL, in bytes.
	at, length int
	aliased    bool
}

// functionStages holds the functions that docs/design.md names. An operator is
// a function with the name of its sign.
var functionStages = stages(map[int]string{
	1: `~~ !~~ ~~* !~~* like_escape not_like_escape ilike_escape not_ilike_escape
	    list_contains len strptime try_strptime`,
	2: `count count_star sum min max avg list string_agg first last arg_max arg_min arg_max_null arg_min_null
	    any_value count_if bool_or bool_and median`,
	3: `unnest json_each list_filter list_transform list_sum list_min list_max list_sort list_distinct
	    array_to_string json_keys json_type json_extract json_extract_string to_json -> ->>`,
	// "String functions" and "regular expressions" are the functions that
	// duckdb_functions() of DuckDB 2.0.1 puts in the categories string and regex,
	// without those about files, hashes and encodings.
	4: `|| ^@ array_extract ascii bar bin bit_length char_length character_length chr concat concat_ws
	    contains ends_with format instr lcase left left_grapheme length length_grapheme lower lpad ltrim
	    nfc_normalize ord position prefix printf repeat replace reverse right right_grapheme rpad rtrim
	    split split_part starts_with str_split string_split string_to_array strip_accents strlen strpos substr
	    substring substring_grapheme suffix to_binary to_hex translate trim ucase unicode upper hex
	    greatest least
	    regexp_escape regexp_extract regexp_extract_all regexp_full_match regexp_matches regexp_replace
	    regexp_split_to_array str_split_regex string_split_regex
	    date_part datepart date_trunc datetrunc date_diff datediff date_sub datesub date_add age
	    strftime last_day dayname monthname make_date make_time make_timestamp make_timestamptz
	    epoch epoch_ms epoch_us epoch_ns to_timestamp timezone time_bucket
	    year month day hour minute second millisecond microsecond quarter week weekday weekofyear
	    dayofmonth dayofweek dayofyear isodow isoyear yearweek decade century millennium era julian
	    to_years to_months to_weeks to_days to_hours to_minutes to_seconds to_milliseconds
	    to_microseconds
	    if ifnull nullif`,
})

// gapFunctions are the functions and operators that a page of docs/ uses in an
// example without giving them a stage. They count as stage 4, which has the
// other functions of one value.
var gapFunctions = map[string]string{
	"+": "arithmetic", "-": "arithmetic", "*": "arithmetic", "/": "arithmetic", "//": "arithmetic", "%": "arithmetic",
	"round": "number function", "abs": "number function", "floor": "number function", "ceil": "number function",
	"list_value": "list literal",
}

// madeUpFunctions are the ones that the parser writes for other syntax:
// `interval 1 day` and `[x for x in xs if x > 1]`.
var madeUpFunctions = words("trunc struct_pack struct_extract")

// changing are the names whose value depends on the clock or on chance.
var changing = words(`
now today current_date current_time current_timestamp current_localtime current_localtimestamp localtime
localtimestamp get_current_time get_current_timestamp transaction_timestamp random uuid gen_random_uuid uuidv4
uuidv7 setseed nextval currval
`)

// castStages are the types that docs/design.md names for a cast. castGaps are the
// others that a value has in quern (internal/value), so an example of the
// documents can cast to them.
var (
	castStages = words("DATE TIMESTAMP TIMESTAMPTZ VARCHAR TEXT STRING")
	castGaps   = words("BOOLEAN BOOL INTEGER INT INT4 SIGNED BIGINT INT8 LONG HUGEINT DOUBLE FLOAT8 DECIMAL NUMERIC DEC TIME UUID")
)

func stages(names map[int]string) map[string]int {
	m := map[string]int{}
	for stage, list := range names {
		for name := range words(list) {
			m[name] = stage
		}
	}
	return m
}

// parsed is the answer of json_serialize_sql for one query.
type parsed struct {
	Error      bool     `json:"error"`
	Statements []object `json:"statements"`
}

// parseAll lets DuckDB parse the queries. dir is a directory for its files.
func parseAll(ctx context.Context, db *slt.DuckDB, dir string, queries []string) ([]parsed, error) {
	in, out := filepath.Join(dir, "queries.json"), filepath.Join(dir, "trees.json")
	rows := make([]map[string]string, len(queries))
	for i, sql := range queries {
		rows[i] = map[string]string{"sql": strings.ToValidUTF8(sql, "\uFFFD")}
	}
	text, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(in, text, 0o600); err != nil {
		return nil, err
	}
	// The trees go to a file, because DuckDB prints the warnings of its parser
	// between the rows.
	outputs, err := db.Steps(ctx, dir, time.Minute, []string{fmt.Sprintf(
		"copy (select json_serialize_sql(sql) as tree from read_json('%s', columns={sql: 'VARCHAR'}, maximum_object_size=67108864)) to '%s' (format json, array true)", in, out)})
	if err != nil {
		return nil, err
	}
	if outputs[0] != "" {
		return nil, fmt.Errorf("DuckDB gave no trees: %s", outputs[0])
	}
	if text, err = os.ReadFile(out); err != nil {
		return nil, err
	}
	var trees []struct {
		Tree parsed `json:"tree"`
	}
	if err := json.Unmarshal(text, &trees); err != nil {
		return nil, err
	}
	if len(trees) != len(queries) {
		return nil, fmt.Errorf("DuckDB gave %d trees for %d queries", len(trees), len(queries))
	}
	answers := make([]parsed, len(trees))
	for i, t := range trees {
		answers[i] = t.Tree
	}
	return answers, nil
}

// object is a node of the tree.
type object = map[string]any

// implied is the lowest query_location of a node that the parser made up, such
// as the cast in `done is true`: it is 2^64-1.
const implied = 1 << 62

type walker struct {
	usage
	// sql is the text in lower case, which has the length of the text.
	sql string
}

// readTree returns what the statement of tree needs. sql is its text.
func readTree(tree object, sql string) usage {
	w := &walker{sql: lower(sql)}
	w.stage = 1
	w.qualifiers = map[string]bool{}
	w.query(tree, nil)
	slices.SortFunc(w.tables, func(a, b tableName) int { return a.at - b.at })
	slices.Sort(w.gaps)
	w.gaps = slices.Compact(w.gaps)
	node, _ := tree["node"].(object)
	from, _ := node["from_table"].(object)
	w.withoutFrom = text(from, "type") == "EMPTY"
	ctes, _ := node["cte_map"].(object)
	w.bare = w.withoutFrom && node["where_clause"] == nil && node["having"] == nil &&
		len(list(node, "modifiers"))+len(list(node, "group_expressions"))+len(list(ctes, "map")) == 0
	for _, m := range list(node, "modifiers") {
		w.ordered = w.ordered || text(m.(object), "type") == "ORDER_MODIFIER"
	}
	return w.usage
}

// lower changes only the letters of ASCII, so every offset stays right.
func lower(sql string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, sql)
}

func text(n object, key string) string { s, _ := n[key].(string); return s }

func list(n object, key string) []any { l, _ := n[key].([]any); return l }

func (w *walker) needs(stage int) { w.stage = max(w.stage, stage) }

func (w *walker) gap(stage int, what string) { w.needs(stage); w.gaps = append(w.gaps, what) }

func (w *walker) out(format string, args ...any) {
	if w.outside == "" {
		w.outside = fmt.Sprintf(format, args...)
	}
}

// everywhere are the keys of a node that say nothing about what it needs.
var everywhere = words("class type alias query_location query_location_length catalog schema qualified_name")

// only makes the query one outside of the range if n has a value under a key
// that is not in known. So nothing that this file does not know of is missed.
func (w *walker) only(n object, known string) {
	keys := words(known)
	for _, key := range slices.Sorted(maps.Keys(n)) {
		if keys[key] || everywhere[key] {
			continue
		}
		switch v := n[key].(type) {
		case nil:
			continue
		case bool:
			if !v {
				continue
			}
		case string:
			if v == "" {
				continue
			}
		case []any:
			if len(v) == 0 {
				continue
			}
		}
		w.out("%s that has %s", cmp.Or(strings.ToLower(text(n, "type")), "a with"), key)
	}
}

// query reads {"node": …}. withs are the names of the WITHs in sight.
func (w *walker) query(statement object, withs []string) {
	w.only(statement, "node")
	n, _ := statement["node"].(object)
	w.selectNode(n, withs)
}

func (w *walker) selectNode(n object, withs []string) {
	if kind := text(n, "type"); kind != "SELECT_NODE" {
		if kind == "SET_OPERATION_NODE" {
			kind = "union, except or intersect"
		}
		w.out("%s", strings.ToLower(kind))
		return
	}
	w.only(n, "modifiers cte_map select_list from_table where_clause group_expressions group_sets aggregate_handling having")

	ctes, _ := n["cte_map"].(object)
	for _, entry := range list(ctes, "map") {
		w.needs(3)
		e, _ := entry.(object)
		value, _ := e["value"].(object)
		w.only(value, "aliases query_node materialized")
		if text(value, "materialized") != "CTE_MATERIALIZE_DEFAULT" {
			w.out("a materialized with")
		}
		inner, _ := value["query_node"].(object)
		w.selectNode(inner, withs)
		withs = append(withs[:len(withs):len(withs)], strings.ToLower(text(e, "key")))
	}

	from, _ := n["from_table"].(object)
	w.from(from, withs)
	for _, item := range list(n, "select_list") {
		w.expr(item, withs)
	}
	w.expr(n["where_clause"], withs)
	if groups := list(n, "group_expressions"); len(groups) > 0 {
		w.needs(2)
		for _, g := range groups {
			w.expr(g, withs)
		}
	}
	if len(list(n, "group_sets")) > 1 {
		w.out("grouping sets")
	}
	if handling := text(n, "aggregate_handling"); handling == "FORCE_AGGREGATES" {
		w.needs(2)
	} else if handling != "STANDARD_HANDLING" {
		w.out("%s", strings.ToLower(handling))
	}
	if n["having"] != nil {
		w.needs(2)
		w.expr(n["having"], withs)
	}
	for _, m := range list(n, "modifiers") {
		w.modifier(m.(object), withs)
	}
}

func (w *walker) modifier(m object, withs []string) {
	switch kind := text(m, "type"); kind {
	case "ORDER_MODIFIER":
		w.only(m, "orders")
		for _, o := range list(m, "orders") {
			order := o.(object)
			w.only(order, "null_order expression")
			if e, _ := order["expression"].(object); text(e, "class") == "STAR" {
				w.only(e, "columns") // ORDER BY ALL, and not ORDER BY COLUMNS('a')
				w.needs(2)
				continue
			}
			w.expr(order["expression"], withs)
		}
	case "LIMIT_MODIFIER":
		w.only(m, "limit offset limit_type")
		w.limited = true
		if text(m, "limit_type") != "ROW_COUNT" {
			w.out("limit with a percentage")
		}
		w.expr(m["limit"], withs)
		w.expr(m["offset"], withs)
	case "DISTINCT_MODIFIER":
		w.only(m, "distinct_on_targets")
		w.needs(2)
		for _, target := range list(m, "distinct_on_targets") {
			w.needs(5)
			w.expr(target, withs)
		}
	default:
		w.out("%s", strings.ToLower(kind))
	}
}

func (w *walker) from(n object, withs []string) {
	switch kind := text(n, "type"); kind {
	case "EMPTY":
	case "BASE_TABLE":
		w.only(n, "schema_name table_name catalog_name column_name_alias")
		if len(list(n, "column_name_alias")) > 0 {
			w.gap(1, "column names after a table alias")
		}
		name := text(n, "table_name")
		if text(n, "schema_name") == "" && slices.Contains(withs, strings.ToLower(name)) {
			return
		}
		var path []string
		for _, part := range []string{text(n, "catalog_name"), text(n, "schema_name"), name} {
			if part != "" {
				path = append(path, part)
			}
		}
		// query_location_length counts the alias too.
		at, _ := n["query_location"].(float64)
		length := nameLength(w.sql, at, path)
		if length == 0 {
			w.out("a file in from")
			return
		}
		w.tables = append(w.tables, tableName{path, int(at), length, text(n, "alias") != ""})
	case "SUBQUERY":
		w.only(n, "subquery column_name_alias")
		w.needs(3)
		inner, _ := n["subquery"].(object)
		w.query(inner, withs)
	case "TABLE_FUNCTION":
		w.only(n, "function column_name_alias with_ordinality")
		if text(n, "with_ordinality") != "WITHOUT_ORDINALITY" {
			w.out("with ordinality")
		}
		if name := functionOf(n); name != "unnest" && name != "json_each" {
			w.out("the table function %s", name)
			return
		}
		w.expr(n["function"], withs)
	case "JOIN":
		w.join(n, withs)
	case "EXPRESSION_LIST":
		w.out("values in from")
	default:
		w.out("%s in from", strings.ToLower(kind))
	}
}

// nameLength returns the length of the name path at the offset at of sql, where
// each part may have quotes and spaces around it, or 0 if sql has another text
// there.
func nameLength(sql string, at float64, path []string) int {
	if at < 0 || at >= float64(len(sql)) {
		return 0
	}
	start := int(at)
	rest := sql[start:]
	for i, part := range path {
		if i > 0 {
			var ok bool
			if rest, ok = strings.CutPrefix(strings.TrimLeft(rest, " \t\n"), "."); !ok {
				return 0
			}
			rest = strings.TrimLeft(rest, " \t\n")
		}
		part = lower(part)
		after, ok := strings.CutPrefix(rest, slt.Quote(part))
		if !ok {
			after, ok = strings.CutPrefix(rest, part)
		}
		if !ok {
			return 0
		}
		rest = after
	}
	return len(sql) - start - len(rest)
}

func functionOf(table object) string {
	f, _ := table["function"].(object)
	return strings.ToLower(text(f, "function_name"))
}

func (w *walker) join(n object, withs []string) {
	w.only(n, "left right condition join_type ref_type using_columns is_implicit nearest_count nearest_order_type")
	left, _ := n["left"].(object)
	right, _ := n["right"].(object)
	w.from(left, withs)
	w.from(right, withs)
	w.expr(n["condition"], withs)
	switch ref := text(n, "ref_type"); ref {
	case "REGULAR", "CROSS", "NATURAL":
	default:
		w.out("%s join", strings.ToLower(ref))
	}
	switch kind := text(n, "join_type"); kind {
	case "INNER", "LEFT", "RIGHT", "OUTER", "FULL":
	default:
		w.out("%s join", strings.ToLower(kind))
	}
	// `from t, unnest(t.l)` and `left join unnest(t.l) on true` are stage 3.
	if text(right, "type") != "TABLE_FUNCTION" {
		w.needs(5)
	}
}

func (w *walker) expr(v any, withs []string) {
	n, _ := v.(object)
	if n == nil {
		return
	}
	each := func(key string) {
		for _, child := range list(n, key) {
			w.expr(child, withs)
		}
	}
	switch class := text(n, "class"); class {
	case "COLUMN_REF":
		w.only(n, "column_names")
		names := list(n, "column_names")
		first, _ := names[0].(string)
		first = strings.ToLower(first)
		w.qualifiers[first] = true
		if len(names) == 1 && changing[first] {
			w.out("a value that changes: %s", first)
		}
	case "CONSTANT":
		w.only(n, "literal")
		literal, _ := n["literal"].(object)
		switch kind := text(literal, "kind"); kind {
		case "NULL_LITERAL", "BOOLEAN", "INTEGER", "NUMERIC", "STRING":
		default:
			w.out("a literal of the kind %s", strings.ToLower(kind))
		}
	case "STAR":
		w.only(n, "relation_name exclude_list qualified_exclude_list")
		w.qualifiers[strings.ToLower(text(n, "relation_name"))] = true
	case "COMPARISON":
		w.only(n, "left right")
		w.expr(n["left"], withs)
		w.expr(n["right"], withs)
	case "BETWEEN":
		w.only(n, "input lower upper")
		w.gap(1, "between")
		w.expr(n["input"], withs)
		w.expr(n["lower"], withs)
		w.expr(n["upper"], withs)
	case "CONJUNCTION":
		w.only(n, "children")
		each("children")
	case "OPERATOR":
		w.only(n, "children")
		switch kind := text(n, "type"); kind {
		case "OPERATOR_NOT", "OPERATOR_IS_NULL", "OPERATOR_IS_NOT_NULL", "COMPARE_IN", "COMPARE_NOT_IN", "OPERATOR_COALESCE", "ARRAY_EXTRACT", "STRUCT_EXTRACT":
		case "ARRAY_SLICE":
			w.gap(4, "slice")
		default:
			w.out("%s", strings.ToLower(kind))
		}
		each("children")
	case "CAST":
		w.cast(n)
		w.expr(n["child"], withs)
	case "CASE":
		w.only(n, "case_checks else_expr")
		w.needs(4)
		for _, c := range list(n, "case_checks") {
			check := c.(object)
			w.expr(check["when_expr"], withs)
			w.expr(check["then_expr"], withs)
		}
		w.expr(n["else_expr"], withs)
	case "FUNCTION":
		w.function(n, withs)
	case "LAMBDA":
		// Outside of a function on lists, `a -> b` is the operator of JSON.
		w.only(n, "lhs expr syntax_type")
		w.needs(3)
		w.expr(n["lhs"], withs)
		w.expr(n["expr"], withs)
	case "SUBQUERY":
		w.subquery(n, withs)
	case "WINDOW":
		w.only(n, "function_name partitions orders start end exclude_clause")
		if name := strings.ToLower(text(n, "function_name")); name != "row_number" {
			w.out("the window function %s", name)
		}
		w.needs(5)
		each("partitions")
		for _, o := range list(n, "orders") {
			w.expr(o.(object)["expression"], withs)
		}
	default:
		w.out("%s", strings.ToLower(class))
	}
}

func (w *walker) cast(n object) {
	w.only(n, "child try_cast type_expr")
	at, _ := n["query_location"].(float64)
	if at >= implied {
		// `done is true` compares the value as a BOOLEAN, and `interval 1 day`
		// calculates with an INTEGER.
		return
	}
	typ, _ := n["type_expr"].(object)
	name := strings.ToUpper(text(typ, "type_name"))
	child, _ := n["child"].(object)
	if childAt, _ := child["query_location"].(float64); childAt >= implied && name != "INTERVAL" {
		w.gap(1, "a type in front of a string")
	}
	switch {
	case castStages[name] || name == "TIMESTAMP WITH TIME ZONE":
	case castGaps[name]:
		w.gap(1, "cast to another type")
	case name == "INTERVAL":
		w.needs(4)
	default:
		w.out("a cast to %s", strings.ToLower(name))
	}
}

func (w *walker) function(n object, withs []string) {
	w.only(n, "function_name filter order_bys distinct is_operator arguments")
	name := strings.ToLower(text(n, "function_name"))
	stage, known := functionStages[name]
	at, _ := n["query_location"].(float64)
	madeUp := at >= implied && madeUpFunctions[name]
	switch {
	case madeUp:
	case known:
		w.needs(stage)
	case gapFunctions[name] != "":
		w.gap(4, gapFunctions[name])
	case name == "list_apply" && !strings.Contains(w.sql, name):
		w.needs(3) // [x for x in xs]
	case changing[name]:
		w.out("a value that changes: %s", name)
	default:
		w.out("the function %s", name)
	}
	w.expr(n["filter"], withs)
	if orders, _ := n["order_bys"].(object); orders != nil {
		for _, o := range list(orders, "orders") {
			w.expr(o.(object)["expression"], withs)
		}
	}
	for _, a := range list(n, "arguments") {
		arg := a.(object)
		if text(arg, "name") != "" && !madeUp {
			w.out("a named argument")
		}
		e, _ := arg["expression"].(object)
		if text(e, "class") == "LAMBDA" && text(e, "syntax_type") == "SINGLE_ARROW" && strings.HasPrefix(name, "list_") {
			w.out("a lambda with ->")
		}
		w.expr(e, withs)
	}
}

func (w *walker) subquery(n object, withs []string) {
	w.only(n, "subquery_type subquery child comparison_type")
	w.expr(n["child"], withs)
	inner, _ := n["subquery"].(object)
	node, _ := inner["node"].(object)
	from, _ := node["from_table"].(object)
	switch kind := text(n, "subquery_type"); kind {
	case "ANY":
		if text(n, "comparison_type") != "COMPARE_EQUAL" {
			w.out("any (…) with another operator than =")
		}
		var f object
		if items := list(node, "select_list"); len(items) == 1 {
			f, _ = items[0].(object)
		}
		if at, _ := f["query_location"].(float64); text(f, "function_name") == "unnest" && at >= implied {
			// `x = any(xs)`, which the parser turns into a subquery.
			for _, a := range list(f, "arguments") {
				w.expr(a.(object)["expression"], withs)
			}
			return
		}
		w.needs(5)
	case "EXISTS", "NOT_EXISTS", "SCALAR":
		w.needs(3)
		if text(from, "type") != "TABLE_FUNCTION" {
			w.gap(3, "subquery over a table")
		}
	default:
		w.out("a subquery of the type %s", strings.ToLower(kind))
	}
	w.query(inner, withs)
}
