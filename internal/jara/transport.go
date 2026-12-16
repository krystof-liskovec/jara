package jara

import (
	"encoding/base64"
	"encoding/json"
)

// token encodes v for a command line; decode reads it back.
func token(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }

func decode(s string, v any) error {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// Request starts a session daemon (jara _chat-daemon REQUEST): the
// workspace, its folder and the conversation to continue.
type Request struct {
	UserInterface string   `json:"interface,omitempty"`
	Runtime       string   `json:"runtime,omitempty"`
	AgentExplicit bool     `json:"agent_explicit,omitempty"` // Runtime was chosen explicitly
	Conversation  string   `json:"conversation,omitempty"`
	ID            string   `json:"id,omitempty"`
	New           bool     `json:"new,omitempty"`
	CodexArgs     []string `json:"codex_args,omitempty"`
	AgentArgs     []string `json:"agent_args,omitempty"` // Claude Code arguments
	Epoch         int64    `json:"epoch,omitempty"`
	Headless      bool     `json:"headless,omitempty"`
	Continue      string   `json:"continue,omitempty"` // prompt that continues an interrupted turn
	Root          string   `json:"root,omitempty"`
	Workspace     string   `json:"workspace,omitempty"`
}
