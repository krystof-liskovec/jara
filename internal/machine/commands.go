package machine

import (
	"flag"
	"fmt"
	"net"
	"os"
	"strings"

	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/wire"
)

// Hooks the jara package fills in for the client's link service.
var (
	InstallService   func() error // install and start the user service that keeps the link
	UninstallService func() error // stop and remove it, handing its sessions to workers
	ServiceStatus    func()       // print whether that service runs
)

// Command runs one of a joined machine's own commands (`jara add`, `jara
// status`, …). handled is false for a command it does not know.
func Command(args []string) (handled bool, err error) {
	if len(args) == 0 {
		return false, nil
	}
	dir := Dir()
	switch args[0] {
	case "status":
		return true, statusCommand(dir)
	case "add":
		return true, addCommand(dir, args[1:])
	case "serve":
		return true, serveCommand(dir, args[1:])
	case "update":
		if err = UpdateClient(dir, os.Stdout); err != nil {
			return true, err
		}
		return true, UpdateAgents(dir, os.Stdout)
	case "shell", "forward":
		return true, accessCommand(dir, args[0], args[1:])
	case "workspaces":
		return true, workspacesCommand(dir)
	case "auth":
		return true, authCommand(dir, args[1:])
	case "leave":
		return true, leaveCommand(dir, args[1:])
	case "_health": // a container health check: the link is up
		return true, healthCommand(dir)
	}
	return false, nil
}

// statusCommand is `jara status`: what this machine joined and, on a
// client, whether its link service runs.
func statusCommand(dir string) error {
	c, err := Load(dir)
	if err != nil {
		return err
	}
	out := termout.Stdout()
	key := keyPath(dir)
	if !fileExists(key) {
		key += out.Paint(termout.Red, " (missing)")
	}
	out.Heading(c.Name)
	out.Info("  Role           %s", c.Role)
	out.Info("  Machine id     %s", c.MachineID)
	out.Info("  Control plane  %s@%s", c.User, strings.Join(c.Addresses, ", "))
	out.Info("  Key            %s", key)
	if c.Role == "client" {
		if Serves(dir) {
			out.Info("  Serves         as a worker too (`jara serve off` stops it)")
		}
		fmt.Println()
		if ServiceStatus != nil {
			ServiceStatus()
		}
	}
	return nil
}

func workspacesCommand(dir string) error {
	list, err := Workspaces(dir)
	if err != nil {
		return err
	}
	out := termout.Stdout()
	if len(list) == 0 {
		out.Info("No workspaces yet.")
		out.Hint("Make one of a project's folder with `jara add`")
		return nil
	}
	table := out.Table("WORKSPACE", "MACHINE", "SESSION")
	for _, w := range list {
		where := "-"
		if w.Machine != "" {
			where = w.Machine
		}
		table.Row(w.Name, where, w.Session)
	}
	table.Flush()
	return nil
}

// openNamed is `jara open WORKSPACE [--on MACHINE|here]`, or `jara open -`
// to choose one: a chat window on a workspace wherever the folder is. One
// not running starts in this client's folder for it, if any, or on a
// worker; --on moves it.
func openNamed(dir string, args []string) error {
	workspace, rest := args[0], args[1:]
	f := flag.NewFlagSet("jara open", flag.ContinueOnError)
	on := f.String("on", "", "start or move it to this machine, or here")
	if err := f.Parse(rest); err != nil {
		return err
	}
	if f.NArg() > 0 {
		return termout.Usage("jara open [WORKSPACE|-] [--on MACHINE|here]")
	}
	if workspace == "-" {
		list, err := Workspaces(dir)
		if err != nil {
			return err
		}
		if workspace, err = controlplane.ChooseWorkspace(os.Stdin, os.Stderr, list); err != nil {
			return err
		}
	}
	if RunWindow == nil {
		return fmt.Errorf("this build of Jara has no chat interface")
	}
	if done, err := prepareWindow(dir); done || err != nil {
		return err
	}
	tellNotices(dir, os.Stderr)
	conn, err := OpenWindow(dir, workspace, *on)
	if err != nil {
		return err
	}
	shareBackend(dir)
	return RunWindow(conn, func() (net.Conn, error) { return Window(dir, workspace, false) }, "", false)
}

// healthCommand succeeds when this machine's link to the control plane is
// up: the control plane answers through it.
func healthCommand(dir string) error {
	c, err := Load(dir)
	if err != nil {
		return err
	}
	if _, err = askControlPlane[wire.UpdateStatus](dir, localRequest{Action: wire.MethodUpdateStatus}); err != nil {
		return err
	}
	termout.Stdout().Success("%s is linked to the control plane", c.Name)
	return nil
}
