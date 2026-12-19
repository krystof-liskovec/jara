package cpstore

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

func TestMaintainRemovesOldAuditRowsAndExpiredInvites(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Now()
	old, recent := now.Add(-AuditRetention-time.Hour).Unix(), now.Add(-AuditRetention+time.Hour).Unix()
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if err := Audit(tx, old, "owner", "old", "", nil); err != nil {
			return err
		}
		return Audit(tx, recent, "owner", "recent", "", nil)
	}); err != nil {
		t.Fatal(err)
	}
	for id, expires := range map[string]time.Time{"gone": now.Add(-2 * inviteGrace), "grace": now.Add(-time.Hour), "live": now.Add(time.Hour)} {
		if err := s.CreateInvite(ctx, Invite{ID: id, PublicKey: "k " + id, Role: RoleClient, CreatedAt: now.Unix(), ExpiresAt: expires.Unix()}, "owner"); err != nil {
			t.Fatal(err)
		}
	}
	audit, invites, err := s.Maintain(ctx)
	if err != nil || audit != 1 || invites != 1 {
		t.Fatalf("removed %d audit rows and %d invites: %v", audit, invites, err)
	}
	var actions []string
	rows, _ := s.read.Query(`SELECT action FROM audit WHERE action IN ('old', 'recent')`)
	for rows.Next() {
		var a string
		_ = rows.Scan(&a)
		actions = append(actions, a)
	}
	rows.Close()
	if len(actions) != 1 || actions[0] != "recent" {
		t.Fatalf("audit rows left: %v", actions)
	}
	var left int
	_ = s.read.QueryRow(`SELECT count(*) FROM invites`).Scan(&left)
	if left != 2 {
		t.Fatalf("%d invitations left", left)
	}
	var plan string
	_ = s.read.QueryRow(`EXPLAIN QUERY PLAN DELETE FROM audit WHERE at < 1`).Scan(new(int), new(int), new(int), &plan)
	if plan == "" || plan == "SCAN audit" {
		t.Fatalf("deleting by time scans the audit log: %q", plan)
	}
}
