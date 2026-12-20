package cpstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Importing a workspace another control plane exported (jara join
// --replace): its conversations come through AppendEvents, these write the
// rest as it was there.

// SetBaseEpoch records that workspace's history reaches epoch, as a
// released lease of machine: the next lease granted continues above it, so
// the imported events are never newer than the lease.
func (s *Store) SetBaseEpoch(ctx context.Context, workspace, machine string, epoch int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		now := s.unix()
		_, err := tx.Exec(`INSERT INTO leases (`+leaseColumns+`) VALUES (?, ?, ?, ?, ?, ?, 0, 'imported')
			ON CONFLICT (workspace) DO UPDATE SET epoch = excluded.epoch WHERE leases.epoch < excluded.epoch
			AND leases.state NOT IN ('preparing', 'running', 'draining')`,
			workspace, machine, epoch, LeaseReleased, now, now)
		return err
	})
}

// ImportConversation sets what an imported conversation was on the control
// plane it came from: its title, times and fork, after its events.
func (s *Store) ImportConversation(ctx context.Context, c Conversation) error {
	if !ConversationIDOK(c.ID) {
		return fmt.Errorf("invalid conversation id %q", c.ID)
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		var workspace string
		err := tx.QueryRow(`SELECT workspace FROM conversations WHERE id = ?`, c.ID).Scan(&workspace)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			_, err = tx.Exec(`INSERT INTO conversations (id, workspace, title, created_at, updated_at, forked_from, fork_seq)
				VALUES (?, ?, ?, ?, ?, ?, ?)`, c.ID, c.Workspace, c.Title, c.CreatedAt, c.UpdatedAt, c.ForkedFrom, c.ForkSeq)
			return err
		case err != nil:
			return err
		case workspace != c.Workspace:
			return fmt.Errorf("conversation %s belongs to another workspace", c.ID)
		}
		_, err = tx.Exec(`UPDATE conversations SET title = ?, created_at = ?, updated_at = ?, forked_from = ?, fork_seq = ?
			WHERE id = ?`, c.Title, c.CreatedAt, c.UpdatedAt, c.ForkedFrom, c.ForkSeq, c.ID)
		return err
	})
}

// ImportNative stores a native file whole, as it was exported.
func (s *Store) ImportNative(ctx context.Context, f NativeFile, data []byte) error {
	if err := nativeOK(f); err != nil {
		return err
	}
	defer s.lockNative(f.Conversation)()
	if _, err := s.nativeLength(ctx, f); err != nil {
		return err
	}
	path := s.NativePath(f)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if err := writeAtomic(path, data); err != nil {
		return err
	}
	f.Length = int64(len(data))
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO native_files (workspace, conversation, agent, backend_id, rel_path, length, epoch, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (conversation, agent, backend_id) DO UPDATE SET
			rel_path = excluded.rel_path, length = excluded.length, epoch = excluded.epoch, updated_at = excluded.updated_at`,
			f.Workspace, f.Conversation, f.Agent, f.BackendID, f.RelPath, f.Length, f.Epoch, f.UpdatedAt)
		return err
	})
}

// ImportRecord stores a conversation's router record, as it was exported.
func (s *Store) ImportRecord(conversation string, record []byte) error {
	if !ConversationIDOK(conversation) {
		return fmt.Errorf("invalid conversation id %q", conversation)
	}
	defer s.lockNative(conversation)()
	path := s.RecordPath(conversation)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return writeAtomic(path, record)
}

// ImportWork stores a workspace's waiting work, as it was exported.
func (s *Store) ImportWork(ctx context.Context, workspace string, w Work) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO work (workspace, schedules, crunch, epoch, updated_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (workspace) DO UPDATE SET schedules = excluded.schedules, crunch = excluded.crunch,
			epoch = excluded.epoch, updated_at = excluded.updated_at`, workspace, w.Schedules, w.Crunch, w.Epoch, s.unix())
		return err
	})
}
