package jara

import (
	"testing"

	"krystof.liskovec/jara/internal/machine"
)

// The machine moves a workspace's waiting work through the files the
// session daemon keeps it in.
func TestTheMachineKnowsWhereWaitingWorkIs(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	paths, err := chatDaemonPathSet("w0123456789ab")
	if err != nil {
		t.Fatal(err)
	}
	schedules, crunch := machine.WorkPaths("w0123456789ab")
	if schedules != paths.schedules || crunch != paths.crunch {
		t.Fatalf("machine %s %s, session daemon %s %s", schedules, crunch, paths.schedules, paths.crunch)
	}
}
