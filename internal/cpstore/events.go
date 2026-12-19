package cpstore

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Event is one line of a conversation's log. Seq is per conversation,
// assigned by the machine, contiguous from 1.
type Event struct {
	Seq     int64           `json:"seq"`
	At      int64           `json:"at"`
	Epoch   int64           `json:"epoch"`
	Machine string          `json:"machine,omitempty"`
	Kind    string          `json:"kind"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Conversation is one agent thread of a workspace.
type Conversation struct {
	ID        string `json:"id"`
	Workspace string `json:"workspace"`
	Title     string `json:"title,omitempty"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
	LastSeq   int64  `json:"last_seq"`
	LastEpoch int64  `json:"last_epoch"`
	// A fork holds events a machine wrote offline after the CP's line had
	// moved on: it continues ForkedFrom after its event ForkSeq.
	ForkedFrom string `json:"forked_from,omitempty"`
	ForkSeq    int64  `json:"fork_seq,omitempty"`
}

// GapError says which seq the conversation expects next.
type GapError struct{ Expected int64 }

func (e *GapError) Error() string {
	return fmt.Sprintf("events out of sequence: expected %d", e.Expected)
}

// segmentLimit closes a segment once it is this large (events_close.go).
var segmentLimit int64 = 8 << 20

// eventLocks serializes appends per conversation.
var eventLocks sync.Map

func (s *Store) eventDir(conversation string) string {
	return filepath.Join(s.dir, "events", conversation)
}

func segmentPath(dir string, number int) string {
	return filepath.Join(dir, fmt.Sprintf("%06d.jsonl", number))
}

// ConversationIDOK reports whether id is safe as a file name.
func ConversationIDOK(id string) bool {
	if id == "" || len(id) > 128 || id[0] == '.' {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

// AppendEvents stores events of conversation, which belongs to workspace,
// and returns the last seq stored. Events at or below the stored seq are
// acknowledged again without being stored twice; a gap fails with a
// *GapError. The events reach the segment file and are synced before
// last_seq is committed, so an acknowledged event is never lost.
func (s *Store) AppendEvents(ctx context.Context, workspace, conversation string, events []Event) (int64, error) {
	if !ConversationIDOK(conversation) {
		return 0, fmt.Errorf("invalid conversation id %q", conversation)
	}
	lock, _ := eventLocks.LoadOrStore(s.dir+"\x00"+conversation, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()
	c, err := s.Conversation(ctx, conversation)
	switch {
	case errors.Is(err, ErrNotFound):
		c = Conversation{ID: conversation, Workspace: workspace}
	case err != nil:
		return 0, err
	case c.Workspace != workspace:
		return 0, fmt.Errorf("conversation %s belongs to another workspace", conversation)
	}
	var fresh []Event
	for _, e := range events {
		if e.Seq <= c.LastSeq {
			continue // a resend
		}
		if e.Seq != c.LastSeq+int64(len(fresh))+1 {
			return c.LastSeq, &GapError{Expected: c.LastSeq + int64(len(fresh)) + 1}
		}
		fresh = append(fresh, e)
	}
	if len(fresh) == 0 {
		return c.LastSeq, nil
	}
	number, err := s.writeSegment(conversation, fresh)
	if err != nil {
		return c.LastSeq, err
	}
	last := fresh[len(fresh)-1]
	title := c.Title
	if title == "" {
		title = titleOf(fresh)
	}
	now := s.unix()
	err = s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO conversations (id, workspace, title, created_at, updated_at, last_seq, last_epoch)
			VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO UPDATE SET title = excluded.title,
			updated_at = excluded.updated_at, last_seq = excluded.last_seq, last_epoch = excluded.last_epoch`,
			conversation, workspace, title, now, now, last.Seq, last.Epoch); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO event_segments (conversation, number, first_seq, last_seq, path)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT (conversation, number) DO UPDATE SET last_seq = excluded.last_seq`,
			conversation, number, fresh[0].Seq, last.Seq, filepath.Base(segmentPath("", number)))
		return err
	})
	if err != nil {
		return c.LastSeq, err
	}
	return last.Seq, nil
}

