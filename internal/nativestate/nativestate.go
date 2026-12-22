// Package nativestate moves conversations' native agent sessions (Codex
// rollouts, Claude Code transcripts and Jara's router records) between a
// machine and the control plane.
//
// What the control plane stores is canonical: the workspace's path on the
// machine is replaced by Placeholder, so another machine installs the files
// at its own path. Native files only grow by whole lines, so a machine sends
// the lines added since its last upload; State remembers how far that was,
// both in the local file and in the canonical copy.
package nativestate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"krystof.liskovec/jara/internal/agentrouter"
	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/portable"
	"krystof.liskovec/jara/internal/protocol"
	"krystof.liskovec/jara/internal/wire"
)

// Placeholder stands for the workspace's path in what the CP stores.
const Placeholder = "/jara-workspace"

// tailSize matches the CP's check of a piece's Tail.
const tailSize = 64

// Sent is how much of one native file the CP has.
type Sent struct {
	Local int64  `json:"local"` // bytes of the local file sent
	Canon int64  `json:"canon"` // length of the canonical copy
	Tail  []byte `json:"tail"`  // the canonical copy's last bytes
}

// State is what a machine sent of a workspace's conversations.
type State struct {
	Files   map[string]Sent   `json:"files"`
	Records map[string]string `json:"records"` // conversation → sha256 of the record sent
	// Rollouts are where Codex rollouts were found, relative to CodexHome
	// (thread ID → path), so the sessions are walked again only for one
	// not seen yet or no longer there.
	Rollouts map[string]string `json:"rollouts,omitempty"`
	// Pieces: the CP sends large files in pieces, so files of any size go up.
	Pieces  bool              `json:"-"`
	walked  map[string]string // this round's walk of the sessions
	changed bool              // Rollouts changed since Load
}

func key(conversation, agent, backend string) string {
	return conversation + "/" + agent + "/" + backend
}

// Load reads the state at path; a missing or broken one is empty.
func Load(path string) *State {
	s := &State{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, s)
	}
	if s.Files == nil {
		s.Files = map[string]Sent{}
	}
	if s.Records == nil {
		s.Records = map[string]string{}
	}
	if s.Rollouts == nil {
		s.Rollouts = map[string]string{}
	}
	return s
}

// Save writes the state to path.
func (s *State) Save(path string) error {
	s.changed = false
	return fsutil.WriteJSON(path, s)
}

// Forget makes the next upload send everything: the CP lost what it had.
func (s *State) Forget() { s.Files, s.Records = map[string]Sent{}, map[string]string{} }

// Changed says whether s learned something worth saving since Load or
// Save, though nothing was sent.
func (s *State) Changed() bool { return s.changed }

// rollout finds the Codex rollout of thread id: where it was last, while
// it is there, or else in one walk of the sessions per round.
func (s *State) rollout(id string) (string, bool) {
	if rel, ok := s.Rollouts[id]; ok {
		if info, err := os.Stat(filepath.Join(portable.CodexHome(), filepath.FromSlash(rel))); err == nil && info.Mode().IsRegular() {
			return rel, true
		}
	}
	if s.walked == nil {
		s.walked = portable.IndexCodexRollouts()
	}
	rel, ok := s.walked[id]
	if s.Rollouts[id] != rel {
		if ok {
			s.Rollouts[id] = rel
		} else {
			delete(s.Rollouts, id)
		}
		s.changed = true
	}
	return rel, ok
}

// file is one native file of a conversation on this machine.
type file struct {
	agent, backend, rel, local string
}

// files lists a conversation's native files here, existing or not.
func files(thread *agentrouter.Thread, rollout func(id string) (string, bool)) []file {
	var out []file
	seen := map[string]bool{}
	for _, segment := range thread.Segments {
		k := segment.Agent + "/" + segment.BackendID
		if seen[k] || !portable.ValidBackendID(segment.BackendID) {
			continue
		}
		seen[k] = true
		switch segment.Agent {
		case protocol.AgentClaude:
			if segment.Started {
				out = append(out, file{agent: segment.Agent, backend: segment.BackendID,
					local: portable.ClaudeSessionPath(thread.CWD, segment.BackendID)})
			}
		case protocol.AgentCodex:
			if rel, ok := rollout(segment.BackendID); ok {
				out = append(out, file{agent: segment.Agent, backend: segment.BackendID, rel: rel,
					local: filepath.Join(portable.CodexHome(), filepath.FromSlash(rel))})
			}
		}
	}
	return out
}

