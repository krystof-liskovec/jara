// Package buildinfo names the build of this binary for the link: until v2
// publishes numbered releases, a build is named by its Git revision.
package buildinfo

import (
	"runtime/debug"
	"sync"
)

var version = sync.OnceValue(func() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	revision, dirty := "", false
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if len(revision) < 12 {
		return "dev"
	}
	if dirty {
		return revision[:12] + "-dirty"
	}
	return revision[:12]
})

// Version is this build's name.
func Version() string { return version() }
