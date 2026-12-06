package jara

import (
	"path/filepath"
	"strings"
	"testing"
)

// Two commands that read the configuration at once and change different
// things both keep their change; the same entry changed both ways is refused.
func TestSaveConfigMergesConcurrentChanges(t *testing.T) {
	t.Setenv("JARA_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	seed, _ := readConfig()
	seed.Remotes["old"] = Remote{Host: "old.example"}
	seed.Remotes["shared"] = Remote{Host: "shared.example"}
	seed.Default = "old"
	if err := saveConfig(seed); err != nil {
		t.Fatal(err)
	}

	first, _ := readConfig()
	second, _ := readConfig()
	first.Remotes["work"] = Remote{Host: "work.example"}
	first.Bindings["/src/app"] = Binding{Remote: "work", Workspace: "w-1"}
	if err := saveConfig(first); err != nil {
		t.Fatal(err)
	}
	delete(second.Remotes, "old") // a different remote and setting
	second.Default = "shared"
	if err := saveConfig(second); err != nil {
		t.Fatalf("separate changes conflicted: %v", err)
	}
	got, _ := readConfig()
	if _, ok := got.Remotes["work"]; !ok || got.Bindings["/src/app"].Workspace != "w-1" {
		t.Fatalf("first command's changes lost: %+v", got)
	}
	if _, ok := got.Remotes["old"]; ok || got.Default != "shared" || got.Remotes["shared"].Host != "shared.example" {
		t.Fatalf("second command's changes lost: %+v", got)
	}

	third, _ := readConfig()
	fourth, _ := readConfig()
	third.Remotes["shared"] = Remote{Host: "one.example"}
	fourth.Remotes["shared"] = Remote{Host: "two.example"}
	if err := saveConfig(third); err != nil {
		t.Fatal(err)
	}
	if err := saveConfig(fourth); err == nil || !strings.Contains(err.Error(), "remotes.shared") {
		t.Fatalf("conflicting change = %v", err)
	}
	if got, _ = readConfig(); got.Remotes["shared"].Host != "one.example" {
		t.Fatalf("a refused save changed the file: %+v", got.Remotes["shared"])
	}
}
