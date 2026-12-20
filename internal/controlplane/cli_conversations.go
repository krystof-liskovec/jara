package controlplane

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/termout"
)

// conversationAdmin serves the conversation commands of AdminRequest.
func (s *Server) conversationAdmin(ctx context.Context, r AdminRequest, a *AdminAnswer) error {
	switch r.Command {
	case "conversations":
		workspace := ""
		if r.Target != "" {
			w, err := s.store.Workspace(ctx, r.Target)
			if err != nil {
				return notFound(err, "workspace", r.Target)
			}
			workspace = w.ID
		}
		list, err := s.store.Conversations(ctx, workspace)
		a.Conversations = list
		return err
	case "events":
		c, err := s.store.Conversation(ctx, r.Target)
		if err != nil {
			return notFound(err, "conversation", r.Target)
		}
		a.Conversations = []cpstore.Conversation{c}
		a.Events, err = s.store.Events(ctx, c.ID, 0, 0)
		return err
	}
	return fmt.Errorf("unknown command %q", r.Command)
}

func conversationsCommand(home string, args []string) error {
	if len(args) > 0 && args[0] == "show" {
		return conversationCommand(home, args[1:])
	}
	if len(args) > 1 {
		return termout.Usage("jara-cp conversations [WORKSPACE | show ID [--json]]")
	}
	r := AdminRequest{Command: "conversations"}
	if len(args) == 1 {
		r.Target = args[0]
	}
	a, err := Admin(home, r)
	if err != nil {
		return err
	}
	if len(a.Conversations) == 0 {
		termout.Stdout().Info("No conversations yet.")
		return nil
	}
	names := map[string]string{}
	if w, err := Admin(home, AdminRequest{Command: "workspaces"}); err == nil {
		for _, ws := range w.Workspaces {
			names[ws.ID] = ws.Name
		}
	}
	table := termout.Stdout().Table("ID", "WORKSPACE", "EVENTS", "UPDATED", "TITLE")
	for _, c := range a.Conversations {
		table.Row(c.ID, dash(names[c.Workspace]), strconv.FormatInt(int64(c.LastSeq), 10),
			time.Unix(c.UpdatedAt, 0).Format("2006-01-02 15:04"), c.Title)
	}
	table.Flush()
	return nil
}

func conversationCommand(home string, args []string) error {
	raw := len(args) == 2 && args[1] == "--json"
	if len(args) != 1 && !raw {
		return termout.Usage("jara-cp conversations show ID [--json]")
	}
	a, err := Admin(home, AdminRequest{Command: "events", Target: args[0]})
	if err != nil {
		return err
	}
	if raw {
		out := json.NewEncoder(os.Stdout)
		for _, e := range a.Events {
			if err = out.Encode(e); err != nil {
				return err
			}
		}
		return nil
	}
	return printTranscript(os.Stdout, a.Events)
}

// printTranscript shows a conversation as prompts and the agent's messages,
// with the other items it completed as one line each.
func printTranscript(out io.Writer, events []cpstore.Event) error {
	for _, e := range events {
		var line string
		switch e.Kind {
		case "user.message":
			var m struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(e.Data, &m)
			line = "> " + strings.ReplaceAll(m.Text, "\n", "\n> ")
		case "item.completed":
			var item struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Command string `json:"command"`
			}
			_ = json.Unmarshal(e.Data, &item)
			switch {
			case item.Type == "agentMessage":
				line = item.Text
			case item.Command != "":
				line = "[" + item.Type + "] " + item.Command
			default:
				line = "[" + item.Type + "]"
			}
		case "turn.completed":
			var turn struct {
				Status string `json:"status"`
			}
			if json.Unmarshal(e.Data, &turn) == nil && turn.Status != "" && turn.Status != "completed" {
				line = "[turn " + turn.Status + "]"
			}
		}
		if line == "" {
			continue
		}
		if _, err := fmt.Fprintf(out, "%s\n\n", line); err != nil {
			return err
		}
	}
	return nil
}
