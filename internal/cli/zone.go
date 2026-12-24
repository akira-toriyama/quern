package cli

import (
	"os"
	"strings"
	"time"

	"github.com/akira-toriyama/quern/internal/fn"
)

// zone is the time zone of a run, with the name to tell the reader.
type zone struct {
	loc  *time.Location
	name string
	// fromTZ says that the environment variable TZ names it, and not the machine.
	fromTZ bool
}

func (z zone) line() string {
	if z.fromTZ {
		return "time zone: " + z.name + ", from TZ\n"
	}
	return "time zone: " + z.name + ", from this machine (set TZ to change it)\n"
}

// localtime is the file with the time zone of the machine, usually a link to one
// that is named after the zone.
const localtime = "/etc/localtime"

// findZone returns the time zone that tz, the value of TZ, names, or that of the
// machine if tz is empty. DuckDB 2.0.1 does the same with an empty TZ, and reads
// the same names. It then also takes the zone of the machine for a name that it
// does not know, and says nothing. Here that is an error, because the reader has
// asked for another zone.
//
// time.Local is of no use here: it has no name, reads fewer forms of TZ, and is
// UTC if TZ is empty or wrong.
func findZone(tz, localtime string) (zone, error) {
	if tz == "" {
		return machineZone(localtime), nil
	}
	name := strings.TrimPrefix(tz, ":")
	if tail, ok := inZoneinfo(name); ok {
		name = tail
	}
	if loc, ok := fn.Zone(name); ok {
		return zone{loc: loc, name: name, fromTZ: true}, nil
	}
	if strings.HasPrefix(name, "/") {
		if z, err := zoneFile(name); err == nil {
			z.fromTZ = true
			return z, nil
		}
	}
	return zone{}, usageErr("quern does not know the time zone %q, which the environment variable TZ names", tz).
		WithHint("set TZ to a name such as Asia/Tokyo, or unset it to use the time zone of this machine")
}

// machineZone reads the file localtime. A machine without one is in UTC.
func machineZone(localtime string) zone {
	z, err := zoneFile(localtime)
	if err != nil {
		return zone{loc: time.UTC, name: "UTC"}
	}
	return z
}

// zoneFile reads a file of the time zone database. The file does not say which
// zone it is, so without a link to a named one the path has to do as the name.
func zoneFile(path string) (zone, error) {
	data, err := os.ReadFile(path) // #nosec G304 G703 -- the user names the file in TZ, and it is only read as a time zone
	if err != nil {
		return zone{}, err
	}
	name := path
	if target, err := os.Readlink(path); err == nil {
		if tail, ok := inZoneinfo(target); ok {
			name = tail
		}
	}
	loc, err := time.LoadLocationFromTZData(name, data)
	return zone{loc: loc, name: name}, err
}

// inZoneinfo returns the part of path below the directory zoneinfo.
func inZoneinfo(path string) (string, bool) {
	_, tail, ok := strings.Cut(path, "/zoneinfo/")
	return tail, ok
}
