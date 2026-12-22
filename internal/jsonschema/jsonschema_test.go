package jsonschema

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// typeText prints a type with the values that enum allows: VARCHAR{ready,done}[].
func typeText(t value.Type) string {
	var s string
	switch t.Kind {
	case value.KindList:
		s = typeText(*t.Elem) + "[]"
	case value.KindMap:
		s = "MAP(" + typeText(*t.Key) + ", " + typeText(*t.Elem) + ")"
	case value.KindStruct:
		fields := make([]string, len(t.Fields))
		for i, f := range t.Fields {
			fields[i] = f.Name + " " + typeText(f.Type)
		}
		s = "STRUCT(" + strings.Join(fields, ", ") + ")"
	default:
		s = t.String()
	}
	if t.Allowed != nil {
		values := make([]string, len(t.Allowed))
		for i, v := range t.Allowed {
			if v.Kind() != t.Kind {
				return "a value of the wrong kind in " + s
			}
			values[i] = v.Text()
		}
		s += "{" + strings.Join(values, ",") + "}"
	}
	return s
}

// text prints a schema: one line for each column, with a ? when it is
// nullable, and then the place of each keyword that is not checked.
func text(s *Schema) string {
	var lines []string
	for _, c := range s.Columns {
		line := c.Name + " " + typeText(c.Type)
		if c.Nullable {
			line += " ?"
		}
		lines = append(lines, line)
	}
	for _, u := range s.Unchecked {
		if !strings.HasSuffix(u.At, "/"+u.Keyword) {
			lines = append(lines, "the place does not end in "+u.Keyword)
		}
		lines = append(lines, "unchecked "+u.At)
	}
	return strings.Join(lines, "\n")
}

func readFile(t *testing.T, name string) *Schema {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "testdata", "schema", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s, err := Read(f)
	if err != nil {
		t.Fatalf("Read(%s): %v", name, err)
	}
	return s
}

const furrowTask = `id VARCHAR
title VARCHAR
lane VARCHAR
priority BIGINT
value BIGINT ?
effort BIGINT ?
labels VARCHAR[]
repos VARCHAR[]
deps VARCHAR[]
refs VARCHAR[]
checklist STRUCT(text VARCHAR, done BOOLEAN)[]
created TIMESTAMP WITH TIME ZONE
updated TIMESTAMP WITH TIME ZONE
closed TIMESTAMP WITH TIME ZONE ?
epic VARCHAR ?
repeat VARCHAR ?
repeat_anchor TIMESTAMP WITH TIME ZONE ?
due TIMESTAMP WITH TIME ZONE ?
follows VARCHAR ?
assignee_repo VARCHAR ?
claim STRUCT(by VARCHAR, until TIMESTAMP WITH TIME ZONE) ?
unchecked #/properties/value/minimum
unchecked #/properties/value/maximum
unchecked #/properties/effort/minimum
unchecked #/properties/effort/maximum
unchecked #/properties/repos/items/pattern
unchecked #/properties/assignee_repo/pattern
unchecked #/$defs/checklistItem/additionalProperties
unchecked #/$defs/claim/additionalProperties
unchecked #/$defs/claim/properties/by/pattern`

