package machine

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/term"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/termout"
)

// On a client, `jara` in a folder opens the folder's workspace through the
// control plane: in the folder itself unless it runs elsewhere now. A
// folder that is not a workspace yet is added first, once the owner agrees.

// IsClient reports whether this machine joined a control plane as a client.
func IsClient() bool {
	c, err := Load(Dir())
	return err == nil && c.Role == "client"
}

// FolderCommands are the commands a client serves for the current folder.
var FolderCommands = map[string]bool{"open": true, "new": true, "resume": true}

// OpenFolderCommand is `jara [open|new|resume] [--on WORKER|here]` on a
// client, for the current folder.
func OpenFolderCommand(args []string) error {
	action := "open"
	if len(args) > 0 && FolderCommands[args[0]] {
		action, args = args[0], args[1:]
	}
	if action == "open" && len(args) > 0 && !strings.HasPrefix(args[0], "--") {
		return openNamed(Dir(), args)
	}
	f := flag.NewFlagSet("jara "+action, flag.ContinueOnError)
	on := f.String("on", "", "start or move it to this machine, or here")
	yes := f.Bool("yes", false, "add the folder as a workspace without asking")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() > 0 {
		return termout.Usage("jara " + action + " [--on WORKER|here] [--yes]")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	dir := Dir()
	if done, err := prepareWindow(dir); done || err != nil {
		return err
	}
	added, err := folderWorkspace(dir, cwd, *yes, os.Stdin, os.Stderr)
	if err != nil {
		return err
	}
	tellNotices(dir, os.Stderr)
	if RunWindow == nil {
		return fmt.Errorf("this build of Jara has no chat interface")
	}
	conn, err := OpenWindow(dir, added.Workspace, *on)
	if err != nil {
		return err
	}
	reconnect := func() (net.Conn, error) { return Window(dir, added.Workspace, false) }
	shareBackend(dir)
	return RunWindow(conn, reconnect, "", action == "new")
}

// prepareWindow runs before a window opens on a client: it offers the Jara
// release the control plane has, asks about the owner's own newer agents,
// installs the agent versions the control plane runs, and waits while an
// update restarts the swarm. done means Jara should exit (it updated).
func prepareWindow(dir string) (done bool, err error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return false, nil
	}
	out := termout.Stderr()
	if installed, updateErr := offerUpdate(dir, os.Stdin, os.Stderr, time.Now()); updateErr != nil {
		out.Warn("The update failed: %v", updateErr)
	} else if installed {
		out.Hint("Run `jara` again to use it.")
		return true, nil
	}
	if err = offerNewerAgents(dir, os.Stdin, os.Stderr, time.Now()); err != nil {
		out.Warn("The agent update failed: %v", err)
	}
	if err = syncClientAgents(dir, os.Stderr); err != nil {
		out.Warn("Could not fetch the control plane's agents: %v", err)
		out.Hint("Sessions here run your own for now.")
	}
	return false, waitForUpdate(dir)
}

// folderWorkspace finds the workspace this client added for the folder at
// path (or one containing it), adding the folder when there is none.
func folderWorkspace(dir, path string, yes bool, in io.Reader, out io.Writer) (Added, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return Added{}, err
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	p := termout.New(out)
	best := Added{}
	for _, a := range folders(dir) {
		if within(path, a.Path) && len(a.Path) > len(best.Path) {
			best = a
		}
	}
	if best.Workspace != "" {
		return best, nil
	}
	root := path
	if top, err := checkpoint.Git(path, "rev-parse", "--show-toplevel"); err == nil {
		root = top
	}
	if home, _ := os.UserHomeDir(); root == home || root == "/" {
		return Added{}, termout.Fail(root+" is not a workspace",
			"Run `jara` in a project's folder, or open a workspace with `jara open WORKSPACE`")
	}
	if !yes {
		file, ok := in.(*os.File)
		if !ok || !term.IsTerminal(int(file.Fd())) {
			return Added{}, termout.Fail(root+" is not a workspace yet", "Add it with `jara add`, or run `jara --yes`")
		}
		p.Info("%s is not a workspace yet.", root)
		p.Ask("Add it to the control plane as it is now, with its earlier conversations? [Y/n]")
		answer, _ := bufio.NewReader(in).ReadString('\n')
		if answer = strings.ToLower(strings.TrimSpace(answer)); answer != "" && answer != "y" && answer != "yes" {
			return Added{}, errors.New("not added")
		}
	}
	added, err := Add(dir, AddOptions{Path: root})
	if err != nil {
		return Added{}, err
	}
	if added.Offline {
		p.Success("Added %s as %s while offline; the control plane learns of it at the next link", root, added.Name)
		return added, nil
	}
	p.Success("Added %s as %s", root, added.Name)
	if hint := added.siblingsHint(); hint != "" {
		p.Hint(hint)
	}
	return added, nil
}

// within reports whether path is root or inside it.
func within(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}
