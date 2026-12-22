package cpstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Lease states. A lease is active while preparing, running or draining.
const (
	LeasePreparing = "preparing"
	LeaseRunning   = "running"
	LeaseDraining  = "draining"
	LeaseReleased  = "released"
	LeaseLost      = "lost"
)

// Lease says which machine runs a workspace, at which epoch. The epoch only
// grows, so a machine holding an older one learns the workspace moved.
type Lease struct {
	Workspace     string `json:"workspace"`
	Machine       string `json:"machine"`
	Epoch         int64  `json:"epoch"`
	State         string `json:"state"`
	GrantedAt     int64  `json:"granted_at"`
	RenewedAt     int64  `json:"renewed_at"`
	CheckpointSeq int64  `json:"checkpoint_seq"`
	Reason        string `json:"reason,omitempty"`
}

// Active reports whether the lease still holds the workspace.
func (l Lease) Active() bool {
	return l.State == LeasePreparing || l.State == LeaseRunning || l.State == LeaseDraining
}

var (
	// ErrBusy means another machine holds an active lease; the error is a
	// *BusyError naming it.
	ErrBusy = errors.New("the workspace runs on another machine")
	// ErrStaleEpoch means the lease moved on since the caller's epoch.
	ErrStaleEpoch = errors.New("the lease moved to a newer epoch")
)

// BusyError carries the lease that holds the workspace.
type BusyError struct{ Lease Lease }

func (e *BusyError) Error() string {
	return fmt.Sprintf("the workspace runs on machine %s (epoch %d)", e.Lease.Machine, e.Lease.Epoch)
}
func (e *BusyError) Unwrap() error { return ErrBusy }

const leaseColumns = `workspace, machine, epoch, state, granted_at, renewed_at, checkpoint_seq, reason`

func scanLease(scan func(...any) error) (Lease, error) {
	var l Lease
	err := scan(&l.Workspace, &l.Machine, &l.Epoch, &l.State, &l.GrantedAt, &l.RenewedAt, &l.CheckpointSeq, &l.Reason)
	return l, err
}

// Grant gives machine a new lease on workspace, one epoch above the last
// and above what the workspace's history has.
// An active lease on another machine is refused with a *BusyError unless
// takeOver is set: the caller has decided that machine lost it.
func (s *Store) Grant(ctx context.Context, workspace, machine string, takeOver bool, actor string) (Lease, error) {
	var granted Lease
	err := s.Write(ctx, func(tx *sql.Tx) error {
		now := s.unix()
		old, err := scanLease(tx.QueryRow(`SELECT `+leaseColumns+` FROM leases WHERE workspace = ?`, workspace).Scan)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		case old.Active() && old.Machine != machine && !takeOver:
			return &BusyError{Lease: old}
		}
		written, err := lastEpoch(tx, workspace)
		if err != nil {
			return err
		}
		granted = Lease{Workspace: workspace, Machine: machine, Epoch: max(old.Epoch, written) + 1, State: LeasePreparing,
			GrantedAt: now, RenewedAt: now, CheckpointSeq: old.CheckpointSeq}
		if _, err = tx.Exec(`INSERT INTO leases (`+leaseColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, '')
			ON CONFLICT (workspace) DO UPDATE SET machine = excluded.machine, epoch = excluded.epoch,
			state = excluded.state, granted_at = excluded.granted_at, renewed_at = excluded.renewed_at, reason = '', busy = 0`,
			granted.Workspace, granted.Machine, granted.Epoch, granted.State, now, now, granted.CheckpointSeq); err != nil {
			return err
		}
		detail := map[string]any{"machine": machine, "epoch": granted.Epoch}
		if old.Active() && old.Machine != machine {
			detail["took_over_from"] = old.Machine
		}
		return Audit(tx, now, actor, "lease.grant", workspace, detail)
	})
	return granted, err
}

// SetLeaseState moves the lease (workspace, machine, epoch) to state. It
// fails with ErrStaleEpoch when the lease has moved on, and leaves a lease
// that already ended as it is.
func (s *Store) SetLeaseState(ctx context.Context, workspace, machine string, epoch int64, state, reason string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		current, err := scanLease(tx.QueryRow(`SELECT `+leaseColumns+` FROM leases WHERE workspace = ?`, workspace).Scan)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrStaleEpoch
		}
		if err != nil {
			return err
		}
		if current.Machine != machine || current.Epoch != epoch {
			return ErrStaleEpoch
		}
		if !current.Active() || current.State == state {
			return nil
		}
		_, err = tx.Exec(`UPDATE leases SET state = ?, reason = ?, renewed_at = ? WHERE workspace = ?`,
			state, reason, s.unix(), workspace)
		return err
	})
}

// SetLeaseBusy records whether the session under the lease (workspace,
// machine, epoch) has work to do; a lease that moved on is left as it is.
func (s *Store) SetLeaseBusy(ctx context.Context, workspace, machine string, epoch int64, busy bool) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE leases SET busy = ? WHERE workspace = ? AND machine = ? AND epoch = ?`, busy, workspace, machine, epoch)
		return err
	})
}

// BusyLeases lists the active leases last recorded as busy.
func (s *Store) BusyLeases(ctx context.Context) ([]Lease, error) {
	return s.activeLeases(ctx, `busy = 1`)
}

// Lease returns workspace's lease, active or not.
func (s *Store) Lease(ctx context.Context, workspace string) (Lease, error) {
	l, err := scanLease(s.read.QueryRowContext(ctx, `SELECT `+leaseColumns+` FROM leases WHERE workspace = ?`, workspace).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrNotFound
	}
	return l, err
}

// ActiveLeases lists the active leases, of one machine or ("") all.
func (s *Store) ActiveLeases(ctx context.Context, machine string) ([]Lease, error) {
	return s.activeLeases(ctx, `(? = '' OR machine = ?)`, machine, machine)
}

func (s *Store) activeLeases(ctx context.Context, condition string, args ...any) ([]Lease, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT `+leaseColumns+` FROM leases
		WHERE state IN ('preparing', 'running', 'draining') AND `+condition+` ORDER BY workspace`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Lease
	for rows.Next() {
		l, err := scanLease(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
