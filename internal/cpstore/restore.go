package cpstore

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

// A store put back from a backup is behind the machines: leases it granted
// since, and the events and checkpoints written under them, are unknown to
// it. The machines have them, and a proof of each lease.

// ReasonRestored is the reason of a lease taken over from its machine's
// proof.
const ReasonRestored = "known again after the store was restored"

// LeaseProof is what machine shows later for having been granted
// workspace's lease at epoch: only this control plane can make it.
func (s *Store) LeaseProof(workspace, machine string, epoch int64) (string, error) {
	key, err := secretKey(s.dir)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "jara lease\x00%s\x00%s\x00%d", workspace, machine, epoch)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// ProvesLease checks a proof made by LeaseProof.
func (s *Store) ProvesLease(proof, workspace, machine string, epoch int64) bool {
	want, err := s.LeaseProof(workspace, machine, epoch)
	return err == nil && hmac.Equal([]byte(want), []byte(proof))
}

// RestoreLease records that machine was granted workspace's lease at epoch,
// and with a state other than "" makes it the workspace's lease, in that
// state, unless the lease has moved past epoch.
func (s *Store) RestoreLease(ctx context.Context, workspace, machine string, epoch int64, state string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		if err := notDeleted(tx, workspace); err != nil {
			return err
		}
		now := s.unix()
		if state != "" {
			res, err := tx.Exec(`INSERT INTO leases (`+leaseColumns+`) VALUES (?, ?, ?, ?, ?, ?, 0, ?)
				ON CONFLICT (workspace) DO UPDATE SET machine = excluded.machine, epoch = excluded.epoch, state = excluded.state,
				granted_at = excluded.granted_at, renewed_at = excluded.renewed_at, reason = excluded.reason, busy = 0
				WHERE leases.epoch <= excluded.epoch`, workspace, machine, epoch, state, now, now, ReasonRestored)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return ErrStaleEpoch
			}
		}
		return Audit(tx, now, machine, "lease.grant", workspace, map[string]any{"machine": machine, "epoch": epoch, "restored": true})
	})
}

// RaiseEpoch makes the next lease on workspace, which has none active, be
// granted above epoch.
func (s *Store) RaiseEpoch(ctx context.Context, workspace string, epoch int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE leases SET epoch = ? WHERE workspace = ? AND epoch < ?
			AND state NOT IN ('preparing', 'running', 'draining')`, epoch, workspace, epoch)
		return err
	})
}

// lastEpoch is the highest epoch workspace's history has: a restored lease
// may be behind it.
func lastEpoch(tx *sql.Tx, workspace string) (int64, error) {
	var epoch int64
	err := tx.QueryRow(`SELECT max(
		(SELECT coalesce(max(last_epoch), 0) FROM conversations WHERE workspace = ?1),
		(SELECT coalesce(max(epoch), 0) FROM checkpoints WHERE workspace = ?1))`, workspace).Scan(&epoch)
	return epoch, err
}

// RecoverEvents takes up the events that are on disk but not in the
// database, as when only the database was restored: they were acknowledged
// once. It returns how many conversations had some. Nothing may append
// meanwhile.
func (s *Store) RecoverEvents(ctx context.Context) (int, error) {
	list, err := s.Conversations(ctx, "")
	if err != nil {
		return 0, err
	}
	recovered := 0
	var errs []error
	for _, c := range list {
		more, err := s.recoverEvents(ctx, c)
		if err != nil {
			errs = append(errs, fmt.Errorf("recover the events of %s: %w", c.ID, err))
		} else if more {
			recovered++
		}
	}
	return recovered, errors.Join(errs...)
}

// recoverEvents reads c's segments from the last one the database knows,
// unless that is closed and the last there is.
func (s *Store) recoverEvents(ctx context.Context, c Conversation) (bool, error) {
	dir := s.eventDir(c.ID)
	last := lastSegment(dir)
	number, closed := 0, false
	err := s.read.QueryRowContext(ctx, `SELECT number, closed FROM event_segments WHERE conversation = ? ORDER BY number DESC LIMIT 1`,
		c.ID).Scan(&number, &closed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if last == 0 || closed && number >= last {
		return false, nil
	}
	type span struct {
		number      int
		first, last int64
	}
	var spans []span
	seq, epoch := c.LastSeq, c.LastEpoch
	for n := max(number, 1); n <= last; n++ {
		f, err := openSegment(dir, n)
		if err != nil {
			return false, err
		}
		if f == nil {
			continue
		}
		g := span{number: n}
		lines := bufio.NewScanner(f)
		lines.Buffer(make([]byte, 64<<10), 64<<20)
		for lines.Scan() {
			var e Event
			if json.Unmarshal(lines.Bytes(), &e) != nil || e.Seq != seq+1 {
				continue
			}
			seq, epoch = e.Seq, max(epoch, e.Epoch)
			if g.first == 0 {
				g.first = seq
			}
			g.last = seq
		}
		err = lines.Err()
		f.Close()
		if err != nil {
			return false, err
		}
		if g.first > 0 {
			spans = append(spans, g)
		}
	}
	if len(spans) == 0 {
		return false, nil
	}
	return true, s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE conversations SET last_seq = ?, last_epoch = ?, updated_at = ? WHERE id = ?`,
			seq, epoch, s.unix(), c.ID); err != nil {
			return err
		}
		for _, g := range spans {
			if _, err := tx.Exec(`INSERT INTO event_segments (conversation, number, first_seq, last_seq, path)
				VALUES (?, ?, ?, ?, ?) ON CONFLICT (conversation, number) DO UPDATE SET last_seq = excluded.last_seq`,
				c.ID, g.number, g.first, g.last, segmentPath("", g.number)); err != nil {
				return err
			}
		}
		return nil
	})
}
