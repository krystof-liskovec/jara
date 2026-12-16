package machine

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/agentrouter"
	"krystof.liskovec/jara/internal/journal"
	"krystof.liskovec/jara/internal/portable"
	"krystof.liskovec/jara/internal/protocol"
	"krystof.liskovec/jara/internal/wire"
)

// Adding a folder brings along the conversations Jara 1 held for it on this
// machine: its conversation records, and Codex sessions it never recorded
// (rebuilt from Codex's session files). Each is journaled with its original
// times, so the control plane gets its history, and its native files go up
// with the first checkpoint, so it continues natively on any machine.

// within reports whether path is root or inside it.
func within(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// v1Conversations finds the conversations held here for the folder at root,
// oldest first; with store, it stores a record for each Codex session that
// had none.
func v1Conversations(root string, store bool) []*agentrouter.Thread {
	var out []*agentrouter.Thread
	known := map[string]bool{}
	for _, id := range agentrouter.ThreadIDs() {
		t := agentrouter.LoadThread(id)
		if t == nil {
			continue
		}
		for _, s := range t.Segments {
			known[s.BackendID] = true
		}
		if within(t.CWD, root) && len(t.Turns) > 0 {
			out = append(out, t)
		}
	}
	for id, rel := range portable.IndexCodexRollouts() {
		if known[id] {
			continue
		}
		t := codexRolloutThread(id, filepath.Join(portable.CodexHome(), filepath.FromSlash(rel)))
		if t == nil || !within(t.CWD, root) || len(t.Turns) == 0 {
			continue
		}
		if !store || agentrouter.StoreThread(t) == nil {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created < out[j].Created })
	return out
}

// codexRolloutThread rebuilds a conversation record from a Codex session
// file: its folder, and each turn's prompt and final reply. Newer Codex
// writes them as item_completed events; older Codex as user_message and
// agent_message events.
func codexRolloutThread(id, path string) *agentrouter.Thread {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	t := &agentrouter.Thread{ID: id, Portable: true,
		Segments: []agentrouter.ThreadSegment{{Agent: protocol.AgentCodex, BackendID: id, StartTurn: 1}}}
	items, legacy := &rebuilt{}, &rebuilt{}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 64<<20)
	for scanner.Scan() {
		var line struct {
			Timestamp string `json:"timestamp"`
			Type      string `json:"type"`
			Payload   struct {
				Type    string `json:"type"`
				ID      string `json:"id"`
				CWD     string `json:"cwd"`
				Message string `json:"message"`
				Item    struct {
					Type    string `json:"type"`
					Phase   string `json:"phase"`
					Content []struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"item"`
			} `json:"payload"`
		}
		if json.Unmarshal(scanner.Bytes(), &line) != nil {
			continue
		}
		at := int64(0)
		if when, err := time.Parse(time.RFC3339Nano, line.Timestamp); err == nil {
			at = when.Unix()
		}
		p := line.Payload
		switch {
		case line.Type == "session_meta":
			if p.ID != "" && p.ID != id {
				return nil
			}
			t.CWD, t.Created = p.CWD, at
		case line.Type != "event_msg":
		case p.Type == "item_completed" && (p.Item.Type == "UserMessage" || p.Item.Type == "AgentMessage"):
			var text []string
			for _, c := range p.Item.Content {
				text = append(text, c.Text)
			}
			items.add(p.Item.Type == "UserMessage", strings.Join(text, "\n"), at, p.Item.Phase == "final_answer")
		case p.Type == "user_message" || p.Type == "agent_message":
			legacy.add(p.Type == "user_message", p.Message, at, false)
		}
	}
	t.Turns = items.turns
	if len(t.Turns) == 0 {
		t.Turns = legacy.turns
	}
	if t.CWD == "" {
		return nil
	}
	if len(t.Turns) > 0 {
		t.Updated = t.Turns[len(t.Turns)-1].At
	}
	return t
}

// rebuilt collects a session file's turns: each prompt, and the last of
// its replies, a final answer taking precedence over commentary.
type rebuilt struct {
	turns []agentrouter.TranscriptTurn
	final bool // the last turn's reply is a final answer
}

func (r *rebuilt) add(user bool, text string, at int64, final bool) {
	text = strings.TrimSpace(text)
	switch {
	case text == "":
	case user:
		r.turns = append(r.turns, agentrouter.TranscriptTurn{User: text, Agent: protocol.AgentCodex, At: at})
		r.final = false
	case len(r.turns) > 0 && (final || !r.final):
		r.turns[len(r.turns)-1].Reply = text
		r.final = final
	}
}

// journalConversations records the conversations' turns as events of
// workspace under epoch, so the link ships them to the control plane.
func journalConversations(workspace string, epoch int64, threads []*agentrouter.Thread) error {
	if len(threads) == 0 {
		return nil
	}
	if err := journal.Begin(journal.Root(), workspace, epoch, nil); err != nil {
		return err
	}
	w := journal.Open(journal.Root(), workspace)
	for _, t := range threads {
		for i, turn := range t.Turns {
			id := "v1-turn-" + strconv.Itoa(i+1)
			at := turn.At
			if at == 0 {
				at = t.Created
			}
			events := []struct {
				kind string
				data any
			}{
				{"user.message", map[string]any{"text": turn.User, "imported": true}},
				{"turn.started", map[string]any{"id": id}},
				{"item.completed", map[string]any{"type": "agentMessage", "id": id + "-reply", "text": turn.Reply}},
				{"turn.completed", map[string]any{"id": id, "status": "completed"}},
			}
			for _, e := range events {
				if e.kind == "item.completed" && turn.Reply == "" {
					continue
				}
				if err := w.AppendAt(t.ID, e.kind, at, e.data); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// importConversations journals the folder's v1 conversations for the
// workspace just added and uploads their native files.
func importConversations(dir, root string, granted wire.AddResult) (int, error) {
	threads := v1Conversations(root, true)
	if len(threads) == 0 {
		return 0, nil
	}
	if err := journalConversations(granted.Workspace, granted.Epoch, threads); err != nil {
		return 0, err
	}
	var ignored struct{}
	err := uiCall(dir, localRequest{Action: uiNative, Workspace: granted.Workspace, Epoch: granted.Epoch, Root: root}, &ignored)
	return len(threads), err
}
