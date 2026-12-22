package nativestate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"krystof.liskovec/jara/internal/agentrouter"
	"krystof.liskovec/jara/internal/portable"
	"krystof.liskovec/jara/internal/protocol"
	"krystof.liskovec/jara/internal/wire"
)

// haveBudget bounds what Holding tells, so the stream header carrying it
// stays well within its limit; the CP sends the rest whole.
const haveBudget = 40 << 10

// Held is what a machine has of a workspace's conversations, canonical,
// as it told the CP in a Get: the CP then sends a record the machine has
// as kept, and of a file only what follows the start the machine has.
type Held struct {
	Have    wire.NativeHave
	records map[string][]byte // conversation → its canonical record
	files   map[string][]byte // key → the canonical start of its file
}

// Holding reads what this machine has of a workspace kept at root: the
// conversations s sent or installed, as they are here now. Of a file only
// the start s recorded counts, as what follows may not be the CP's.
func Holding(s *State, root string) *Held {
	h := &Held{Have: wire.NativeHave{Records: map[string]string{}}, records: map[string][]byte{}, files: map[string][]byte{}}
	conversations := map[string]bool{}
	for conversation := range s.Records {
		conversations[conversation] = true
	}
	for k := range s.Files {
		conversation, _, _ := strings.Cut(k, "/")
		conversations[conversation] = true
	}
	s.walked = nil
	size := 0
	for conversation := range conversations {
		if size > haveBudget {
			break
		}
		thread := agentrouter.LoadThread(conversation)
		if thread == nil || len(thread.Segments) == 0 {
			continue
		}
		record, err := json.Marshal(thread)
		if err != nil {
			continue
		}
		record = portable.RewritePath(record, root, Placeholder)
		h.records[conversation] = record
		h.Have.Records[conversation] = sha256Hex(record)
		size += len(conversation) + 72
		for _, f := range files(thread, s.rollout) {
			k := key(conversation, f.agent, f.backend)
			sent, ok := s.Files[k]
			if !ok || sent.Local <= 0 || sent.Canon <= 0 {
				continue
			}
			info, err := os.Stat(f.local)
			if err != nil || !info.Mode().IsRegular() || info.Size() < sent.Local {
				continue
			}
			data, err := readFrom(f.local, 0, sent.Local)
			if err != nil {
				continue
			}
			canon := portable.RewritePath(data, root, Placeholder)
			if int64(len(canon)) != sent.Canon {
				continue // not what was sent: the CP sends it whole
			}
			h.files[k] = canon
			size += len(k) + 160
			h.Have.Files = append(h.Have.Files, wire.NativeHeld{Conversation: conversation, Agent: f.agent, BackendID: f.backend,
				Length: sent.Canon, SHA256: sha256Hex(canon)})
		}
	}
	return h
}

// Complete makes what the CP sent whole: a kept record becomes the record
// held, and the rest of a file follows the start held. A CP that ignored
// what the machine has sent everything whole, which stays as it is. The
// pieces of a large file become one.
func (h *Held) Complete(batch wire.NativeBatch, bodies [][]byte) (wire.NativeBatch, [][]byte, error) {
	if len(bodies) != len(batch.Records)+len(batch.Files) {
		return batch, bodies, fmt.Errorf("the native batch has %d bodies for %d items", len(bodies), len(batch.Records)+len(batch.Files))
	}
	out := wire.NativeBatch{Records: append([]wire.NativeRecord(nil), batch.Records...), Files: append([]wire.NativePiece(nil), batch.Files...)}
	whole := append([][]byte(nil), bodies...)
	for i, r := range out.Records {
		if !r.Kept {
			continue
		}
		record, ok := h.records[r.Conversation]
		if !ok {
			return batch, bodies, fmt.Errorf("the control plane kept the record of %s, which this machine lacks", r.Conversation)
		}
		out.Records[i].Kept, out.Records[i].Size = false, int64(len(record))
		whole[i] = record
	}
	out.Files, whole = nil, whole[:len(out.Records)]
	at := map[string]int{} // key → its place in out.Files
	for i, piece := range batch.Files {
		k, body := key(piece.Conversation, piece.Agent, piece.BackendID), bodies[len(batch.Records)+i]
		n, begun := at[k]
		start := h.files[k]
		if begun {
			start = whole[len(out.Records)+n]
		}
		if piece.Offset != 0 && int64(len(start)) != piece.Offset || piece.Offset == 0 && begun {
			return batch, bodies, fmt.Errorf("the control plane continued a %s session at %d bytes, which this machine lacks", piece.Agent, piece.Offset)
		}
		switch {
		case begun:
			body = append(start, body...)
		case piece.Offset != 0:
			body = append(start[:len(start):len(start)], body...)
		default:
			body = body[:len(body):len(body)] // appending must copy it
		}
		piece.Offset, piece.Size = 0, int64(len(body))
		if begun {
			out.Files[n], whole[len(out.Records)+n] = piece, body
			continue
		}
		at[k] = len(out.Files)
		out.Files, whole = append(out.Files, piece), append(whole, body)
	}
	return out, whole, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Local lists the native files s sent or installed for a workspace kept at
// root, by backend ID: where they are on this machine.
func (s *State) Local(root string) map[string]string {
	out := map[string]string{}
	for k := range s.Files {
		parts := strings.Split(k, "/")
		if len(parts) != 3 || !portable.ValidBackendID(parts[2]) {
			continue
		}
		switch agent, backend := parts[1], parts[2]; agent {
		case protocol.AgentClaude:
			out[backend] = portable.ClaudeSessionPath(root, backend)
		case protocol.AgentCodex:
			if rel, ok := s.Rollouts[backend]; ok {
				out[backend] = filepath.Join(portable.CodexHome(), filepath.FromSlash(rel))
			}
		}
	}
	return out
}
