package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"krystof.liskovec/jara/deploy"
	"krystof.liskovec/jara/internal/buildinfo"
	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/jara"
	"krystof.liskovec/jara/internal/machine"
	"krystof.liskovec/jara/internal/termout"
)

func main() {
	machine.SessionHost = jara.WorkerHost{}
	machine.ClientHost = jara.ClientHost{}
	machine.ReloadDaemon = jara.ReloadDaemon
	machine.InstallService = jara.InstallDaemon
	machine.UninstallService = jara.UninstallDaemon
	machine.ServiceStatus = jara.DaemonStatus
	machine.WatchSleep = machine.WatchLogindSleep
	machine.AgentsInUse = jara.AgentLaunchersInUse
	controlplane.RunWindow = jara.RunWindow
	controlplane.QuitError = jara.ErrUIQuit
	controlplane.LauncherBehind = jara.SetLauncherBehind
	machine.LauncherBehind = jara.SetLauncherBehind
	machine.WentBack = jara.WentBack
	machine.RunWindow = func(conn net.Conn, reconnect func() (net.Conn, error), conversation string, newConversation bool) error {
		linkLatency := func() (time.Duration, error) { return machine.LinkLatency(machine.Dir()) }
		return jara.RunLinkedWindow(conn, reconnect, conversation, newConversation, linkLatency)
	}
	if err := dispatch(os.Args); err != nil && !errors.Is(err, flag.ErrHelp) { // flag printed the help
		if errors.Is(err, jara.ErrUIQuit) {
			os.Exit(130)
		}
		termout.Stderr().Failed(err)
		os.Exit(1)
	}
}

// dispatch runs the control plane's commands when this binary is started as
// jara-cp (a link to it), and jara's own otherwise.
func dispatch(argv []string) error {
	if filepath.Base(argv[0]) == "jara-cp" {
		return controlplane.Main(argv[1:])
	}
	return run(argv[1:])
}

// run sends each command to the package that serves it.
func run(args []string) error {
	if len(args) > 0 {
		if handled, err := controlplane.Internal(args); handled {
			return err
		}
		if helped(args) {
			return nil
		}
		switch args[0] {
		case "worker":
			return machine.WorkerCommand(args[1:])
		case "join":
			return machine.JoinCommand(args[1:])
		case "version", "--version", "_version": // _version: what an update checks a binary with
			fmt.Println(buildinfo.Version())
			return nil
		case "_worker-image": // what a worker image is stamped with as it is built
			fmt.Println(deploy.WorkerImageRevision())
			return nil
		case "_git-credential": // the Git credential helper machines add
			return machine.GitCredential(args[1:])
		case "_git-stream":
			return machine.GitStream(args[1:])
		case "help", "--help", "-h":
			termout.Stdout().Help(usage)
			return nil
		}
	}
	if handled, err := machine.Command(args); handled {
		return err
	}
	// On a client, the launcher, and the current folder's sessions, go
	// through the control plane.
	if len(args) == 0 && machine.IsClient() {
		return machine.LauncherCommand()
	}
	if (len(args) == 0 || machine.FolderCommands[args[0]] || strings.HasPrefix(args[0], "--on") || args[0] == "--yes") && machine.IsClient() {
		return machine.OpenFolderCommand(args)
	}
	if err := jara.Run(args); !errors.Is(err, jara.ErrNotHere) {
		return err
	}
	if len(args) == 0 || machine.FolderCommands[args[0]] {
		return termout.Fail("This machine has not joined a control plane yet",
			"Get an invite code on the control plane's host:  `jara-cp invite --client`",
			"Then join with it here:                          `jara join CODE`",
			"",
			"No control plane yet? deploy/README.md sets one up with Docker Compose.")
	}
	return termout.Fail(fmt.Sprintf("Unknown command %q", args[0]), "See `jara help`")
}

const usage = `jara: agent sessions run by a control plane on its workers and clients

On a client:
  jara                                    in a project's folder: a new conversation there
                                          (Left goes on to the launcher); elsewhere the
                                          launcher: workspaces, conversations, machines
  jara open|new|resume [--on MACHINE|here]
                                          this folder's workspace: its current, a new,
                                          or an earlier conversation
  jara open WORKSPACE|- [--on MACHINE|here]
                                          a chat window on any workspace (-: choose one)
  jara add [PATH] [--name N] [--labels a,b]
                                          make a folder a workspace, as it is now
  jara workspaces                         the control plane's workspaces
  jara serve [on|off]                     also serve as a worker: picked workspaces run
                                          here, new ones start in its Git checkouts, and
                                          the owner reaches its shell and ports
  jara shell MACHINE                      a login shell on a worker or serving client
  jara forward MACHINE PORT [LOCAL_PORT]  its loopback port at 127.0.0.1 here
  jara update                             install the Jara release the control plane offers

Any machine:
  jara join CODE [--name N] [--replace]   join a control plane with an invite code; a
                                          client also installs the service keeping its link
  jara status                             what this machine joined, and its link
  jara leave [--yes] [--force]            leave the control plane and delete Jara's data here
  jara auth claude                        sign Claude in with this machine's browser; the
                                          control plane keeps the token for every session
  jara version

Setting up (deploy/README.md: Docker Compose or systemd on each host):
  jara-cp ...                             the control plane's own commands, on its host
  jara worker ...                         a worker's own commands
`
