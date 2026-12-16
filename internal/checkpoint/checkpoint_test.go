package checkpoint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.name", "Test"}, {"config", "user.email", "test@example.com"},
	} {
		if _, err := Git(root, args...); err != nil {
			t.Fatal(err)
		}
	}
	write(t, root, "tracked.txt", "one\n")
	write(t, root, "gone.txt", "will be deleted\n")
	write(t, root, ".gitignore", "*.log\n")
	commit(t, root, "first")
	return root
}

func write(t *testing.T, root, name, text string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

func commit(t *testing.T, root, message string) {
	t.Helper()
	if _, err := Git(root, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := Git(root, "commit", "-qm", message); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, root, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		return "<missing>"
	}
	return string(data)
}

func TestACheckpointMovesWorkWithoutTouchingTheIndex(t *testing.T) {
	src := repo(t)
	write(t, src, "unpublished.txt", "a commit not pushed anywhere\n")
	commit(t, src, "unpublished")
	write(t, src, "tracked.txt", "one\ntwo\n")
	write(t, src, "staged.txt", "staged\n")
	if _, err := Git(src, "add", "staged.txt"); err != nil {
		t.Fatal(err)
	}
	write(t, src, "sub/new.txt", "untracked\n")
	write(t, src, "debug.log", "ignored\n")
	if err := os.Remove(filepath.Join(src, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	statusBefore, _ := Git(src, "status", "--porcelain")

	s, err := Take(src, "checkpoint")
	if err != nil {
		t.Fatal(err)
	}
	if s.Branch != "main" || s.Head == "" || s.Commit == "" {
		t.Fatalf("snapshot: %+v", s)
	}
	if statusAfter, _ := Git(src, "status", "--porcelain"); statusAfter != statusBefore {
		t.Fatalf("taking a checkpoint changed the index:\n%s\n---\n%s", statusBefore, statusAfter)
	}
	if changed, err := Changed(src, s); err != nil || changed {
		t.Fatalf("changed right after: %v %v", changed, err)
	}
	write(t, src, "tracked.txt", "one\ntwo\nthree\n")
	if changed, _ := Changed(src, s); !changed {
		t.Fatal("an edit was not seen")
	}

	// Another machine with an older clone of the same repository.
	dst := t.TempDir()
	if _, err := Git(dst, "clone", "-q", src, "."); err != nil {
		t.Fatal(err)
	}
	if _, err := Git(dst, "reset", "-q", "--hard", "HEAD~1"); err != nil {
		t.Fatal(err)
	}
	if _, err := Git(dst, "fetch", "-q", src, s.Commit); err != nil {
		t.Fatal(err)
	}
	if stale, err := Stale(dst, s); err != nil || stale {
		t.Fatalf("a clean older clone is stale: %v %v", stale, err)
	}
	if err = Restore(dst, s); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"tracked.txt": "one\ntwo\n", "staged.txt": "staged\n", "sub/new.txt": "untracked\n",
		"unpublished.txt": "a commit not pushed anywhere\n", "gone.txt": "<missing>", "debug.log": "<missing>",
	} {
		if got := read(t, dst, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if h, _ := Git(dst, "rev-parse", "HEAD"); h != s.Head {
		t.Fatalf("HEAD %s, want %s", h, s.Head)
	}
	// What was staged is staged again, and nothing else.
	if status, _ := Git(dst, "status", "--porcelain"); status != statusBefore {
		t.Fatalf("restored status:\n%s\nwant:\n%s", status, statusBefore)
	}
	if again, _ := Take(dst, "again"); again.Tree != s.Tree || again.Index != s.Index || s.Index == "" {
		t.Fatalf("the restored checkout differs: %+v, took %+v", again, s)
	}
	if matches, err := (Repo{Root: dst}).Matches(s); err != nil || !matches {
		t.Fatalf("the restored checkout does not match: %v %v", matches, err)
	}
}

func TestStaleWorkIsNoticed(t *testing.T) {
	root := repo(t)
	s, err := Take(root, "checkpoint")
	if err != nil {
		t.Fatal(err)
	}
	if stale, _ := Stale(root, s); stale {
		t.Fatal("unchanged work is stale")
	}
	write(t, root, "tracked.txt", "edited here\n")
	if stale, _ := Stale(root, s); !stale {
		t.Fatal("an edit is not stale")
	}
	if _, err = Git(root, "checkout", "-q", "--", "tracked.txt"); err != nil {
		t.Fatal(err)
	}
	write(t, root, "x.txt", "x\n")
	commit(t, root, "local commit")
	if stale, _ := Stale(root, s); !stale {
		t.Fatal("a commit the checkpoint lacks is not stale")
	}
	if err = Restore(root, Snapshot{}); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("restoring nothing: %v", err)
	}
}

func TestAFolderIsKeptWithoutChangingIt(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, "main.go", "package main\n")
	write(t, folder, ".gitignore", "build/\n")
	write(t, folder, "build/out.bin", "ignored\n")
	r := Repo{Root: folder, GitDir: filepath.Join(t.TempDir(), "own.git")}
	if err := r.Init(); err != nil {
		t.Fatal(err)
	}
	if err := r.Base("main"); err != nil {
		t.Fatal(err)
	}
	write(t, folder, "main.go", "package main\n\nfunc main() {}\n")
	s, err := r.Take("checkpoint")
	if err != nil || s.Head == "" || s.Branch != "main" {
		t.Fatalf("snapshot: %+v %v", s, err)
	}
	if _, err = os.Stat(filepath.Join(folder, ".git")); !os.IsNotExist(err) {
		t.Fatalf("the folder got a .git: %v", err)
	}

	// A worker's checkout continues from it.
	dst := t.TempDir()
	if _, err = Git(dst, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	if _, err = Git(dst, "fetch", "-q", r.GitDir, s.Commit); err != nil {
		t.Fatal(err)
	}
	if stale, err := Stale(dst, s); err != nil || stale {
		t.Fatalf("an empty checkout is stale: %v %v", stale, err)
	}
	if err = Restore(dst, s); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dst, "main.go"); got != "package main\n\nfunc main() {}\n" {
		t.Fatalf("main.go = %q", got)
	}
	if got := read(t, dst, "build/out.bin"); got != "<missing>" {
		t.Fatal("an ignored file came along")
	}
	if err = r.Base("main"); err != nil {
		t.Fatal("Base on a folder with history:", err)
	}
}

// A checkpoint with nothing staged records no index, and one that has the
// index carries it even when only its commit is known.
func TestTheIndexIsRecordedOnlyWhenItDiffers(t *testing.T) {
	root := repo(t)
	write(t, root, "tracked.txt", "edited\n")
	s, err := Take(root, "checkpoint")
	if err != nil || s.Index != "" {
		t.Fatalf("nothing staged: %+v %v", s, err)
	}
	if _, err = Git(root, "add", "tracked.txt"); err != nil {
		t.Fatal(err)
	}
	staged, err := Take(root, "checkpoint")
	if err != nil || staged.Index == "" || staged.Tree != s.Tree {
		t.Fatalf("staged: %+v %v", staged, err)
	}
	if got := (Repo{Root: root}).IndexOf(Snapshot{Commit: staged.Commit, Head: staged.Head}); got != staged.Index {
		t.Fatalf("index from the commit alone: %q, want %q", got, staged.Index)
	}
	if changed, _ := Changed(root, s); !changed {
		t.Fatal("staging was not seen as a change")
	}
}
