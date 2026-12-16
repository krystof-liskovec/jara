// Package journal is a machine's record of its conversations' events until
// the control plane acknowledges them. The session daemon appends; the
// machine's link sends what is not acknowledged and records the
// acknowledgements. A workspace is journaled only while its directory has
// an epoch file, which the machine writes when it starts the session.
//
// Layout, under Root():
//
//	<workspace>/epoch               the lease epoch the session runs at
//	<workspace>/<conv>.jsonl        events, one wire.Event per line
//	<workspace>/<conv>.base         last seq the CP had before this machine
//	<workspace>/<conv>.acked        last seq the CP acknowledged
package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/wire"
)

// Root is where journals live.
func Root() string { return filepath.Join(fsutil.DataRoot(), "journal") }

func validName(name string) bool {
	return name != "" && len(name) <= 128 && name[0] != '.' && !strings.ContainsAny(name, "/\\\x00") &&
		strings.TrimLeft(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.") == ""
}

func readInt(path string) int64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	return n
}

func writeInt(path string, n int64) error {
	return fsutil.WritePrivateFile(path, []byte(strconv.FormatInt(n, 10)+"\n"))
}

// Begin prepares workspace's journal for a session at epoch, with the last
// seq the CP stored for each conversation it already has.
func Begin(root, workspace string, epoch int64, conversations map[string]int64) error {
	if !validName(workspace) {
		return fmt.Errorf("invalid workspace %q", workspace)
	}
	dir := filepath.Join(root, workspace)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	for conversation, seq := range conversations {
		if !validName(conversation) {
			continue
		}
		base := filepath.Join(dir, conversation+".base")
		if seq > readInt(base) {
			if err := writeInt(base, seq); err != nil {
				return err
			}
		}
	}
	return writeInt(filepath.Join(dir, "epoch"), epoch)
}

// Writer appends a workspace's events. It is safe for concurrent use.
type Writer struct {
	dir  string
	mu   sync.Mutex
	next map[string]int64 // conversation → its next seq
}

// Open returns the workspace's writer, or nil when the workspace is not
// journaled (no epoch file).
func Open(root, workspace string) *Writer {
	dir := filepath.Join(root, workspace)
	if !validName(workspace) || readInt(filepath.Join(dir, "epoch")) == 0 {
		return nil
	}
	return &Writer{dir: dir, next: map[string]int64{}}
}

// Append records one event of conversation and syncs it.
func (w *Writer) Append(conversation, kind string, data any) error {
	return w.AppendAt(conversation, kind, time.Now().Unix(), data)
}

// AppendAt records an event that happened at at (Unix seconds), as when
// importing a conversation held elsewhere.
func (w *Writer) AppendAt(conversation, kind string, at int64, data any) error {
	if w == nil || !validName(conversation) {
		return nil
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	path := filepath.Join(w.dir, conversation+".jsonl")
	seq, ok := w.next[conversation]
	if !ok {
		last, err := lastSeq(path)
		if err != nil {
			return err
		}
		seq = max(last, readInt(filepath.Join(w.dir, conversation+".base"))) + 1
	}
	line, _ := json.Marshal(wire.Event{Seq: seq, At: at, Epoch: readInt(filepath.Join(w.dir, "epoch")), Kind: kind, Data: raw})
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(append(line, '\n')); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		delete(w.next, conversation) // reread the file next time
		return err
	}
	w.next[conversation] = seq + 1
	return nil
}

// lastSeq reads the last complete event of a journal file, cutting a torn
// last line first.
func lastSeq(path string) (int64, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		data = data[:bytes.LastIndexByte(data, '\n')+1]
		if err = os.Truncate(path, int64(len(data))); err != nil {
			return 0, err
		}
	}
	var last int64
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		var e wire.Event
		if json.Unmarshal(line, &e) == nil && e.Seq > last {
			last = e.Seq
		}
	}
	return last, nil
}

// Batch is a run of unacknowledged events of one conversation at one epoch.
type Batch struct {
	Workspace    string
	Conversation string
	Epoch        int64
	Events       []wire.Event
}

