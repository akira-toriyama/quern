package fn

import (
	_ "embed" // zones.txt
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // the zones for a machine that has none, such as a small container

	"github.com/akira-toriyama/quern/internal/value"
)

// zones.txt has the names of the time zones that DuckDB 2.0.1 knows, one per
// line: `select name from pg_timezone_names()`. The second word of a line is the
// zone that a name stands for which Go does not have, such as JST. Left out are
// the 13 names of SystemV/, which the time zone database dropped in 2020 (D-037 in
// docs/duckdb-differences.md).
//
//go:embed zones.txt
var zoneNames string

// knownZone is a time zone by the name that DuckDB has for it, and by the one that
// Go loads.
type knownZone struct{ name, target string }

// knownZones has each zone under its name in lower case, because DuckDB takes a
// name in any case.
var knownZones = sync.OnceValue(func() map[string]knownZone {
	known := map[string]knownZone{}
	for line := range strings.Lines(zoneNames) {
		name, target, aliased := strings.Cut(strings.TrimSpace(line), " ")
		if !aliased {
			target = name
		}
		known[strings.ToLower(name)] = knownZone{name: name, target: target}
	}
	return known
})

// loadedZones keeps each *time.Location by the name in a text: a query looks the
// same few names up in every row.
var loadedZones sync.Map

// aliasedZones has the name of each *time.Location whose own one is that of
// another zone: the name JST, of the zone that Go loads as Asia/Tokyo.
var aliasedZones sync.Map

// nameOfZone returns the name of the zone as DuckDB has it in its setting
// TimeZone.
func nameOfZone(zone *value.Zone) string {
	if zone == nil {
		return time.UTC.String()
	}
	if name, ok := aliasedZones.Load(zone.Loc); ok {
		return name.(string)
	}
	return zone.Loc.String()
}

// Zone returns the time zone that DuckDB takes name for. The command line reads
// the name of the time zone of a query with it.
func Zone(name string) (*time.Location, bool) { return zoneNamed(name) }

// zoneNamed returns the time zone that DuckDB takes name for, as
// GetTimeZoneInternal in its extension/icu/icu_extension.cpp finds it.
func zoneNamed(name string) (*time.Location, bool) {
	if loc, ok := loadedZones.Load(name); ok {
		return loc.(*time.Location), true
	}
	loc, ok := findZone(name)
	if ok {
		loadedZones.Store(name, loc)
	}
	return loc, ok
}

func findZone(name string) (*time.Location, bool) {
	known, ok := knownZones()[strings.ToLower(name)]
	if !ok {
		if seconds, ok := offsetFromGMT(name); ok {
			return time.FixedZone(name, seconds), true
		}
		if known, ok = zoneOfUTC(name); !ok {
			return nil, false
		}
	}
	loc, err := time.LoadLocation(known.target)
	if err != nil {
		return nil, false
	}
	if known.name != known.target {
		aliasedZones.Store(loc, known.name)
	}
	return loc, true
}

// offsetFromGMT reads GMT+9, GMT-0930 and GMT+09:30:15, which the ICU library in
// DuckDB takes as a zone, in any case.
func offsetFromGMT(name string) (seconds int, ok bool) {
	if len(name) < 5 || !value.EqualName(name[:3], "GMT") || name[3] != '+' && name[3] != '-' {
		return 0, false
	}
	parts := strings.Split(name[4:], ":")
	if len(parts) == 1 {
		// Without colons the last digits are the minutes, or the minutes and the
		// seconds, and one or two digits are the hour.
		digits := parts[0]
		if len(digits) > 6 {
			return 0, false
		}
		hour := (len(digits)-1)%2 + 1
		parts = []string{digits[:hour]}
		for rest := digits[hour:]; rest != ""; rest = rest[2:] {
			parts = append(parts, rest[:2])
		}
	}
	if len(parts) > 3 {
		return 0, false
	}
	for i, part := range parts {
		n, digits := number(part)
		switch {
		case digits != len(part) || digits == 0 || digits > 2:
			return 0, false
		case i == 0 && n > 23, i > 0 && (n > 59 || digits != 2):
			return 0, false
		}
		seconds = seconds*60 + n
	}
	for range 3 - len(parts) {
		seconds *= 60
	}
	if name[3] == '-' {
		seconds = -seconds
	}
	return seconds, true
}

// zoneOfUTC reads UTC+9, UTC+0930 and UTC+09:30 as DuckDB does: only in upper
// case, only whole hours, and without a word about minutes that it drops. The
// sign in the name of the zone is the other way round.
func zoneOfUTC(name string) (knownZone, bool) {
	rest, ok := strings.CutPrefix(name, "UTC")
	if !ok || len(rest) < 2 || rest[0] != '+' && rest[0] != '-' {
		return knownZone{}, false
	}
	sign := "-"
	if rest[0] == '-' {
		sign = "+"
	}
	hours := strings.TrimLeft(rest[1:], "0")
	if before, _, ok := strings.Cut(hours, ":"); ok {
		hours = before
	} else if len(hours) > 2 {
		hours = hours[:len(hours)-2]
	}
	if hours == "" {
		sign, hours = "+", "0"
	}
	known, ok := knownZones()[strings.ToLower("Etc/GMT"+sign+hours)]
	return known, ok
}

// number reads the digits at the start of s, and returns how many there are.
func number(s string) (n, digits int) {
	for digits < len(s) && isDigit(s[digits]) {
		digits++
	}
	n, _ = strconv.Atoi(s[:digits])
	return n, digits
}
