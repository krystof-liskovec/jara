package jara

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateBlankWorkspace(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	w, err := createBlankWorkspace("  My new app  ")
	if err != nil {
		t.Fatal(err)
	}
	if w.Name != "My new app" || !w.Ready || w.URL != "" {
		t.Fatalf("unexpected workspace %+v", w)
	}
	if _, err = os.Stat(filepath.Join(w.Path, ".git")); err != nil {
		t.Fatalf("blank project is not a Git repository: %v", err)
	}
	saved, err := workspaceInfo(w.ID)
	if err != nil || saved.ID != w.ID || saved.Name != w.Name || !saved.Ready {
		t.Fatalf("saved workspace %+v, %v", saved, err)
	}
	other, err := createBlankWorkspace("My new app")
	if err != nil || other.ID == w.ID {
		t.Fatalf("same name should create a separate project: %+v, %v", other, err)
	}
	if got := projectName(conversationProject{Workspace: w, Path: w.Path}); got != "My new app" {
		t.Fatalf("project name = %q", got)
	}
}

func TestValidateBlankProjectName(t *testing.T) {
	for _, name := range []string{"", "   ", "bad\nname", strings.Repeat("x", maxBlankProjectName+1)} {
		if _, err := validateBlankProjectName(name); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	if got, err := validateBlankProjectName(" ok name "); err != nil || got != "ok name" {
		t.Fatalf("got %q, %v", got, err)
	}
}
