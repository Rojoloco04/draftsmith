package main

import (
	"os"
	"runtime/debug"
	"time"

	"github.com/rojoloco04/draftsmith/internal/web"
)

// version is Draftsmith's release number. Bump it with each change worth
// telling someone about (patch for fixes, minor for features) and tag the
// commit v<version> when it goes out as a GitHub release.
const version = "0.3.2"

// buildVersion describes the running exe. go build records the commit and
// its time when it builds from a git checkout; a build with uncommitted
// changes is dated by the exe itself, since the commit time would undersell
// it.
func buildVersion() web.Version {
	v := web.Version{Number: version}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				v.Commit = s.Value
				if len(v.Commit) > 7 {
					v.Commit = v.Commit[:7]
				}
			case "vcs.time":
				v.Date, _ = time.Parse(time.RFC3339, s.Value)
			case "vcs.modified":
				v.Dev = s.Value == "true"
			}
		}
	}
	if v.Dev || v.Date.IsZero() {
		if exe, err := exePath(); err == nil {
			if fi, err := os.Stat(exe); err == nil {
				v.Date = fi.ModTime()
			}
		}
	}
	return v
}

// versionLine is what `draftsmith version` prints.
func versionLine() string {
	v := buildVersion()
	line := "draftsmith " + v.Number
	if v.Dev {
		line += "-dev"
	}
	if v.Commit != "" {
		line += " (" + v.Commit
		if !v.Date.IsZero() {
			line += ", " + v.Date.Local().Format(time.DateOnly)
		}
		line += ")"
	}
	return line
}
