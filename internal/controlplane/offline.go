package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// resumeLease continues a session a client kept or started while it was
// not linked, when its lease is still the latest; the client becomes the
// workspace's home, as for any session in its folder.
func (s *Server) resumeLease(ctx context.Context, l *link, params json.RawMessage) (any, error) {
	if l.machine.Role != cpstore.RoleClient {
		return nil, wire.Errorf(wire.ReasonNotPermitted, "only a client works offline")
	}
	var p wire.ResumeParams
	if json.Unmarshal(params, &p) != nil || p.Workspace == "" {
		return nil, &wire.Error{Code: wire.CodeInvalidParams, Message: "invalid parameters"}
	}
	err := s.store.ResumeLease(ctx, p.Workspace, l.machine.ID, p.Epoch)
	if errors.Is(err, cpstore.ErrStaleEpoch) {
		lease, _ := s.store.Lease(ctx, p.Workspace)
		s.log.Printf("%s: worked offline on %s at epoch %d, which moved on to %d", l.machine.Name, p.Workspace, p.Epoch, lease.Epoch)
		return wire.ResumeResult{Epoch: lease.Epoch}, nil
	}
	if err != nil {
		return nil, err
	}
	if err = s.store.SetHome(ctx, p.Workspace, l.machine.ID, l.machine.ID); err != nil {
		s.log.Printf("%s: record its home: %v", p.Workspace, err)
	}
	s.log.Printf("%s: continues %s at epoch %d, worked on offline", l.machine.Name, p.Workspace, p.Epoch)
	return wire.ResumeResult{Continue: true, Epoch: p.Epoch}, nil
}

// forkEvents stores events the CP refused, which a machine wrote at an
// epoch it held after the CP's line moved on, as a fork conversation.
func (s *Server) forkEvents(ctx context.Context, l *link, params json.RawMessage) (any, error) {
	var p wire.AppendParams
	if json.Unmarshal(params, &p) != nil || len(p.Events) == 0 || p.FirstSeq < 1 {
		return nil, &wire.Error{Code: wire.CodeInvalidParams, Message: "invalid parameters"}
	}
	held, err := s.store.HeldLease(ctx, p.Workspace, l.machine.ID, p.Epoch)
	if err != nil {
		return nil, err
	}
	if !held {
		return nil, wire.Errorf(wire.ReasonNotPermitted, "%s never held %s at epoch %d", l.machine.Name, p.Workspace, p.Epoch)
	}
	events := make([]cpstore.Event, 0, len(p.Events))
	for _, e := range p.Events {
		if e.Epoch != p.Epoch {
			return nil, &wire.Error{Code: wire.CodeInvalidParams, Message: "a batch carries one epoch"}
		}
		events = append(events, cpstore.Event{Seq: e.Seq, At: e.At, Epoch: e.Epoch, Machine: l.machine.ID, Kind: e.Kind, Data: e.Data})
	}
	id, acked, err := s.store.Fork(ctx, p.Workspace, p.Conversation, l.machine.ID, p.Epoch, p.FirstSeq-1, events)
	if errors.Is(err, cpstore.ErrWorkspaceDeleted) {
		return nil, wire.Errorf(wire.ReasonNotPermitted, "%s was deleted", p.Workspace)
	}
	var gap *cpstore.GapError
	if errors.As(err, &gap) {
		e := wire.Errorf(wire.ReasonGap, "%s", gap.Error())
		e.Data.Expected = gap.Expected
		return nil, e
	}
	if err != nil {
		return nil, err
	}
	s.log.Printf("%s: events of %s written offline at epoch %d are kept as the fork %s", l.machine.Name, p.Conversation, p.Epoch, id)
	s.tell(ctx, p.Workspace, l.machine.ID, ForkNotice(l.machine.Name, id))
	return wire.ForkResult{Conversation: id, AckedSeq: acked}, nil
}

// noticeLife is how long a notice is told again where a moved session
// starts: long enough for a window to follow the session there.
const noticeLife = 10 * time.Minute

type notice struct {
	message string
	at      time.Time
}

// tell tells the windows on workspace's session message, unless that
// session runs on except, the machine the news is about. It is told again
// where the session starts next, should it move before its windows
// followed (see retell).
func (s *Server) tell(ctx context.Context, workspace, except, message string) {
	s.mu.Lock()
	kept := s.notices[workspace][:0:0]
	for _, n := range s.notices[workspace] {
		if time.Since(n.at) < noticeLife {
			kept = append(kept, n)
		}
	}
	s.notices[workspace] = append(kept, notice{message: message, at: time.Now()})
	s.mu.Unlock()
	if lease, err := s.store.Lease(ctx, workspace); err == nil && lease.Active() && lease.Machine != except {
		if holder := s.linkOf(lease.Machine); holder != nil {
			_ = holder.control.Load().Notify(wire.MethodSessionNotice, wire.NoticeParams{Workspace: workspace, Message: message})
		}
	}
}

// retell tells a session just started on target the workspace's recent
// notices: windows that followed it there have not missed them.
func (s *Server) retell(workspace string, target *link) {
	s.mu.Lock()
	var recent []string
	for _, n := range s.notices[workspace] {
		if time.Since(n.at) < noticeLife {
			recent = append(recent, n.message)
		}
	}
	s.mu.Unlock()
	for _, message := range recent {
		_ = target.control.Load().Notify(wire.MethodSessionNotice, wire.NoticeParams{Workspace: workspace, Message: message})
	}
}

// putWork stores a workspace's waiting work from the lease holder.
func (s *Server) putWork(ctx context.Context, l *link, params json.RawMessage) (any, error) {
	var p wire.WorkParams
	if json.Unmarshal(params, &p) != nil || p.Workspace == "" {
		return nil, &wire.Error{Code: wire.CodeInvalidParams, Message: "invalid parameters"}
	}
	for _, part := range []json.RawMessage{p.Files.Schedules, p.Files.Crunch} {
		if len(part) > 0 && !json.Valid(part) || len(part) > 4<<20 {
			return nil, &wire.Error{Code: wire.CodeInvalidParams, Message: "invalid work"}
		}
	}
	err := s.store.PutWork(ctx, p.Workspace, l.machine.ID, p.Epoch, cpstore.Work{Schedules: string(p.Files.Schedules), Crunch: string(p.Files.Crunch)})
	if errors.Is(err, cpstore.ErrStaleEpoch) {
		return nil, wire.Errorf(wire.ReasonStaleEpoch, "the lease moved on")
	}
	return struct{}{}, err
}

// workFiles is the waiting work a session on workspace starts with.
func (s *Server) workFiles(ctx context.Context, workspace string) (wire.WorkFiles, error) {
	w, err := s.store.WorkOf(ctx, workspace)
	var files wire.WorkFiles
	if w.Schedules != "" {
		files.Schedules = json.RawMessage(w.Schedules)
	}
	if w.Crunch != "" {
		files.Crunch = json.RawMessage(w.Crunch)
	}
	return files, err
}

// ForkNotice tells about work a machine did offline that became the
// separate conversation fork.
func ForkNotice(machine, fork string) string {
	return fmt.Sprintf("While it was offline, %s went on with this conversation here too. Its turns are kept as the separate conversation %s (jara-cp conversations show %s).",
		machine, fork, fork)
}
