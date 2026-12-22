package journal

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/wire"
)

// Reader finds the events to send. It remembers, per journal file, where
// the first event not yet acknowledged starts, and reads a file again only
// from there, and only once it changed or its acknowledgement did. The
// files of a quiet workspace are not even looked at: writing an event, like
// anything else done to a journal, changes the workspace's directory.
type Reader struct {
	root   string
	files  map[string]cursor // journal file → what the last read found
	spaces map[string]quiet  // workspace directory → its last look
}

// A quiet workspace is still looked at every quietLook, and is not quiet
// until quietAfter its last event: sessions started by an older version do
// not mark the directory.
const (
	quietAfter = time.Minute
	quietLook  = 5 * time.Second
)

// quiet is what a look at a workspace found.
type quiet struct {
	info   os.FileInfo // the directory, taken before the look
	at     time.Time
	files  []string
	idle   bool      // nothing to send
	newest time.Time // when its last event was written
}

func (q quiet) holds(info os.FileInfo, now time.Time) bool {
	return q.idle && unchanged(q.info, info) && now.Sub(q.at) < quietLook && now.Sub(q.newest) > quietAfter
}

type cursor struct {
	info   os.FileInfo
	acked  int64 // the acknowledged seq the read went by
	offset int64 // where the first event after acked starts
	idle   bool  // nothing to send
}

// NewReader reads the journals under root.
func NewReader(root string) *Reader { return &Reader{root: root} }

// Pending lists, per conversation, the next batch to send: up to max
// events after the acknowledged seq.
func (r *Reader) Pending(max int) ([]Batch, error) {
	workspaces, err := os.ReadDir(r.root)
	if errors.Is(err, os.ErrNotExist) {
		r.files, r.spaces = nil, nil
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Batch
	seen, spaces := map[string]cursor{}, map[string]quiet{}
	defer func() { r.files, r.spaces = seen, spaces }()
	for _, ws := range workspaces {
		if !ws.IsDir() || !validName(ws.Name()) {
			continue
		}
		dir := filepath.Join(r.root, ws.Name())
		dirInfo, err := os.Stat(dir)
		if err != nil {
			continue // removed meanwhile
		}
		now := time.Now()
		if q, ok := r.spaces[dir]; ok && q.holds(dirInfo, now) {
			spaces[dir] = q
			for _, file := range q.files {
				seen[file] = r.files[file]
			}
			continue
		}
		look := quiet{info: dirInfo, at: now, idle: true}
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
			look.files = append(look.files, file)
			if info.ModTime().After(look.newest) {
				look.newest = info.ModTime()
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
				look.idle = false
			}
		}
		spaces[dir] = look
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
