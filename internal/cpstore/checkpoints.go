package cpstore

import (
	"context"
	"database/sql"
	"errors"
)

// Checkpoint kinds.
const (
	CheckpointTurn     = "turn"
	CheckpointPeriodic = "periodic"
	CheckpointFiles    = "files"
	CheckpointFinal    = "final"
	CheckpointAside    = "aside"
)

// Checkpoint is a workspace's working tree, recorded as a commit in its
// mirror at Ref.
type Checkpoint struct {
	Workspace string `json:"workspace"`
	Seq       int64  `json:"seq"`
	Epoch     int64  `json:"epoch"`
	Machine   string `json:"machine"`
	Kind      string `json:"kind"`
	Ref       string `json:"ref"`
	Commit    string `json:"commit"`
	Tree      string `json:"tree"`
	Branch    string `json:"branch"`
	Head      string `json:"head"`
	CreatedAt int64  `json:"created_at"`
}

const checkpointColumns = `workspace, seq, epoch, machine, kind, ref, commit_id, tree, branch, head, created_at`

func scanCheckpoint(scan func(...any) error) (Checkpoint, error) {
	var c Checkpoint
	err := scan(&c.Workspace, &c.Seq, &c.Epoch, &c.Machine, &c.Kind, &c.Ref, &c.Commit, &c.Tree, &c.Branch, &c.Head, &c.CreatedAt)
	return c, err
}

// holds checks inside a transaction that machine holds workspace's lease at
// epoch, and returns the lease.
func holds(tx *sql.Tx, workspace, machine string, epoch int64) (Lease, error) {
	lease, err := scanLease(tx.QueryRow(`SELECT `+leaseColumns+` FROM leases WHERE workspace = ?`, workspace).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return lease, ErrStaleEpoch
	}
	if err != nil {
		return lease, err
	}
	if !lease.Active() || lease.Machine != machine || lease.Epoch != epoch {
		return lease, ErrStaleEpoch
	}
	return lease, nil
}

// RecordCheckpoint records c, whose commit is already in the mirror, as the
// workspace's next checkpoint. The machine must hold the lease at c.Epoch;
// otherwise it fails with ErrStaleEpoch. An aside checkpoint keeps stale
// work and does not become the one to continue from.
func (s *Store) RecordCheckpoint(ctx context.Context, c Checkpoint) (Checkpoint, error) {
	err := s.Write(ctx, func(tx *sql.Tx) error {
		lease, err := holds(tx, c.Workspace, c.Machine, c.Epoch)
		if err != nil {
			return err
		}
		var last int64
		if err = tx.QueryRow(`SELECT coalesce(max(seq), 0) FROM checkpoints WHERE workspace = ?`, c.Workspace).Scan(&last); err != nil {
			return err
		}
		c.Seq, c.CreatedAt = max(last, lease.CheckpointSeq)+1, s.unix()
		if _, err = tx.Exec(`INSERT INTO checkpoints (`+checkpointColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			c.Workspace, c.Seq, c.Epoch, c.Machine, c.Kind, c.Ref, c.Commit, c.Tree, c.Branch, c.Head, c.CreatedAt); err != nil {
			return err
		}
		if c.Kind == CheckpointAside {
			return nil
		}
		_, err = tx.Exec(`UPDATE leases SET checkpoint_seq = ?, renewed_at = ? WHERE workspace = ?`, c.Seq, c.CreatedAt, c.Workspace)
		return err
	})
	return c, err
}

// LatestCheckpoint returns the checkpoint a workspace continues from, or
// ErrNotFound when it has none.
func (s *Store) LatestCheckpoint(ctx context.Context, workspace string) (Checkpoint, error) {
	c, err := scanCheckpoint(s.read.QueryRowContext(ctx, `SELECT `+checkpointColumns+` FROM checkpoints
		WHERE workspace = ? AND seq = (SELECT checkpoint_seq FROM leases WHERE workspace = ?)`, workspace, workspace).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// Checkpoints lists a workspace's checkpoints, newest first.
func (s *Store) Checkpoints(ctx context.Context, workspace string, limit int) ([]Checkpoint, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT `+checkpointColumns+` FROM checkpoints
		WHERE workspace = ? ORDER BY seq DESC LIMIT ?`, workspace, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Checkpoint
	for rows.Next() {
		c, err := scanCheckpoint(rows.Scan)
		if err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}
