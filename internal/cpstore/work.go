package cpstore

import (
	"context"
	"database/sql"
	"errors"
)

// Work is a workspace's waiting work, as the session daemon keeps it.
type Work struct {
	Schedules string `json:"schedules,omitempty"`
	Crunch    string `json:"crunch,omitempty"`
	Epoch     int64  `json:"epoch"`
}

// PutWork stores the waiting work of the lease (workspace, machine,
// epoch); ErrStaleEpoch when the lease moved on.
func (s *Store) PutWork(ctx context.Context, workspace, machine string, epoch int64, w Work) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := holds(tx, workspace, machine, epoch); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO work (workspace, schedules, crunch, epoch, updated_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (workspace) DO UPDATE SET schedules = excluded.schedules, crunch = excluded.crunch,
			epoch = excluded.epoch, updated_at = excluded.updated_at`, workspace, w.Schedules, w.Crunch, epoch, s.unix())
		return err
	})
}

// WorkOf returns the workspace's waiting work; none is the zero Work.
func (s *Store) WorkOf(ctx context.Context, workspace string) (Work, error) {
	var w Work
	err := s.read.QueryRowContext(ctx, `SELECT schedules, crunch, epoch FROM work WHERE workspace = ?`, workspace).
		Scan(&w.Schedules, &w.Crunch, &w.Epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return Work{}, nil
	}
	return w, err
}
