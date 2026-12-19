// Package testenv keeps tests away from the user's own Jara, Codex and
// Claude Code data.
package testenv

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Isolate points HOME and every data and configuration location Jara and
// the agent CLIs use at a fresh temporary directory, so a test that forgets
// its own setup cannot read or change the user's real files. Tests that set
// their own values with t.Setenv still override these. Call it from
// TestMain; the returned function removes the directory.
func Isolate() (cleanup func()) {
	dir, err := os.MkdirTemp("", "jara-test-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "isolate test environment:", err)
		os.Exit(1)
	}
	// Go's caches stay the user's: under the new HOME a go command would
	// download every module again, into a read-only cache nothing removes.
	keepGoCaches()
	for key, value := range map[string]string{
		"HOME":              dir,
		"XDG_CONFIG_HOME":   filepath.Join(dir, ".config"),
		"XDG_DATA_HOME":     filepath.Join(dir, ".local", "share"),
		"XDG_STATE_HOME":    filepath.Join(dir, ".local", "state"),
		"JARA_DATA":         filepath.Join(dir, ".local", "share", "jara"),
		"JARA_CONFIG":       filepath.Join(dir, ".config", "jara", "config.json"),
		"CODEX_HOME":        filepath.Join(dir, ".codex"),
		"CLAUDE_CONFIG_DIR": filepath.Join(dir, ".claude"),
		// No control plane a test starts looks at the real npm registry.
		"JARA_AUTO_UPDATE":  "off",
		"JARA_NPM_REGISTRY": "http://127.0.0.1:9",
	} {
		if err = os.Setenv(key, value); err != nil {
			fmt.Fprintln(os.Stderr, "isolate test environment:", err)
			os.Exit(1)
		}
	}
	return func() { removeAll(dir) }
}

// keepGoCaches pins GOPATH and GOCACHE to where they are before HOME moves.
func keepGoCaches() {
	if home, err := os.UserHomeDir(); err == nil && os.Getenv("GOPATH") == "" {
		_ = os.Setenv("GOPATH", filepath.Join(home, "go"))
	}
	if cache, err := os.UserCacheDir(); err == nil && os.Getenv("GOCACHE") == "" {
		_ = os.Setenv("GOCACHE", filepath.Join(cache, "go-build"))
	}
}

// removeAll removes dir even where a tool left read-only folders in it, as
// Go's module cache does.
func removeAll(dir string) {
	if os.RemoveAll(dir) == nil {
		return
	}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(path, 0700)
		}
		return nil
	})
	_ = os.RemoveAll(dir)
}
