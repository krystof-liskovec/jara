package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"krystof.liskovec/jara/deploy"
	"krystof.liskovec/jara/internal/buildinfo"
	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/jara"
	"krystof.liskovec/jara/internal/machine"
)

func main() {
	machine.SessionHost = jara.WorkerHost{}
	machine.ClientHost = jara.ClientHost{}
	machine.ReloadDaemon = jara.ReloadDaemon
	machine.InstallService = jara.InstallDaemon
	machine.ServiceStatus = jara.DaemonStatus
	machine.WatchSleep = machine.WatchLogindSleep
	controlplane.RunWindow = jara.RunWindow
	controlplane.QuitError = jara.ErrUIQuit
	controlplane.LauncherBehind = jara.SetLauncherBehind
	machine.RunWindow = jara.RunWindow
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, jara.ErrUIQuit) {
			os.Exit(130)
		}
		fmt.Fprintln(os.Stderr, "jara:", err)
		os.Exit(1)
	}
}

// run sends each command to the package that serves it.
func run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "cp", "_link", "_authorized-keys", "_join":
			if len(args) > 1 && args[0] == "cp" && args[1] == "install" {
				return jara.InstallControlPlane(args[2:])
			}
			return controlplane.Main(args)
		case "worker":
			if len(args) > 1 && args[1] == "install" {
				return jara.InstallWorker(args[2:])
			}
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
			fmt.Print(usage)
			return nil
		}
	}
	if handled, err := machine.Command(args); handled {
		return err
	}
	// On a client, the current folder's sessions go through the control plane.
	if (len(args) == 0 || machine.FolderCommands[args[0]] || strings.HasPrefix(args[0], "--on") || args[0] == "--yes") && machine.IsClient() {
		return machine.OpenFolderCommand(args)
	}
	if err := jara.Run(args); !errors.Is(err, jara.ErrNotHere) {
		return err
	}
	if len(args) == 0 || machine.FolderCommands[args[0]] {
		return errors.New("this machine has not joined a control plane: run jara join CODE with a code from jara cp invite --client, or set one up with jara cp install HOST")
	}
	return fmt.Errorf("unknown command %q; see jara help", args[0])
}

const usage = `jara: agent sessions run by a control plane on its workers and clients

On a client:
  jara [new|resume] [--on MACHINE|here]   a chat window on this folder's workspace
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
  jara update                             install the release the control plane offers

Any machine:
  jara join CODE [--name N] [--replace]   join a control plane with an invite code; a
                                          client also installs the service keeping its link
  jara status                             what this machine joined, and its link
  jara version

Setting up:
  jara cp install [USER@]HOST             a control plane in Docker there, over SSH
  jara worker install [USER@]HOST --code CODE
                                          a worker in Docker there, over SSH
  jara cp ...                             the control plane's own commands, on its host
  jara worker ...                         a worker's own commands
`
