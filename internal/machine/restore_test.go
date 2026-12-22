package machine

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/fsutil"
)

// The control plane is put back to an older copy of its store, whole or
// only its database, while a worker went on: the session the worker holds
// lives on, the conversation continues, and nothing the worker has is lost.
func TestARestoredCP(t *testing.T) {
	for _, only := range []string{"cp.db", "."} {
		for _, session := range []string{"held", "stopped", "unproven"} { // the last by a Jara that kept no proofs
			t.Run(map[string]string{"cp.db": "db", ".": "all"}[only]+"-"+session, func(t *testing.T) {
				held := session == "held"
				cpHome, _ := setup(t)
				worker := startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
				ask := func(prompt string) string {
					return admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: prompt}).Reply
				}
				status := func() controlplane.WorkspaceStatus {
					return admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]
				}
				stop := func() { admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"}) }
				admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
				ask("one")
				stop()

				stopCP()
				backup := t.TempDir()
				if out, err := exec.Command("cp", "-a", cpHome+"/"+only, backup).CombinedOutput(); err != nil {
					t.Fatalf("back up: %s", out)
				}
				again := runCP(t, cpHome, "cp.test:2222")
				waitFor(t, "build-1 is linked", func() bool { return linked(t, cpHome, "build-1") })
				ask("two")
				stop()
				ask("three")
				epoch := status().Lease.Epoch
				late := filepath.Join(worker.data, "workspaces", status().ID, "late.txt")
				if err := os.WriteFile(late, []byte("late\n"), 0644); err != nil {
					t.Fatal(err)
				}
				if !held {
					stop()
				}
				time.Sleep(2 * time.Second) // the checkpoint after the turn

				again()
				if session == "unproven" {
					worker.kill()
					path := leasesPath(worker.dir)
					var leases leaseFile
					if err := json.Unmarshal([]byte(readText(t, path)), &leases); err != nil || len(leases.Proofs) != 1 {
						t.Fatalf("leases: %v, %+v", err, leases)
					}
					leases.Proofs = nil
					if err := fsutil.WriteJSON(path, leases); err != nil {
						t.Fatal(err)
					}
				}
				for _, file := range []string{"cp.db", "cp.db-wal", "cp.db-shm"} {
					_ = os.Remove(filepath.Join(cpHome, file))
				}
				if only == "." {
					for _, dir := range []string{"events", "native", "mirrors"} {
						if err := os.RemoveAll(filepath.Join(cpHome, dir)); err != nil {
							t.Fatal(err)
						}
					}
				}
				if out, err := exec.Command("cp", "-a", backup+"/.", cpHome).CombinedOutput(); err != nil {
					t.Fatalf("restore: %s", out)
				}
				runCP(t, cpHome, "cp.test:2222")
				if session == "unproven" {
					worker.run()
				}
				waitFor(t, "build-1 is linked", func() bool { return linked(t, cpHome, "build-1") })
				if ws := status(); held && (ws.Lease.State != "running" || ws.Lease.Epoch != epoch) {
					t.Errorf("the live session was not kept at epoch %d: %+v", epoch, ws.Lease)
				}
				if reply := ask("four"); !strings.Contains(reply, "codex: four (turn 4)") {
					t.Errorf("the agent went on with %q", reply)
				}
				if session == "unproven" { // the files here are newer than the checkpoint, and kept
					if got := gitIn(t, filepath.Dir(late), "for-each-ref", "--format=%(refname)", "refs/jara/aside"); got == "" {
						t.Error("the work after the backup was not set aside")
					} else if got = gitIn(t, filepath.Dir(late), "show", strings.Fields(got)[0]+":late.txt"); got != "late" {
						t.Errorf("the set-aside work has %q", got)
					}
				} else if got := readText(t, late); got != "late\n" {
					t.Errorf("late.txt = %q", got)
				}
				waitFor(t, "the transcript is whole", func() bool {
					_, events := transcript(t, cpHome)
					var said []string
					for _, e := range events {
						if e.Kind == "user.message" {
							for _, word := range []string{"one", "two", "three", "four"} {
								if strings.Contains(string(e.Data), `"`+word) {
									said = append(said, word)
								}
							}
						}
					}
					return strings.Join(said, " ") == "one two three four"
				})
				stop()
			})
		}
	}
}
