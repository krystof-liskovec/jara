package jara

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// `jara cp install` and `jara worker install` put a control plane or a
// worker in Docker on a host this machine reaches over SSH: they send the
// source bundle this CLI carries, build the image there and start it. The
// control plane's first invite code, for this workstation, comes back.

var dockerTagRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// shQuote quotes s for a POSIX shell.
func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// sshRun runs script with sh on target, giving it stdin.
func sshRun(target, script string, stdin io.Reader, out io.Writer) error {
	cmd := exec.Command("ssh", "-o", "BatchMode=yes", target, "sh -c "+shQuote(script))
	cmd.Stdin, cmd.Stdout = stdin, out
	var stderr bytes.Buffer
	cmd.Stderr = io.MultiWriter(&stderr, os.Stderr)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("on %s: %w", target, err)
	}
	return nil
}

// sendBundle unpacks this CLI's source bundle into dir on target.
func sendBundle(target, dir string) error {
	bundle := deploymentBundle()
	if len(bundle) == 0 {
		return fmt.Errorf("this Jara CLI does not include the source bundle; reinstall it with install.sh")
	}
	fmt.Fprintf(os.Stderr, "Sending Jara's source to %s...\n", target)
	script := `set -eu
d="$HOME/` + dir + `"
rm -rf "$d" && mkdir -p "$d" && cd "$d"
cat > bundle.tar.gz
tar -xzf bundle.tar.gz
command -v docker >/dev/null || { echo "Docker is not installed on this host" >&2; exit 1; }`
	return sshRun(target, script, bytes.NewReader(bundle), io.Discard)
}

// ownerKey reads the public key the owner logs in to the control plane with.
func ownerKey(path string) (string, error) {
	candidates := []string{path}
	if path == "" {
		home, _ := os.UserHomeDir()
		candidates = []string{filepath.Join(home, ".ssh", "id_ed25519.pub"), filepath.Join(home, ".ssh", "id_ecdsa.pub"), filepath.Join(home, ".ssh", "id_rsa.pub")}
	}
	for _, candidate := range candidates {
		data, err := os.ReadFile(candidate)
		key := strings.TrimSpace(string(data))
		if err == nil && (strings.HasPrefix(key, "ssh-") || strings.HasPrefix(key, "ecdsa-")) && !strings.Contains(key, "\n") {
			return key, nil
		}
	}
	return "", fmt.Errorf("no SSH public key found; give one with --key FILE")
}

// InstallControlPlane is `jara cp install TARGET`.
func InstallControlPlane(args []string) error {
	f := flag.NewFlagSet("jara cp install", flag.ContinueOnError)
	port := f.Int("port", 2222, "the host port machines reach the control plane's SSH at")
	address := f.String("address", "", "HOST:PORT machines reach it at (default: the SSH target's host and --port)")
	keyFile := f.String("key", "", "your SSH public key, which logs in as the owner (default: ~/.ssh/id_*.pub)")
	name := f.String("name", "", "this workstation's name in the first invite (default: its hostname)")
	replace := f.Bool("replace", false, "replace a jara-cp container already there (its data volumes stay)")
	target, err := installTarget(f, args, "use jara cp install [USER@]HOST [--port 2222] [--address HOST:PORT] [--key FILE] [--replace]")
	if err != nil {
		return err
	}
	key, err := ownerKey(*keyFile)
	if err != nil {
		return err
	}
	if *address == "" {
		host := target[strings.LastIndex(target, "@")+1:]
		*address = net.JoinHostPort(host, fmt.Sprint(*port))
	}
	if *name == "" {
		*name, _ = os.Hostname()
	}
	if err = sendBundle(target, ".local/share/jara-install/cp"); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Building and starting the control plane...")
	script := `set -eu
cd "$HOME/.local/share/jara-install/cp"
docker build -q -f deploy/cp/Dockerfile -t jara-cp . >/dev/null
if docker container inspect jara-cp >/dev/null 2>&1; then
  if [ ` + shQuote(fmt.Sprint(*replace)) + ` = true ]; then docker rm -f jara-cp >/dev/null
  else echo "a jara-cp container is already there; --replace replaces it (its data stays)" >&2; exit 3; fi
fi
keys="$HOME/.config/jara-cp/authorized_keys"
mkdir -p "$(dirname "$keys")" && printf '%s\n' ` + shQuote(key) + ` > "$keys" && chmod 600 "$keys"
docker run -d --name jara-cp --restart unless-stopped -p ` + shQuote(fmt.Sprintf("%d:22", *port)) + ` \
  -e JARA_CP_ADDRESS=` + shQuote(*address) + ` -v jara-cp:/var/lib/jara-cp -v jara-cp-ssh:/var/lib/jara-ssh \
  -v "$keys:/run/secrets/authorized_keys:ro" jara-cp >/dev/null
for _ in $(seq 120); do docker exec jara-cp test -S /var/lib/jara-cp/cp.sock 2>/dev/null && break; sleep 0.5; done
echo "Host key:"
docker exec jara-cp sh -c 'for k in /var/lib/jara-ssh/ssh_host_*_key.pub; do ssh-keygen -lf "$k"; done'
docker exec -u cp -e JARA_CP_HOME=/var/lib/jara-cp jara-cp jara cp invite --client --name ` + shQuote(*name)
	var out bytes.Buffer
	if err = sshRun(target, script, nil, io.MultiWriter(os.Stdout, &out)); err != nil {
		return err
	}
	fmt.Printf("\nThe control plane runs on %s at %s. Join this workstation with the code above: jara join CODE\n", target, *address)
	fmt.Printf("Then: jara worker install HOST --code CODE for each worker (codes from: ssh -p %d cp@%s jara cp invite --worker).\n",
		*port, (*address)[:strings.LastIndex(*address, ":")])
	return nil
}

