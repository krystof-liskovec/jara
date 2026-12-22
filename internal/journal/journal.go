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
		if _, err := Restored(root, workspace, conversation, seq); err != nil {
			return err
		}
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
	// file is each journal file as last written: another one there means
	// Continue renumbered it.
	file map[string]os.FileInfo
	// epoch is the epoch file's value as last read, while it stays the
	// same file (epochAt).
	epoch   int64
	epochAt os.FileInfo
}

// Open returns the workspace's writer, or nil when the workspace is not
// journaled (no epoch file).
func Open(root, workspace string) *Writer {
	dir := filepath.Join(root, workspace)
	if !validName(workspace) || readInt(filepath.Join(dir, "epoch")) == 0 {
		return nil
	}
	return &Writer{dir: dir, next: map[string]int64{}, file: map[string]os.FileInfo{}}
}

// Append records one event of conversation and syncs it.
func (w *Writer) Append(conversation, kind string, data any) error {
	if w == nil || !validName(conversation) {
		return nil
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	unlock, err := lockJournal(w.dir)
	if err != nil {
		return err
	}
	defer unlock()
	path := filepath.Join(w.dir, conversation+".jsonl")
	if info, statErr := os.Stat(path); statErr == nil && w.file[conversation] != nil && !os.SameFile(info, w.file[conversation]) {
		delete(w.next, conversation)
	}
	seq, ok := w.next[conversation]
	if !ok {
		last, err := lastSeq(path)
		if err != nil {
			return err
		}
		seq = max(last, readInt(filepath.Join(w.dir, conversation+".base"))) + 1
	}
	line, _ := json.Marshal(wire.Event{Seq: seq, At: time.Now().Unix(), Epoch: w.currentEpoch(), Kind: kind, Data: raw})
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(append(line, '\n')); err == nil {
		err = f.Sync()
	}
	if err == nil {
		w.file[conversation], err = f.Stat()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		delete(w.next, conversation) // reread the file next time
		return err
	}
	w.next[conversation] = seq + 1
	now := time.Now()
	_ = os.Chtimes(w.dir, now, now) // tells a Reader to look; it does so anyway later
	return nil
}

// currentEpoch is the epoch the session runs at, read again only when the
// epoch file changed; the caller holds w.mu.
func (w *Writer) currentEpoch() int64 {
	path := filepath.Join(w.dir, "epoch")
	info, err := os.Stat(path)
	if err == nil && w.epochAt != nil && unchanged(w.epochAt, info) {
		return w.epoch
	}
	w.epoch, w.epochAt = readInt(path), info
	if err != nil {
		w.epochAt = nil
	}
	return w.epoch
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
// events after the acknowledged seq. A Reader does it again without
// reading what it read before.
func Pending(root string, max int) ([]Batch, error) { return NewReader(root).Pending(max) }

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
	_ = os.Remove(forkedPath(dir, conversation))
	return nil
}

// Restored rewinds conversation when the CP, which has it up to seq, lacks
// events it acknowledged: it was restored from a backup. Events it keeps
// as a fork are not among those. It reports whether some are sent again.
func Restored(root, workspace, conversation string, seq int64) (bool, error) {
	if !validName(workspace) || !validName(conversation) {
		return false, fmt.Errorf("invalid journal name")
	}
	seq = max(seq, Forked(root, workspace, conversation))
	if seq >= acknowledged(filepath.Join(root, workspace), conversation) {
		return false, nil
	}
	return Rewind(root, workspace, conversation, seq)
}

// Rewind sets the acknowledged seq to what the CP says it has, which may be
// lower than recorded when the CP lost events (restored from a backup). It
// reports whether that changes what is sent next.
func Rewind(root, workspace, conversation string, seq int64) (moved bool, err error) {
	if !validName(workspace) || !validName(conversation) {
		return false, fmt.Errorf("invalid journal name")
	}
	dir := filepath.Join(root, workspace)
	was := acknowledged(dir, conversation)
	// The base goes back too, unless new events count on from it: the file
	// ends before it.
	base := filepath.Join(dir, conversation+".base")
	if have := readInt(base); have > seq {
		last, _, err := lastWhole(filepath.Join(dir, conversation+".jsonl"))
		if err != nil && !os.IsNotExist(err) {
			return false, err
		}
		if last >= have {
			if err = writeInt(base, seq); err != nil {
				return false, err
			}
		}
	}
	err = writeInt(filepath.Join(dir, conversation+".acked"), seq)
	return acknowledged(dir, conversation) != was, err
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
