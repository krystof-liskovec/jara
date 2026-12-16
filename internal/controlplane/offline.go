package controlplane

import (
	"context"
	"encoding/json"
	"errors"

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
	return wire.ForkResult{Conversation: id, AckedSeq: acked}, nil
}
