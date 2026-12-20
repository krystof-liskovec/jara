package machine

import (
	"context"
	"os"

	"krystof.liskovec/jara/internal/claudelogin"
	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/termout"
)

// authCommand is `jara auth claude`: sign the Claude subscription in here,
// with this machine's Claude Code and browser, and hand the control plane
// the token it lends to sessions.
func authCommand(dir string, args []string) error {
	if len(args) != 1 || args[0] != "claude" {
		return termout.Fail("Usage: `jara auth claude`", "Codex signs in on the control plane: `jara-cp auth codex`")
	}
	c, err := Load(dir)
	if err != nil {
		return err
	}
	claude := SelectedAgents()["claude"]
	if claude == "" {
		var ok bool
		if claude, ok = agentBinary("claude"); !ok {
			return termout.Fail("No Claude Code here to sign in with",
				"Install the control plane's: `jara update`",
				"Or sign in on the control plane: `jara-cp auth claude`")
		}
	}
	token, err := claudelogin.SetupToken(context.Background(), claude, claudelogin.Env(true),
		claudelogin.Terminal{Out: os.Stdout, In: os.Stdin, Browser: true})
	if err != nil {
		return termout.Wrap(err, "The sign-in did not finish")
	}
	if _, err = clientAdmin(dir, c.Name, controlplane.AdminRequest{Command: "credential-set", Target: "claude", Role: "setup-token", Value: token}); err != nil {
		return termout.Wrap(err, "The control plane did not take the token")
	}
	out := termout.Stdout()
	out.Success("The control plane holds the Claude Code token")
	out.Hint("Machines get it per session.")
	return nil
}
