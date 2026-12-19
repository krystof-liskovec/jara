package journal

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"krystof.liskovec/jara/internal/wire"
)

// Reader finds the events to send. It remembers, per journal file, where
// the first event not yet acknowledged starts, and reads a file again only
// from there, and only once it changed or its acknowledgement did.
type Reader struct {
	root  string
	files map[string]cursor // journal file → what the last read found
}

type cursor struct {
	info   os.FileInfo
	acked  int64 // the acknowledged seq the read went by
	offset int64 // where the first event after acked starts
	idle   bool  // nothing to send
}

// NewReader reads the journals under root.
func NewReader(root string) *Reader { return &Reader{root: root, files: map[string]cursor{}} }

// Pending lists, per conversation, the next batch to send: up to max
// events after the acknowledged seq.
func (r *Reader) Pending(max int) ([]Batch, error) {
	workspaces, err := os.ReadDir(r.root)
	if errors.Is(err, os.ErrNotExist) {
		r.files = map[string]cursor{}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Batch
	seen := map[string]cursor{}
	defer func() { r.files = seen }()
	for _, ws := range workspaces {
		if !ws.IsDir() || !validName(ws.Name()) {
			continue
		}
		dir := filepath.Join(r.root, ws.Name())
		files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
		for _, file := range files {
			conversation := strings.TrimSuffix(filepath.Base(file), ".jsonl")
			if !validName(conversation) {
				continue
			}
			info, err := os.Stat(file)
			if err != nil {
				continue // set aside meanwhile
			}
			acked := max64(readInt(filepath.Join(dir, conversation+".acked")), readInt(filepath.Join(dir, conversation+".base")))
			c, known := r.files[file]
			if known && c.idle && c.acked == acked && unchanged(c.info, info) {
				seen[file] = c
				continue
			}
			from := int64(0)
			if known && acked >= c.acked && os.SameFile(c.info, info) && info.Size() >= c.info.Size() {
				from = c.offset // what lies before is acknowledged
			}
			b, offset, err := readBatch(file, from, acked, max)
			if err != nil {
				return out, err
			}
			seen[file] = cursor{info: info, acked: acked, offset: offset, idle: len(b.Events) == 0}
			if len(b.Events) > 0 {
				b.Workspace, b.Conversation = ws.Name(), conversation
				out = append(out, b)
			}
		}
	}
	return out, nil
}

func unchanged(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// readBatch reads file's whole lines from offset from, and returns the
// batch after acked and where its first event starts: past every whole
// line when there is none.
func readBatch(file string, from, acked int64, max int) (Batch, int64, error) {
	f, err := os.Open(file)
	if err != nil {
		return Batch{}, from, err
	}
	defer f.Close()
	if _, err = f.Seek(from, io.SeekStart); err != nil {
		return Batch{}, from, err
	}
	var b Batch
	lines := bufio.NewReaderSize(f, 64<<10)
	pos, first := from, int64(-1)
	for {
		line, err := lines.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			break // a line still being written waits
		}
		if err != nil {
			return b, from, err
		}
		start := pos
		pos += int64(len(line))
		var e wire.Event
		if json.Unmarshal(line, &e) != nil || e.Seq <= acked {
			continue
		}
		if first < 0 {
			first = start
		}
		if len(b.Events) > 0 && (e.Epoch != b.Epoch || len(b.Events) == max) {
			break
		}
		b.Epoch = e.Epoch
		b.Events = append(b.Events, e)
	}
	if first < 0 {
		first = pos
	}
	return b, first, nil
}
