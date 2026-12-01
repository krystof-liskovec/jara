package jara

import "testing"

// Actions that need only a remote end the command: they must not go on to
// clone or open the folder's workspace afterwards.
func TestEarlyClientActionsEndTheCommand(t *testing.T) {
	opened := []Request{}
	open := func(q Request) error { opened = append(opened, q); return nil }
	handled, err := earlyClientAction{action: "sessions", openSession: open}.run()
	if !handled || err != nil || len(opened) != 1 || opened[0].ID != "" {
		t.Fatalf("sessions = %v %v, opened %+v", handled, err, opened)
	}
	for _, action := range []string{"open", "new", "resume", "sync", "edit", "tools"} {
		if handled, err := (earlyClientAction{action: action, openSession: open}).run(); handled || err != nil {
			t.Fatalf("%s was handled early: %v %v", action, handled, err)
		}
	}
	if len(opened) != 1 {
		t.Fatalf("later actions opened sessions: %+v", opened)
	}
}
