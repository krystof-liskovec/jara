package cpstore

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func said(seq int64, kind string, data map[string]any) Event {
	raw, _ := json.Marshal(data)
	return Event{Seq: seq, At: seq, Epoch: 1, Kind: kind, Data: raw}
}

func TestSearchFindsTitlesAndWhatWasSaid(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	w, _ := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit}, "owner")
	other, _ := s.CreateWorkspace(ctx, Workspace{Name: "other", Kind: KindGit}, "owner")
	if _, err := s.AppendEvents(ctx, w.ID, "th-title", []Event{said(1, "user.message", map[string]any{"text": "Fix the Deploy script"})}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendEvents(ctx, other.ID, "th-reply", []Event{
		said(1, "user.message", map[string]any{"text": "why is it slow"}),
		said(2, "item.completed", map[string]any{"type": "commandExecution", "command": "deploy --dry-run"}),
		said(3, "item.completed", map[string]any{"type": "agentMessage", "text": "The cache is cold on every\nrun, so the deploy\nstep rebuilds everything from scratch each time it starts."}),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendEvents(ctx, w.ID, "th-none", []Event{said(1, "user.message", map[string]any{"text": "unrelated"})}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SearchConversations(ctx, "  DEPLOY ", 10)
	if err != nil || len(hits) != 2 {
		t.Fatalf("hits: %+v %v", hits, err)
	}
	byID := map[string]SearchHit{}
	for _, h := range hits {
		byID[h.ID] = h
	}
	if h, ok := byID["th-title"]; !ok || h.Snippet != "" {
		t.Fatalf("title hit: %+v", h)
	}
	// The agent's message matches, not the command it ran; the snippet is
	// one line, cut with ….
	h := byID["th-reply"]
	if h.Workspace != other.ID || !strings.Contains(h.Snippet, "so the deploy step") || strings.Contains(h.Snippet, "\n") || !strings.HasPrefix(h.Snippet, "…ry run, so") {
		t.Fatalf("reply hit: %+v", h)
	}
	// Words split across a line break still match a phrase.
	if hits, _ = s.SearchConversations(ctx, "so the deploy step", 10); len(hits) != 1 || hits[0].ID != "th-reply" {
		t.Fatalf("phrase: %+v", hits)
	}
	if hits, _ = s.SearchConversations(ctx, "dry-run", 10); len(hits) != 0 {
		t.Fatalf("a command matched: %+v", hits)
	}
	if hits, _ = s.SearchConversations(ctx, "deploy", 1); len(hits) != 1 {
		t.Fatalf("limit: %+v", hits)
	}
	if hits, _ = s.SearchConversations(ctx, "   ", 10); len(hits) != 0 {
		t.Fatalf("blank query: %+v", hits)
	}
}
