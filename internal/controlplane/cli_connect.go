package controlplane

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/tui"
	"krystof.liskovec/jara/internal/wire"
)

// connectCommand is `jara cp connect [WORKSPACE]`: a window on a workspace,
// started on a worker when it is not running. Phone keys run it.
func connectCommand(home string, args []string) error {
	f := flag.NewFlagSet("jara cp connect", flag.ContinueOnError)
	f.StringVar(&home, "home", home, "the control plane's data directory")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() > 1 {
		return termout.Usage("jara cp connect [WORKSPACE]")
	}
	workspace := f.Arg(0)
	if interactive() {
		if err := waitForUpdate(home); err != nil {
			return err
		}
	}
	if workspace == "" && interactive() {
		return launch(home)
	}
	if workspace == "" {
		a, err := Admin(home, AdminRequest{Command: "workspaces"})
		if err != nil {
			return err
		}
		var infos []wire.WorkspaceInfo
		for _, ws := range a.Workspaces {
			info := wire.WorkspaceInfo{ID: ws.ID, Name: ws.Name, Session: ws.Session}
			if ws.Lease != nil && ws.Lease.Active() {
				info.Machine = ws.Machine
			}
			infos = append(infos, info)
		}
		if workspace, err = ChooseWorkspace(os.Stdin, os.Stderr, infos); err != nil {
			return err
		}
	}
	return runWindow(func(open bool) (net.Conn, error) { return Window(home, workspace, open) }, "", false)
}

// waitForUpdate shows a waiting screen while the control plane upgrades
// itself or workers restart into an update; Esc stops waiting.
func waitForUpdate(home string) error {
	check := func() (bool, string, error) {
		a, err := Admin(home, AdminRequest{Command: "update-status"})
		switch {
		case err != nil && upgradingNow(home):
			return false, "The control plane is upgrading itself", nil
		case err == nil && a.Value != "":
			return false, "Updating " + strings.ReplaceAll(a.Value, ",", ", "), nil
		}
		return true, "", nil
	}
	done, message, _ := check()
	if done {
		return nil
	}
	err := tui.Wait("update", message+": please wait", 2*time.Second, check, tui.Options{})
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// upgradingNow says whether the control plane stopped to upgrade itself
// in the last few minutes.
func upgradingNow(home string) bool {
	info, err := os.Stat(filepath.Join(home, "upgrading"))
	return err == nil && time.Since(info.ModTime()) < 3*time.Minute
}

// runWindow runs the interface on the window dial opens, reconnecting
// without starting the workspace again.
func runWindow(dial func(open bool) (net.Conn, error), conversation string, newConversation bool) error {
	if RunWindow == nil {
		return fmt.Errorf("this build of Jara has no chat interface")
	}
	conn, err := dial(true)
	if err != nil {
		return err
	}
	return RunWindow(conn, func() (net.Conn, error) { return dial(false) }, conversation, newConversation)
}

// ChooseWorkspace asks which workspace to open.
func ChooseWorkspace(in io.Reader, out io.Writer, list []wire.WorkspaceInfo) (string, error) {
	if len(list) == 0 {
		return "", termout.Fail("No workspaces yet", "Add one with `jara add` in a project's folder, or `jara cp workspaces add NAME ORIGIN`")
	}
	p := termout.New(out)
	for i, w := range list {
		where := "not running"
		if w.Machine != "" {
			where = "on " + w.Machine
			if w.Session != "" {
				where += ", " + w.Session
			}
		}
		fmt.Fprintf(out, "%3d  %s %s\n", i+1, w.Name, p.Paint(termout.Dim, "("+where+")"))
	}
	reader := bufio.NewReader(in)
	for {
		p.Ask("Workspace [1-%d]:", len(list))
		line, err := reader.ReadString('\n')
		answer := strings.TrimSpace(line)
		if n, convErr := strconv.Atoi(answer); convErr == nil && n >= 1 && n <= len(list) {
			return list[n-1].Name, nil
		}
		for _, w := range list {
			if answer != "" && (answer == w.Name || answer == w.ID) {
				return w.Name, nil
			}
		}
		if err != nil {
			return "", fmt.Errorf("no workspace chosen")
		}
	}
}
