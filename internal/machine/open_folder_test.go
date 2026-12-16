package machine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJaraInAFolderFindsOrAddsItsWorkspace(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	cpHome, dir := setup(t)
	linkClient(t, cpHome, dir, "laptop")
	checkout := filepath.Join(t.TempDir(), "shop")
	gitIn(t, filepath.Dir(checkout), "clone", "-q", originRepo(t), checkout)
	nested := filepath.Join(checkout, "web", "src")
	if err := os.MkdirAll(nested, 0755); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder

	// Not a workspace yet, and nobody to ask: nothing is added.
	if _, err := folderWorkspace(dir, nested, false, strings.NewReader("y\n"), &out); err == nil || !strings.Contains(err.Error(), "not a workspace yet") {
		t.Fatalf("without a terminal: %v", err)
	}
	if len(folders(dir)) != 0 {
		t.Fatal("a folder was added without asking")
	}
	// The repository's top is added, from a folder inside it.
	added, err := folderWorkspace(dir, nested, true, nil, &out)
	if err != nil {
		t.Fatal(err)
	}
	if added.Path != checkout || added.Name != "shop" {
		t.Fatalf("added %+v", added)
	}
	// Later runs, anywhere in it, find the same workspace.
	again, err := folderWorkspace(dir, filepath.Join(checkout, "web"), false, nil, &out)
	if err != nil || again.Workspace != added.Workspace {
		t.Fatalf("again: %+v %v", again, err)
	}
	home, _ := os.UserHomeDir()
	if _, err = folderWorkspace(dir, home, true, nil, &out); err == nil {
		t.Fatal("the home folder was added as a workspace")
	}
}
