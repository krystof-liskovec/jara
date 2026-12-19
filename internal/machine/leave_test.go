package machine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
)

// jara leave revokes the machine on its control plane and deletes its data.
func TestLeavingRevokesTheMachineAndDeletesItsData(t *testing.T) {
	cpHome, _ := setup(t)
	w := startWorker(t, cpHome, "build-1")
	waitFor(t, "the link", func() bool { return strings.Contains(w.log.String(), "linked to the control plane") })
	data := filepath.Join(t.TempDir(), "jara")
	if err := os.MkdirAll(filepath.Join(data, "chat"), 0700); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	if err := leave(context.Background(), w.dir, leaveOptions{yes: true, folders: []string{data}}, nil, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Left the control plane") || !strings.Contains(out.String(), "Deleted "+data) {
		t.Fatalf("said:\n%s", out.String())
	}
	if _, err := os.Stat(data); !os.IsNotExist(err) {
		t.Fatalf("the data is still there: %v", err)
	}
	revoked := false
	for _, m := range admin(t, cpHome, controlplane.AdminRequest{Command: "machines"}).Machines {
		revoked = revoked || (m.Name == "build-1" && m.RevokedAt != 0)
	}
	if !revoked {
		t.Fatal("the control plane still lets the machine in")
	}
	// The running worker hears it and forgets the control plane.
	waitFor(t, "the worker to forget", func() bool { _, err := Load(w.dir); return err != nil })
}

// Without the control plane, jara leave keeps everything unless forced.
func TestLeavingWithoutTheControlPlaneNeedsForce(t *testing.T) {
	cpHome, _ := setup(t)
	w := startWorker(t, cpHome, "build-1")
	waitFor(t, "the link", func() bool { return strings.Contains(w.log.String(), "linked to the control plane") })
	w.kill()
	if err := os.WriteFile(filepath.Join(cpHome, "down"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	var out strings.Builder
	err := leave(context.Background(), w.dir, leaveOptions{yes: true, folders: []string{data}}, nil, &out)
	if err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("left without the control plane: %v", err)
	}
	if _, err = os.Stat(data); err != nil {
		t.Fatalf("deleted the data anyway: %v", err)
	}
	out.Reset()
	if err = leave(context.Background(), w.dir, leaveOptions{yes: true, force: true, folders: []string{data}}, nil, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "jara cp machines revoke build-1") {
		t.Fatalf("did not say how to revoke it:\n%s", out.String())
	}
	if _, err = os.Stat(data); !os.IsNotExist(err) {
		t.Fatalf("the data is still there: %v", err)
	}
}

// A confirmation other than yes keeps everything.
func TestLeavingAsksFirst(t *testing.T) {
	data := t.TempDir()
	var out strings.Builder
	if err := leave(context.Background(), t.TempDir(), leaveOptions{folders: []string{data}}, strings.NewReader("n\n"), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "not joined") || !strings.Contains(out.String(), data) || !strings.Contains(out.String(), "Stayed.") {
		t.Fatalf("said:\n%s", out.String())
	}
	if _, err := os.Stat(data); err != nil {
		t.Fatalf("deleted the data: %v", err)
	}
}