// Pending lists, per conversation, the next batch to send: up to max
// events after the acknowledged seq.
func Pending(root string, max int) ([]Batch, error) {
	workspaces, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Batch
	for _, ws := range workspaces {
		if !ws.IsDir() || !validName(ws.Name()) {
			continue
		}
		dir := filepath.Join(root, ws.Name())
		files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
		for _, file := range files {
			conversation := strings.TrimSuffix(filepath.Base(file), ".jsonl")
			if !validName(conversation) {
				continue
			}
			acked := max64(readInt(filepath.Join(dir, conversation+".acked")), readInt(filepath.Join(dir, conversation+".base")))
			b, err := readBatch(file, acked, max)
			if err != nil {
				return out, err
			}
			if len(b.Events) > 0 {
				b.Workspace, b.Conversation = ws.Name(), conversation
				out = append(out, b)
			}
		}
	}
	return out, nil
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func readBatch(file string, acked int64, max int) (Batch, error) {
	f, err := os.Open(file)
	if err != nil {
		return Batch{}, err
	}
	defer f.Close()
	var b Batch
	lines := bufio.NewScanner(f)
	lines.Buffer(make([]byte, 64<<10), 64<<20)
	for lines.Scan() {
		var e wire.Event
		if json.Unmarshal(lines.Bytes(), &e) != nil || e.Seq <= acked {
			continue
		}
		if len(b.Events) > 0 && (e.Epoch != b.Epoch || len(b.Events) == max) {
			break
		}
		b.Epoch = e.Epoch
		b.Events = append(b.Events, e)
	}
	return b, lines.Err()
}

// Ack records that the CP stored conversation's events up to seq.
func Ack(root, workspace, conversation string, seq int64) error {
	if !validName(workspace) || !validName(conversation) {
		return fmt.Errorf("invalid journal name")
	}
	path := filepath.Join(root, workspace, conversation+".acked")
	if seq <= readInt(path) {
		return nil
	}
	return writeInt(path, seq)
}

// SetAside moves a conversation's journal out of the way when the CP
// refuses it (the lease moved on), keeping the events for later repair.
func SetAside(root, workspace, conversation string) error {
	if !validName(workspace) || !validName(conversation) {
		return fmt.Errorf("invalid journal name")
	}
	dir := filepath.Join(root, workspace)
	aside := filepath.Join(dir, "aside")
	if err := os.MkdirAll(aside, 0700); err != nil {
		return err
	}
	stamp := time.Now().UTC().Format("20060102T150405")
	if err := os.Rename(filepath.Join(dir, conversation+".jsonl"), filepath.Join(aside, conversation+"-"+stamp+".jsonl")); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(dir, conversation+".acked"))
	return nil
}

// Rewind sets the acknowledged seq to what the CP says it has, which may be
// lower than recorded when the CP lost events (restored from a backup).
func Rewind(root, workspace, conversation string, seq int64) error {
	if !validName(workspace) || !validName(conversation) {
		return fmt.Errorf("invalid journal name")
	}
	return writeInt(filepath.Join(root, workspace, conversation+".acked"), seq)
}

// Conversations lists the conversations journaled for workspace here.
func Conversations(root, workspace string) []string {
	if !validName(workspace) {
		return nil
	}
	entries, _ := os.ReadDir(filepath.Join(root, workspace))
	seen := map[string]bool{}
	var out []string
	for _, e := range entries {
		name := e.Name()
		for _, suffix := range []string{".jsonl", ".base"} {
			if c, ok := strings.CutSuffix(name, suffix); ok && validName(c) && !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	return out
}

// Size is how many bytes workspace's journal holds here; it grows with
// every event, so a change means the session did something.
func Size(root, workspace string) int64 {
	if !validName(workspace) {
		return 0
	}
	entries, _ := os.ReadDir(filepath.Join(root, workspace))
	var total int64
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".jsonl") {
			if info, err := e.Info(); err == nil {
				total += info.Size()
			}
		}
	}
	return total
}
