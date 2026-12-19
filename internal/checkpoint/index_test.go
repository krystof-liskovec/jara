package checkpoint

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// freshTree is the working tree as a fresh copy of the repository's index
// stages it, as checkpoints did before the private index.
func freshTree(t *testing.T, root string) string {
	t.Helper()
	r := Repo{Root: root}
	gitDir, err := r.git(nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		t.Fatal(err)
	}
	indexFile := filepath.Join(t.TempDir(), "index")
	if data, err := os.ReadFile(filepath.Join(gitDir, "index")); err == nil {
		if err = os.WriteFile(indexFile, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"GIT_INDEX_FILE=" + indexFile}
	if _, err = r.git(env, "add", "--all", "--", ":/"); err != nil {
		t.Fatal(err)
	}
	tree, err := r.git(env, "write-tree")
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func lookTree(t *testing.T, root string) Snapshot {
	t.Helper()
	s, err := Repo{Root: root}.Look()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestThePrivateIndexStagesWhatAFreshCopyWould(t *testing.T) {
	root := repo(t)
	write(t, root, "vendor/kept.txt", "tracked, and ignored later\n")
	commit(t, root, "vendor")
	steps := []struct {
		name string
		do   func()
	}{
		{"an untracked file", func() { write(t, root, "notes/draft.txt", "draft\n") }},
		{"the untracked file changes", func() { write(t, root, "notes/draft.txt", "draft, longer\n") }},
		{"the untracked file becomes ignored", func() { write(t, root, ".gitignore", "*.log\nnotes/\nvendor/\n") }},
		{"a tracked file is ignored but stays", func() { write(t, root, "vendor/kept.txt", "changed\n") }},
		{"an untracked file goes away", func() {
			write(t, root, "tmp.txt", "x\n")
			lookTree(t, root)
			if err := os.Remove(filepath.Join(root, "tmp.txt")); err != nil {
				t.Fatal(err)
			}
		}},
		{"the user untracks a file", func() {
			if _, err := Git(root, "rm", "--cached", "-q", "tracked.txt"); err != nil {
				t.Fatal(err)
			}
		}},
		{"the user stages a file", func() {
			write(t, root, "staged.txt", "staged\n")
			if _, err := Git(root, "add", "staged.txt"); err != nil {
				t.Fatal(err)
			}
		}},
		{"the ignore rules no longer ignore it", func() { write(t, root, ".gitignore", "*.log\n") }},
	}
	for _, step := range steps {
		step.do()
		got := lookTree(t, root)
		if want := freshTree(t, root); got.Tree != want {
			t.Fatalf("%s: the private index staged %s, a fresh copy %s", step.name, got.Tree, want)
		}
	}
	if s := lookTree(t, root); s.Index == "" {
		t.Fatalf("the staged file is not recorded: %+v", s)
	}
}

func TestABrokenPrivateIndexStartsOver(t *testing.T) {
	root := repo(t)
	write(t, root, "new.txt", "new\n")
	want := lookTree(t, root).Tree
	if err := os.WriteFile(filepath.Join(root, ".git", "jara", "index"), []byte("not an index"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := lookTree(t, root).Tree; got != want {
		t.Fatalf("after a broken private index: %s, want %s", got, want)
	}
}

func TestOldScratchIndexesAreSweptAway(t *testing.T) {
	root := repo(t)
	old := filepath.Join(root, ".git", "jara-index-123")
	recent := filepath.Join(root, ".git", "jara-index-456")
	for _, dir := range []string{old, recent} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	long := time.Now().Add(-2 * scratchAge)
	if err := os.Chtimes(old, long, long); err != nil {
		t.Fatal(err)
	}
	lookTree(t, root)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("an old scratch index is still there: %v", err)
	}
	if _, err := os.Stat(recent); err != nil {
		t.Fatalf("a recent scratch index went: %v", err)
	}
}

func TestLookThenCommitRecordsWhatTakeWould(t *testing.T) {
	root := repo(t)
	write(t, root, "tracked.txt", "changed\n")
	r := Repo{Root: root}
	now, err := r.Look()
	if err != nil || now.Commit != "" {
		t.Fatalf("look: %+v %v", now, err)
	}
	if changed, err := r.Changed(now); err != nil || changed {
		t.Fatalf("nothing changed since the look: %v %v", changed, err)
	}
	s, err := r.Commit(now, "checkpoint")
	if err != nil || s.Commit == "" || s.Tree != now.Tree {
		t.Fatalf("commit: %+v %v", s, err)
	}
	if tree, _ := r.Git("rev-parse", s.Commit+"^{tree}"); tree != now.Tree {
		t.Fatalf("the commit's tree is %s, not %s", tree, now.Tree)
	}
}

// The staged tree only the private index wrote may be pruned by the
// repository's gc; the next look writes it again.
func TestAPrunedStagedTreeIsWrittenAgain(t *testing.T) {
	root := repo(t)
	write(t, root, "tracked.txt", "staged\n")
	r := Repo{Root: root}
	if out, err := r.Git("add", "tracked.txt"); err != nil {
		t.Fatal(out)
	}
	write(t, root, "tracked.txt", "changed after staging\n") // so only the staged tree has it
	first, err := r.Look()
	if err != nil || first.Index == "" {
		t.Fatalf("look: %+v %v", first, err)
	}
	object := filepath.Join(root, ".git", "objects", first.Index[:2], first.Index[2:])
	if err = os.Remove(object); err != nil {
		t.Fatal(err)
	}
	again, err := r.Look()
	if err != nil || again.Index != first.Index {
		t.Fatalf("look after the prune: %+v %v", again, err)
	}
	if _, err = r.Git("cat-file", "-e", again.Index+"^{tree}"); err != nil {
		t.Fatal("the staged tree was not written again")
	}
	if s, err := r.Commit(again, "checkpoint"); err != nil || s.Commit == "" {
		t.Fatalf("commit after the prune: %+v %v", s, err)
	}
}