// writeSegment appends events to the conversation's open segment, starting
// a new one past segmentLimit or after a closed one, syncs it, and returns
// its number.
func (s *Store) writeSegment(conversation string, events []Event) (int, error) {
	dir := s.eventDir(conversation)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return 0, err
	}
	number := lastSegment(dir)
	if number == 0 {
		number = 1
	} else if segmentClosed(dir, number) {
		number++
	} else if info, err := os.Stat(segmentPath(dir, number)); err == nil && info.Size() >= segmentLimit {
		number++
	}
	var buf bytes.Buffer
	for _, e := range events {
		line, err := json.Marshal(e)
		if err != nil {
			return 0, err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if err := trimTornLine(segmentPath(dir, number)); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(segmentPath(dir, number), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return 0, err
	}
	if _, err = f.Write(buf.Bytes()); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return number, err
}

// trimTornLine cuts a segment after its last complete line: a crash while
// appending may leave half a line, which the next append would corrupt.
func trimTornLine(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return err
	}
	size := info.Size()
	var last [1]byte
	if _, err = f.ReadAt(last[:], size-1); err != nil || last[0] == '\n' {
		return err // the usual case: whole lines
	}
	tail := make([]byte, min(size, 64<<10))
	for end := size; end > 0; {
		start := max(end-int64(len(tail)), 0)
		chunk := tail[:end-start]
		if _, err = f.ReadAt(chunk, start); err != nil {
			return err
		}
		if i := bytes.LastIndexByte(chunk, '\n'); i >= 0 {
			return f.Truncate(start + int64(i) + 1)
		}
		end = start
	}
	return f.Truncate(0)
}

// lastSegment is the highest segment number in dir, open or closed, or 0.
func lastSegment(dir string) int {
	matches, _ := filepath.Glob(filepath.Join(dir, "*.jsonl*"))
	last := 0
	for _, m := range matches {
		var n int
		if _, err := fmt.Sscanf(filepath.Base(m), "%06d.jsonl", &n); err == nil && n > last {
			last = n
		}
	}
	return last
}

func titleOf(events []Event) string {
	for _, e := range events {
		if e.Kind != "user.message" {
			continue
		}
		var m struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(e.Data, &m) == nil && m.Text != "" {
			title := []rune(m.Text)
			if len(title) > 80 {
				title = append(title[:79], '…')
			}
			return string(title)
		}
	}
	return ""
}

const conversationColumns = `id, workspace, title, created_at, updated_at, last_seq, last_epoch, forked_from, fork_seq`

func scanConversation(scan func(...any) error) (Conversation, error) {
	var c Conversation
	err := scan(&c.ID, &c.Workspace, &c.Title, &c.CreatedAt, &c.UpdatedAt, &c.LastSeq, &c.LastEpoch, &c.ForkedFrom, &c.ForkSeq)
	return c, err
}

// Conversation returns one conversation.
func (s *Store) Conversation(ctx context.Context, id string) (Conversation, error) {
	c, err := scanConversation(s.read.QueryRowContext(ctx, `SELECT `+conversationColumns+` FROM conversations WHERE id = ?`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// Conversations lists a workspace's conversations, or ("") all, latest first.
func (s *Store) Conversations(ctx context.Context, workspace string) ([]Conversation, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT `+conversationColumns+` FROM conversations
		WHERE ? = '' OR workspace = ? ORDER BY updated_at DESC, id`, workspace, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		c, err := scanConversation(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Events reads a conversation's events after seq, up to limit (0: all) and
// never past the committed last_seq.
func (s *Store) Events(ctx context.Context, conversation string, after int64, limit int) ([]Event, error) {
	c, err := s.Conversation(ctx, conversation)
	if err != nil {
		return nil, err
	}
	dir := s.eventDir(conversation)
	var out []Event
	seen := after // a crash before a commit may leave a resent event twice
	for n := 1; n <= lastSegment(dir); n++ {
		f, err := openSegment(dir, n)
		if err != nil {
			return nil, err
		}
		if f == nil {
			continue
		}
		lines := bufio.NewScanner(f)
		lines.Buffer(make([]byte, 64<<10), 64<<20)
		for lines.Scan() {
			var e Event
			if json.Unmarshal(lines.Bytes(), &e) != nil || e.Seq <= seen || e.Seq > c.LastSeq {
				continue
			}
			seen = e.Seq
			out = append(out, e)
			if limit > 0 && len(out) == limit {
				f.Close()
				return out, nil
			}
		}
		err = lines.Err()
		f.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
