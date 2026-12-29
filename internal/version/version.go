// Package version carries quern's build identity. Version/Commit/Date are
// injected at release time via -ldflags "-X .../internal/version.Version=...".
// What the linker did not set, Get takes from what the Go toolchain embedded in
// the binary (runtime/debug): the commit and date in a build from a checkout, the
// version in a `go install <module>@<version>`.
//
// It imports nothing local and does no I/O.
package version

import (
	"runtime"
	"runtime/debug"
	"strings"
)

// Injected by the linker at release time. Do not set these here.
var (
	Version = "dev"
	Commit  = ""
	Date    = ""
)

// Info is the build identity that `quern --version` prints.
type Info struct {
	Version string
	Commit  string
	Date    string
	Go      string
}

// Get returns the build identity of the running binary.
func Get() Info {
	info := Info{Version: Version, Commit: Commit, Date: Date, Go: runtime.Version()}
	if bi, ok := debug.ReadBuildInfo(); ok {
		info = resolve(info, bi)
	}
	return info
}

// resolve fills what the linker did not set from bi. It is split from Get because
// a test binary cannot carry the build info of a `go install`.
//
// The module version counts only in a build without VCS stamps, which is what
// `go install <module>@<version>` makes. A build from a checkout stays "dev",
// although Go gives it a module version too: past the tag v0.2.0 that is
// v0.2.1-0.<time>-<commit>, which looks like a release and repeats the stamps.
func resolve(info Info, bi *debug.BuildInfo) Info {
	if info.Commit != "" && info.Date != "" {
		return info
	}
	checkout := false
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			checkout = true
			if info.Commit == "" {
				info.Commit = s.Value
			}
		case "vcs.time":
			if info.Date == "" {
				info.Date = s.Value
			}
		}
	}
	// "(devel)" is a build from a directory without VCS stamps.
	if v := bi.Main.Version; info.Version == "dev" && !checkout && v != "" && v != "(devel)" {
		info.Version = v
	}
	return info
}

// Human renders the build identity as a single line.
func (i Info) Human() string {
	var b strings.Builder
	b.WriteString(i.Version)
	if i.Commit != "" {
		c := i.Commit
		if len(c) > 12 {
			c = c[:12]
		}
		b.WriteString(" (" + c)
		if i.Date != "" {
			b.WriteString(", " + i.Date)
		}
		b.WriteString(")")
	} else if i.Date != "" {
		b.WriteString(" (" + i.Date + ")")
	}
	b.WriteString(" " + i.Go)
	return b.String()
}
