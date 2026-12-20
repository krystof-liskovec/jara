package cpstore

import (
	"bufio"
	"context"
	"encoding/json"
	"strings"
	"unicode"
)

// SearchHit is a conversation a search found: by its title, or by what was
// said in it, with the words around the first match.
type SearchHit struct {
	Conversation
	Snippet string `json:"snippet,omitempty"` // "" when the title matched
}

// SearchConversations finds the conversations, newest first and at most
// limit, whose title or prompts and agent messages contain query, ignoring
// case. It reads every log it has to, so it stops early when ctx ends and
// returns what it found so far.
func (s *Store) SearchConversations(ctx context.Context, query string, limit int) ([]SearchHit, error) {
	needle := strings.ToLower(strings.Join(strings.Fields(query), " "))
	if needle == "" || limit <= 0 {
		return nil, nil
	}
	conversations, err := s.Conversations(ctx, "")
	if err != nil {
		return nil, err
	}
	var hits []SearchHit
	for _, c := range conversations {
		if ctx.Err() != nil || len(hits) == limit {
			break
		}
		if strings.Contains(strings.ToLower(c.Title), needle) {
			hits = append(hits, SearchHit{Conversation: c})
			continue
		}
		snippet, err := s.searchEvents(ctx, c, needle)
		if err != nil {
			return hits, err
		}
		if snippet != "" {
			hits = append(hits, SearchHit{Conversation: c, Snippet: snippet})
		}
	}
	return hits, nil
}

// searchEvents returns the words around needle's first match in what was
// said in c, or "".
func (s *Store) searchEvents(ctx context.Context, c Conversation, needle string) (string, error) {
	// A line that does not contain needle as it is written cannot match,
	// unless JSON escaped some of needle's characters, or the text breaks
	// a line where needle has a space.
	quick := !strings.ContainsAny(needle, " \"\\<>&") && strings.IndexFunc(needle, unicode.IsControl) < 0
	dir := s.eventDir(c.ID)
	for n := 1; n <= lastSegment(dir); n++ {
		if ctx.Err() != nil {
			return "", nil
		}
		f, err := openSegment(dir, n)
		if err != nil {
			return "", err
		}
		if f == nil {
			continue
		}
		lines := bufio.NewScanner(f)
		lines.Buffer(make([]byte, 64<<10), 64<<20)
		for lines.Scan() {
			if quick && !strings.Contains(strings.ToLower(lines.Text()), needle) {
				continue
			}
			var e Event
			if json.Unmarshal(lines.Bytes(), &e) != nil || e.Seq > c.LastSeq {
				continue
			}
			if text := spokenText(e); text != "" {
				if snippet := around(text, needle); snippet != "" {
					f.Close()
					return snippet, nil
				}
			}
		}
		err = lines.Err()
		f.Close()
		if err != nil {
			return "", err
		}
	}
	return "", nil
}

// spokenText is what an event says: a prompt, or an agent's message.
func spokenText(e Event) string {
	var m struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(e.Data, &m) != nil {
		return ""
	}
	if e.Kind == "user.message" || e.Kind == "item.completed" && m.Type == "agentMessage" {
		return m.Text
	}
	return ""
}

// around returns text's words around needle's first match, on one line,
// with … where it was cut; "" when needle is not there. Little comes
// before the match, so a phone's narrow line still shows it.
func around(text, needle string) string {
	words := []rune(strings.Join(strings.Fields(text), " "))
	lower := []rune(strings.ToLower(string(words)))
	if len(lower) != len(words) {
		lower = words // a rune changed width; match the text as it is
	}
	at := strings.Index(string(lower), needle)
	if at < 0 {
		return ""
	}
	start := len([]rune(string(lower)[:at]))
	from, to := max(0, start-15), min(len(words), start+len([]rune(needle))+60)
	snippet := string(words[from:to])
	if from > 0 {
		snippet = "…" + snippet
	}
	if to < len(words) {
		snippet += "…"
	}
	return snippet
}
