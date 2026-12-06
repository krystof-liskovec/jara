package jara

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlanUpdatesOffersJaraAndAgentsOnADirectInstall(t *testing.T) {
	c := Config{Remotes: map[string]Remote{
		"lab":  {Host: "l", Command: "/home/me/.local/share/jara-host/jara"},
		"bare": {Host: "b"},
	}}
	behind := remoteVersions{machineVersions: machineVersions{Jara: "0.0.1", Codex: "0.1.0", CodexAuth: true, Claude: "2.1.1", ClaudeAuth: true}}
	check := updateCheck{
		Latest:  map[string]string{"codex": "0.171.0", "claude": "2.1.300"},
		Remotes: map[string]remoteVersions{"lab": behind, "bare": behind},
		Snoozed: map[string]int64{},
	}
	plan := planUpdates(c, check, machineVersions{}, time.Now())
	if !plan.jara["lab"] || plan.jara["bare"] {
		t.Fatalf("jara %v", plan.jara)
	}
	if len(plan.agents) != 2 {
		t.Fatalf("agents %+v", plan.agents)
	}
	for _, update := range plan.agents {
		if strings.Join(sortedKeys(update.remotes), ",") != "lab" {
			t.Fatalf("%s offered on %v", update.agent, update.remotes)
		}
	}
}

func TestUpdateAgentsRunsEachUpdater(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	for _, name := range []string{"codex", "claude"} {
		script := "#!/bin/sh\necho \"" + name + " $*\" >> '" + log + "'\n"
		if name == "claude" {
			script += "exit 3\n"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("JARA_CODEX_BIN", filepath.Join(dir, "codex"))
	t.Setenv("JARA_CLAUDE_BIN", filepath.Join(dir, "claude"))
	err := updateAgentsCommand([]string{"codex", "claude"})
	if err == nil || !strings.Contains(err.Error(), "claude update") {
		t.Fatalf("a failed updater was not reported: %v", err)
	}
	data, _ := os.ReadFile(log)
	if string(data) != "codex update\nclaude update\n" {
		t.Fatalf("updaters ran %q", data)
	}
	if updateAgentsCommand([]string{"jara"}) == nil || updateAgentsCommand(nil) == nil {
		t.Fatal("bad arguments were accepted")
	}
	if got := agentNames([]string{"claude", "codex"}); got != "Claude Code and Codex" {
		t.Fatalf("names = %q", got)
	}
}