// Upload is what to send: a batch and its bodies, in order.
type Upload struct {
	Batch  wire.NativeBatch
	Bodies [][]byte
	// More says a file has more to send than this upload's piece of it.
	More bool
	// after is the state each piece leaves once stored, by Batch.Files index.
	after   []Sent
	keys    []string
	records map[string]string
}

// Empty says there is nothing to send.
func (u *Upload) Empty() bool { return len(u.Batch.Files) == 0 && len(u.Batch.Records) == 0 }

// Collect reads what the CP lacks of conversations, for a workspace kept at
// root.
func Collect(s *State, root string, conversations []string) (*Upload, error) {
	u := &Upload{records: map[string]string{}}
	s.walked = nil // a new round
	for _, conversation := range conversations {
		thread := agentrouter.LoadThread(conversation)
		if thread == nil || len(thread.Segments) == 0 {
			continue
		}
		record, err := json.Marshal(thread)
		if err != nil {
			return nil, err
		}
		record = portable.RewritePath(record, root, Placeholder)
		sum := sha256.Sum256(record)
		if hash := hex.EncodeToString(sum[:]); s.Records[conversation] != hash {
			u.Batch.Records = append(u.Batch.Records, wire.NativeRecord{Conversation: conversation, Size: int64(len(record))})
			u.Bodies = append(u.Bodies, record)
			u.records[conversation] = hash
		}
		for _, f := range files(thread, s.rollout) {
			if err = u.add(s, conversation, f, root); err != nil {
				return nil, err
			}
		}
	}
	return u, nil
}

// pieceSize is how much of a file one upload sends; tests lower it.
var pieceSize int64 = wire.NativePieceSize

// add appends the piece of f that the CP lacks, up to pieceSize and a line.
func (u *Upload) add(s *State, conversation string, f file, root string) error {
	info, err := os.Stat(f.local)
	if err != nil || !info.Mode().IsRegular() || info.Size() > portable.MaxNativeFile && !s.Pieces {
		return nil
	}
	k := key(conversation, f.agent, f.backend)
	sent, ok := s.Files[k]
	if !ok || sent.Local > info.Size() {
		sent = Sent{} // new here, or rewritten: send it whole
	}
	if sent.Local == info.Size() {
		return nil
	}
	var data []byte
	more := false
	for size := pieceSize; ; size *= 2 { // a line may be longer than a piece
		end := min(info.Size(), sent.Local+size)
		if data, err = readFrom(f.local, sent.Local, end); err != nil {
			return err
		}
		if cut := bytes.LastIndexByte(data, '\n'); cut >= 0 {
			data = data[:cut+1]
			more = end < info.Size()
			break
		}
		if end == info.Size() {
			return nil // no whole line yet
		}
	}
	canon := portable.RewritePath(data, root, Placeholder)
	piece := wire.NativePiece{Conversation: conversation, Agent: f.agent, BackendID: f.backend, RelPath: f.rel,
		Offset: sent.Canon, Size: int64(len(canon)), Tail: sent.Tail, More: more}
	u.More = u.More || more
	u.Batch.Files = append(u.Batch.Files, piece)
	u.Bodies = append(u.Bodies, canon)
	u.keys = append(u.keys, k)
	u.after = append(u.after, Sent{Local: sent.Local + int64(len(data)), Canon: sent.Canon + int64(len(canon)),
		Tail: tail(append(append([]byte(nil), sent.Tail...), canon...))})
	return nil
}

// Stored records the CP's answer in s. A piece to repair is forgotten, so
// the next upload sends its file whole; Stored reports whether one was.
func (u *Upload) Stored(s *State, answer wire.NativeAnswer) (repair bool) {
	for conversation, hash := range u.records {
		s.Records[conversation] = hash
	}
	for i, stored := range answer.Files {
		if i >= len(u.keys) {
			break
		}
		if stored.Repair {
			delete(s.Files, u.keys[i])
			repair = true
			continue
		}
		s.Files[u.keys[i]] = u.after[i]
	}
	return repair
}

