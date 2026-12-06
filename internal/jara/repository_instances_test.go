package jara

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/fsutil"
)

func TestRepositoryInstancesKeepSeveralPerProvider(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	for _, instance := range []repositoryInstance{
		{"gitlab", "gitlab.com", "one"},
		{"gitlab", "gitlab.example.org", "two"},
		{"gitea", "https://git.example.org", "three"},
		{"gitlab", "gitlab.com", "rotated"},
	} {
		if err := saveRepositoryInstance(instance.Provider, instance.Host, instance.Token); err != nil {
			t.Fatal(err)
		}
	}
	providers := remoteRepositoryProviders()
	if len(providers) != 3 {
		t.Fatalf("providers = %+v", providers)
	}
	found, err := findRepositoryInstance("gitlab", "gitlab.example.org")
	if err != nil || found.Token != "two" {
		t.Fatalf("found %+v, %v", found, err)
	}
	if found, err = findRepositoryInstance("gitlab", "gitlab.com"); err != nil || found.Token != "rotated" {
		t.Fatalf("token was not replaced: %+v, %v", found, err)
	}
	if found, err = findRepositoryInstance("gitlab", ""); err != nil || found.Host != "gitlab.com" {
		t.Fatalf("older clients should get the first instance: %+v, %v", found, err)
	}
	if _, err = findRepositoryInstance("gitea", "https://other.example.org"); err == nil {
		t.Fatal("found an instance that was never saved")
	}
}

func TestRepositoryInstancesReadLegacyCredentials(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	if err := fsutil.WriteJSON(legacyProviderCredentialPath("gitea"), providerCredential{Host: "https://git.example.org", Token: "old"}); err != nil {
		t.Fatal(err)
	}
	if err := saveRepositoryInstance("gitlab", "gitlab.com", "new"); err != nil {
		t.Fatal(err)
	}
	providers := remoteRepositoryProviders()
	if len(providers) != 2 || providers[0].Name != "gitea" || providers[1].Name != "gitlab" {
		t.Fatalf("legacy instance was not kept: %+v", providers)
	}
}

func TestGiteaInstancesGetSeparateTeaLogins(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	dir := t.TempDir()
	t.Setenv("JARA_DATA", filepath.Join(dir, "data"))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CAPTURE", filepath.Join(dir, "capture"))
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$CAPTURE\"\n"
	if err := os.WriteFile(filepath.Join(dir, "tea"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"https://one.example.org", "https://two.example.org"} {
		if err := configureRepositoryInstance("gitea", host, []byte("token")); err != nil {
			t.Fatal(err)
		}
	}
	calls, _ := os.ReadFile(filepath.Join(dir, "capture"))
	lines := strings.Split(strings.TrimSpace(string(calls)), "\n")
	if len(lines) != 2 || strings.Fields(lines[0])[3] == strings.Fields(lines[1])[3] {
		t.Fatalf("tea logins share a name: %q", lines)
	}
	if len(remoteRepositoryProviders()) != 2 {
		t.Fatal("second Gitea instance replaced the first")
	}
}

// Tea refuses to add a login that exists, so a rotated token replaces the
// login Jara added for that instance and no other.
func TestGiteaTokenRotationReplacesItsTeaLogin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	dir := t.TempDir()
	t.Setenv("JARA_DATA", filepath.Join(dir, "data"))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("LOGINS", filepath.Join(dir, "logins"))
	script := `#!/bin/sh
touch "$LOGINS"
case "$2" in
add) grep -qx "$4" "$LOGINS" && exit 1; echo "$4" >> "$LOGINS";;
delete) grep -vx "$3" "$LOGINS" > "$LOGINS.new"; mv "$LOGINS.new" "$LOGINS";;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "tea"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "logins"), []byte("personal\n"), 0600); err != nil {
		t.Fatal(err)
	}
	host := "https://git.example.org"
	for _, token := range []string{"first", "first", "rotated"} {
		if err := configureRepositoryInstance("gitea", host, []byte(token)); err != nil {
			t.Fatalf("token %s: %v", token, err)
		}
	}
	logins, _ := os.ReadFile(filepath.Join(dir, "logins"))
	if lines := strings.Fields(string(logins)); len(lines) != 2 || lines[0] != "personal" || !strings.HasPrefix(lines[1], "jara-") {
		t.Fatalf("logins %q", lines)
	}
	if found, err := findRepositoryInstance("gitea", host); err != nil || found.Token != "rotated" {
		t.Fatalf("found %+v, %v", found, err)
	}
}

func TestNormalizeInstanceAddress(t *testing.T) {
	for _, c := range []struct{ provider, in, want string }{
		{"gitlab", "https://gitlab.example.org/", "gitlab.example.org"},
		{"gitlab", "gitlab.com", "gitlab.com"},
		{"gitea", "git.example.org", "https://git.example.org"},
		{"gitea", "https://git.example.org/", "https://git.example.org"},
	} {
		if got := normalizeInstanceAddress(c.provider, c.in); got != c.want {
			t.Errorf("%s %q = %q, want %q", c.provider, c.in, got, c.want)
		}
	}
}
