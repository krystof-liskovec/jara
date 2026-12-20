package controlplane

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// Moving a client's folders between control planes (wire.UIExport,
// wire.UIImport): the export is JSON lines, one moveLine each, which the
// client keeps as they are and gives the new control plane.

const (
	moveWorkspace    = "workspace"    // first: the workspace and its epoch
	moveConversation = "conversation" // one per conversation, before its events
	moveEvents       = "events"       // a batch of one conversation's events
	moveNative       = "native"       // a native session file, whole
	moveRecord       = "record"       // a conversation's router record
	moveWork         = "work"         // the waiting work
	moveEnd          = "end"          // last: the export is whole
	moveError        = "error"        // instead of end: why it is not
)

// eventBatch is how many events one moveEvents line carries.
const eventBatch = 500

type moveLine struct {
	Kind         string                `json:"kind"`
	Workspace    *cpstore.Workspace    `json:"workspace,omitempty"`
	Epoch        int64                 `json:"epoch,omitempty"`
	Conversation *cpstore.Conversation `json:"conversation,omitempty"`
	ID           string                `json:"id,omitempty"` // the conversation of events and record
	Events       []cpstore.Event       `json:"events,omitempty"`
	Native       *cpstore.NativeFile   `json:"native,omitempty"`
	Data         []byte                `json:"data,omitempty"`
	Work         *cpstore.Work         `json:"work,omitempty"`
	Message      string                `json:"message,omitempty"`
}

// exportable says why workspace cannot move with client l, if it cannot:
// it must be at home there, with its latest work in the client's folder.
func (s *Server) exportable(ctx context.Context, l *link, w cpstore.Workspace) error {
	if w.HomeClient != l.machine.ID {
		return wire.Errorf(wire.ReasonNotPermitted, "%s is not at home on %s", w.Name, l.machine.Name)
	}
	away, err := s.store.Away(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(away, func(a cpstore.Workspace) bool { return a.ID == w.ID }) {
		return wire.Errorf(wire.ReasonNotPermitted, "%s ran elsewhere since and has not come back to %s's folder", w.Name, l.machine.Name)
	}
	if lease, err := s.store.Lease(ctx, w.ID); err == nil && lease.Active() && lease.Machine != l.machine.ID {
		return wire.Errorf(wire.ReasonNotPermitted, "%s runs on another machine", w.Name)
	}
	return nil
}

// serveExport streams a workspace for its client to take along.
func (s *Server) serveExport(ctx context.Context, l *link, in *wire.Incoming, workspace string) {
	w, err := s.store.Workspace(ctx, workspace)
	if err == nil {
		err = s.exportable(ctx, l, w)
	}
	if err != nil {
		in.Refuse(err)
		return
	}
	if in.Accept() != nil {
		in.Close()
		return
	}
	defer in.Close()
	out := bufio.NewWriter(in)
	if err = s.export(ctx, w, out); err != nil {
		_ = writeMoveLine(out, moveLine{Kind: moveError, Message: err.Error()})
	} else {
		_ = writeMoveLine(out, moveLine{Kind: moveEnd})
	}
	_ = out.Flush()
	s.log.Printf("%s: exported %s (%v)", l.machine.Name, w.Name, err)
}

func (s *Server) export(ctx context.Context, w cpstore.Workspace, out io.Writer) error {
	conversations, err := s.store.Conversations(ctx, w.ID)
	if err != nil {
		return err
	}
	var epoch int64
	if lease, err := s.store.Lease(ctx, w.ID); err == nil {
		epoch = lease.Epoch
	}
	for _, c := range conversations {
		epoch = max(epoch, c.LastEpoch)
	}
	if err = writeMoveLine(out, moveLine{Kind: moveWorkspace, Workspace: &w, Epoch: epoch}); err != nil {
		return err
	}
	for _, c := range conversations {
		if err = writeMoveLine(out, moveLine{Kind: moveConversation, Conversation: &c}); err != nil {
			return err
		}
		for after := int64(0); ; {
			events, err := s.store.Events(ctx, c.ID, after, eventBatch)
			if err != nil {
				return err
			}
			if len(events) == 0 {
				break
			}
			if err = writeMoveLine(out, moveLine{Kind: moveEvents, ID: c.ID, Events: events}); err != nil {
				return err
			}
			after = events[len(events)-1].Seq
		}
		if record, err := os.ReadFile(s.store.RecordPath(c.ID)); err == nil {
			if err = writeMoveLine(out, moveLine{Kind: moveRecord, ID: c.ID, Data: record}); err != nil {
				return err
			}
		}
	}
	natives, err := s.store.NativeFiles(ctx, w.ID)
	if err != nil {
		return err
	}
	for _, f := range natives {
		data, err := os.ReadFile(s.store.NativePath(f))
		if err != nil {
			return fmt.Errorf("native file %s/%s: %w", f.Conversation, f.BackendID, err)
		}
		if err = writeMoveLine(out, moveLine{Kind: moveNative, Native: &f, Data: data[:min(int64(len(data)), f.Length)]}); err != nil {
			return err
		}
	}
	if work, err := s.store.WorkOf(ctx, w.ID); err != nil {
		return err
	} else if work != (cpstore.Work{}) {
		return writeMoveLine(out, moveLine{Kind: moveWork, Work: &work})
	}
	return nil
}

func writeMoveLine(out io.Writer, line moveLine) error {
	return wire.WriteJSONLine(out, line)
}

// serveImport creates a workspace a client brings from another control
// plane, at home on the client, and lends the client its lease for the
// first checkpoint of its folder.
func (s *Server) serveImport(ctx context.Context, l *link, in *wire.Incoming) {
	if l.machine.Role != cpstore.RoleClient {
		in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "only a client brings its folders"))
		return
	}
	if in.Accept() != nil {
		in.Close()
		return
	}
	defer in.Close()
	result, err := s.importWorkspace(ctx, l, bufio.NewReader(in))
	if err != nil {
		s.log.Printf("%s: import: %v", l.machine.Name, err)
		_ = wire.WriteJSONLine(in, map[string]any{"method": "jara/error", "params": map[string]string{"message": err.Error()}})
		return
	}
	_ = wire.WriteJSONLine(in, result)
}

