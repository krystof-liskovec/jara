package jara

import (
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
