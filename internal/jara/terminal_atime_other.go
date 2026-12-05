//go:build !linux

package jara

import "time"

// Jara hosts run on Linux; elsewhere no terminal counts as idle.
func terminalAccessTime(string) (time.Time, bool) { return time.Time{}, false }
