package controlplane

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"strings"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/tui"
)

// moreNewFromURL is the launcher's More entry that adds a workspace from a
// Git URL; the entry after it reloads.
const moreNewFromURL = 0

// scpOrigin is an SSH origin in Git's short form, user@host:owner/repo.
var scpOrigin = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[^/].*$`)

// checkOrigin accepts the Git URLs a worker can clone: HTTPS, SSH in
// either form, or git://.
func checkOrigin(origin string) error {
	if strings.ContainsAny(origin, " \t") {
		return errors.New("a Git URL has no spaces")
	}
	if scpOrigin.MatchString(origin) {
		return nil
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || strings.Trim(u.Path, "/") == "" {
		return errors.New("that is not a Git URL: give https://host/owner/repo.git or git@host:owner/repo.git")
	}
	switch u.Scheme {
	case "https", "http", "ssh", "git":
		return nil
	}
	return fmt.Errorf("%s:// is not a Git URL a worker can clone: use https:// or ssh://", u.Scheme)
}

// suggestName is a workspace name from origin's repository, not one of
// taken: app.git becomes app, then app-2.
func suggestName(origin string, taken map[string]bool) string {
	repo := origin
	if u, err := url.Parse(origin); err == nil && u.Path != "" && !scpOrigin.MatchString(origin) {
		repo = u.Path
	} else if _, after, ok := strings.Cut(origin, ":"); ok {
		repo = after
	}
	repo = strings.TrimSuffix(path.Base(strings.TrimRight(repo, "/")), ".git")
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(repo) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	name := strings.Trim(b.String(), "-")
	if name == "" || !cpstore.NameRE.MatchString(name) {
		name = "workspace"
	}
	for i, base := 2, name; taken[name]; i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

// newWorkspaceFromURL asks for a Git URL and a name, adds the workspace and
// opens a new conversation in it, asking where to start it when there is a
// choice. It returns a notice for the launcher; Esc at any step goes back.
func newWorkspaceFromURL(b LauncherBackend, d launcherData) (string, error) {
	origin, err := tui.Input("New workspace", "The Git URL to clone:", "",
		"https://host/owner/repo.git or git@host:owner/repo.git. A private repository needs its host's token on the control plane: jara-cp auth git HOST.",
		checkOrigin, tui.Options{})
	if errors.Is(err, io.EOF) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	taken := map[string]bool{}
	for _, ws := range d.Workspaces {
		taken[ws.Name] = true
	}
	checkName := func(name string) error {
		if !cpstore.NameRE.MatchString(name) {
			return errors.New("a name uses lowercase letters, digits and dashes")
		}
		if taken[name] {
			return fmt.Errorf("a workspace is already called %s", name)
		}
		return nil
	}
	name, err := tui.Input("New workspace", "Its name:", suggestName(origin, taken), origin, checkName, tui.Options{})
	if errors.Is(err, io.EOF) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	added, err := b.ask("Adding "+name, AdminRequest{Command: "workspace-add", Name: name, Origin: origin})
	if errors.Is(err, tui.ErrLeft) {
		return "Adding " + name + " goes on; Refresh shows it once it is there.", nil
	}
	if err != nil {
		return "", err
	}
	ws := added.Workspaces[0]
	on := ""
	if places := d.places(ws, ""); len(places) > 1 {
		var items []tui.Item
		for _, p := range places {
			items = append(items, tui.Item{Icon: "▸", Title: p.title, Detail: p.detail})
		}
		chosen, err := tui.Pick("Start "+ws.Name+" on…", items, 0, tui.Options{})
		if errors.Is(err, io.EOF) {
			return "Added " + ws.Name + "; start it from its entry.", nil
		}
		if err != nil {
			return "", err
		}
		on = places[chosen].name
	}
	return LauncherAction{Kind: "new", Workspace: ws.Name, On: on}.Do(b)
}
