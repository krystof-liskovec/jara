package controlplane

import (
	"context"
	"encoding/json"
	"strings"

	"krystof.liskovec/jara/internal/wire"
)

// SiblingFiles is a sibling as a session's agent sees it: with the files
// that differ from the commit both share, committed or not.
type SiblingFiles struct {
	Sibling
	Base    string   `json:"base,omitempty"`
	Files   []string `json:"files,omitempty"`
	At      int64    `json:"at,omitempty"`      // when its files were recorded
	Working bool     `json:"working,omitempty"` // a turn runs there now
	Problem string   `json:"problem,omitempty"` // why its files are unknown
}

// machineSiblings answers a session's questions about the workspaces of its
// repository. A machine learns only about those of a workspace it runs.
func (s *Server) machineSiblings(ctx context.Context, l *link, method string, params json.RawMessage) (any, error) {
	var p wire.SiblingsParams
	if json.Unmarshal(params, &p) != nil || p.Workspace == "" {
		return nil, &wire.Error{Code: wire.CodeInvalidParams, Message: "invalid parameters"}
	}
	w, err := s.store.Workspace(ctx, p.Workspace)
	if err != nil {
		return nil, notFound(err, "workspace", p.Workspace)
	}
	if lease, err := s.store.Lease(ctx, w.ID); err != nil || !lease.Active() || lease.Machine != l.machine.ID {
		return nil, wire.Errorf(wire.ReasonNotPermitted, "%s does not run this workspace", l.machine.Name)
	}
	if method == wire.MethodSiblingChanges {
		return s.siblingChanges(ctx, w.ID, p.Name)
	}
	all, err := s.siblings(ctx)
	if err != nil {
		return nil, err
	}
	out := []SiblingFiles{}
	for _, sibling := range all[w.ID] {
		view := SiblingFiles{Sibling: sibling, Working: s.siblingWorking(ctx, sibling.ID)}
		base, theirs, err := s.siblingBase(ctx, w, sibling)
		view.At = theirs.CreatedAt
		if err == nil {
			view.Base = base
			var names string
			names, err = s.readMirrors(ctx, []string{w.ID, sibling.ID}, "diff-tree", "-r", "-z", "--name-only", base, theirs.Tree)
			view.Files = strings.FieldsFunc(names, func(c rune) bool { return c == 0 })
		}
		if err != nil {
			view.Problem = err.Error()
		}
		out = append(out, view)
	}
	return out, nil
}
