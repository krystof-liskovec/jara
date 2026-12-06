package jara

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// A direct install runs Jara on a machine without Docker, as the SSH user
// you log in with: this CLI copies itself (or a build for the host's
// platform) to ~/.local/share/jara-host and writes a launcher beside it that
// sets the PATH a login shell has there. A noninteractive SSH session has
// almost no PATH, so clients run the launcher by its path (Remote.Command)
// and the host runs it for itself through JARA_SELF (host_self.go).
//
// There is no container around the agents: they run as that user, with what
// the user can reach, inside each provider's own sandbox.

const directHostDir = ".local/share/jara-host"

// directHostProbe is what installing needs to know about the host.
type directHostProbe struct {
	System, Machine, Home, Path string
	Missing                     []string // tools the install itself needs
}

var directHostPathRE = regexp.MustCompile(`@@JARA-PATH@@(.*?)@@`)

// directHostProbeScript prints the host's platform and home, and the PATH
// of the user's interactive login shell between markers, since a shell's
// startup files may print anything around it. fish prints a list once per
// element; those join with colons.
const directHostProbeScript = `set -u
printf 'system=%s\nmachine=%s\nhome=%s\n' "$(uname -s)" "$(uname -m)" "$HOME"
for tool in gzip mktemp; do command -v "$tool" >/dev/null 2>&1 || printf 'missing=%s\n' "$tool"; done
shell=${SHELL:-/bin/sh}
limit=
if command -v timeout >/dev/null 2>&1; then limit='timeout 20'; fi
$limit "$shell" -lic 'printf "\n@@JARA-PATH@@%s@@\n" "$PATH"' </dev/null 2>/dev/null ||
  $limit "$shell" -lc 'printf "\n@@JARA-PATH@@%s@@\n" "$PATH"' </dev/null 2>/dev/null || true
printf '\n@@JARA-FALLBACK@@%s@@\n' "$PATH"
`

func parseDirectHostProbe(output string) (directHostProbe, error) {
	var p directHostProbe
	var fallback string
	for _, line := range strings.Split(output, "\n") {
		key, value, _ := strings.Cut(strings.TrimRight(line, "\r"), "=")
		switch key {
		case "system":
			p.System = value
		case "machine":
			p.Machine = value
		case "home":
			p.Home = value
		case "missing":
			p.Missing = append(p.Missing, value)
		}
		if rest, ok := strings.CutPrefix(line, "@@JARA-FALLBACK@@"); ok {
			fallback = strings.TrimSuffix(strings.TrimRight(rest, "\r"), "@@")
		}
	}
	var parts []string
	for _, match := range directHostPathRE.FindAllStringSubmatch(output, -1) {
		if match[1] != "" {
			parts = append(parts, match[1])
		}
	}
	p.Path = strings.Join(parts, ":")
	if p.Path == "" {
		p.Path = fallback
	}
	if !strings.HasPrefix(p.Home, "/") || strings.ContainsAny(p.Home, "\x00\n") {
		return p, fmt.Errorf("the host reported no usable home directory")
	}
	if p.Path == "" || strings.ContainsAny(p.Path, "\x00\n") {
		return p, fmt.Errorf("could not read the PATH of a login shell on the host")
	}
	return p, nil
}

func probeDirectHost(r Remote) (directHostProbe, error) {
	cmd := sshCommand(r, false, shellArgs("sh", "-c", directHostProbeScript))
	var out bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, &out, os.Stderr
	if err := cmd.Run(); err != nil {
		return directHostProbe{}, fmt.Errorf("log in to %s: %w", r.Host, err)
	}
	return parseDirectHostProbe(out.String())
}

// directHostLauncher is the launcher script: Jara with the login PATH.
func directHostLauncher(home, path string) string {
	dir := home + "/" + directHostDir
	return "#!/bin/sh\n" +
		"# Written by jara setup (direct install). Runs this host's Jara with the PATH\n" +
		"# a login shell had at install time: install again after changing it.\n" +
		"PATH=" + quote(path) + "\n" +
		"JARA_SELF=" + quote(dir+"/jara") + "\n" +
		"export PATH JARA_SELF\n" +
		"exec " + quote(dir+"/bin/jara") + " \"$@\"\n"
}