// InstallWorker is `jara worker install TARGET --code CODE`.
func InstallWorker(args []string) error {
	f := flag.NewFlagSet("jara worker install", flag.ContinueOnError)
	code := f.String("code", "", "the code from jara cp invite --worker (not needed to --replace a worker that joined)")
	name := f.String("name", "", "the worker's name (default: the invite's)")
	container := f.String("container", "jara-worker", "the container's name, for several workers on one host")
	codex := f.String("codex-version", "latest", "the Codex CLI version to install")
	claude := f.String("claude-version", "latest", "the Claude Code version to install")
	replace := f.Bool("replace", false, "replace a container of that name already there (its volumes stay)")
	target, err := installTarget(f, args, "use jara worker install [USER@]HOST --code CODE [--name N] [--container NAME] [--replace]")
	if err != nil {
		return err
	}
	if *code != "" && !strings.HasPrefix(*code, "jara2.") || *code == "" && !*replace {
		return fmt.Errorf("give the worker's invite code with --code (from jara cp invite --worker), or --replace an installed worker")
	}
	if !dockerTagRE.MatchString(*container) {
		return fmt.Errorf("--container may use lowercase letters, digits, ., _ and -")
	}
	if err = sendBundle(target, ".local/share/jara-install/worker"); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Building the worker image (the agent CLIs download now)...")
	script := `set -eu
cd "$HOME/.local/share/jara-install/worker"
docker build -q -f deploy/worker/Dockerfile --build-arg CODEX_VERSION=` + shQuote(*codex) + ` \
  --build-arg CLAUDE_CODE_VERSION=` + shQuote(*claude) + ` -t jara-worker . >/dev/null
c=` + shQuote(*container) + `
if docker container inspect "$c" >/dev/null 2>&1; then
  # A stop drains the worker: its sessions hand over before it exits.
  if [ ` + shQuote(fmt.Sprint(*replace)) + ` = true ]; then docker stop -t 30 "$c" >/dev/null 2>&1 || true; docker rm -f "$c" >/dev/null
  else echo "a container $c is already there; --replace replaces it (its volumes stay)" >&2; exit 3; fi
fi
seccomp="$HOME/.config/jara-worker/codex-seccomp.json"
mkdir -p "$(dirname "$seccomp")" && cp deploy/seccomp/codex.json "$seccomp"
docker run -d --name "$c" --restart unless-stopped --stop-timeout 30 --init \
  --security-opt seccomp="$seccomp" --security-opt apparmor=unconfined \
  -e JARA_JOIN_CODE=` + shQuote(*code) + ` -e JARA_WORKER_NAME=` + shQuote(*name) + ` \
  -v "$c-state:/var/lib/jara" -v "$c-home:/home/agent" jara-worker >/dev/null
for _ in $(seq 60); do
  if docker exec "$c" jara worker status >/dev/null 2>&1; then echo "joined"; exit 0; fi
  [ "$(docker inspect -f '{{.State.Running}}' "$c")" = true ] || break
  sleep 1
done
docker logs --tail 20 "$c" >&2; exit 1`
	if err = sshRun(target, script, nil, io.Discard); err != nil {
		return err
	}
	fmt.Printf("The worker on %s joined the control plane; jara cp machines lists it.\n", target)
	return nil
}

func installTarget(f *flag.FlagSet, args []string, usage string) (string, error) {
	target := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		target, args = args[0], args[1:]
	}
	if err := f.Parse(args); err != nil {
		return "", err
	}
	if target == "" || f.NArg() > 0 || strings.ContainsAny(target, " \t'\"") {
		return "", fmt.Errorf("%s", usage)
	}
	return target, nil
}
