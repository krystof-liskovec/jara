package jara

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func watchTestRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	writeWatchFile(t, filepath.Join(root, ".gitignore"), "build/\n*.log\n")
	writeWatchFile(t, filepath.Join(root, "src", "a.go"), "package a\n")
	writeWatchFile(t, filepath.Join(root, "build", "out"), "binary\n")
	writeWatchFile(t, filepath.Join(root, ".jaraignore"), "secret\n")
	run("add", ".")
	run("commit", "-qm", "init")
	return root
}

func writeWatchFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRelevantChangesSkipsIgnoredPaths(t *testing.T) {
	root := watchTestRepo(t)
	for _, tc := range []struct {
		changed []string
		want    bool
	}{
		{[]string{"build/out", "src/debug.log", "secret"}, false},
		{[]string{"build/out", "src/a.go"}, true},
		{[]string{"src/new/deleted.go"}, true}, // gone again: still synced
		{[]string{gitWatchRefs}, true},
		{nil, false},
	} {
		changed := map[string]bool{}
		for _, rel := range tc.changed {
			changed[rel] = true
		}
		if got := relevantChanges(root, changed); got != tc.want {
			t.Errorf("relevantChanges(%v) = %v, want %v", tc.changed, got, tc.want)
		}
	}
}

func TestCheckoutFingerprintFollowsEdits(t *testing.T) {
	root := watchTestRepo(t)
	before := checkoutFingerprint(root)
	if checkoutFingerprint(root) != before {
		t.Fatal("fingerprint changed without edits")
	}
	writeWatchFile(t, filepath.Join(root, "src", "a.go"), "package a // edited\n")
	edited := checkoutFingerprint(root)
	if edited == before {
		t.Fatal("fingerprint missed an edit")
	}
	// A second edit of an already modified file changes its size.
	writeWatchFile(t, filepath.Join(root, "src", "a.go"), "package a // edited again\n")
	if checkoutFingerprint(root) == edited {
		t.Fatal("fingerprint missed a second edit")
	}
}

func TestWatchCheckoutReportsEditsCommitsAndNewDirectories(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("file watching is only implemented on Linux")
	}
	root := watchTestRepo(t)
	watcher, err := watchCheckout(root)
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()
	expect := func(want string, action func()) {
		t.Helper()
		action()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case rel := <-watcher.Events():
				if rel == want {
					return
				}
			case <-deadline:
				t.Fatalf("no event for %q", want)
			}
		}
	}
	expect("src/a.go", func() { writeWatchFile(t, filepath.Join(root, "src", "a.go"), "package a // edited\n") })
	// A directory created after the watch started is watched too.
	expect("pkg", func() { writeWatchFile(t, filepath.Join(root, "pkg", "b.go"), "package b\n") })
	expect("pkg/c.go", func() { writeWatchFile(t, filepath.Join(root, "pkg", "c.go"), "package b\n") })
	expect(gitWatchRefs, func() {
		cmd := exec.Command("git", "-C", root, "commit", "-qam", "edit")
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
	})
	expect(gitWatchHead, func() {
		if out, err := exec.Command("git", "-C", root, "switch", "-qc", "feature/x").CombinedOutput(); err != nil {
			t.Fatalf("switch: %v\n%s", err, out)
		}
	})
	// Ignored directories are not watched; git status rewriting the index
	// reports nothing.
	writeWatchFile(t, filepath.Join(root, "build", "out"), "rebuilt\n")
	_ = exec.Command("git", "-C", root, "status").Run()
	writeWatchFile(t, filepath.Join(root, "marker"), "x\n")
	for {
		select {
		case rel := <-watcher.Events():
			switch rel {
			case "marker":
				return
			case "build/out", gitWatchHead, gitWatchRefs, gitWatchUnknown:
				t.Fatalf("unexpected event %q", rel)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no event for marker")
		}
	}
}