// directHostInstallScript installs the binary arriving gzipped on stdin and
// the launcher, links the launcher into ~/.local/bin for interactive logins
// (unless something else is there), keeps the user's processes running
// after logout where systemd allows it, and runs the session janitor as a
// user service. It reports each outcome as key=value.
func directHostInstallScript(home, path string) string {
	dir := home + "/" + directHostDir
	return `set -eu
umask 022
dir=` + quote(dir) + `
mkdir -p "$dir/bin"
tmp=$(mktemp "$dir/bin/.jara.XXXXXX")
trap 'rm -f "$tmp"' EXIT
gzip -dc > "$tmp"
chmod 755 "$tmp"
"$tmp" version >/dev/null
mv -f "$tmp" "$dir/bin/jara"
tmp=$(mktemp "$dir/.jara.XXXXXX")
printf '%s' ` + quote(directHostLauncher(home, path)) + ` > "$tmp"
chmod 755 "$tmp"
mv -f "$tmp" "$dir/jara"
mkdir -p "$HOME/.local/bin"
link=$HOME/.local/bin/jara
if [ ! -e "$link" ] && [ ! -L "$link" ]; then
  ln -s "$dir/jara" "$link" && echo link=yes
elif [ "$(readlink "$link" 2>/dev/null || true)" = "$dir/jara" ]; then
  echo link=yes
else
  echo link=kept
fi
if command -v loginctl >/dev/null 2>&1; then
  loginctl enable-linger "$(id -un)" >/dev/null 2>&1 || true
  linger=$(loginctl show-user "$(id -un)" -p Linger --value 2>/dev/null || true)
  echo "linger=${linger:-no}"
fi
if command -v busctl >/dev/null 2>&1; then
  kill=$(busctl get-property org.freedesktop.login1 /org/freedesktop/login1 org.freedesktop.login1.Manager KillUserProcesses 2>/dev/null || true)
  [ "$kill" != "b true" ] || echo kill-user-processes=yes
fi
if command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
  unit=$HOME/.config/systemd/user/jara-session-janitor.service
  mkdir -p "$HOME/.config/systemd/user"
  printf '%s\n' '[Unit]' 'Description=Jara: end delegated agent sessions left detached' '' \
    '[Service]' "ExecStart=$dir/jara _session-janitor" 'Restart=on-failure' 'RestartSec=60' '' \
    '[Install]' 'WantedBy=default.target' > "$unit"
  if systemctl --user daemon-reload && systemctl --user enable jara-session-janitor.service >/dev/null 2>&1 &&
    systemctl --user restart jara-session-janitor.service; then echo janitor=yes; else echo janitor=no; fi
else
  echo janitor=no
fi
`
}

// installDirectHost installs Jara on r's machine and returns r with the
// launcher as its command. log receives progress and advice.
func installDirectHost(r Remote, log io.Writer) (Remote, error) {
	fmt.Fprintf(log, "Checking %s...\n", r.Host)
	probe, err := probeDirectHost(r)
	if err != nil {
		return r, err
	}
	if len(probe.Missing) > 0 {
		return r, fmt.Errorf("the host needs %s to install Jara", strings.Join(probe.Missing, " and "))
	}
	goos, goarch, goarm, err := hostPlatform(probe.System, probe.Machine)
	if err != nil {
		return r, err
	}
	binary, err := hostBinary(goos, goarch, goarm, log)
	if err != nil {
		return r, err
	}
	fmt.Fprintf(log, "Installing Jara in ~/%s on %s...\n", directHostDir, r.Host)
	cmd := sshCommand(r, false, shellArgs("sh", "-c", directHostInstallScript(probe.Home, probe.Path)))
	var out bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(binary), &out, os.Stderr
	if err = cmd.Run(); err != nil {
		return r, fmt.Errorf("install Jara on %s: %w", r.Host, err)
	}
	reportDirectInstall(out.String(), log)
	r.Command = probe.Home + "/" + directHostDir + "/jara"
	return r, validateRemote(r)
}

func reportDirectInstall(output string, log io.Writer) {
	report := map[string]string{}
	for _, line := range strings.Split(output, "\n") {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			report[key] = value
		}
	}
	if report["link"] == "kept" {
		fmt.Fprintf(log, "~/.local/bin/jara on the host is another Jara; `jara connect` there runs that one. Use ~/%s/jara instead.\n", directHostDir)
	}
	if report["linger"] != "" && report["linger"] != "yes" {
		fmt.Fprintln(log, "Could not keep your processes running without a login session; ask an administrator to run `loginctl enable-linger USER` on the host.")
	}
	if report["kill-user-processes"] == "yes" {
		fmt.Fprintln(log, "WARNING: the host ends a user's processes at logout (KillUserProcesses=yes in logind.conf), which stops conversations when you disconnect.")
	}
	if report["janitor"] != "yes" {
		fmt.Fprintf(log, "No systemd user service: delegated tasks left detached are not ended after a day. Run ~/%s/jara _session-janitor in the background to do that.\n", directHostDir)
	}
}

// askDirectHost asks for the SSH login of the machine to install on.
func askDirectHost(reader *bufio.Reader) (Remote, error) {
	fmt.Println("Jara installs for the SSH user you log in with; agents run as that user. No root, Docker or existing Jara is needed,")
	fmt.Println("but install Git, tmux and Codex (or Claude Code) on the host first, so that a login shell finds them.")
	host, err := askSetup(reader, "Host SSH alias/address", "")
	if err != nil || host == "" {
		return Remote{}, fmt.Errorf("host SSH address is required")
	}
	user, err := askSetup(reader, "SSH login user (blank uses SSH config)", "")
	if err != nil {
		return Remote{}, err
	}
	port, err := askSetupPort(reader, "SSH port (blank uses SSH config/default)")
	if err != nil {
		return Remote{}, err
	}
	identity, err := askSetupKey(reader, "Private SSH key path (blank uses SSH config/agent)")
	if err != nil {
		return Remote{}, err
	}
	r := Remote{Host: host, User: user, Port: port, Identity: identity}
	return r, validateRemote(r)
}

// installDirectHostFromSetup is jara setup's install method.
func installDirectHostFromSetup(reader *bufio.Reader) (Remote, error) {
	r, err := askDirectHost(reader)
	if err != nil {
		return r, err
	}
	fmt.Printf("Ready to copy Jara to ~/%s on %s and link it as ~/.local/bin/jara if that is free.\n", directHostDir, r.Host)
	if ok, err := askYes(reader, "Install Jara on this host now?", false); err != nil || !ok {
		if err == nil {
			err = fmt.Errorf("install cancelled; host was not changed")
		}
		return r, err
	}
	return installDirectHost(r, os.Stdout)
}
