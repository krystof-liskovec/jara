package checkpoint

import "testing"

func TestCommitsOnABranchNotCheckedOutAreNoticed(t *testing.T) {
	root := repo(t)
	git := func(args ...string) string {
		t.Helper()
		out, err := Git(root, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	s, err := Take(root, "checkpoint")
	if err != nil {
		t.Fatal(err)
	}
	lost := func() Snapshot {
		t.Helper()
		r := Repo{Root: root}
		now, err := r.Look()
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.LostBranch(s, now)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	git("checkout", "-q", "-b", "other")
	if got := lost(); got.Head != "" {
		t.Fatalf("main has nothing new, but %+v", got)
	}
	git("checkout", "-q", "main")
	write(t, root, "mine.txt", "unpushed\n")
	commit(t, root, "mine")
	tip := git("rev-parse", "HEAD")
	git("checkout", "-q", "other")
	if stale, err := Stale(root, s); err != nil || stale {
		t.Fatalf("stale %v %v", stale, err)
	}
	if got := lost(); got.Head != tip || got.Branch != "main" || got.Tree != git("rev-parse", tip+"^{tree}") {
		t.Fatalf("lost %+v, want %s", got, tip)
	}
	git("branch", "keeps-it", tip)
	if got := lost(); got.Head != "" {
		t.Fatalf("another branch has the commit, but %+v", got)
	}
}
