package controlplane

import (
	"context"
	"maps"
	"slices"

	"krystof.liskovec/jara/internal/wire"
)

// addresses are the ones the owner set for machines to reach this control
// plane at, or nil.
func (s *Server) addresses(ctx context.Context) []string {
	text, err := s.store.Meta(ctx, "address")
	if err != nil {
		return nil
	}
	return splitList(text)
}

// announceAddresses tells every linked machine the addresses now, so they
// still find the control plane once an old address stops working.
func (s *Server) announceAddresses(ctx context.Context) {
	addresses := s.addresses(ctx)
	if len(addresses) == 0 {
		return
	}
	s.mu.Lock()
	links := slices.Collect(maps.Values(s.links))
	s.mu.Unlock()
	for _, l := range links {
		if control := l.control.Load(); control != nil {
			_ = control.Notify(wire.MethodCPAddresses, wire.AddressesParams{Addresses: addresses})
		}
	}
}
