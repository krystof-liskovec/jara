// Package buildinfo names the build of this binary for the link: a release
// build by its version, any other by its Git revision.
package buildinfo

import (
	"runtime/debug"
	"sync"
)

// release is a published release's version, set when it is built:
// go build -ldflags "-X krystof.liskovec/jara/internal/buildinfo.release=2.0.1".
var release string

var version = sync.OnceValue(func() string {
	if release != "" {
		return release
	}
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
