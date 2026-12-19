package cpstore

import (
	"context"
	"database/sql"
	"time"
)

// AuditRetention is how long audit rows are kept.
const AuditRetention = 365 * 24 * time.Hour

// inviteGrace keeps an expired invitation a day before it is deleted; none
// is accepted once expired.
const inviteGrace = 24 * time.Hour

// Maintain removes audit rows older than AuditRetention and invitations
// expired for a day, and has SQLite refresh what its query planner knows
// (PRAGMA optimize). It returns how many audit rows and invitations went.
func (s *Store) Maintain(ctx context.Context) (audit, invites int64, err error) {
	now := s.now()
	err = s.Write(ctx, func(tx *sql.Tx) error {
		result, err := tx.Exec(`DELETE FROM audit WHERE at < ?`, now.Add(-AuditRetention).Unix())
		if err != nil {
			return err
		}
		audit, _ = result.RowsAffected()
		if result, err = tx.Exec(`DELETE FROM invites WHERE expires_at < ?`, now.Add(-inviteGrace).Unix()); err != nil {
			return err
		}
		invites, _ = result.RowsAffected()
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	err = s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`PRAGMA optimize`)
		return err
	})
	return audit, invites, err
}
