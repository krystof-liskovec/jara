package jara

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"krystof.liskovec/jara/internal/protocol"
)

// connectCommand is `jara connect` on a host: the launcher, or one
// workspace's conversation directly. Codex and Claude Code are providers
// behind Jara's interface; --agent picks the one new conversations start on.
func connectCommand(args []string) error {
	args, tail := splitCodexArgs(args)
	f := flag.NewFlagSet("connect", flag.ContinueOnError)
	var codexArgs codexArgList
	f.Var(&codexArgs, "codex-arg", "additional Codex argument (repeatable)")
	agentName := f.String("agent", os.Getenv("JARA_AGENT"), "provider new conversations start on: codex or claude")
	fresh := f.Bool("new", false, "start a new conversation")
	worktree := f.Bool("worktree", false, "start a new conversation in a Git worktree")
	last := f.Bool("last", false, "open the most recently used running session")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() > 1 {
		return fmt.Errorf("use jara connect [options] [WORKSPACE]")
	}
	id := ""
	if f.NArg() == 1 {
		id = f.Arg(0)
		if !nameRE.MatchString(id) {
			return fmt.Errorf("invalid workspace ID")
		}
	}
	resumed := false
	if *last && id == "" {
		// Phones reconnect often (network changes, the app suspended); go
		// straight back to the session, or to the launcher when none runs.
		id = lastActiveWorkspace()
		resumed = id != ""
	}
	runtime, err := protocol.NormalizeAgent(*agentName)
	if err != nil {
		return err
	}
	explicit := false
	f.Visit(func(set *flag.Flag) { explicit = explicit || set.Name == "agent" })
	q := Request{UserInterface: "jara", Runtime: runtime, AgentExplicit: explicit, ID: id,
		New: *fresh || *worktree, Worktree: *worktree, CodexArgs: append(codexArgs, tail...)}
	launcherBehind.Store(resumed && menuTerminal())
	err = remoteOpen(q)
	if resumed && err == nil && !terminalGone.Load() && menuTerminal() {
		// Leaving the resumed session shows the launcher, as leaving one
		// opened from it does.
		q.ID = ""
		err = remoteOpen(q)
	}
	return err
}

// remoteOpen opens Jara's interface on this host: the launcher when q names
// no workspace, then the chosen conversation.
func remoteOpen(q Request) error {
	q.UserInterface = "jara"
	rememberHostName(q.RemoteName)
	runtime, err := protocol.NormalizeAgent(q.Runtime)
	if err != nil {
		return err
	}
	q.Runtime = runtime
	// Jara's app-server keeps Codex's defaults; arguments given for Claude
	// Code travel separately to the agent router.
	if q.Runtime == protocol.AgentClaude && len(q.CodexArgs) > 0 {
		q.AgentArgs, q.CodexArgs = q.CodexArgs, nil
	}
	codexArgs, err := configuredCodexArgs(q.CodexArgs)
	if err != nil {
		return err
	}
	if _, err = chatServerArgs(codexArgs); err != nil {
		return err
	}
	if q.ID != "" {
		return openWorkspaceConversation(q)
	}
	// The launcher comes back when a conversation ends (/detach, /quit,
	// Ctrl-D), showing why when opening it failed; Esc there leaves. A
	// window whose terminal went away just ends.
	notice := ""
	launcherBehind.Store(menuTerminal())
	for {
		selected, err := browseProjects(notice)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		err = openLauncherChoice(q, codexArgs, selected)
		if errors.Is(err, ErrUIQuit) || terminalGone.Load() || !menuTerminal() {
			return err
		}
		notice = ""
		if err != nil {
			notice = err.Error()
		}
	}
}

// openLauncherChoice opens what the launcher chose, in Jara's interface.
func openLauncherChoice(q Request, codexArgs []string, selected menuItem) error {
	switch selected.Kind {
	case "network-host":
		return hopToNetworkHost(selected.Group)
	case "device-session":
		return openHubDeviceSession(selected.Group, selected.Path, selected.Action == "new")
	case "chat-daemon":
		return runRemoteChatClient(Request{UserInterface: "jara", ID: selected.Workspace})
	case "conversation":
		q.Conversation = selected.Action
		if selected.Workspace == "" {
			// A conversation outside every workspace: open it in place.
			q.CodexArgs = codexArgs
			if err := os.Chdir(selected.Path); err != nil {
				return err
			}
			return runJaraChat(q)
		}
	case "new":
		q.New = true
		if selected.Agent != "" {
			q.Runtime, q.AgentExplicit = selected.Agent, true
		}
		if selected.Place != "" {
			if err := placeWorkspace(selected.Workspace, selected.Place, selected.Group); err != nil {
				return err
			}
		}
	}
	q.ID = selected.Workspace
	if q.ID == "" {
		return nil
	}
	return openWorkspaceConversation(q)
}

// openWorkspaceConversation opens workspace q.ID's conversation on this host.
func openWorkspaceConversation(q Request) error {
	// Through a relay that follows the conversation between this host and
	// the devices running it.
	handled, err := openHostJaraClient(q)
	if err != nil || handled {
		return err
	}
	return fmt.Errorf("an old native agent terminal still runs in this workspace; end it (tmux -L jara kill-session) and open the workspace again")
}
