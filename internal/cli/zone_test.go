package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/quern/internal/diag"
)

// The offsets are those that DuckDB 2.0.1 gives '2026-07-01'::timestamptz with
// the same value of TZ (2026-12-24), on a machine in Asia/Tokyo. It reads the
// values that are an error here as the zone of the machine.
func TestFindZone(t *testing.T) {
	dir := t.TempDir()
	database := filepath.Join(dir, "zoneinfo", "Asia")
	if err := os.MkdirAll(database, 0o755); err != nil {
		t.Fatal(err)
	}
	// Version 1 of the format of the time zone database, for a zone that is
	// always 9 hours east of UTC: no transitions, one type, the name JST.
	tokyo := "TZif" + strings.Repeat("\x00", 16+4*4) + "\x00\x00\x00\x01" + "\x00\x00\x00\x04" + "\x00\x00\x7e\x90" + "\x00\x00" + "JST\x00"
	named, plain, link := filepath.Join(database, "Tokyo"), filepath.Join(dir, "plain"), filepath.Join(dir, "localtime")
	for _, path := range []string{named, plain} {
		if err := os.WriteFile(path, []byte(tokyo), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(named, link); err != nil {
		t.Fatal(err)
	}
	const fromMachine = ", from this machine (set TZ to change it)\n"
	cases := []struct {
		name, tz, localtime string
		// line is "" for an error, and offset is in hours.
		line   string
		offset int
	}{
		{"the machine", "", link, "Asia/Tokyo" + fromMachine, 9},
		{"a machine whose zone has no name", "", plain, plain + fromMachine, 9},
		{"a machine without a zone", "", filepath.Join(dir, "none"), "UTC" + fromMachine, 0},
		{"a name", "America/New_York", link, "America/New_York, from TZ\n", -4},
		{"another case", "asia/tokyo", plain, "asia/tokyo, from TZ\n", 9},
		{"with a colon", ":Asia/Tokyo", plain, "Asia/Tokyo, from TZ\n", 9},
		{"a path in the database", "/usr/share/zoneinfo/Asia/Tokyo", plain, "Asia/Tokyo, from TZ\n", 9},
		{"a path that links to the database", ":" + link, plain, "Asia/Tokyo, from TZ\n", 9},
		{"a short name", "JST", plain, "JST, from TZ\n", 9},
		{"an offset", "GMT+9", plain, "GMT+9, from TZ\n", 9},
		{"a name that does not exist", "Nope/X", link, "", 0},
		{"the form of POSIX", "JST-9", link, "", 0},
		{"a path that does not exist", filepath.Join(dir, "none"), link, "", 0},
		{"a file that is no time zone", ":" + os.Args[0], link, "", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			z, err := findZone(c.tz, c.localtime)
			if c.line == "" {
				de, ok := err.(*diag.Error)
				if !ok || de.Kind != diag.Usage || !strings.Contains(de.Message, c.tz) || de.Hint == "" {
					t.Errorf("error = %+v, want a usage error that quotes %q", err, c.tz)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, want := z.line(), "time zone: "+c.line; got != want {
				t.Errorf("line = %q, want %q", got, want)
			}
			if _, offset := time.Date(2026, 7, 1, 0, 0, 0, 0, z.loc).Zone(); offset != c.offset*3600 {
				t.Errorf("offset = %d seconds, want %d hours", offset, c.offset)
			}
		})
	}
}