// furrow-task.json and furrow-epic.json are what `furrow schema task` and
// `furrow schema epic` print, at furrow v11.0.0-17-g587f2c5.
func TestRead_Furrow(t *testing.T) {
	cases := []struct {
		file string
		want string
	}{
		{"furrow-task.json", furrowTask},
		{"furrow-epic.json", `id VARCHAR
title VARCHAR
goal VARCHAR
active BOOLEAN
labels VARCHAR[]
repos VARCHAR[]
meta MAP(VARCHAR, VARCHAR)
created TIMESTAMP WITH TIME ZONE
updated TIMESTAMP WITH TIME ZONE
closed TIMESTAMP WITH TIME ZONE ?
deps VARCHAR[]
standing BOOLEAN
pinned BOOLEAN
anchor DATE ?
successor VARCHAR ?
activated TIMESTAMP WITH TIME ZONE ?
unchecked #/properties/repos/items/pattern`},
		// furrow writes no enum. This is furrow-task.json with one added by
		// hand to lane and one to the items of labels.
		{"furrow-task-enum.json", strings.NewReplacer(
			"lane VARCHAR", "lane VARCHAR{inbox,backlog,ready,in-progress,waiting,done,icebox,bin}",
			"labels VARCHAR[]", "labels VARCHAR{cli,docs,web}[]",
		).Replace(furrowTask)},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			if got := text(readFile(t, c.file)); got != c.want {
				t.Errorf("read:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

// A case with a schema in prop reads it as the one property p, which is
// required. The others give the whole document.
func TestRead(t *testing.T) {
	cases := []struct {
		name   string
		prop   string
		schema string
		want   string
	}{
		// type
		{name: "string", prop: `{"type":"string"}`, want: `p VARCHAR`},
		{name: "integer", prop: `{"type":"integer"}`, want: `p BIGINT`},
		{name: "number", prop: `{"type":"number"}`, want: `p DOUBLE`},
		{name: "boolean", prop: `{"type":"boolean"}`, want: `p BOOLEAN`},
		{name: "null", prop: `{"type":"null"}`, want: `p "NULL" ?`},
		{name: "a type or null", prop: `{"type":["string","null"]}`, want: `p VARCHAR ?`},
		{name: "an array of one type", prop: `{"type":["integer"]}`, want: `p BIGINT`},
		{name: "integer or number", prop: `{"type":["integer","number"]}`, want: `p DOUBLE`},
		{name: "several types", prop: `{"type":["string","integer"]}`, want: `p JSON`},
		{name: "several types or null", prop: `{"type":["null","string","integer"]}`, want: `p JSON ?`},
		{name: "nothing said", prop: `{"description":"free"}`, want: `p "NULL" ?`},
		{name: "true", prop: `true`, want: `p "NULL" ?`},

		// format
		{name: "date-time", prop: `{"type":"string","format":"date-time"}`, want: `p TIMESTAMP WITH TIME ZONE`},
		{name: "date-time or null", prop: `{"type":["string","null"],"format":"date-time"}`, want: `p TIMESTAMP WITH TIME ZONE ?`},
		{name: "date", prop: `{"type":"string","format":"date"}`, want: `p DATE`},
		{name: "uuid", prop: `{"type":"string","format":"uuid"}`, want: `p UUID`},
		{name: "a format that changes no type", prop: `{"type":"string","format":"email"}`, want: "p VARCHAR\nunchecked #/properties/p/format"},
		{name: "a time has an offset, so it stays a string", prop: `{"type":"string","format":"time"}`, want: "p VARCHAR\nunchecked #/properties/p/format"},
		{name: "a format on a number", prop: `{"type":"integer","format":"int64"}`, want: "p BIGINT\nunchecked #/properties/p/format"},

		// enum
		{name: "enum of strings", prop: `{"type":"string","enum":["ready","in progress",""]}`, want: `p VARCHAR{ready,in progress,}`},
		{name: "enum of integers", prop: `{"type":"integer","enum":[1,2.0,1e2,-9223372036854775808]}`, want: `p BIGINT{1,2,100,-9223372036854775808}`},
		{name: "enum of numbers", prop: `{"type":"number","enum":[1,2.5]}`, want: `p DOUBLE{1.0,2.5}`},
		{name: "enum of fractions gives the type", prop: `{"enum":[0.5]}`, want: `p DOUBLE{0.5}`},
		{name: "a number stays one when enum lists only integers", prop: `{"type":"number","enum":[1,2]}`, want: `p DOUBLE{1.0,2.0}`},
		{name: "enum of booleans", prop: `{"type":"boolean","enum":[true]}`, want: `p BOOLEAN{true}`},
		{name: "enum gives the type", prop: `{"enum":["a","b"]}`, want: `p VARCHAR{a,b}`},
		{name: "enum of integers gives the type", prop: `{"enum":[1,2]}`, want: `p BIGINT{1,2}`},
		{name: "enum with null", prop: `{"enum":["a",null]}`, want: `p VARCHAR{a} ?`},
		{name: "null in type and in enum", prop: `{"type":["string","null"],"enum":["a",null]}`, want: `p VARCHAR{a} ?`},
		{name: "null in type and not in enum", prop: `{"type":["string","null"],"enum":["a"]}`, want: `p VARCHAR{a}`},
		{name: "null in enum and not in type", prop: `{"type":"string","enum":["a",null]}`, want: `p VARCHAR{a}`},
		{name: "enum of null", prop: `{"enum":[null]}`, want: `p "NULL" ?`},
		{name: "a value of another type is not possible", prop: `{"type":"string","enum":["a",1]}`, want: `p VARCHAR{a}`},
		{name: "enum leaves one of several types", prop: `{"type":["string","integer"],"enum":["a"]}`, want: `p VARCHAR{a}`},
		{name: "enum of mixed types", prop: `{"enum":["auto",1]}`, want: "p JSON\nunchecked #/properties/p/enum"},
		{name: "enum of dates", prop: `{"type":"string","format":"date","enum":["2026-12-16"]}`, want: "p DATE\nunchecked #/properties/p/enum"},
		{name: "enum of arrays", prop: `{"type":"array","enum":[["a"]]}`, want: "p \"NULL\"[]\nunchecked #/properties/p/enum"},
		{name: "enum with an escape", prop: `{"enum":["\u77f3\u81fc"]}`, want: `p VARCHAR{石臼}`},

		// items
		{name: "items", prop: `{"type":"array","items":{"type":"integer"}}`, want: `p BIGINT[]`},
		{name: "enum of the items", prop: `{"type":"array","items":{"type":"string","enum":["x","y"]}}`, want: `p VARCHAR{x,y}[]`},
		{name: "arrays of arrays", prop: `{"type":"array","items":{"type":"array","items":{"enum":[1]}}}`, want: `p BIGINT{1}[][]`},
		{name: "array without items", prop: `{"type":"array"}`, want: `p "NULL"[]`},
		{name: "items without type", prop: `{"items":{"type":"string"}}`, want: `p VARCHAR[] ?`},
		{name: "items for each position", prop: `{"type":"array","items":[{"type":"string"}]}`, want: "p \"NULL\"[]\nunchecked #/properties/p/items"},
		{name: "items after prefixItems", prop: `{"type":"array","prefixItems":[{"type":"string"}],"items":{"type":"integer"}}`,
			want: "p \"NULL\"[]\nunchecked #/properties/p/prefixItems\nunchecked #/properties/p/items"},
		{name: "no items", prop: `{"type":"array","items":false}`, want: "p \"NULL\"[]\nunchecked #/properties/p/items"},

		// properties, required, additionalProperties
		{name: "nested object", prop: `{"type":"object","properties":{"a":{"type":"string","enum":["x"]},"b":{"type":"object","properties":{"c":{"type":"integer"}}}}}`,
			want: `p STRUCT(a VARCHAR{x}, b STRUCT(c BIGINT))`},
		{name: "properties without type", prop: `{"properties":{"a":{"type":"string"}}}`, want: `p STRUCT(a VARCHAR) ?`},
		{name: "object or null", prop: `{"type":["object","null"],"properties":{"a":{"type":"string"}}}`, want: `p STRUCT(a VARCHAR) ?`},
		{name: "object that names no key", prop: `{"type":"object"}`, want: `p "NULL"`},
		{name: "object of any keys", prop: `{"type":"object","additionalProperties":{"type":"integer"}}`, want: `p MAP(VARCHAR, BIGINT)`},
		{name: "object of any keys without type", prop: `{"additionalProperties":{"type":"integer"}}`, want: `p MAP(VARCHAR, BIGINT) ?`},
		{name: "object of no keys", prop: `{"type":"object","additionalProperties":false}`, want: "p \"NULL\"\nunchecked #/properties/p/additionalProperties"},
		{name: "object of any keys and values", prop: `{"type":"object","additionalProperties":true}`, want: `p "NULL"`},
		{name: "object of named keys and more", prop: `{"type":"object","properties":{"a":{"type":"string"}},"additionalProperties":{"type":"integer"}}`,
			want: "p STRUCT(a VARCHAR)\nunchecked #/properties/p/additionalProperties"},
		{name: "object of keys that match a pattern", prop: `{"type":"object","patternProperties":{"^n_":{"type":"integer"}},"additionalProperties":{"type":"string"}}`,
			want: "p \"NULL\"\nunchecked #/properties/p/patternProperties\nunchecked #/properties/p/additionalProperties"},
		{name: "a keyword of a type that the value may not have", prop: `{"type":["string","object"],"properties":{"a":true}}`,
			want: "p JSON\nunchecked #/properties/p/properties"},
		{name: "required and not", schema: `{"type":"object","required":["b"],"properties":{"a":{"type":"string"},"b":{"type":"string"},"c":{"type":["string","null"]}}}`,
			want: "a VARCHAR ?\nb VARCHAR\nc VARCHAR ?"},
		{name: "a key that only required names", schema: `{"type":"object","required":["z","a"],"properties":{"a":{"type":"string"}}}`,
			want: "a VARCHAR\nz \"NULL\" ?"},
		{name: "a key that no row can have", schema: `{"type":"object","properties":{"a":{"type":"string"},"old":false}}`,
			want: "a VARCHAR ?"},
		{name: "a key named like a keyword", schema: `{"type":"object","properties":{"type":{"type":"string"},"$ref":{"type":"integer"},"pattern":{"type":"boolean"}}}`,
			want: "type VARCHAR ?\n$ref BIGINT ?\npattern BOOLEAN ?"},

		// The root
		{name: "an array of rows", schema: `{"type":"array","minItems":1,"items":{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}}`,
			want: "id VARCHAR\nunchecked #/minItems"},
		{name: "an array of rows by $ref", schema: `{"type":"array","items":{"$ref":"#/$defs/row"},"$defs":{"row":{"type":"object","properties":{"id":{"type":"string"}}}}}`,
			want: "id VARCHAR ?"},
		{name: "a root that is a $ref", schema: `{"$schema":"http://json-schema.org/draft-07/schema#","$ref":"#/definitions/row","definitions":{"row":{"type":"object","properties":{"id":{"type":"string"}}}}}`,
			want: "id VARCHAR ?"},
		{name: "a root without type", schema: `{"properties":{"id":{"type":"string"}}}`, want: "id VARCHAR ?"},
		{name: "an array of rows or null", schema: `{"type":["null","array"],"items":{"type":"object","properties":{"id":{"type":"string"}}}}`, want: "id VARCHAR ?"},

		// $ref
		{name: "$ref in the items", schema: `{"type":"object","properties":{"p":{"type":"array","items":{"$ref":"#/$defs/lane"}}},"$defs":{"lane":{"enum":["a"]}}}`,
			want: "p VARCHAR{a}[] ?"},
		{name: "$ref to a $ref", schema: `{"type":"object","properties":{"p":{"$ref":"#/$defs/a"}},"$defs":{"a":{"$ref":"#/$defs/b"},"b":{"type":"integer"}}}`,
			want: "p BIGINT ?"},
		{name: "$ref to another property", schema: `{"type":"object","properties":{"a":{"type":"string"},"p":{"$ref":"#/properties/a"}}}`,
			want: "a VARCHAR ?\np VARCHAR ?"},
		{name: "$ref with escapes", schema: `{"type":"object","properties":{"p":{"$ref":"#/$defs/a~1b%20~0c"}},"$defs":{"a/b ~c":{"type":"integer"}}}`,
			want: "p BIGINT ?"},
		{name: "$ref into an array", schema: `{"type":"object","properties":{"p":{"$ref":"#/anyOf/1"}},"anyOf":[{},{"type":"integer"}]}`,
			want: "p BIGINT ?\nunchecked #/anyOf"},
		{name: "a description beside a $ref", schema: `{"type":"object","required":["p"],"properties":{"p":{"$ref":"#/$defs/n","description":"x"}},"$defs":{"n":{"type":"integer"}}}`,
			want: "p BIGINT"},
		{name: "keywords beside a $ref apply too", schema: `{"type":"object","required":["p"],"properties":{"p":{"enum":["a"],"$ref":"#/$defs/s"}},"$defs":{"s":{"type":["string","null"]}}}`,
			want: "p VARCHAR{a}"},
		{name: "properties beside a $ref are added", schema: `{"$ref":"#/$defs/base","required":["id"],"properties":{"n":{"type":"integer"},"id":{"enum":["x"]}},"$defs":{"base":{"type":"object","required":["n"],"properties":{"id":{"type":"string"},"m":{"type":"boolean"}}}}}`,
			want: "n BIGINT\nid VARCHAR{x}\nm BOOLEAN ?"},
		{name: "the second of two enums", schema: `{"type":"object","required":["p"],"properties":{"p":{"enum":["a"],"$ref":"#/$defs/s"}},"$defs":{"s":{"enum":["a","b"]}}}`,
			want: "p VARCHAR{a}\nunchecked #/$defs/s/enum"},
		{name: "no keys by $ref", schema: `{"properties":{"p":{"$ref":"#/$defs/a","additionalProperties":{"type":"string"}}},"$defs":{"a":{"additionalProperties":false}}}`, want: "p \"NULL\" ?\nunchecked #/properties/p/additionalProperties\nunchecked #/$defs/a/additionalProperties"},
		{name: "one definition reached twice for the same key", schema: `{"$ref":"#/$defs/base","properties":{"p":{"$ref":"#/$defs/x"}},"$defs":{"base":{"type":"object","properties":{"p":{"$ref":"#/$defs/x"}}},"x":{"enum":["a"]}}}`,
			want: "p VARCHAR{a} ?"},
		{name: "one definition used twice is not a cycle", schema: `{"type":"object","properties":{"a":{"$ref":"#/$defs/x"},"b":{"type":"object","properties":{"c":{"$ref":"#/$defs/x"}}}},"$defs":{"x":{"type":"string","pattern":"^x"}}}`,
			want: "a VARCHAR ?\nb STRUCT(c VARCHAR) ?\nunchecked #/$defs/x/pattern"},
		{name: "a definition inside a row that is the same definition", schema: `{"$ref":"#/$defs/x","properties":{"a":{"$ref":"#/$defs/x"}},"$defs":{"x":{"type":"object","properties":{"b":{"type":"string"}}}}}`,
			want: "a STRUCT(b VARCHAR) ?\nb VARCHAR ?"},

		// Keywords that are not checked
		{name: "unchecked keywords are in the order of the document", schema: `{"type":"object","maxProperties":9,"properties":{"a":{"type":"string","pattern":"^x","minLength":1},"b":{"type":"integer","maximum":5}},"additionalProperties":false,"x-made-up":1}`,
			want: "a VARCHAR ?\nb BIGINT ?\nunchecked #/maxProperties\nunchecked #/properties/a/pattern\nunchecked #/properties/a/minLength\nunchecked #/properties/b/maximum\nunchecked #/additionalProperties\nunchecked #/x-made-up"},
		{name: "a keyword that gives the type and is not read", prop: `{"anyOf":[{"type":"string"},{"type":"null"}]}`, want: "p \"NULL\" ?\nunchecked #/properties/p/anyOf"},
		{name: "annotations are not listed", schema: `{"$schema":"x","$id":"https://example.com/s.json","$comment":"c","title":"t","description":"d","default":{},"examples":[],"deprecated":true,"type":"object","additionalProperties":true,"properties":{"a":{"$id":"#a","type":"string","readOnly":true}}}`,
			want: "a VARCHAR ?"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			schema := c.schema
			if schema == "" {
				schema = `{"type":"object","required":["p"],"properties":{"p":` + c.prop + `}}`
			}
			s, err := Read(strings.NewReader(schema))
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if got := text(s); got != c.want {
				t.Errorf("read:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

func TestRead_Errors(t *testing.T) {
	// A case with a schema in prop reads it as the property p of an object.
	cases := []struct {
		name   string
		prop   string
		schema string
		want   string
	}{
		// Not a schema
		{name: "empty", schema: " \n", want: `the schema is empty`},
		{name: "not JSON", schema: `{"type": oops}`, want: `the schema is not valid JSON: invalid character 'o'`},
		{name: "cut off", schema: `{"type":"object"`, want: `the schema is not valid JSON: unexpected EOF`},
		{name: "the same key twice", schema: `{"type":"object","type":"array"}`, want: `the schema is not valid JSON: duplicate object member name "type"`},
		{name: "two values", schema: `{} {}`, want: `the schema is more than one JSON value`},
		{name: "a string", schema: `"object"`, want: `the schema at # is a string, and a schema is an object`},
		{name: "false", schema: `false`, want: `the schema at # is false, which allows no value`},

		// Malformed keywords
		{name: "a schema that is a number", prop: `5`, want: `the schema at #/properties/p is a number, and a schema is an object`},
		{name: "type is a number", prop: `{"type":5}`, want: `the schema at #/properties/p/type is a number, and type is a name or an array of names`},
		{name: "type is misspelled", prop: `{"type":["null","strng"]}`, want: `the schema at #/properties/p/type/1 is "strng", and the types are null, boolean, integer, number, string, array and object`},
		{name: "type is empty", prop: `{"type":[]}`, want: `the schema at #/properties/p/type is an empty array, which allows no value`},
		{name: "enum is a string", prop: `{"enum":"a"}`, want: `the schema at #/properties/p/enum is a string, and enum is an array of values`},
		{name: "enum is empty", prop: `{"enum":[]}`, want: `the schema at #/properties/p/enum is an empty array, and enum is an array of values`},
		{name: "enum has no value of the type", prop: `{"type":"string","enum":[1,2]}`, want: `the schema at #/properties/p/enum lists no value of the type that the schema gives`},
		{name: "an integer past 64 bits", prop: `{"enum":[1,9223372036854775808]}`, want: `the schema at #/properties/p/enum/1 is 9223372036854775808, which does not fit in a BIGINT`},
		{name: "an integer below 64 bits", prop: `{"enum":[-9223372036854775809]}`, want: `the schema at #/properties/p/enum/0 is -9223372036854775809, which does not fit in a BIGINT`},
		{name: "a number past a DOUBLE", prop: `{"type":"number","enum":[1e999]}`, want: `the schema at #/properties/p/enum/0 is 1e999, which does not fit in a DOUBLE`},
		{name: "format is a number", prop: `{"type":"string","format":1}`, want: `the schema at #/properties/p/format is a number, and format is a string`},
		{name: "items is a string", prop: `{"type":"array","items":"string"}`, want: `the schema at #/properties/p/items is a string, and a schema is an object`},
		{name: "properties is an array", prop: `{"properties":["a"]}`, want: `the schema at #/properties/p/properties is an array, and properties is an object of schemas`},
		{name: "required is a boolean", prop: `{"type":"object","required":true}`, want: `the schema at #/properties/p/required is a boolean, and required is an array of names`},
		{name: "required has a number", prop: `{"type":"object","required":["a",1]}`, want: `the schema at #/properties/p/required/1 is a number, and required is an array of names`},
		{name: "a place with a slash in it", schema: `{"properties":{"a/b":{"type":"x"}}}`, want: `the schema at #/properties/a~1b/type is "x"`},

		// $ref
		{name: "$ref to another file", prop: `{"$ref":"other.json#/$defs/x"}`, want: `the schema at #/properties/p/$ref is "other.json#/$defs/x", and quern follows a $ref only to a path in the same file`},
		{name: "$ref to a URL", prop: `{"$ref":"https://example.com/s.json"}`, want: `the schema at #/properties/p/$ref is "https://example.com/s.json", and quern follows`},
		{name: "$ref to an anchor", prop: `{"$ref":"#lane"}`, want: `the schema at #/properties/p/$ref is "#lane", and quern follows`},
		{name: "$ref with a bad escape", prop: `{"$ref":"#/$defs/a~2"}`, want: `the schema at #/properties/p/$ref is "#/$defs/a~2", and quern follows`},
		{name: "$ref to nothing", prop: `{"$ref":"#/$defs/nope"}`, want: `the schema at #/properties/p/$ref is "#/$defs/nope", and the schema has nothing there`},
		{name: "$ref is a number", prop: `{"$ref":1}`, want: `the schema at #/properties/p/$ref is a number, and a $ref is a string`},
		{name: "$ref to something that is not a schema", schema: `{"properties":{"p":{"$ref":"#/title"}},"title":"t"}`, want: `the schema at #/title is a string, and a schema is an object`},
		{name: "$ref to itself", prop: `{"$ref":"#/properties/p"}`, want: `the schema at #/properties/p/$ref refers back to #/properties/p`},
		{name: "$ref to the root", prop: `{"type":"array","items":{"$ref":"#"}}`, want: `the schema at #/properties/p/items/$ref refers back to #, which it is a part of, and no column type can contain itself`},
		{name: "the root is a $ref to itself", schema: `{"$ref":"#"}`, want: `the schema at #/$ref refers back to #,`},
		{name: "two $refs that name each other", schema: `{"properties":{"p":{"$ref":"#/$defs/a"}},"$defs":{"a":{"$ref":"#/$defs/b"},"b":{"$ref":"#/$defs/a"}}}`,
			want: `the schema at #/$defs/b/$ref refers back to #/$defs/a`},
		{name: "a definition that contains itself", schema: `{"properties":{"p":{"$ref":"#/$defs/tree"}},"$defs":{"tree":{"type":"object","properties":{"kids":{"type":"array","items":{"$ref":"#/$defs/tree"}}}}}}`,
			want: `the schema at #/$defs/tree/properties/kids/items/$ref refers back to #/$defs/tree`},
		{name: "a map of itself", schema: `{"properties":{"p":{"$ref":"#/$defs/m"}},"$defs":{"m":{"type":"object","additionalProperties":{"$ref":"#/$defs/m"}}}}`,
			want: `the schema at #/$defs/m/additionalProperties/$ref refers back to #/$defs/m`},
		{name: "types that a $ref contradicts", schema: `{"properties":{"p":{"type":"string","$ref":"#/$defs/n"}},"$defs":{"n":{"type":"integer"}}}`,
			want: `the schema at #/$defs/n/type allows no type that the schemas joined to it by $ref allow too`},
		{name: "a schema with its own $id inside", prop: `{"$id":"https://example.com/p.json","type":"string"}`, want: `the schema at #/properties/p/$id starts another schema inside this one, which is not supported`},

		// Not rows
		{name: "says nothing", schema: `{}`, want: `the schema at # does not say that a row is an object`},
		{name: "a number", schema: `{"type":"number"}`, want: `the schema at # does not say that a row is an object`},
		{name: "an object or an array", schema: `{"type":["object","array"]}`, want: `the schema at # does not say that a row is an object`},
		{name: "an array without items", schema: `{"type":"array"}`, want: `the schema at # is an array that does not say what its items are`},
		{name: "an array of strings", schema: `{"type":"array","items":{"type":"string"}}`, want: `the schema at #/items does not say that a row is an object`},
		{name: "an object without properties", schema: `{"type":"array","items":{"type":"object"}}`, want: `the schema at #/items names no columns`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			schema := c.schema
			if schema == "" {
				schema = `{"type":"object","properties":{"p":` + c.prop + `}}`
			}
			s, err := Read(strings.NewReader(schema))
			if err == nil {
				t.Fatalf("Read = %q, want an error", text(s))
			}
			de, ok := errors.AsType[*diag.Error](err)
			if !ok {
				t.Fatalf("error %v is %T, want *diag.Error", err, err)
			}
			if de.Kind != diag.SchemaParse {
				t.Errorf("Kind = %q, want %q", de.Kind, diag.SchemaParse)
			}
			if !strings.HasPrefix(de.Message, c.want) {
				t.Errorf("Message = %q, want it to start with %q", de.Message, c.want)
			}
			if de.Span != nil {
				t.Errorf("Span = %+v: a schema error is not about the SQL text", de.Span)
			}
		})
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("disk on fire") }

// A reader that fails is not the schema being wrong.
func TestRead_ReaderFailureIsInternal(t *testing.T) {
	_, err := Read(failingReader{})
	de, ok := errors.AsType[*diag.Error](err)
	if !ok {
		t.Fatalf("error %v is %T, want *diag.Error", err, err)
	}
	if de.Kind != diag.Internal || de.Message != "read the schema: disk on fire" {
		t.Fatalf("error = %q %q, want internal naming the read error", de.Kind, de.Message)
	}
}
