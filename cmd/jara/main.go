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
		case "client":
			return machine.ClientCommand(args[1:])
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

  jara [open|new|resume]                  a chat window on the current folder's workspace
                                          (on a client; jara client add makes one)
  jara cp install [USER@]HOST             set up a control plane in Docker there, over SSH
  jara cp ...                             the control plane's own commands (on its host)
  jara worker install [USER@]HOST --code CODE
                                          set up a worker in Docker there, over SSH
  jara join CODE                          join a control plane with an invite code
  jara client ...                         this workstation as a client
  jara worker ...                         this machine as a worker
  jara daemon install|uninstall|status|reload
                                          the service that keeps a client's link
  jara version

Run jara cp, jara client or jara worker alone for their commands.
`
