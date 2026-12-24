// Package keyword lists the words that DuckDB's grammar knows. The parser needs
// them to tell which words can still be names, and package value to print a type
// as DuckDB does, so the list is here and not in either.
//
// The lists are the output of DuckDB 2.0.1 for
//
//	select keyword_name, keyword_category from duckdb_keywords()
//
// Running each word as a name on DuckDB 2.0.1 gave one rule per position
// (2026-12-22). IsColumn, IsBareAlias and IsFunction are three of them. After a
// dot, and after AS in the select list, every keyword can be a name.
//
// It imports no other quern package.
package keyword

import (
	"strconv"
	"strings"
	"sync"
)

// Class is how far a keyword is reserved. It is a set of bits, because DuckDB
// puts six words (map and struct among them) in two classes. Zero is a word
// that is no keyword.
type Class uint8

// The classes, under the names DuckDB gives them.
const (
	Unreserved Class = 1 << iota
	ColumnName
	TypeFunction
	Reserved
)

// Lookup returns the class of word, without regard to case.
func Lookup(word string) Class { return classes()[strings.ToLower(word)] }

// IsColumn reports whether word can be a column, a table or the alias of a table
// without quotes.
func IsColumn(word string) bool {
	class := Lookup(word)
	return class == 0 || class&(Unreserved|ColumnName) != 0
}

// IsBareAlias reports whether word can be the alias of a column without quotes
// and without AS. Fewer words can than IsColumn allows, because the word may go
// on with the expression in front of it: `interval 1 day`, `sum(n) over (…)`.
func IsBareAlias(word string) bool { return IsColumn(word) && !needsAs()[strings.ToLower(word)] }

// IsFunction reports whether word can be called without quotes.
func IsFunction(word string) bool {
	class := Lookup(word)
	return class == 0 || class&(Unreserved|TypeFunction) != 0 || callable()[strings.ToLower(word)]
}

var needsAs = sync.OnceValue(func() map[string]bool { return set(needsAsWords) })

var callable = sync.OnceValue(func() map[string]bool { return set(callableWords) })

func set(words string) map[string]bool {
	m := map[string]bool{}
	for word := range strings.FieldsSeq(words) {
		m[word] = true
	}
	return m
}

var classes = sync.OnceValue(func() map[string]Class {
	m := map[string]Class{}
	for _, list := range []struct {
		class Class
		words string
	}{
		{Unreserved, unreserved},
		{ColumnName, columnName},
		{TypeFunction, typeFunction},
		{Reserved, reserved},
	} {
		for word := range strings.FieldsSeq(list.words) {
			m[word] |= list.class
		}
	}
	return m
})

// needsAsWords are the IsColumn words that are not in bare_label_keyword.list of
// the grammar of DuckDB.
const needsAsWords = `
centuries century day days decade decades escape exclude export_state filter hour hours ignore
microsecond microseconds millennia millennium millisecond milliseconds minute minutes month months
over precision quarter quarters rename replace respect second seconds varying week weeks within
without year years
`

// callableWords are the words that are only ColumnName and that the grammar of
// DuckDB gives a call syntax of their own.
const callableWords = `
coalesce exists extract grouping grouping_id interval nullif overlay position row substring trim
`

const reserved = `
all analyse analyze and any array as asc asymmetric both case cast check collate column
constraint create default deferrable desc describe distinct do else end except false fetch for
foreign from group having in initially intersect into lambda lateral leading limit not null
offset on only or order pivot pivot_longer pivot_wider placing primary qualify references
returning select show some summarize symmetric table then to trailing true union unique unpivot
using variadic when where window with
`

const typeFunction = `
anti asof at authorization binary by collation columns concurrently cross freeze full generated
glob ilike inner is isnull join left like map natural notnull outer overlaps positional right
semi similar struct tablesample try_cast tuple unpack verbose
`

const columnName = `
between bigint bit boolean char character coalesce columns dec decimal exists extract float
generated grouping grouping_id inout int integer interval map national nchar none nullif numeric
out overlay position precision real row setof smallint struct substring time timestamp treat
trim try_cast tuple values varchar xmlattributes xmlconcat xmlelement xmlexists xmlforest
xmlnamespaces xmlparse xmlpi xmlroot xmlserialize xmltable
`

const unreserved = `
abort absolute access action add admin after aggregate also alter always approx assertion
assignment attach attribute backward before begin cache call called cascade cascaded catalog
centuries century chain characteristics checkpoint class close cluster comment comments commit
committed compression configuration conflict connect connection constraints content continue
conversion copy cost csv cube current cursor cycle data database day days deallocate decade
decades declare defaults deferred definer delete delimiter delimiters depends destroy detach
dictionary disable discard disconnect distance document domain double drop each enable encoding
encrypted enum error escape event exact exclude excluding exclusive execute explain export
export_state extension extensions external family filter first following force forward function
functions global grant granted groups handler header hold hour hours identity if ignore
immediate immutable implicit import include including increment index indexes inherit inherits
inline input insensitive insert install instead invoker isolation json key label language large
last leakproof level listen load local location lock locked logged macro mapping match matched
materialized maxvalue merge method microsecond microseconds millennia millennium millisecond
milliseconds minute minutes minvalue mode month months move name names nearest new next no
nothing notify nowait nulls object of off oids old operator option options ordinality others
over overriding owned owner parallel parser partial partition partitioned passing password
percent persistent plans policy pragma preceding prepare prepared preserve prior privileges
procedural procedure program publication quarter quarters quote range read reassign recheck
recursive ref referencing refresh register reindex relative release rename repeatable replace
replica reset resource resources respect restart restrict returns revoke role rollback rollup
rows rule sample savepoint schema schemas scope scroll search second seconds secret secure
security sequence sequences serializable server session set sets share similarity simple skip
snapshot sorted source sql stable standalone start statement statistics stdin stdout storage
stored strict strip subscription sysid system tables tablespace target temp template temporary
text ties transaction transform trigger truncate trusted type types unbounded uncommitted
unencrypted unknown unlisten unlogged until update use user vacuum valid validate validator
value variable varying version view views virtual volatile week weeks whitespace within without
work wrapper write xml year years yes zone
`

// Quote returns name as an identifier the way DuckDB prints one: in quotes if it
// is a keyword of any class, reserved or not ("type", "value"), or if it has
// anything but ASCII letters, digits after the first character and underscores.
func Quote(name string) string {
	if plain(name) && Lookup(name) == 0 {
		return name
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// Shown returns name for a message, where it is not SQL: in quotes only if
// something in it could be taken for a part of the message or breaks the line.
func Shown(name string) string {
	if plain(name) {
		return name
	}
	return strconv.Quote(name)
}

func plain(name string) bool {
	for i, c := range []byte(name) {
		letter := c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if !letter && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return name != ""
}
