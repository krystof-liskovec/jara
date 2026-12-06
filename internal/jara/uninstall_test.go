package jara

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Uninstall removes leftover rollback containers and upgrade images, and an
// image that cannot be removed does not stop it halfway.
func TestUninstallRemovesUpgradeLeftovers(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "docker.log")
	fake := `#!/bin/sh
echo "$*" >> "` + log + `"
case "$1 $2" in
"ps -a") printf '%s\n' jara-agent-work jara-agent-work-rollback-ab12cd34 jara-agent-other unrelated ;;
"image ls") case "$5" in
  jara-upgrade-jara-work) echo jara-upgrade-jara-work:previous-ab12cd34 ;;
  jara-update-jara-work) echo jara-update-jara-work:server-1 ;;
  esac ;;
"image rm") [ "$3" = jara-update-jara-work:server-1 ] && exit 1 ;;
esac
exit 0
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(fake), 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", uninstallHostCommand("work")+"; echo done")
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "done") || !strings.Contains(string(out), "Kept image jara-update-jara-work:server-1") {
		t.Fatalf("uninstall command: %v\n%s", err, out)
	}
	data, _ := os.ReadFile(log)
	calls := string(data)
	for _, want := range []string{"rm -f jara-agent-work\n", "rm -f jara-agent-work-rollback-ab12cd34\n",
		"image rm jara-agent-work\n", "image rm jara-upgrade-jara-work:previous-ab12cd34\n", "image rm jara-update-jara-work:server-1\n"} {
		if !strings.Contains(calls, want) {
			t.Fatalf("missing docker %q in:\n%s", want, calls)
		}
	}
	if strings.Contains(calls, "rm -f jara-agent-other") || strings.Contains(calls, "rm -f unrelated") {
		t.Fatalf("removed another deployment's container:\n%s", calls)
	}
}