func (s *Server) importWorkspace(ctx context.Context, l *link, in *bufio.Reader) (wire.AddResult, error) {
	var first moveLine
	if err := readMoveLine(in, &first); err != nil || first.Kind != moveWorkspace || first.Workspace == nil ||
		!cpstore.WorkspaceIDRE.MatchString(first.Workspace.ID) {
		return wire.AddResult{}, fmt.Errorf("not a workspace export")
	}
	w, err := s.store.Workspace(ctx, first.Workspace.ID)
	switch {
	case err == nil && w.HomeClient == l.machine.ID && !s.unfinished(ctx, w, l):
		return wire.AddResult{Workspace: w.ID, Name: w.Name}, nil // imported before
	case err == nil && w.HomeClient != l.machine.ID:
		return wire.AddResult{}, fmt.Errorf("workspace %s exists", w.ID)
	case errors.Is(err, cpstore.ErrNotFound):
		if w, err = s.createImported(ctx, l, *first.Workspace); err != nil {
			return wire.AddResult{}, err
		}
	case err != nil:
		return wire.AddResult{}, err
	}
	if err = s.store.SetBaseEpoch(ctx, w.ID, l.machine.ID, first.Epoch); err != nil {
		return wire.AddResult{}, err
	}
	var conversations []cpstore.Conversation
	for {
		var line moveLine
		if err = readMoveLine(in, &line); err != nil {
			return wire.AddResult{}, fmt.Errorf("the export ended early: %w", err)
		}
		switch line.Kind {
		case moveConversation:
			if line.Conversation != nil {
				c := *line.Conversation
				c.Workspace = w.ID
				conversations = append(conversations, c)
			}
		case moveEvents:
			_, err = s.store.AppendEvents(ctx, w.ID, line.ID, line.Events)
		case moveRecord:
			err = s.store.ImportRecord(line.ID, line.Data)
		case moveNative:
			if line.Native != nil {
				f := *line.Native
				f.Workspace = w.ID
				err = s.store.ImportNative(ctx, f, line.Data)
			}
		case moveWork:
			if line.Work != nil {
				err = s.store.ImportWork(ctx, w.ID, *line.Work)
			}
		case moveError:
			return wire.AddResult{}, fmt.Errorf("the export failed: %s", line.Message)
		case moveEnd:
			for _, c := range conversations {
				if err = s.store.ImportConversation(ctx, c); err != nil {
					return wire.AddResult{}, err
				}
			}
			return s.lendImported(ctx, l, w)
		}
		if err != nil {
			return wire.AddResult{}, err
		}
	}
}