func tail(data []byte) []byte {
	if len(data) > tailSize {
		data = data[len(data)-tailSize:]
	}
	return append([]byte(nil), data...)
}

func readFrom(path string, from, to int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data := make([]byte, to-from)
	if _, err = f.ReadAt(data, from); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return data, nil
}

// continues says whether the file at path goes on from start, and is larger
// than one piece or has all sent bytes the CP once had of it.
func continues(path string, start []byte, sent int64) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() <= int64(len(start)) {
		return false, nil
	}
	if had := sent > int64(len(start)) && info.Size() >= sent; !had && info.Size() <= pieceSize {
		return false, nil
	}
	have, err := readFrom(path, 0, int64(len(start)))
	return bytes.Equal(have, start), err
}

// Install writes what the CP sent for a workspace kept at root, and records
// it in s. A conversation whose current agent session did not arrive
// continues from a briefing on its transcript.
func Install(s *State, root string, batch wire.NativeBatch, bodies [][]byte) error {
	if len(bodies) != len(batch.Records)+len(batch.Files) {
		return fmt.Errorf("the native batch has %d bodies for %d items", len(bodies), len(batch.Records)+len(batch.Files))
	}
	threads := map[string]*agentrouter.Thread{}
	for i, r := range batch.Records {
		var thread agentrouter.Thread
		if err := json.Unmarshal(portable.RewritePath(bodies[i], Placeholder, root), &thread); err != nil || thread.ID != r.Conversation {
			return fmt.Errorf("invalid record of conversation %s", r.Conversation)
		}
		threads[r.Conversation] = &thread
		sum := sha256.Sum256(bodies[i])
		s.Records[r.Conversation] = hex.EncodeToString(sum[:])
	}
	restored := map[string]bool{}
	for i, piece := range batch.Files {
		body := bodies[len(batch.Records)+i]
		thread := threads[piece.Conversation]
		var dest string
		switch {
		case !portable.ValidBackendID(piece.BackendID):
			continue
		case piece.Agent == protocol.AgentClaude && thread != nil:
			dest = portable.ClaudeSessionPath(thread.CWD, piece.BackendID)
		case piece.Agent == protocol.AgentCodex:
			var err error
			if dest, err = portable.CodexRolloutDestination(piece.RelPath, piece.BackendID); err != nil {
				continue
			}
			if rel, err := filepath.Rel(portable.CodexHome(), dest); err == nil {
				s.Rollouts[piece.BackendID] = filepath.ToSlash(rel)
			}
		default:
			continue
		}
		local := portable.RewritePath(body, Placeholder, root)
		// A large file may be here in full while the CP has only its start:
		// it was still going up in pieces, or was too large for an older
		// version. So may any file the CP once had more of, and lost to a
		// restore from a backup. It stays, and the rest goes up next.
		k := key(piece.Conversation, piece.Agent, piece.BackendID)
		if longer, err := continues(dest, local, s.Files[k].Local); err != nil {
			return fmt.Errorf("read a %s session: %w", protocol.AgentDisplayName(piece.Agent), err)
		} else if longer {
			// kept
		} else if err := portable.WriteFileAtomic(dest, local); err != nil {
			return fmt.Errorf("install a %s session: %w", protocol.AgentDisplayName(piece.Agent), err)
		}
		s.Files[k] = Sent{Local: int64(len(local)), Canon: int64(len(body)), Tail: tail(body)}
		restored[piece.Conversation+"/"+piece.Agent+"/"+piece.BackendID] = true
	}
	for id, thread := range threads {
		current := thread.Current()
		native := restored[id+"/"+current.Agent+"/"+current.BackendID] || current.Agent == protocol.AgentClaude && !current.Started
		if !native {
			thread.MarkMoved()
		}
		if err := agentrouter.StoreThread(thread); err != nil {
			return fmt.Errorf("store conversation %s: %w", id, err)
		}
	}
	return nil
}
