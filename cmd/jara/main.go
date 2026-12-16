package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"krystof.liskovec/jara/internal/buildinfo"
	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/jara"
	"krystof.liskovec/jara/internal/machine"
	"krystof.liskovec/jara/internal/wire"
)

func main() {
	machine.SessionHost = jara.WorkerHost{}
	machine.ClientHost = jara.ClientHost{}
	machine.WatchSleep = jara.WatchSleep
	machine.ReloadDaemon = jara.ReloadDaemon
	machine.Jara1.Settings, machine.Jara1.Folders = jara.Jara1Settings, jara.Jara1Folders
	controlplane.RunWindow = jara.RunWindow
	controlplane.QuitError = jara.ErrUIQuit
	machine.RunWindow = jara.RunWindow
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, jara.ErrUIQuit) {
			os.Exit(130)
		}
		fmt.Fprintln(os.Stderr, "jara:", err)
		os.Exit(1)
	}
}

// run sends the v2 commands (control plane and machines) to their packages
// and everything else to v1.
func run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "cp", "_link", "_authorized-keys":
			if len(args) > 1 && args[0] == "cp" && args[1] == "install" {
				return jara.InstallControlPlane(args[2:])
			}
			return controlplane.Main(args)
		case "_join": // v1's `jara _join ID` takes no flags
			if len(args) > 1 && strings.HasPrefix(args[1], "--") {
				return controlplane.Main(args)
			}
		case "worker":
			if len(args) > 1 && args[1] == "install" {
				return jara.InstallWorker(args[2:])
			}
			return machine.WorkerCommand(args[1:])
		case "_version": // what an update checks a downloaded binary with
			fmt.Println(buildinfo.Version())
			return nil
		case "_git-credential": // the Git credential helper machines add
			return machine.GitCredential(args[1:])
		case "_git-stream":
			return machine.GitStream(args[1:])
		case "client":
			return machine.ClientCommand(args[1:])
		case "join":
			if len(args) > 1 && strings.HasPrefix(args[1], wire.InvitePrefix) {
				return machine.JoinCommand(args[1:])
			}
		}
	}
	// On a client, the current folder's sessions go through the control
	// plane; v1 serves a machine that never joined one.
	if (len(args) == 0 || machine.FolderCommands[args[0]] || strings.HasPrefix(args[0], "--on") || args[0] == "--yes") && machine.IsClient() {
		return machine.OpenFolderCommand(args)
	}
	return jara.Run(args)
}
