package agentrouter

import (
	"io"
	"os"
	"testing"

	"krystof.liskovec/jara/internal/agentfake"
	"krystof.liskovec/jara/internal/testenv"
)

// The test binary doubles as the fake agent CLIs; see internal/agentfake.
func TestMain(m *testing.M) {
	agentfake.ServeIfRequested()
	cleanup := testenv.Isolate() // never the user's real data
	code := m.Run()
	cleanup()
	os.Exit(code)
}

func startRouterHarness(t *testing.T, defaultAgent string, claudeArgs ...string) *agentfake.Harness {
	t.Helper()
	return agentfake.StartHarness(t, func(input io.Reader, output io.Writer) error {
		return runRouter(input, output, agentfake.CodexCommand(), defaultAgent, false, claudeArgs...)
	})
}
