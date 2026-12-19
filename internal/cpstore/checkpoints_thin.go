package cpstore

import (
	"context"
	"database/sql"
	"time"
)

// Checkpoint retention: the latest KeepCheckpoints of a workspace and all
// those younger than ThinAfter are kept; older ones are thinned to the
// newest of each day (UTC). Final and aside checkpoints, and the one the
// workspace continues from, are always kept.
const (
	KeepCheckpoints = 50
	ThinAfter       = 30 * 24 * time.Hour
)

// ThinCheckpoints forgets the workspace's checkpoints that retention does
// not keep and returns the refs no kept checkpoint names, for the caller to
// delete from the mirror.
func (s *Store) ThinCheckpoints(ctx context.Context, workspace string) ([]string, error) {
	var refs []string
	err := s.Write(ctx, func(tx *sql.Tx) error {
		refs = nil
		var current int64
		err := tx.QueryRow(`SELECT checkpoint_seq FROM leases WHERE workspace = ?`, workspace).Scan(&current)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		rows, err := tx.Query(`SELECT `+checkpointColumns+` FROM checkpoints WHERE workspace = ? ORDER BY seq DESC`, workspace)
		if err != nil {
			return err
		}
		var all []Checkpoint
		for rows.Next() {
			c, err := scanCheckpoint(rows.Scan)
			if err != nil {
				rows.Close()
				return err
			}
			all = append(all, c)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return err
		}
		cutoff := s.unix() - int64(ThinAfter/time.Second)
		keptRefs := map[string]bool{}
		days := map[string]bool{} // the days that have their newest kept
		var drop []Checkpoint
		for i, c := range all { // newest first
			day := time.Unix(c.CreatedAt, 0).UTC().Format(time.DateOnly)
			keep := i < KeepCheckpoints || c.CreatedAt >= cutoff || c.Seq == current ||
				c.Kind == CheckpointFinal || c.Kind == CheckpointAside || !days[day]
			days[day] = true
			if keep {
				keptRefs[c.Ref] = true
			} else {
				drop = append(drop, c)
			}
		}
		for _, c := range drop {
			if _, err = tx.Exec(`DELETE FROM checkpoints WHERE workspace = ? AND seq = ?`, workspace, c.Seq); err != nil {
				return err
			}
			if !keptRefs[c.Ref] {
				keptRefs[c.Ref] = true // once
				refs = append(refs, c.Ref)
			}
		}
		return nil
	})
	return refs, err
}

// DeletedWorkspaces lists the IDs of the deleted workspaces.
func (s *Store) DeletedWorkspaces(ctx context.Context) ([]string, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT id FROM workspaces WHERE deleted_at IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ForgetCheckpoints forgets every checkpoint of a deleted workspace, whose
// mirror is gone.
func (s *Store) ForgetCheckpoints(ctx context.Context, workspace string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM checkpoints WHERE workspace = ?
			AND workspace IN (SELECT id FROM workspaces WHERE deleted_at IS NOT NULL)`, workspace)
		return err
	})
}
