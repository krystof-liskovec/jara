package jara

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestDeleteProjectRemovesItsWorkspaceAndHidesItsConversations(t *testing.T) {
	runnerTestHomes(t)
	held := makeRunnerWorkspace(t, "ws1")
	gone := makeRunnerWorkspace(t, "ws2")
	paths, err := runnerPathSet("ws1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = claimRunner(Request{ID: "ws1", Runner: "laptop"}, paths); err != nil {
		t.Fatal(err)
	}
	if _, err = updateRunnerLease(paths, "ws1", func(lease *runnerLease) error {
		lease.LastSeen = time.Now().Unix()
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	project := conversationProject{Workspace: Workspace{ID: "ws2", Path: gone, Ready: true}, Path: gone}
	rows := deleteProjectRow(project)
	if len(rows) != 1 || rows[0].Kind != deleteProjectKind || rows[0].Workspace != "ws2" {
		t.Fatalf("delete row = %+v", rows)
	}
	if rows := deleteProjectRow(conversationProject{Path: "/src/loose"}); len(rows) != 0 {
		t.Fatalf("a project without a workspace offers deletion: %+v", rows)
	}
	if answers := deleteProjectAnswers(rows[0]); answers[0].Kind != "" || answers[1].Kind != deleteProjectKind {
		t.Fatalf("answers = %+v", answers)
	}

	if _, err = deleteHostProject("ws1", "held"); err == nil || !strings.Contains(err.Error(), "laptop runs held") {
		t.Fatalf("deleting a project a device runs: %v", err)
	}
	if _, err = os.Stat(held); err != nil {
		t.Fatalf("the held workspace was touched: %v", err)
	}
	notice, err := deleteHostProject("ws2", "gone")
	if err != nil || notice != "Deleted gone." {
		t.Fatalf("delete = %q, %v", notice, err)
	}
	if _, err = os.Stat(gone); !os.IsNotExist(err) {
		t.Fatalf("workspace files remain: %v", err)
	}
	if _, err = os.Stat(gone + ".json"); !os.IsNotExist(err) {
		t.Fatalf("workspace metadata remains: %v", err)
	}

	workspaces, err := readBrowserWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	threads := []Conversation{{ID: "a", CWD: held + "/sub"}, {ID: "b", CWD: gone}, {ID: "c", CWD: gone + "/sub"}, {ID: "d", CWD: "/src/loose"}, {ID: "e"}}
	kept := dropDeletedWorkspaceConversations(workspaces, threads)
	var ids []string
	for _, c := range kept {
		ids = append(ids, c.ID)
	}
	if strings.Join(ids, ",") != "a,d,e" {
		t.Fatalf("kept conversations = %v", ids)
	}
}
