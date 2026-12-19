package controlplane

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/termout"
)

// workspaceAdmin serves the workspace commands of AdminRequest.
func (s *Server) workspaceAdmin(ctx context.Context, r AdminRequest, a *AdminAnswer) error {
	switch r.Command {
	case "workspace-add":
		if r.Origin == "" {
			return fmt.Errorf("a workspace needs a Git origin for now")
		}
		w, err := s.store.CreateWorkspace(ctx, cpstore.Workspace{Name: r.Name, Kind: cpstore.KindGit,
			Origin: r.Origin, Branch: r.Branch, Labels: r.Labels}, "owner")
		if err != nil {
			return err
		}
		status, err := s.workspaceStatus(ctx, w)
		a.Workspaces = []WorkspaceStatus{status}
		return err
	case "workspaces":
		list, err := s.store.Workspaces(ctx)
		if err != nil {
			return err
		}
		for _, w := range list {
			status, err := s.workspaceStatus(ctx, w)
			if err != nil {
				return err
			}
			a.Workspaces = append(a.Workspaces, status)
		}
		return nil
	case "open":
		o := openOptions{On: r.On}
		if client := s.clientNamed(ctx, r.On); client != nil {
			o = openOptions{Client: client} // in the client's own folder
		}
		status, err := s.open(ctx, r.Target, o)
		if err != nil {
			return err
		}
		a.Workspaces = []WorkspaceStatus{status}
		if r.Prompt == "" {
			return nil
		}
		conn, err := s.attach(ctx, r.Target)
		if err != nil {
			return err
		}
		defer conn.Close()
		a.Reply, err = runPrompt(ctx, conn, r.Prompt)
		return err
	case "workspace-delete":
		w, err := s.store.Workspace(ctx, r.Target)
		if err != nil {
			return notFound(err, "workspace", r.Target)
		}
		if err = s.store.DeleteWorkspace(ctx, w.ID, "owner"); err != nil {
			return err
		}
		_, err = s.purgeWorkspace(ctx, w.ID)
		return err
	case "stop":
		return s.stop(ctx, r.Target)
	case "workspace-branch":
		w, err := s.branchWorkspace(ctx, r.Target, r.Name)
		if err != nil {
			return err
		}
		status, err := s.workspaceStatus(ctx, w)
		a.Workspaces = []WorkspaceStatus{status}
		return err
	}
	return fmt.Errorf("unknown command %q", r.Command)
}

func workspacesCommand(home string, args []string) error {
	if (len(args) == 2 || len(args) == 3) && args[0] == "branch" {
		r := AdminRequest{Command: "workspace-branch", Target: args[1]}
		if len(args) == 3 {
			r.Name = args[2]
		}
		a, err := Admin(home, r)
		if err != nil {
			return err
		}
		w := a.Workspaces[0]
		out := termout.Stdout()
		out.Success("Made %s from %s's latest checkpoint, on the branch %s", w.Name, args[1], w.Branch)
		out.Hint("Start it with `jara cp open " + w.Name + "`")
		return nil
	}
	if len(args) >= 2 && args[0] == "delete" {
		return deleteWorkspaceCommand(home, args[1:], os.Stdin)
	}
	if len(args) > 0 && args[0] == "add" {
		f := flag.NewFlagSet("jara cp workspaces add", flag.ContinueOnError)
		branch := f.String("branch", "", "the branch to work on (default: the origin's)")
		labels := f.String("labels", "", "comma-separated labels a worker needs to run it")
		var positional []string
		rest := args[1:]
		for len(rest) > 0 {
			if err := f.Parse(rest); err != nil {
				return err
			}
			if f.NArg() == 0 {
				break
			}
			positional, rest = append(positional, f.Arg(0)), f.Args()[1:]
		}
		if len(positional) != 2 {
			return termout.Usage("jara cp workspaces add NAME ORIGIN [--branch B] [--labels a,b]")
		}
		a, err := Admin(home, AdminRequest{Command: "workspace-add", Name: positional[0], Origin: positional[1],
			Branch: *branch, Labels: splitList(*labels)})
		if err != nil {
			return err
		}
		termout.Stdout().Success("Added the workspace %s (%s)", a.Workspaces[0].Name, a.Workspaces[0].ID)
		return nil
	}
	if len(args) != 0 {
		return termout.Usage("jara cp workspaces [add NAME ORIGIN | branch NAME [NEW] | delete NAME [--yes]]")
	}
	a, err := Admin(home, AdminRequest{Command: "workspaces"})
	if err != nil {
		return err
	}
	out := termout.Stdout()
	if len(a.Workspaces) == 0 {
		out.Info("No workspaces yet.")
		out.Hint("Add one with `jara cp workspaces add NAME ORIGIN`")
		return nil
	}
	table := out.Table("NAME", "ORIGIN", "LABELS", "MACHINE", "EPOCH", "LEASE", "SESSION")
	for _, ws := range a.Workspaces {
		machine, epoch, lease := "-", "-", "-"
		if ws.Lease != nil {
			machine, epoch, lease = ws.Machine, fmt.Sprint(ws.Lease.Epoch), ws.Lease.State
			if ws.Lease.Active() && !ws.Linked {
				machine += " (away)"
			}
		}
		table.Row(ws.Name, ws.Origin, dash(strings.Join(ws.Labels, ",")), machine, epoch, lease, dash(ws.Session))
	}
	table.Flush()
	return nil
}

func openCommand(home string, args []string) error {
	f := flag.NewFlagSet("jara cp open", flag.ContinueOnError)
	on := f.String("on", "", "the worker to run it on (default: placement picks)")
	prompt := f.String("prompt", "", "run one turn with this prompt and print the answer")
	var name string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name, args = args[0], args[1:]
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	if name == "" && f.NArg() == 1 {
		name = f.Arg(0)
	} else if name == "" || f.NArg() != 0 {
		return termout.Usage("jara cp open WORKSPACE [--on WORKER] [--prompt TEXT]")
	}
	a, err := Admin(home, AdminRequest{Command: "open", Target: name, On: *on, Prompt: *prompt})
	if len(a.Workspaces) == 1 && a.Workspaces[0].Lease != nil {
		ws := a.Workspaces[0]
		termout.Stdout().Success("%s runs on %s (epoch %d)", ws.Name, ws.Machine, ws.Lease.Epoch)
	}
	if err != nil {
		return err
	}
	if a.Reply != "" {
		fmt.Println(a.Reply)
	}
	return nil
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// deleteWorkspaceCommand is jara cp workspaces delete NAME [--yes]: it asks
// first, as the workspace's conversations and checkpoints go with it.
func deleteWorkspaceCommand(home string, args []string, in *os.File) error {
	name, yes := args[0], len(args) == 2 && args[1] == "--yes"
	if len(args) > 2 || (len(args) == 2 && !yes) {
		return termout.Usage("jara cp workspaces delete NAME [--yes]")
	}
	out := termout.Stdout()
	if !yes {
		if !term.IsTerminal(int(in.Fd())) {
			return termout.Fail("Deleting "+name+" removes its conversations and checkpoints for good",
				"Confirm with `jara cp workspaces delete "+name+" --yes`")
		}
		out.Ask("Delete %s with its conversations and checkpoints? They cannot be recovered. [y/N]", name)
		answer, _ := bufio.NewReader(in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			out.Info("Kept it.")
			return nil
		}
	}
	if _, err := Admin(home, AdminRequest{Command: "workspace-delete", Target: name}); err != nil {
		return err
	}
	out.Success("Deleted %s with its conversations and checkpoints", name)
	return nil
}
