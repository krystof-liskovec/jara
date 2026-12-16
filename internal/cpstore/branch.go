package cpstore

import (
	"context"
	"database/sql"
)

// SeedCheckpoint makes c, whose commit the workspace's mirror already has,
// the checkpoint a new workspace starts from: one branched from another
// workspace, with no lease yet. machine is recorded as the lease's last
// holder (the one c came from), at epoch 0, so the first grant is epoch 1.
func (s *Store) SeedCheckpoint(ctx context.Context, c Checkpoint, actor string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		now := s.unix()
		if _, err := tx.Exec(`INSERT INTO leases (`+leaseColumns+`) VALUES (?, ?, 0, ?, ?, ?, 1, 'branched')`,
			c.Workspace, c.Machine, LeaseReleased, now, now); err != nil {
			return err
		}
		c.Seq, c.Epoch, c.CreatedAt = 1, 0, now
		if _, err := tx.Exec(`INSERT INTO checkpoints (`+checkpointColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			c.Workspace, c.Seq, c.Epoch, c.Machine, c.Kind, c.Ref, c.Commit, c.Tree, c.Branch, c.Head, c.CreatedAt); err != nil {
			return err
		}
		return Audit(tx, now, actor, "workspace.branch", c.Workspace, map[string]string{"branch": c.Branch, "commit": c.Commit})
	})
}
