package checkpoint

import (
	"os"
	"path/filepath"
	"testing"
)

// Only commits on top of a checkpoint, with nothing uncommitted on either
// side, make a folder ahead of it.
func TestAheadIsOnlyCommitsBeyond(t *testing.T) {
	for name, c := range map[string]struct {
		before, after func(r Repo, write func(name string), git func(args ...string))
		want          bool
	}{
		"committed": {after: func(_ Repo, w func(string), g func(...string)) { w("a"); g("add", "-A"); g("commit", "-qm", "a") }, want: true},
		"unchanged": {after: func(Repo, func(string), func(...string)) {}},
		"edited":    {after: func(_ Repo, w func(string), _ func(...string)) { w("a") }},
		"committed, edited": {after: func(_ Repo, w func(string), g func(...string)) {
			w("a")
			g("add", "-A")
			g("commit", "-qm", "a")
			w("b")
		}},
		"another branch": {after: func(_ Repo, w func(string), g func(...string)) {
			g("checkout", "-qb", "x")
			w("a")
			g("add", "-A")
			g("commit", "-qm", "a")
		}},
		"rewritten": {after: func(_ Repo, w func(string), g func(...string)) {
			w("a")
			g("add", "-A")
			g("commit", "-qm", "a", "--amend")
		}},
		"checkpoint had edits": {before: func(_ Repo, w func(string), _ func(...string)) { w("draft") },
			after: func(_ Repo, _ func(string), g func(...string)) { g("add", "-A"); g("commit", "-qm", "a") }},
	} {
		t.Run(name, func(t *testing.T) {
			r := Repo{Root: t.TempDir()}
			git := func(args ...string) {
				t.Helper()
				if _, err := r.Git(append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com"}, args...)...); err != nil {
					t.Fatal(err)
				}
			}
			write := func(name string) {
				if err := os.WriteFile(filepath.Join(r.Root, name), []byte(name), 0644); err != nil {
					t.Fatal(err)
				}
			}
			git("init", "-q", "-b", "main")
			write("first")
			git("add", "-A")
			git("commit", "-qm", "first")
			if c.before != nil {
				c.before(r, write, git)
			}
			s, err := r.Take("checkpoint")
			if err != nil {
				t.Fatal(err)
			}
			c.after(r, write, git)
			now, err := r.Look()
			if err != nil {
				t.Fatal(err)
			}
			if got := r.Ahead(s, now); got != c.want {
				t.Fatalf("ahead = %v", got)
			}
		})
	}
}
