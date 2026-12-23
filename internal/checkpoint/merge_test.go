package checkpoint

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Merge brings a clone's changes, committed or not, among this checkout's
// own uncommitted ones, and leaves HEAD and the index alone.
func TestMergeBringsAClonesChanges(t *testing.T) {
	here, there := Repo{Root: t.TempDir()}, Repo{Root: filepath.Join(t.TempDir(), "clone")}
	git := func(r Repo, args ...string) string {
		t.Helper()
		out, err := r.Git(append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	write := func(r Repo, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(r.Root, name), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(here.Root, name))
		return string(data)
	}
	git(here, "init", "-q", "-b", "main")
	write(here, "both.txt", "1\n2\n3\n4\n5\n6\n7\n8\n9\n")
	write(here, "gone.txt", "gone\n")
	write(here, "image.bin", "\x00\x01")
	git(here, "add", "-A")
	git(here, "commit", "-qm", "first")
	base := git(here, "rev-parse", "HEAD")
	if _, err := Git(filepath.Dir(there.Root), "clone", "-q", here.Root, there.Root); err != nil {
		t.Fatal(err)
	}

	write(there, "both.txt", "1\n2\n3\n4\n5\n6\n7\n8\nnine\n")
	git(there, "commit", "-qam", "theirs")
	write(there, "latin.txt", "caf\xe9\n") // not UTF-8, not committed
	git(there, "rm", "-q", "gone.txt")
	patchOf := func() []byte {
		t.Helper()
		tree, _, err := WorkingTree(there.Root)
		if err != nil {
			t.Fatal(err)
		}
		patch, err := there.GitInput(nil, nil, "diff-tree", "-r", "-p", "--binary", base, tree)
		if err != nil {
			t.Fatal(err)
		}
		return patch
	}

	write(here, "both.txt", "one\n2\n3\n4\n5\n6\n7\n8\n9\n")
	write(here, "staged.txt", "staged\n")
	git(here, "add", "staged.txt")
	merged, err := Merge(here.Root, base, patchOf())
	if err != nil || len(merged.Conflicts) != 0 || merged.Stat.Files != 3 {
		t.Fatalf("merge: %+v %v", merged, err)
	}
	if got := read("both.txt"); got != "one\n2\n3\n4\n5\n6\n7\n8\nnine\n" {
		t.Fatalf("both.txt = %q", got)
	}
	if read("latin.txt") != "caf\xe9\n" || read("gone.txt") != "" || read("staged.txt") != "staged\n" {
		t.Fatal("the other files are not as merged")
	}
	if git(here, "rev-parse", "HEAD") != base || git(here, "diff", "--cached", "--name-only") != "staged.txt" {
		t.Fatal("HEAD or the index changed")
	}

	// Again, nothing is new.
	if merged, err = Merge(here.Root, base, patchOf()); err != nil || merged.Stat.Files != 0 || len(merged.Conflicts) != 0 {
		t.Fatalf("again: %+v %v", merged, err)
	}

	// The same line, and a binary file, changed on both sides.
	write(there, "both.txt", "eins\n2\n3\n4\n5\n6\n7\n8\nnine\n")
	write(there, "image.bin", "\x00\x02")
	write(here, "image.bin", "\x00\x03")
	merged, err = Merge(here.Root, base, patchOf())
	if err != nil || !slices.Equal(merged.Conflicts, []string{"both.txt", "image.bin"}) {
		t.Fatalf("conflicts: %+v %v", merged, err)
	}
	if read("image.bin") != "\x00\x03" {
		t.Fatal("the binary file is not this checkout's")
	}
	write(there, "both.txt", "one\n2\n3\n4\n5\n6\n7\n8\nnine\n")
	write(here, "both.txt", "one\n2\n3\n4\n5\n6\n7\n8\nnine\n")
	if merged, err = Merge(here.Root, base, patchOf()); err != nil || !slices.Equal(merged.Conflicts, []string{"image.bin"}) {
		t.Fatalf("only the binary conflict: %+v %v", merged, err)
	}

	if _, err = Merge(here.Root, "1234567890123456789012345678901234567890", patchOf()); err == nil {
		t.Fatal("merged from an unknown commit")
	}
}
