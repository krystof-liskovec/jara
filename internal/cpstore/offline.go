package cpstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// HeldLease says whether machine was ever granted workspace's lease at
// epoch, by the audit log.
func (s *Store) HeldLease(ctx context.Context, workspace, machine string, epoch int64) (bool, error) {
	var n int
	err := s.read.QueryRowContext(ctx, `SELECT count(*) FROM audit WHERE action = 'lease.grant' AND target = ?
		AND json_extract(detail, '$.machine') = ? AND json_extract(detail, '$.epoch') = ?`, workspace, machine, epoch).Scan(&n)
	return n > 0, err
}

// ResumeLease makes machine's lease at epoch run again, for a session the
// machine kept or started offline. It fails with ErrStaleEpoch when the
// lease has moved on since, or the workspace was deleted.
func (s *Store) ResumeLease(ctx context.Context, workspace, machine string, epoch int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE leases SET state = ?, reason = '', renewed_at = ? WHERE workspace = ? AND machine = ? AND epoch = ?
			AND workspace IN (SELECT id FROM workspaces WHERE deleted_at IS NULL)`,
			LeaseRunning, s.unix(), workspace, machine, epoch)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrStaleEpoch
		}
		return Audit(tx, s.unix(), machine, "lease.resume", workspace, map[string]any{"epoch": epoch})
	})
}

// ForkID names the fork of parent that machine writes from epoch on: the
// same every time, so a fork sent again continues instead of repeating.
func ForkID(parent, machine string, epoch int64) string {
	return fmt.Sprintf("%s.fork-%s-%d", parent, machine, epoch)
}

// Fork stores events machine wrote offline in parent after its event
// base, which the CP's line has moved past, as a fork conversation; it
// returns the fork's ID and the last seq stored. The events keep their seqs.
func (s *Store) Fork(ctx context.Context, workspace, parent, machine string, epoch, base int64, events []Event) (string, int64, error) {
	p, err := s.Conversation(ctx, parent)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return "", 0, err
	}
	if err == nil && p.Workspace != workspace {
		return "", 0, fmt.Errorf("conversation %s belongs to another workspace", parent)
	}
	if base < 0 || errors.Is(err, ErrNotFound) {
		base = 0
	}
	id := ForkID(parent, machine, epoch)
	if !ConversationIDOK(id) {
		return "", 0, fmt.Errorf("invalid conversation id %q", id)
	}
	now := s.unix()
	err = s.Write(ctx, func(tx *sql.Tx) error {
		if err := notDeleted(tx, workspace); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO conversations (id, workspace, title, created_at, updated_at, last_seq, last_epoch, forked_from, fork_seq)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
			id, workspace, p.Title, now, now, base, epoch, parent, base)
		return err
	})
	if err != nil {
		return "", 0, err
	}
	acked, err := s.AppendEvents(ctx, workspace, id, events)
	return id, acked, err
}
