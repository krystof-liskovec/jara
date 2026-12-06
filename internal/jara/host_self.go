package jara

import (
	"os"
	"os/exec"
	"regexp"
)

// hostSelfRE is what a launcher path may contain to go unquoted into tmux
// hooks and the forced commands of authorized_keys.
var hostSelfRE = regexp.MustCompile(`^/[A-Za-z0-9/._+-]+$`)

// hostJara is how this host runs its own Jara where nothing sets up a PATH
// for it: tmux hooks, delegated tasks and the forced commands of
// authorized_keys. A direct install's launcher (host_install.go) exports its
// own path as JARA_SELF; in the container, fallback works.
func hostJara(fallback string) string {
	if self := os.Getenv("JARA_SELF"); hostSelfRE.MatchString(self) {
		return self
	}
	return fallback
}

// toolchainCommand runs args through mise, which installs a project's
// toolchain, when the host has it: a direct install may not.
func toolchainCommand(args ...string) []string {
	if _, err := exec.LookPath("mise"); err != nil {
		return args
	}
	return append([]string{"mise", "exec", "--"}, args...)
}

// directInstall reports that this host's Jara runs from a direct install
// rather than the container.
func directInstall() bool { return os.Getenv("JARA_SELF") != "" }

// missingToolCheck tells how to add a tool the host lacks; mise is optional
// on a direct install.
func missingToolCheck(tool string) (check string, required bool) {
	switch {
	case !directInstall():
		return "MISSING " + tool + ": rebuild the environment with this tool", true
	case tool == "mise":
		return "INFO mise not installed: project toolchains (mise.toml, .tool-versions) are not installed automatically", false
	}
	return "MISSING " + tool + ": install it on the host so a login shell finds it, then run jara setup again", true
}
