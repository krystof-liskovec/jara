package jara

import (
	"os/exec"
	"strings"
)

// claudeDiagnostics reports optional Claude Code readiness without failing
// hosts that only use Codex.
func claudeDiagnostics() []string {
	if _, err := exec.LookPath("claude"); err != nil && directInstall() {
		return []string{"INFO Claude Code not installed: install it on the host so a login shell finds it, then run jara setup again"}
	} else if err != nil {
		return []string{"INFO Claude Code not installed: set CLAUDE_CODE_VERSION in the deployment settings and rebuild, or run jara deployment upgrade"}
	}
	if claudeCredentialsPresent() {
		return []string{"OK Claude Code", "OK Claude Code authentication"}
	}
	return []string{"OK Claude Code", "SETUP Claude Code authentication: run claude setup-token locally, then jara auth claude --remote NAME"}
}

func claudeAuthenticationMissing(d Diagnosis) bool {
	for _, check := range d.Checks {
		if strings.HasPrefix(check, "SETUP Claude Code authentication:") {
			return true
		}
	}
	return false
}

func claudeInstalled(d Diagnosis) bool {
	for _, check := range d.Checks {
		if check == "OK Claude Code" {
			return true
		}
	}
	return false
}
