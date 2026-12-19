package machine

import (
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
)

// A client may hand the control plane a Claude Code token, and no other
// credential.
func TestAClientSetsOnlyTheClaudeToken(t *testing.T) {
	cpHome, _ := setup(t)
	laptop := startMachine(t, cpHome, "client", "laptop")
	waitFor(t, "the link", func() bool { return strings.Contains(laptop.log.String(), "linked to the control plane") })

	set := controlplane.AdminRequest{Command: "credential-set", Target: "claude", Role: "setup-token", Value: "sk-ant-oat01-" + strings.Repeat("x", 40)}
	if _, err := clientAdmin(laptop.dir, "laptop", set); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range admin(t, cpHome, controlplane.AdminRequest{Command: "credentials"}).Credentials {
		found = found || c.Provider == "claude"
	}
	if !found {
		t.Fatal("the control plane does not hold the token")
	}
	for _, r := range []controlplane.AdminRequest{
		{Command: "credential-set", Target: "git:github.com", Role: "token", Value: "ghp_x"},
		{Command: "credential-set", Target: "claude", Role: "setup-token", Value: "two words"},
		{Command: "credential-remove", Target: "claude"},
	} {
		if _, err := clientAdmin(laptop.dir, "laptop", r); err == nil {
			t.Fatalf("a client ran %+v", r)
		}
	}
}
