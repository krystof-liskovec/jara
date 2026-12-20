package controlplane

import "testing"

func TestCheckOriginTakesWhatAWorkerCanClone(t *testing.T) {
	for _, ok := range []string{
		"https://github.com/me/app.git", "https://gitea.example.com:3000/me/app", "ssh://git@host:2222/me/app.git",
		"git@github.com:me/app.git", "git://host/app",
	} {
		if err := checkOrigin(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"app", "/home/me/app", "file:///home/me/app", "https://host", "https://host/", "git@host:", "https://host/a b"} {
		if checkOrigin(bad) == nil {
			t.Errorf("%s was taken", bad)
		}
	}
}

func TestSuggestNameComesFromTheRepository(t *testing.T) {
	taken := map[string]bool{"app": true, "app-2": true}
	for origin, want := range map[string]string{
		"https://github.com/me/My_Repo.git":   "my-repo",
		"git@github.com:me/app.git":           "app-3",
		"ssh://git@host:2222/team/tools/cli/": "cli",
		"https://host/me/---":                 "workspace",
	} {
		if got := suggestName(origin, taken); got != want {
			t.Errorf("%s: %q, want %q", origin, got, want)
		}
	}
}
