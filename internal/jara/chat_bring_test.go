package jara

import (
	"bytes"
	"encoding/json"
	"net"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/cpstore"
)

type fakeBringBackend struct{ asked controlplane.AdminRequest }

func (f *fakeBringBackend) Window(string, bool) (net.Conn, error) { return nil, net.ErrClosed }

func (f *fakeBringBackend) Admin(r controlplane.AdminRequest) (controlplane.AdminAnswer, error) {
	f.asked = r
	pc := controlplane.Sibling{ID: "w2", Name: "app-pc", Machine: "pc", Branch: "main", Changed: 2}
	switch r.Command {
	case "workspaces":
		return controlplane.AdminAnswer{Workspaces: []controlplane.WorkspaceStatus{{Workspace: cpstore.Workspace{ID: "w1", Name: "app"}}}}, nil
	case "siblings":
		return controlplane.AdminAnswer{Siblings: map[string][]controlplane.Sibling{"w1": {pc}}}, nil
	}
	return controlplane.AdminAnswer{Changes: &controlplane.SiblingChanges{Sibling: pc, Base: "abc", Patch: []byte("caf\xe9"), At: 1, Working: true}}, nil
}

func TestChatBringListsAndMergesASibling(t *testing.T) {
	backend := &fakeBringBackend{}
	saved := chatCompareBackendFor
	chatCompareBackendFor = func() chatCompareBackend { return backend }
	t.Cleanup(func() { chatCompareBackendFor = saved })
	var out, sent bytes.Buffer
	u := newChatCommandTestUI(&out, &sent)
	u.persistentSession, u.connected, u.workspaceLabel = true, true, "app"

	if _, err := u.line("/bring"); err != nil {
		t.Fatal(err)
	}
	drainChatBackground(t, u)
	if !strings.Contains(out.String(), "app-pc · pc · main · 2 files changed") {
		t.Fatalf("list: %s", out.String())
	}

	if _, err := u.line("/bring pc"); err != nil {
		t.Fatal(err)
	}
	drainChatBackground(t, u)
	if backend.asked.Command != "sibling-changes" || backend.asked.Target != "app" || backend.asked.Name != "pc" {
		t.Fatalf("asked %+v", backend.asked)
	}
	var request struct {
		ID     json.RawMessage  `json:"id"`
		Method string           `json:"method"`
		Params chatBringRequest `json:"params"`
	}
	if err := json.Unmarshal(sent.Bytes(), &request); err != nil || request.Method != chatBringMethod ||
		request.Params.Base != "abc" || string(request.Params.Patch) != "caf\xe9" {
		t.Fatalf("sent %s: %v", sent.String(), err)
	}
	if !strings.Contains(out.String(), "half done") {
		t.Fatalf("no word on the running turn: %s", out.String())
	}
	result := `{"name":"app-pc","stat":{"files":2,"added":3,"deleted":1},"conflicts":["a.txt"]}`
	if err := u.response(appMessage{ID: request.ID, Result: json.RawMessage(result)}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "1 file conflicts with changes made here: a.txt") {
		t.Fatalf("conflict: %s", out.String())
	}
}
