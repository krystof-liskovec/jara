package jara

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatusLineHidesTurnedOffItems(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	model := chatViewModel{ControlModel: "Opus 5.5", ControlReasoning: "High", ControlContext: "40%"}
	all := layoutChatControls(model, 160, false, false)
	if line := all.lines[0]; !strings.Contains(line, "(F2/F3)") || !strings.Contains(line, "Context 40%") || all.keys == "" {
		t.Fatalf("everything shows by default: %q keys %q", line, all.keys)
	}
	u := &chatUI{}
	if err := u.runChatStatusLineCommand("model,auto"); err != nil {
		t.Fatal(err)
	}
	if loadChatStatusLine() != u.statusHidden {
		t.Fatalf("the choice was not saved")
	}
	model.StatusHidden = u.statusHidden
	lean := layoutChatControls(model, 160, false, false)
	if len(lean.lines) != 1 || lean.lines[0] != "◈ Opus 5.5  "+chatAutoModeLabel(false) || lean.keys != "" {
		t.Fatalf("only the model and auto mode show: %q keys %q", lean.lines, lean.keys)
	}
	if err := u.runChatStatusLineCommand("all"); err != nil || u.statusHidden != 0 {
		t.Fatalf("all shows everything again: %v %b", err, u.statusHidden)
	}
	for index := range chatStatusItems {
		u.statusHidden = u.statusHidden.toggle(index)
	}
	model.StatusHidden = u.statusHidden
	if none := layoutChatControls(model, 160, false, false); none.lines != nil {
		t.Fatalf("with everything off the row goes: %q", none.lines)
	}
}

func TestStatusLineUnknownItemChangesNothing(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	var out strings.Builder
	u := &chatUI{out: &out}
	if err := u.runChatStatusLineCommand("model,bogus"); err != nil {
		t.Fatal(err)
	}
	if u.statusHidden != 0 || !strings.Contains(out.String(), `"bogus"`) {
		t.Fatalf("hidden %b, said %q", u.statusHidden, out.String())
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("JARA_DATA"), "statusline.json")); !os.IsNotExist(err) {
		t.Fatalf("saved a rejected choice: %v", err)
	}
}

func TestProjectRowShowsWorkingTreeChanges(t *testing.T) {
	isolatedGit(t)
	repo := t.TempDir()
	runTestGit(t, repo, "init", "-q", "-b", "main")
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.txt", "one\ntwo\nthree\n")
	write("b.txt", "old\n")
	runTestGit(t, repo, "add", ".")
	runTestGit(t, repo, "commit", "-qm", "base")
	if got := collectChatProjectLocation(repo); got.label(80) != got.placeLabel(80)+" · clean" {
		t.Fatalf("a clean tree: %q", got.label(80))
	}
	write("a.txt", "one\n2\nthree\nfour\n")
	runTestGit(t, repo, "mv", "b.txt", "c.txt")
	write("new.txt", "fresh\n")
	got := collectChatProjectLocation(repo)
	if got.Files != 3 || got.Added != 2 || got.Removed != 1 {
		t.Fatalf("changes = %+v", got)
	}
	if label := got.label(80); !strings.HasSuffix(label, " · main · 3 files +2 −1") && !strings.HasSuffix(label, "main · 3 files +2 −1") {
		t.Fatalf("label = %q", label)
	}
	if label := got.label(20); strings.Contains(label, "files") {
		t.Fatalf("a narrow row keeps the place, not the changes: %q", label)
	}
}
