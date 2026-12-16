package cpstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestOpenMigratesAndReopens(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetMeta(context.Background(), "address", "cp.lan:22", "owner"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, _ := s.Meta(context.Background(), "address"); v != "cp.lan:22" {
		t.Fatalf("setting lost: %q", v)
	}
	if v, _ := s.Meta(context.Background(), "schema_version"); v != fmt.Sprint(SchemaVersion()) {
		t.Fatalf("schema version %q", v)
	}
}

func TestOpenRefusesNewerSchema(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE meta SET value = '999' WHERE key = 'schema_version'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err = Open(dir); err == nil {
		t.Fatal("opened a newer store")
	}
}

func TestConcurrentWritesFailIndependently(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make([]error, 200)
	for i := range errs {
		wg.Go(func() {
			errs[i] = s.Write(ctx, func(tx *sql.Tx) error {
				if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES (?, 'x')`, fmt.Sprint("k", i)); err != nil {
					return err
				}
				if i%10 == 0 {
					return errors.New("refused")
				}
				return nil
			})
		})
	}
	wg.Wait()
	for i, err := range errs {
		v, _ := s.Meta(ctx, fmt.Sprint("k", i))
		if i%10 == 0 && (err == nil || v != "") {
			t.Fatalf("write %d: failure not rolled back (%v, %q)", i, err, v)
		}
		if i%10 != 0 && (err != nil || v != "x") {
			t.Fatalf("write %d: lost (%v, %q)", i, err, v)
		}
	}
}

func TestWriteAfterCloseFails(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if err = s.SetMeta(context.Background(), "a", "b", "owner"); !errors.Is(err, ErrClosed) {
		t.Fatalf("got %v", err)
	}
}

func TestInviteWorksOnceAndNamesAreNumbered(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Now().Unix()
	for _, id := range []string{"i1", "i2"} {
		if err := s.CreateInvite(ctx, Invite{ID: id, PublicKey: "ssh-ed25519 AAAA", Role: RoleWorker, Name: "build",
			Labels: []string{"gpu"}, CreatedAt: now, ExpiresAt: now + 60}, "owner"); err != nil {
			t.Fatal(err)
		}
	}
	first, err := s.Join(ctx, "i1", JoinRequest{Name: "ignored", PublicKey: "ssh-ed25519 AAA1"}, "SHA256:a")
	if err != nil || first.Name != "build" || first.Role != RoleWorker || len(first.Labels) != 1 {
		t.Fatalf("first join: %+v %v", first, err)
	}
	if _, err = s.Join(ctx, "i1", JoinRequest{PublicKey: "ssh-ed25519 AAA2"}, "SHA256:b"); err == nil {
		t.Fatal("an invitation worked twice")
	}
	second, err := s.Join(ctx, "i2", JoinRequest{PublicKey: "ssh-ed25519 AAA2"}, "SHA256:b")
	if err != nil || second.Name != "build-2" {
		t.Fatalf("second join: %+v %v", second, err)
	}
	if invites, _ := s.Invites(ctx); len(invites) != 0 {
		t.Fatalf("invites left: %+v", invites)
	}
}

func TestExpiredInviteIsRefused(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Now().Unix()
	if err := s.CreateInvite(ctx, Invite{ID: "old", PublicKey: "ssh-ed25519 AAAA", Role: RoleClient,
		CreatedAt: now - 120, ExpiresAt: now - 60}, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Join(ctx, "old", JoinRequest{Name: "laptop", PublicKey: "ssh-ed25519 AAA1"}, "SHA256:a"); err == nil {
		t.Fatal("joined with an expired invitation")
	}
}

func TestLinkStateAndRevoke(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Now().Unix()
	_ = s.CreateInvite(ctx, Invite{ID: "i", PublicKey: "k", Role: RoleClient, CreatedAt: now, ExpiresAt: now + 60}, "owner")
	m, err := s.Join(ctx, "i", JoinRequest{Name: "laptop", PublicKey: "ssh-ed25519 AAA1", OS: "linux", Arch: "amd64"}, "SHA256:a")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.LinkUp(ctx, m.ID, LinkInfo{LinkVersion: 1, JaraVersion: "2.0.0", Agents: map[string]string{"codex": "1"}}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Machine(ctx, "laptop")
	if got.State != "online" || got.JaraVersion != "2.0.0" || got.Agents["codex"] != "1" {
		t.Fatalf("after link up: %+v", got)
	}
	if err = s.Revoke(ctx, m.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if err = s.LinkUp(ctx, m.ID, LinkInfo{LinkVersion: 1}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Machine(ctx, m.ID)
	if got.RevokedAt == 0 || got.State != "offline" {
		t.Fatalf("a revoked machine came online: %+v", got)
	}
	if err = s.Revoke(ctx, m.ID, "owner"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second revoke: %v", err)
	}
	if log, _ := s.AuditLog(ctx, 10); len(log) < 4 {
		t.Fatalf("audit log too short: %+v", log)
	}
}

func TestCredentialsAreEncryptedAtRest(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if err := s.SetCredential(ctx, Credential{Provider: "claude", Kind: "setup-token", Secret: []byte("sk-secret-value")}, "owner"); err != nil {
		t.Fatal(err)
	}
	c, err := s.Credential(ctx, "claude")
	if err != nil || string(c.Secret) != "sk-secret-value" || c.Kind != "setup-token" {
		t.Fatalf("credential: %+v %v", c, err)
	}
	var sealed []byte
	if err = s.Read().QueryRow(`SELECT ciphertext FROM credentials WHERE provider = 'claude'`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sealed), "sk-secret") {
		t.Fatal("the secret is stored in the clear")
	}
	if list, _ := s.Credentials(ctx); len(list) != 1 || list[0].Secret != nil {
		t.Fatalf("list: %+v", list)
	}
	if _, err = s.Credential(ctx, "codex"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing credential: %v", err)
	}
}
