package controlplane

import (
	"context"
	"fmt"
	"os"
	"text/tabwriter"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// servingClient is the linked client named name that serves as a worker.
func (s *Server) servingClient(ctx context.Context, name string) (*link, error) {
	m, err := s.store.Machine(ctx, name)
	if err != nil {
		return nil, notFound(err, "machine", name)
	}
	l := s.linkOf(m.ID)
	switch {
	case m.Role != cpstore.RoleClient:
		return nil, fmt.Errorf("%s is a %s; folders are a serving client's", m.Name, m.Role)
	case l == nil:
		return nil, fmt.Errorf("%s is not linked now", m.Name)
	case !l.serves.Load():
		return nil, fmt.Errorf("%s does not serve as a worker; on it: jara client serve on", m.Name)
	}
	return l, nil
}

// folderAdmin lists the folders a serving client offers, or adds one as a
// workspace and starts it there, in that folder.
func (s *Server) folderAdmin(ctx context.Context, r AdminRequest, a *AdminAnswer) error {
	l, err := s.servingClient(ctx, r.Target)
	if err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, prepareTimeout)
	defer cancel()
	if r.Command == "folders" {
		return l.control.Load().Call(callCtx, wire.MethodFoldersList, struct{}{}, &a.Folders)
	}
	var added wire.FolderAddResult
	if err = l.control.Load().Call(callCtx, wire.MethodFolderAdd, wire.FolderAddParams{Path: r.Path}, &added); err != nil {
		return err
	}
	_ = s.store.Record(ctx, "owner", "folder.add", l.machine.ID, map[string]string{"path": r.Path, "workspace": added.Name})
	status, err := s.open(ctx, added.Workspace, openOptions{Client: l})
	a.Workspaces = []WorkspaceStatus{status}
	return err
}

// foldersCommand is jara cp folders CLIENT [add PATH].
func foldersCommand(home string, args []string) error {
	switch {
	case len(args) == 1:
		a, err := Admin(home, AdminRequest{Command: "folders", Target: args[0]})
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(w, "FOLDER\tWORKSPACE")
		for _, f := range a.Folders {
			fmt.Fprintf(w, "%s\t%s\n", f.Path, f.Workspace)
		}
		return w.Flush()
	case len(args) == 3 && args[1] == "add":
		a, err := Admin(home, AdminRequest{Command: "folder-add", Target: args[0], Path: args[2]})
		if err != nil {
			return err
		}
		fmt.Printf("Added %s as %s; it runs on %s, in that folder.\n", args[2], a.Workspaces[0].Name, args[0])
		return nil
	}
	return fmt.Errorf("use jara cp folders CLIENT [add PATH]")
}
