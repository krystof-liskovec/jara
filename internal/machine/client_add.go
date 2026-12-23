package machine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/wire"
)

// Added is a folder this client added as a workspace: where it is, and the
// Git directory Jara keeps for it when the folder is not a repository.
type Added struct {
	Workspace string `json:"workspace"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	GitDir    string `json:"git_dir,omitempty"`
	// Offline: added without the control plane, which learns of it at the
	// next link; until then it runs only here.
	Offline bool `json:"-"`
	// Siblings are the other workspaces of its repository, when just added.
	Siblings []string `json:"-"`
}

func addedPath(dir string) string { return filepath.Join(dir, "workspaces.json") }

// AddOptions describe a folder to add as a workspace.
type AddOptions struct {
	Path   string
	Name   string // default: the folder's name
	Labels []string
}

var nameCleanRE = regexp.MustCompile(`[^a-z0-9-]+`)

// folderName makes a workspace name from a folder's name.
func folderName(path string) string {
	name := strings.Trim(nameCleanRE.ReplaceAllString(strings.ToLower(filepath.Base(path)), "-"), "-")
	if name == "" {
		name = "workspace"
	}
	return name
}

// Add makes a folder on this client a workspace on the control plane, with
// its current state as the first checkpoint: a Git checkout's branch,
// unpublished commits and uncommitted edits, or a plain folder's files.
// Neither the folder nor its repository is changed.
func Add(dir string, o AddOptions) (Added, error) {
	path, err := filepath.Abs(o.Path)
	if err != nil {
		return Added{}, err
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return Added{}, fmt.Errorf("%s is not a folder", path)
	}
	add := wire.AddParams{Kind: "copy", Labels: o.Labels}
	if top, err := checkpoint.Git(path, "rev-parse", "--show-toplevel"); err == nil {
		path, add.Kind = top, "git"
		if head, err := checkpoint.Git(path, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil || head == "" {
			return Added{}, errors.New("the repository has no commit yet; commit something first")
		}
		add.Origin, _ = checkpoint.Git(path, "remote", "get-url", "origin")
		add.Branch, _ = checkpoint.Git(path, "symbolic-ref", "--quiet", "--short", "HEAD")
	}
	add.Name = o.Name
	if add.Name == "" {
		add.Name = folderName(path)
		add.AutoName = !isAdded(dir, path) // else it is taken by this folder
	}

	var granted wire.AddResult
	if err = uiCall(dir, localRequest{Action: wire.UIAdd, Add: &add}, &granted); err != nil {
		return Added{}, err
	}
	added := Added{Workspace: granted.Workspace, Name: granted.Name, Path: path, Siblings: granted.Siblings}
	repo := checkpoint.Repo{Root: path}
	if add.Kind == "copy" {
		added.GitDir = filepath.Join(dir, "gitdirs", granted.Workspace+".git")
		repo.GitDir = added.GitDir
	}
	if granted.Offline {
		// Uploaded at the next link (registerPending); it runs here meanwhile.
		if repo.GitDir != "" {
			if err = repo.Init(); err == nil {
				err = repo.Base("main")
			}
			if err != nil {
				return Added{}, err
			}
		}
		list := folders(dir)
		list[added.Workspace] = added
		added.Offline = true
		return added, writeFolders(dir, list)
	}
	if err = upload(dir, repo, granted); err != nil {
		var ignored struct{}
		release := &wire.CheckpointParams{Workspace: granted.Workspace, Epoch: granted.Epoch}
		_ = uiCall(dir, localRequest{Action: wire.UIRelease, Checkpoint: release}, &ignored)
		return Added{}, fmt.Errorf("upload %s: %w (adding it again continues)", path, err)
	}
	list := folders(dir)
	list[added.Workspace] = added
	return added, writeFolders(dir, list)
}

func writeFolders(dir string, list map[string]Added) error {
	return fsutil.WriteJSON(addedPath(dir), list)
}

// folders lists this client's folders by workspace.
func folders(dir string) map[string]Added {
	list := map[string]Added{}
	if data, err := os.ReadFile(addedPath(dir)); err == nil {
		_ = json.Unmarshal(data, &list)
	}
	return list
}

// isAdded says whether the folder at path is a workspace's already.
func isAdded(dir, path string) bool {
	for _, f := range folders(dir) {
		if f.Path == path {
			return true
		}
	}
	return false
}

// siblingsHint tells of a new workspace's siblings; "" when it has none.
func (a Added) siblingsHint() string {
	if len(a.Siblings) == 0 {
		return ""
	}
	return "Of the same repository: " + strings.Join(a.Siblings, ", ") + ". Each keeps its own files and conversations"
}

// Folder is this client's folder for workspace, given by ID or name.
func Folder(dir, workspace string) (Added, bool) {
	for _, f := range folders(dir) {
		if f.Workspace == workspace || f.Name == workspace {
			return f, true
		}
	}
	return Added{}, false
}

// upload pushes the folder's state as the workspace's first checkpoint and
// commits it, which ends this client's lease.
func upload(dir string, repo checkpoint.Repo, granted wire.AddResult) error {
	if repo.GitDir != "" {
		if err := repo.Init(); err != nil {
			return err
		}
		if err := repo.Base("main"); err != nil {
			return err
		}
	}
	s, err := repo.Take("Jara: added from this client")
	if err != nil {
		return err
	}
	ref := fmt.Sprintf("%scheckpoints/%d-%d", wire.CheckpointRefs(granted.Workspace), granted.Epoch, time.Now().UnixMilli())
	if err = pushCheckpoint(repo, granted.Workspace, granted.Epoch, s.Commit, ref); err != nil {
		return err
	}
	var result wire.CheckpointResult
	if err = uiCall(dir, localRequest{Action: wire.UICommit, Checkpoint: &wire.CheckpointParams{
		Workspace: granted.Workspace, Epoch: granted.Epoch,
		Checkpoint: wire.Checkpoint{Kind: "final", Ref: ref, Commit: s.Commit, Tree: s.Tree, Branch: s.Branch, Head: s.Head}}}, &result); err != nil {
		return err
	}
	return fsutil.WriteJSON(uploadedPath(dir, granted.Workspace), uploaded{Root: repo.Root, Last: s})
}

// uploaded is the checkpoint upload made of a folder, by which the
// workspace's first session here knows the folder as its source.
type uploaded struct {
	Root string              `json:"root"`
	Last checkpoint.Snapshot `json:"last"`
}

func uploadedPath(dir, workspace string) string {
	return filepath.Join(dir, "uploaded", workspace+".json")
}

// uploadedFrom is what upload last recorded of workspace's folder root.
func uploadedFrom(dir, workspace, root string) checkpoint.Snapshot {
	var u uploaded
	if data, err := os.ReadFile(uploadedPath(dir, workspace)); err != nil || json.Unmarshal(data, &u) != nil || u.Root != root {
		return checkpoint.Snapshot{}
	}
	return u.Last
}
