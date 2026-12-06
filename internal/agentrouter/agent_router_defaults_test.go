package agentrouter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Claude Code's settings are often dotfile-managed symlinks: Jara edits the
// file they point to and keeps its permissions.
func TestClaudeSettingsEditsKeepSymlinksAndPermissions(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	dotfiles := t.TempDir()
	for _, path := range []string{claudeSettingsPath(), ClaudeConfigPath()} {
		target := filepath.Join(dotfiles, filepath.Base(path))
		if err := os.WriteFile(target, []byte(`{"theme":"dark"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Skip("symlinks unavailable:", err)
		}
	}
	if err := writeClaudeDefaultModel("sonnet"); err != nil {
		t.Fatal(err)
	}
	if err := MarkClaudeOnboarded(); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{claudeSettingsPath(): `"model": "sonnet"`, ClaudeConfigPath(): `"hasCompletedOnboarding": true`} {
		if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("%s is no longer a link: %v", path, err)
		}
		target := filepath.Join(dotfiles, filepath.Base(path))
		data, _ := os.ReadFile(target)
		if !strings.Contains(string(data), want) || !strings.Contains(string(data), `"theme": "dark"`) {
			t.Fatalf("%s: %s", target, data)
		}
		if info, _ := os.Stat(target); info.Mode().Perm() != 0o644 {
			t.Fatalf("%s mode %v", target, info.Mode())
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
}
