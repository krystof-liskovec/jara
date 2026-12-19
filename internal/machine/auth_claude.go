package machine

import (
	"context"
	"fmt"
	"os"

	"krystof.liskovec/jara/internal/claudelogin"
	"krystof.liskovec/jara/internal/controlplane"
)

// authCommand is `jara auth claude`: sign the Claude subscription in here,
// with this machine's Claude Code and browser, and hand the control plane
// the token it lends to sessions.
func authCommand(dir string, args []string) error {
	if len(args) != 1 || args[0] != "claude" {
		return fmt.Errorf("use jara auth claude (Codex signs in on the control plane: jara cp auth codex)")
	}
	c, err := Load(dir)
	if err != nil {
		return err
	}
	claude := SelectedAgents()["claude"]
	if claude == "" {
		var ok bool
		if claude, ok = agentBinary("claude"); !ok {
			return fmt.Errorf("no Claude Code here to sign in with: jara update installs the control plane's, or run jara cp auth claude on the control plane")
		}
	}
	token, err := claudelogin.SetupToken(context.Background(), claude, claudelogin.Env(true),
		claudelogin.Terminal{Out: os.Stdout, In: os.Stdin, Browser: true})
	if err != nil {
		return fmt.Errorf("the sign-in did not finish: %w", err)
	}
	if _, err = clientAdmin(dir, c.Name, controlplane.AdminRequest{Command: "credential-set", Target: "claude", Role: "setup-token", Value: token}); err != nil {
		return fmt.Errorf("the control plane did not take the token: %w", err)
	}
	fmt.Println("The control plane holds the Claude Code token; machines get it per session.")
	return nil
}
