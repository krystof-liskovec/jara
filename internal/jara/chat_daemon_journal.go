package jara

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"krystof.liskovec/jara/internal/journal"
)

// journalChatDaemon records a v2 session's conversation events in the
// machine journal by watching what reaches the agent (prompts) and what
// it answers (turns and completed items). The lines pass unchanged; a
// journal failure is reported and never stops the session.
func journalChatDaemon(j *journal.Writer, input io.WriteCloser, output io.Reader) (io.WriteCloser, io.Reader) {
	return &journalInput{WriteCloser: input, j: j}, &journalOutput{Reader: output, j: j}
}

type lineSplitter struct {
	mu      sync.Mutex
	partial []byte
}

// feed returns the complete lines in p, keeping a partial last line.
func (s *lineSplitter) feed(p []byte) [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.partial = append(s.partial, p...)
	var lines [][]byte
	for {
		i := bytes.IndexByte(s.partial, '\n')
		if i < 0 {
			break
		}
		lines = append(lines, append([]byte(nil), s.partial[:i]...))
		s.partial = s.partial[i+1:]
	}
	if len(s.partial) > 64<<20 { // not a protocol line; stop buffering it
		s.partial = nil
	}
	return lines
}

type journalInput struct {
	io.WriteCloser
	j     *journal.Writer
	lines lineSplitter
}

func (w *journalInput) Write(p []byte) (int, error) {
	n, err := w.WriteCloser.Write(p)
	for _, line := range w.lines.feed(p[:n]) {
		journalPrompt(w.j, line)
	}
	return n, err
}

type journalOutput struct {
	io.Reader
	j     *journal.Writer
	lines lineSplitter
}

func (r *journalOutput) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	for _, line := range r.lines.feed(p[:n]) {
		journalAgentLine(r.j, line)
	}
	return n, err
}

func journalPrompt(j *journal.Writer, line []byte) {
	var m struct {
		Method string `json:"method"`
		Params struct {
			ThreadID string            `json:"threadId"`
			Input    []json.RawMessage `json:"input"`
		} `json:"params"`
	}
	if json.Unmarshal(line, &m) != nil || m.Method != "turn/start" || m.Params.ThreadID == "" {
		return
	}
	var texts []string
	for _, raw := range m.Params.Input {
		var item struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &item) == nil && item.Type == "text" {
			texts = append(texts, item.Text)
		}
	}
	report(j.Append(m.Params.ThreadID, "user.message", map[string]any{"text": strings.Join(texts, "\n"), "input": m.Params.Input}))
}

func journalAgentLine(j *journal.Writer, line []byte) {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			ThreadID string          `json:"threadId"`
			Turn     json.RawMessage `json:"turn"`
			Item     json.RawMessage `json:"item"`
		} `json:"params"`
	}
	if json.Unmarshal(line, &m) != nil || len(m.ID) > 0 || m.Params.ThreadID == "" {
		return
	}
	switch m.Method {
	case "turn/started":
		report(j.Append(m.Params.ThreadID, "turn.started", m.Params.Turn))
	case "turn/completed":
		report(j.Append(m.Params.ThreadID, "turn.completed", m.Params.Turn))
	case "item/completed":
		var item struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(m.Params.Item, &item) == nil && item.Type == "userMessage" {
			return // journaled from the prompt
		}
		report(j.Append(m.Params.ThreadID, "item.completed", m.Params.Item))
	}
}

func report(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "journal:", err)
	}
}