// createImported creates the workspace under its ID, with the next free
// name when its own is taken here.
func (s *Server) createImported(ctx context.Context, l *link, from cpstore.Workspace) (cpstore.Workspace, error) {
	w := cpstore.Workspace{ID: from.ID, Name: from.Name, Kind: from.Kind, Origin: from.Origin, Branch: from.Branch,
		HomeClient: l.machine.ID, Labels: from.Labels}
	created, err := s.store.CreateWorkspace(ctx, w, l.machine.Name)
	if errors.Is(err, cpstore.ErrExists) {
		if w.Name, err = s.freeName(ctx, from.Name); err == nil {
			created, err = s.store.CreateWorkspace(ctx, w, l.machine.Name)
		}
	}
	return created, err
}

// lendImported grants the client the imported workspace's lease, as for
// a workspace it adds.
func (s *Server) lendImported(ctx context.Context, l *link, w cpstore.Workspace) (wire.AddResult, error) {
	lease, err := s.store.Grant(ctx, w.ID, l.machine.ID, false, l.machine.Name)
	if err != nil {
		return wire.AddResult{}, err
	}
	if err = s.store.SetLeaseState(ctx, w.ID, l.machine.ID, lease.Epoch, cpstore.LeaseRunning, ""); err != nil {
		return wire.AddResult{}, err
	}
	s.log.Printf("%s: brought workspace %s from another control plane", l.machine.Name, w.Name)
	return wire.AddResult{Workspace: w.ID, Name: w.Name, Epoch: lease.Epoch}, nil
}

func readMoveLine(in *bufio.Reader, line *moveLine) error {
	data, err := in.ReadBytes('\n')
	if err != nil {
		return err
	}
	return json.Unmarshal(data, line)
}

// leaveWorkspaces acts on the workspaces a leaving client takes along:
// gone from here once it took them to another control plane, or at home
// on the machine it joined as next when that is here.
func (s *Server) leaveWorkspaces(ctx context.Context, l *link, p wire.LeaveParams) wire.LeaveResult {
	var result wire.LeaveResult
	var next *cpstore.Machine
	if m, err := s.store.Machine(ctx, p.NewMachine); p.NewMachine != "" && err == nil &&
		m.ID != l.machine.ID && m.Role == cpstore.RoleClient && m.RevokedAt == 0 {
		next = &m
	}
	for _, id := range p.Workspaces {
		w, err := s.store.Workspace(ctx, id)
		if err == nil {
			err = s.exportable(ctx, l, w)
		}
		if err == nil {
			if lease, leaseErr := s.store.Lease(ctx, w.ID); leaseErr == nil && lease.Active() {
				err = s.store.SetLeaseState(ctx, w.ID, l.machine.ID, lease.Epoch, cpstore.LeaseReleased, "moved")
			}
		}
		if err == nil && next != nil {
			if err = s.store.SetHome(ctx, w.ID, next.ID, l.machine.ID); err == nil {
				if paths, _ := s.store.WorkspacePaths(ctx, w.ID); paths[l.machine.ID] != "" {
					err = s.store.SetWorkspacePath(ctx, w.ID, next.ID, paths[l.machine.ID])
				}
			}
			if err == nil {
				result.Rehomed = append(result.Rehomed, w.ID)
				s.log.Printf("%s: %s is at home on %s now", l.machine.Name, w.Name, next.Name)
			}
		} else if err == nil {
			if err = s.store.DeleteWorkspace(ctx, w.ID, l.machine.ID); err == nil {
				_, err = s.purgeWorkspace(ctx, w.ID)
				result.Moved = append(result.Moved, w.ID)
				s.log.Printf("%s: took %s to another control plane", l.machine.Name, w.Name)
			}
		}
		if err != nil {
			s.log.Printf("%s: leaving with workspace %s: %v", l.machine.Name, id, err)
		}
	}
	return result
}
