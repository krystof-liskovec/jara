package controlplane

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
)

// Workspaces of one repository are siblings: its clones on several clients,
// and worktrees. Each keeps its own checkpoints and conversations; the
// launcher lists them together and says how they differ.

// Sibling is another workspace of the same repository, as one sees it.
type Sibling struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Machine string `json:"machine,omitempty"` // where it runs, or its home client
	Branch  string `json:"branch,omitempty"`
	Changed int    `json:"changed,omitempty"` // files with uncommitted changes
	// Ahead and Behind count the commits only it has, and those it lacks.
	Ahead  int `json:"ahead,omitempty"`
	Behind int `json:"behind,omitempty"`
}

// siblingsTime bounds comparing the siblings; what was not compared by then
// is listed without its differences.
const siblingsTime = 5 * time.Second

var scpRemote = regexp.MustCompile(`^(?:[^@/:]+@)?([^/:]+):(.+)$`)

// repositoryKey names the repository origin leads to, the same for its SSH
// and HTTPS URLs; "" without an origin.
func repositoryKey(origin string) string {
	host, path := "", ""
	if u, err := url.Parse(origin); err == nil && u.Scheme != "" && u.Host != "" {
		host, path = u.Hostname(), u.Path // ports differ between SSH and HTTPS
	} else if m := scpRemote.FindStringSubmatch(origin); m != nil && !strings.Contains(origin, "://") {
		host, path = m[1], m[2]
	} else {
		return strings.TrimSuffix(strings.TrimRight(origin, "/"), ".git")
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	return strings.ToLower(host + "/" + path)
}

func sameRepository(a, b string) bool {
	key := repositoryKey(a)
	return key != "" && key == repositoryKey(b)
}

// siblingName is a free name for a workspace l adds whose name another
// has: NAME-MACHINE for a clone of the same repository on another client,
// else NAME-2, NAME-3, …. With resume, a name l began adding counts as free.
func (s *Server) siblingName(ctx context.Context, l *link, taken cpstore.Workspace, origin string, resume bool) (string, error) {
	candidate := taken.Name + "-" + l.machine.Name
	if sameRepository(taken.Origin, origin) && taken.HomeClient != l.machine.ID && cpstore.NameRE.MatchString(candidate) {
		w, err := s.store.Workspace(ctx, candidate)
		if errors.Is(err, cpstore.ErrNotFound) || err == nil && resume && s.unfinished(ctx, w, l) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
	}
	return s.freeName(ctx, taken.Name)
}

// siblingNames are the other workspaces of w's repository.
func (s *Server) siblingNames(ctx context.Context, w cpstore.Workspace) []string {
	list, _ := s.store.Workspaces(ctx)
	var names []string
	for _, other := range list {
		if other.ID != w.ID && sameRepository(w.Origin, other.Origin) {
			names = append(names, other.Name)
		}
	}
	return names
}

// groupSiblings lists the workspaces of one repository one after another,
// where the first of them was.
func groupSiblings(list []WorkspaceStatus) []WorkspaceStatus {
	groups := map[string][]WorkspaceStatus{}
	for _, ws := range list {
		if key := repositoryKey(ws.Origin); key != "" {
			groups[key] = append(groups[key], ws)
		}
	}
	out := make([]WorkspaceStatus, 0, len(list))
	for _, ws := range list {
		key := repositoryKey(ws.Origin)
		if key == "" {
			out = append(out, ws)
			continue
		}
		out = append(out, groups[key]...)
		delete(groups, key)
	}
	return out
}

// siblings maps each workspace that has siblings to them.
func (s *Server) siblings(ctx context.Context) (map[string][]Sibling, error) {
	list, err := s.store.Workspaces(ctx)
	if err != nil {
		return nil, err
	}
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, m := range machines {
		names[m.ID] = m.Name
	}
	groups := map[string][]cpstore.Workspace{}
	for _, w := range list {
		if key := repositoryKey(w.Origin); key != "" {
			groups[key] = append(groups[key], w)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, siblingsTime)
	defer cancel()
	out := map[string][]Sibling{}
	for _, group := range groups {
		if len(group) < 2 {
			continue
		}
		seen := make([]Sibling, len(group))
		points := make([]cpstore.Checkpoint, len(group))
		for i, w := range group {
			seen[i] = Sibling{ID: w.ID, Name: w.Name, Branch: w.Branch, Machine: names[w.HomeClient]}
			if lease, err := s.store.Lease(ctx, w.ID); err == nil && lease.Active() {
				seen[i].Machine = names[lease.Machine]
			}
			if points[i], err = s.store.LatestCheckpoint(ctx, w.ID); err == nil {
				seen[i].Branch = points[i].Branch
				seen[i].Changed = s.changedFiles(ctx, points[i])
			}
		}
		for i := range group {
			for j := i + 1; j < len(group); j++ {
				onlyI, onlyJ := s.countApart(ctx, points[i], points[j])
				a, b := seen[i], seen[j]
				a.Ahead, a.Behind = onlyI, onlyJ
				b.Ahead, b.Behind = onlyJ, onlyI
				out[group[i].ID] = append(out[group[i].ID], b)
				out[group[j].ID] = append(out[group[j].ID], a)
			}
		}
	}
	return out, nil
}

// changedFiles counts the files c has uncommitted changes in; 0 when that
// cannot be told now.
func (s *Server) changedFiles(ctx context.Context, c cpstore.Checkpoint) int {
	if c.Head == "" {
		return 0
	}
	out, err := s.readMirrors(ctx, []string{c.Workspace}, "diff-tree", "-r", "-z", "--name-only", c.Head, c.Tree)
	if err != nil {
		return 0
	}
	return strings.Count(out, "\x00")
}

// countApart counts the commits only a has and only b has; none when they
// share no history or that cannot be told now.
func (s *Server) countApart(ctx context.Context, a, b cpstore.Checkpoint) (onlyA, onlyB int) {
	if a.Head == "" || b.Head == "" || a.Head == b.Head {
		return 0, 0
	}
	both := []string{a.Workspace, b.Workspace}
	if _, err := s.readMirrors(ctx, both, "merge-base", a.Head, b.Head); err != nil {
		return 0, 0
	}
	out, err := s.readMirrors(ctx, both, "rev-list", "--left-right", "--count", a.Head+"..."+b.Head)
	if err != nil {
		return 0, 0
	}
	_, _ = fmt.Sscan(out, &onlyA, &onlyB)
	return onlyA, onlyB
}

var errMirrorBusy = errors.New("the mirror is being cleaned up")

// readMirrors runs a reading git command that sees the objects of all the
// workspaces' mirrors. It does not wait for a mirror's garbage collection.
func (s *Server) readMirrors(ctx context.Context, workspaces []string, args ...string) (string, error) {
	var dirs, objects []string
	for _, w := range workspaces {
		lock := s.mirrorLock(w)
		if !lock.TryRLock() {
			return "", errMirrorBusy
		}
		defer lock.RUnlock()
		dir, err := s.mirror(w)
		if err != nil {
			return "", err
		}
		dirs, objects = append(dirs, dir), append(objects, filepath.Join(dir, "objects"))
	}
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dirs[0]}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_ALTERNATE_OBJECT_DIRECTORIES="+strings.Join(objects[1:], string(os.PathListSeparator)))
	out, err := cmd.Output()
	return string(out), err
}

// Describe says where the sibling is and how it differs, for the launcher.
func (b Sibling) Describe() string {
	var parts []string
	for _, part := range []string{b.Machine, b.Branch} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	count := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	if b.Changed > 0 {
		parts = append(parts, count(b.Changed, "file changed", "files changed"))
	}
	if b.Ahead > 0 {
		parts = append(parts, count(b.Ahead, "commit ahead", "commits ahead"))
	}
	if b.Behind > 0 {
		parts = append(parts, count(b.Behind, "commit behind", "commits behind"))
	}
	return strings.Join(parts, " · ")
}
