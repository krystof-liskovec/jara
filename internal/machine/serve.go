package machine

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/wire"
)

// A client serves as a worker only when its owner turns it on, here: the
// control plane cannot turn a workstation into one.
func servePath(dir string) string { return filepath.Join(dir, "serve") }

// Serves says whether this client serves as a worker.
func Serves(dir string) bool {
	_, err := os.Stat(servePath(dir))
	return err == nil
}

func setServes(dir string, on bool) error {
	if !on {
		if err := os.Remove(servePath(dir)); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return fsutil.WritePrivateFile(servePath(dir), []byte("on\n"))
}

// serves says whether this machine takes worker's work: a worker, or a
// client that serves.
func (s *sessions) serves() bool { return s.worker || s.client && Serves(s.dir) }

// serveCommand is `jara client serve [on|off]`.
func serveCommand(dir string, args []string) error {
	if c, err := Load(dir); err != nil {
		return err
	} else if c.Role != "client" {
		return fmt.Errorf("this machine joined as a %s, which serves already", c.Role)
	}
	if len(args) == 0 {
		if Serves(dir) {
			fmt.Println("This client serves as a worker: any workspace can run here when picked, new ones can start in its Git checkouts, and the owner reaches its shell and ports. jara client serve off stops it.")
		} else {
			fmt.Println("This client does not serve as a worker. jara client serve on lets the control plane run picked workspaces here, start new ones in its Git checkouts, and give the owner its shell and ports.")
		}
		return nil
	}
	if len(args) != 1 || args[0] != "on" && args[0] != "off" {
		return fmt.Errorf("use jara client serve [on|off]")
	}
	if err := setServes(dir, args[0] == "on"); err != nil {
		return err
	}
	var ignored struct{}
	if err := uiCall(dir, localRequest{Action: wire.UIServe}, &ignored); err != nil {
		fmt.Fprintf(os.Stderr, "Saved; the control plane learns of it at the next link (%v).\n", err)
	} else if args[0] == "on" {
		fmt.Println("This client now serves as a worker. Automatic placement and failover still leave it alone.")
	} else {
		fmt.Println("This client no longer serves as a worker; what runs here keeps running.")
	}
	return nil
}

// tellServes tells the control plane this client's serve setting.
func (s *sessions) tellServes() error {
	control := s.control.Load()
	if control == nil {
		return fmt.Errorf("not linked to the control plane now")
	}
	return control.Notify(wire.MethodMachineServes, wire.ServesParams{Serves: Serves(s.dir)})
}

// The folders a serving client offers: Git checkouts under its owner's
// home, a few levels down, and the folders it added.
const (
	folderDepth = 4
	folderLimit = 300
	folderVisit = 50000
)

var skippedFolders = map[string]bool{"node_modules": true, "vendor": true, "target": true, "dist": true, "build": true}

func offeredFolders(dir string) []wire.FolderInfo {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	added := map[string]string{}
	for _, f := range folders(dir) {
		added[f.Path] = f.Name
	}
	var out []wire.FolderInfo
	seen := map[string]bool{}
	visited := 0
	_ = filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
		visited++
		if visited > folderVisit || len(out) >= folderLimit {
			return filepath.SkipAll
		}
		if err != nil {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(home, path)
		if path != home && (strings.HasPrefix(d.Name(), ".") || skippedFolders[d.Name()] || strings.Count(rel, string(filepath.Separator)) >= folderDepth) {
			return filepath.SkipDir
		}
		if _, err := os.Lstat(filepath.Join(path, ".git")); err == nil && path != home {
			out = append(out, wire.FolderInfo{Path: path, Workspace: added[path]})
			seen[path] = true
			return filepath.SkipDir
		}
		return nil
	})
	for path, name := range added {
		if !seen[path] {
			out = append(out, wire.FolderInfo{Path: path, Workspace: name})
		}
	}
	slices.SortFunc(out, func(a, b wire.FolderInfo) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// addOffered adds one of the folders this client offers as a workspace,
// for the control plane: nothing else on the machine can be named.
func (s *sessions) addOffered(path string) (wire.FolderAddResult, error) {
	for _, f := range offeredFolders(s.dir) {
		if f.Path != path {
			continue
		}
		if f.Workspace != "" {
			return wire.FolderAddResult{}, fmt.Errorf("%s is already the workspace %s", path, f.Workspace)
		}
		added, err := Add(s.dir, AddOptions{Path: path})
		if err != nil {
			return wire.FolderAddResult{}, err
		}
		s.logger.Printf("added %s as %s for the control plane", path, added.Name)
		return wire.FolderAddResult{Workspace: added.Workspace, Name: added.Name}, nil
	}
	return wire.FolderAddResult{}, wire.Errorf(wire.ReasonNotPermitted, "%s is not a folder this client offers", path)
}

// handleServing answers the control plane's requests to a serving client.
func (s *sessions) handleServing(_ context.Context, method string, params []byte) (any, error) {
	if !s.client || !Serves(s.dir) {
		return nil, wire.Errorf(wire.ReasonNotPermitted, "this client does not serve as a worker (jara client serve on)")
	}
	switch method {
	case wire.MethodFoldersList:
		return offeredFolders(s.dir), nil
	default: // wire.MethodFolderAdd
		p, err := decode[wire.FolderAddParams](params)
		if err != nil {
			return nil, err
		}
		return s.addOffered(p.Path)
	}
}
