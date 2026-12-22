package cpstore

import (
	"context"
	"database/sql"
)

// Continuation is interrupted work that waits for a worker to go on.
type Continuation struct {
	Workspace string
	Note      string // the prompt that continues it
	Epoch     int64  // the lease after the latest attempt; a later one took it over
	Since     int64
}

// PutContinuation keeps c, over what its workspace had.
func (s *Store) PutContinuation(ctx context.Context, c Continuation) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO continuations (workspace, note, epoch, since) VALUES (?, ?, ?, ?)
			ON CONFLICT (workspace) DO UPDATE SET note = excluded.note, epoch = excluded.epoch, since = excluded.since`,
			c.Workspace, c.Note, c.Epoch, c.Since)
		return err
	})
}

// DeleteContinuation forgets workspace's, if any.
func (s *Store) DeleteContinuation(ctx context.Context, workspace string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM continuations WHERE workspace = ?`, workspace)
		return err
	})
}

// Continuations lists them all.
func (s *Store) Continuations(ctx context.Context) ([]Continuation, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT workspace, note, epoch, since FROM continuations ORDER BY since, workspace`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Continuation
	for rows.Next() {
		var c Continuation
		if err = rows.Scan(&c.Workspace, &c.Note, &c.Epoch, &c.Since); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
