package jara

import (
	"bufio"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/rivo/uniseg"
	"krystof.liskovec/jara/internal/protocol"
	"krystof.liskovec/jara/internal/textutil"
)

type menuItem struct {
	Title, Detail, Workspace string
	Group                    string
	Path                     string
	Agent                    string
	Kind                     string
	Action                   string
	Indent                   int
	// Place is where a new conversation runs, chosen in the launcher:
	// runnerHub or a device; Group then holds the device's folder.
	Place string
}

func menuKindIcon(kind string) string {
	switch kind {
	case "conversation":
		return "○"
	case "terminals":
		return "▤"
	case "running":
		return "●"
	case "terminal", "background":
		return "●"
	case "project", "workspace":
		return "◇"
	case "new", "new-conversation":
		return "+"
	case "tools", "diagnostics", "refresh":
		return "✦"
	case "devices", "device", "hosts", "network-host":
		return "⇄"
	case "device-folder", "device-session":
		return "◇"
	case "group":
		return "…"
	case "history":
		return "↻"
	default:
		return "›"
	}
}

func selectMenu(title string, items []menuItem) (int, error) { return selectMenuAt(title, items, 0) }
func selectMenuAt(title string, items []menuItem, initial int) (int, error) {
	if len(items) == 0 {
		return 0, io.EOF
	}
	if n, handled, err := terminalMenuAt(title, items, initial); handled {
		return n, err
	}
	fmt.Println(textutil.SanitizeText(title))
	for i, item := range items {
		fmt.Printf("  %d) %s%s — %s\n", i+1, strings.Repeat("  ", item.Indent), textutil.SanitizeText(item.Title), textutil.SanitizeText(item.Detail))
	}
	fmt.Print("Choose a number (q to exit): ")
	reader := bufio.NewReader(os.Stdin)
	for {
		s, err := reader.ReadString('\n')
		if err != nil {
			return 0, err
		}
		s = strings.TrimSpace(s)
		if s == "q" {
			return 0, io.EOF
		}
		n, err := strconv.Atoi(s)
		if err == nil && n >= 1 && n <= len(items) {
			return n - 1, nil
		}
		fmt.Print("Invalid choice; enter a number or q: ")
	}
}
func workspaceTitle(w Workspace) string {
	name := strings.TrimSpace(w.Name)
	nameIsID := name == w.ID || isGeneratedWorkspaceID(name)
	if origin, project, _, _, ok := workspaceOriginParts(w.URL); ok {
		if name != "" && !nameIsID && !strings.EqualFold(name, project) {
			return textutil.SanitizeText(origin + " · " + name)
		}
		return textutil.SanitizeText(origin)
	}
	if name != "" && !nameIsID {
		return textutil.SanitizeText(name)
	}
	if w.URL != "" {
		name := strings.SplitN(strings.SplitN(w.URL, "?", 2)[0], "#", 2)[0]
		name = name[strings.LastIndexAny(name, "/:")+1:]
		name = strings.TrimSuffix(name, ".git")
		if name != "" {
			return textutil.SanitizeText(name)
		}
	}
	return "Copied workspace"
}

func workspaceTerminalTitle(w Workspace) string {
	_, project, host, _, ok := workspaceOriginParts(w.URL)
	if !ok {
		return textutil.FitText(workspaceTitle(w), 24)
	}
	provider := workspaceProviderLabel(host)
	suffix := " · " + provider
	projectWidth := 24 - uniseg.StringWidth(suffix)
	return textutil.FitText(project, projectWidth) + suffix
}

func workspaceProviderLabel(host string) string {
	host = strings.ToLower(host)
	switch {
	case strings.Contains(host, "github"):
		return "GitHub"
	case strings.Contains(host, "gitlab"):
		return "GitLab"
	case strings.Contains(host, "gitea"):
		return "Gitea"
	case strings.Contains(host, "codeberg"):
		return "Codeberg"
	}
	host = strings.SplitN(host, ":", 2)[0]
	parts := strings.Split(host, ".")
	provider := parts[0]
	if provider == "git" && len(parts) > 1 {
		provider = parts[1]
	}
	return textutil.FitText(provider, 10)
}

func workspaceOriginParts(origin string) (display, project, host, namespace string, ok bool) {
	if isSSHGitOrigin(origin) {
		if target, err := parseGitCredentialTarget(origin); err == nil {
			origin = target.URL
		}
	}
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.User != nil && u.Scheme != "ssh" {
		return "", "", "", "", false
	}
	host = strings.ToLower(u.Hostname())
	if port := u.Port(); port != "" {
		host += ":" + port
	}
	parts := strings.FieldsFunc(strings.Trim(u.Path, "/"), func(r rune) bool { return r == '/' })
	if len(parts) == 0 {
		return "", "", "", "", false
	}
	project = strings.TrimSuffix(parts[len(parts)-1], ".git")
	if project == "" {
		return "", "", "", "", false
	}
	parts[len(parts)-1] = project
	if len(parts) > 1 {
		namespace = parts[len(parts)-2]
	}
	return strings.Join(parts, "/") + "@" + host, project, host, namespace, true
}

func isGeneratedWorkspaceID(value string) bool {
	if !strings.HasPrefix(value, "w-") {
		return false
	}
	id := strings.TrimPrefix(value, "w-")
	if len(id) != 24 {
		return false
	}
	for _, char := range id {
		if !('0' <= char && char <= '9') && !('a' <= char && char <= 'f') {
			return false
		}
	}
	return true
}

func sessionItem(w Workspace, s Session, number int) menuItem {
	title := strings.TrimSpace(s.Label)
	if title == "" {
		if s.ChatDaemon {
			title = "Persistent Jara session"
		} else if s.Background {
			title = fmt.Sprintf("Background run #%d", number)
		} else {
			title = fmt.Sprintf("Jara terminal #%d", number)
		}
	}
	state := "Running"
	if s.Background {
		state = fmt.Sprintf("Background #%d", number)
	}
	if s.Dead {
		state = "Exited"
		if s.Background {
			state = fmt.Sprintf("Finished background #%d", number)
		}
	}
	viewers := fmt.Sprintf("%d viewers", s.Attached)
	if s.Attached == 1 {
		viewers = "1 viewer"
	}
	if s.Attached == 0 {
		viewers = "detached"
	}
	detail := []string{state, viewers}
	if s.Agent != "" {
		detail = append([]string{protocol.AgentDisplayName(s.Agent)}, detail...)
	}
	if validAgentState(s.AgentState) {
		detail = append(detail, "Agent "+s.AgentState)
	}
	if started := sessionStartedLabel(s); started != "" {
		detail = append(detail, started)
	}
	kind := "terminal"
	if s.Background {
		kind = "background"
	}
	if s.ChatDaemon {
		kind = "chat-daemon"
	}
	return menuItem{Title: title, Detail: strings.Join(detail, " · "), Workspace: w.ID, Group: workspaceTitle(w), Kind: kind, Action: s.Name}
}

func sessionStartedLabel(session Session) string {
	created := session.CreatedAt
	if created == 0 {
		created = session.LastAttach
	}
	if created == 0 {
		return ""
	}
	age := time.Since(time.Unix(0, created))
	switch {
	case age < time.Minute:
		return "just started"
	case age < time.Hour:
		return fmt.Sprintf("%dm ago", int(age.Minutes()))
	case age < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(age.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(age.Hours()/24))
	}
}
