package controlplane

import (
	"context"
	"encoding/json"
	"errors"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// appendEvents stores a machine's events. They are fenced by epoch: the
// current epoch only from the lease holder; an older one (sent late, after
// a move) only while no later epoch wrote to the conversation.
func (s *Server) appendEvents(ctx context.Context, l *link, params json.RawMessage) (any, error) {
	var p wire.AppendParams
	if json.Unmarshal(params, &p) != nil || len(p.Events) == 0 {
		return nil, &wire.Error{Code: wire.CodeInvalidParams, Message: "invalid parameters"}
	}
	lease, err := s.store.Lease(ctx, p.Workspace)
	if errors.Is(err, cpstore.ErrNotFound) {
		return nil, wire.Errorf(wire.ReasonNotPermitted, "no lease on workspace %s was ever granted", p.Workspace)
	}
	if err != nil {
		return nil, wire.Errorf(wire.ReasonUnavailable, "read the lease: %v", err)
	}
	if p.Epoch > lease.Epoch || p.Epoch == lease.Epoch && lease.Machine != l.machine.ID {
		return nil, wire.Errorf(wire.ReasonStaleEpoch, "epoch %d is not this machine's lease on %s", p.Epoch, p.Workspace)
	}
	if c, err := s.store.Conversation(ctx, p.Conversation); err == nil && c.LastEpoch > p.Epoch {
		return nil, wire.Errorf(wire.ReasonStaleEpoch, "conversation %s moved on to epoch %d", p.Conversation, c.LastEpoch)
	}
	events := make([]cpstore.Event, 0, len(p.Events))
	for _, e := range p.Events {
		if e.Epoch != p.Epoch {
			return nil, &wire.Error{Code: wire.CodeInvalidParams, Message: "a batch carries one epoch"}
		}
		events = append(events, cpstore.Event{Seq: e.Seq, At: e.At, Epoch: e.Epoch, Machine: l.machine.ID, Kind: e.Kind, Data: e.Data})
	}
	acked, err := s.store.AppendEvents(ctx, p.Workspace, p.Conversation, events)
	var gap *cpstore.GapError
	if errors.As(err, &gap) {
		e := wire.Errorf(wire.ReasonGap, "%s", gap.Error())
		e.Data.Expected = gap.Expected
		return nil, e
	}
	if err != nil {
		return nil, err
	}
	return wire.AppendResult{AckedSeq: acked}, nil
}

// lastSeqs maps workspace's conversations to their stored last seq.
// It also returns the latest conversation, which a started session continues.
func (s *Server) lastSeqs(ctx context.Context, workspace string) (map[string]int64, string, error) {
	list, err := s.store.Conversations(ctx, workspace)
	if err != nil {
		return nil, "", err
	}
	out := map[string]int64{}
	for _, c := range list {
		out[c.ID] = c.LastSeq
	}
	latest := ""
	if len(list) > 0 {
		latest = list[0].ID
	}
	return out, latest, nil
}
