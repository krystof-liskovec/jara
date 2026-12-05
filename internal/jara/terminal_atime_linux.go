//go:build linux

package jara

import (
	"os"
	"syscall"
	"time"
)

// terminalAccessTime reads when the terminal last received input: the kernel
// updates a tty's access time as its input is read, as `w` shows for IDLE.
func terminalAccessTime(terminal string) (time.Time, bool) {
	info, err := os.Stat(terminal)
	if err != nil {
		return time.Time{}, false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return time.Time{}, false
	}
	return time.Unix(stat.Atim.Sec, stat.Atim.Nsec), true
}
