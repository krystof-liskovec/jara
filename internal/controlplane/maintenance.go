package controlplane

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
)

// The store's maintenance: every segmentInterval the loop closes the event
// segments that are full or idle (cpstore.CloseSegments); at start and
// then daily it removes old audit rows and expired invitations, refreshes
// SQLite's statistics and sweeps what an interrupted write left.
const (
	segmentInterval = 10 * time.Minute
	dailyInterval   = 24 * time.Hour
	// leftoverAge is how old a temporary file must be to be swept: younger
	// ones may belong to a write still running (jara cp upgrade).
	leftoverAge = time.Hour
)

func (s *Server) storeLoop(ctx context.Context) {
	var daily time.Time
	for {
		if time.Since(daily) >= dailyInterval {
			daily = time.Now()
			s.sweepLeftovers()
			audit, invites, err := s.store.Maintain(ctx)
			if err != nil && ctx.Err() == nil {
				s.log.Printf("maintain the store: %v", err)
			} else if audit+invites > 0 {
				s.log.Printf("removed %d old audit row(s) and %d expired invitation(s)", audit, invites)
			}
		}
		if _, err := s.store.CloseSegments(ctx, cpstore.SegmentIdle); err != nil && ctx.Err() == nil {
			s.log.Printf("close event segments: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(segmentInterval):
		}
	}
}

// leftovers are where an interrupted write leaves temporary files, as
// patterns under the control plane's directory: store copies of an
// upgrade's check, and the .tmp files of artifacts, versions, agent
// packages, event segments, native files and backups.
var leftovers = []string{
	"checks/*",
	"releases/*/*.tmp", "versions/*/*.tmp", "versions/.jara-*", ".jara-*",
	"agents/*/*/*.tmp", "agents/*/*.tmp", "mirrors/*.git.new",
	"events/*/*.tmp", "native/*/*.tmp", "backups/*/*.tmp",
}

// sweepLeftovers removes the temporary files an interrupted write left.
func (s *Server) sweepLeftovers() {
	for _, pattern := range leftovers {
		matches, _ := filepath.Glob(filepath.Join(s.home, pattern))
		for _, path := range matches {
			info, err := os.Lstat(path)
			if err != nil || time.Since(info.ModTime()) < leftoverAge {
				continue
			}
			if err = os.RemoveAll(path); err != nil {
				s.log.Printf("remove the leftover %s: %v", path, err)
				continue
			}
			s.log.Printf("removed the leftover %s", path)
		}
	}
}
