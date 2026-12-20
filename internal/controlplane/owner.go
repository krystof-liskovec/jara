package controlplane

import (
	"fmt"
	"os"
	"os/user"
	"strconv"
	"strings"
	"syscall"
)

// homeOwner is the user that owns the control plane's data directory, when
// a command run with euid should run as that user instead: root running
// `jara cp …` (as `docker exec jara-cp` does) while the daemon's own user
// owns its store. It runs as that user, so the files it makes stay the
// daemon's to read.
func homeOwner(euid int, home string) (uid, gid int, ok bool) {
	if euid != 0 {
		return 0, 0, false
	}
	info, err := os.Stat(home)
	if err != nil {
		return 0, 0, false
	}
	st, isUnix := info.Sys().(*syscall.Stat_t)
	if !isUnix || st.Uid == 0 {
		return 0, 0, false
	}
	return int(st.Uid), int(st.Gid), true
}

// becomeHomeOwner runs this command again, in place, as the owner of home
// when homeOwner says it should; otherwise it returns nil and the command
// goes on as it is.
func becomeHomeOwner(home string) error {
	uid, gid, ok := homeOwner(os.Geteuid(), home)
	if !ok {
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find this binary to run it as the control plane's user: %w", err)
	}
	env := os.Environ()
	groups := []int{gid}
	if u, err := user.LookupId(strconv.Itoa(uid)); err == nil {
		env = withEnv(env, "HOME", u.HomeDir)
		env = withEnv(env, "USER", u.Username)
		env = withEnv(env, "LOGNAME", u.Username)
		if ids, err := u.GroupIds(); err == nil {
			groups = groups[:0]
			for _, id := range ids {
				if g, err := strconv.Atoi(id); err == nil {
					groups = append(groups, g)
				}
			}
		}
	}
	env = withEnv(env, "JARA_CP_HOME", home)
	// Go changes the IDs of every thread of the process, so the exec below
	// starts the command as the owner alone.
	if err := syscall.Setgroups(groups); err != nil {
		return fmt.Errorf("switch to the control plane's user: %w", err)
	}
	if err := syscall.Setgid(gid); err != nil {
		return fmt.Errorf("switch to the control plane's user: %w", err)
	}
	if err := syscall.Setuid(uid); err != nil {
		return fmt.Errorf("switch to the control plane's user: %w", err)
	}
	return syscall.Exec(self, os.Args, env)
}

// withEnv sets key to value in env.
func withEnv(env []string, key, value string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, key+"=") {
			out = append(out, kv)
		}
	}
	return append(out, key+"="+value)
}
