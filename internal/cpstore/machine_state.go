package cpstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Revoke stops a machine from linking again. The caller closes its link.
func (s *Store) Revoke(ctx context.Context, id, actor string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		result, err := tx.Exec(`UPDATE machines SET revoked_at = ?, state = 'offline' WHERE id = ? AND revoked_at IS NULL`, s.unix(), id)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return Audit(tx, s.unix(), actor, "machine.revoke", id, nil)
	})
}

// SetLabels replaces a machine's labels.
func (s *Store) SetLabels(ctx context.Context, id string, labels []string, actor string) error {
	if labels == nil {
		labels = []string{}
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		result, err := tx.Exec(`UPDATE machines SET labels = ? WHERE id = ?`, jsonText(labels), id)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return Audit(tx, s.unix(), actor, "machine.labels", id, map[string]any{"labels": labels})
	})
}

// LinkInfo is what a machine reports when its link comes up.
type LinkInfo struct {
	LinkVersion  int
	JaraVersion  string
	Agents       map[string]string
	Capabilities map[string]any
	OS, Arch     string
}

// LinkUp marks a machine online with what it reported.
func (s *Store) LinkUp(ctx context.Context, id string, info LinkInfo) error {
	if info.Agents == nil {
		info.Agents = map[string]string{}
	}
	if info.Capabilities == nil {
		info.Capabilities = map[string]any{}
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE machines SET state = 'online', last_seen = ?, link_version = ?, jara_version = ?,
			agents = ?, capabilities = ?, os = ?, arch = ? WHERE id = ? AND revoked_at IS NULL`,
			s.unix(), info.LinkVersion, info.JaraVersion, jsonText(info.Agents), jsonText(info.Capabilities),
			info.OS, info.Arch, id)
		if err != nil {
			return err
		}
		return Audit(tx, s.unix(), id, "link.up", id, map[string]any{"jara": info.JaraVersion, "link": info.LinkVersion})
	})
}

// SetMachineAgents records the agent versions a machine's new sessions run,
// after it installed new ones.
func (s *Store) SetMachineAgents(ctx context.Context, id string, agents map[string]string) error {
	if agents == nil {
		agents = map[string]string{}
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE machines SET agents = ? WHERE id = ?`, jsonText(agents), id)
		return err
	})
}

// Seen records the machine's heartbeat at at.
func (s *Store) Seen(ctx context.Context, id string, at time.Time) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE machines SET last_seen = ? WHERE id = ? AND state = 'online'`, at.Unix(), id)
		return err
	})
}

// LinkDown marks a machine offline.
func (s *Store) LinkDown(ctx context.Context, id, reason string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		result, err := tx.Exec(`UPDATE machines SET state = 'offline' WHERE id = ? AND state != 'offline'`, id)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return nil
		}
		return Audit(tx, s.unix(), id, "link.down", id, map[string]any{"reason": reason})
	})
}

// ResetLinks marks every machine offline; the control plane calls it at
// start, since no link survives its restart.
func (s *Store) ResetLinks(ctx context.Context) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE machines SET state = 'offline' WHERE state != 'offline'`)
		return err
	})
}

// ClientKey is a key that logs in to the control plane as its owner, or only
// to run `jara connect` (a phone).
type ClientKey struct {
	Fingerprint string `json:"fingerprint"`
	PublicKey   string `json:"public_key"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	AddedAt     int64  `json:"added_at"`
}

// AddClientKey stores a key, replacing one with the same fingerprint.
func (s *Store) AddClientKey(ctx context.Context, key ClientKey, actor string) error {
	if key.Kind != "owner" && key.Kind != "connect-only" {
		return fmt.Errorf("invalid key kind %q", key.Kind)
	}
	key.AddedAt = s.unix()
	return s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO client_keys (fingerprint, public_key, name, kind, added_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (fingerprint) DO UPDATE SET public_key = excluded.public_key, name = excluded.name, kind = excluded.kind`,
			key.Fingerprint, key.PublicKey, key.Name, key.Kind, key.AddedAt); err != nil {
			return err
		}
		return Audit(tx, s.unix(), actor, "key.add", key.Fingerprint, map[string]any{"kind": key.Kind, "name": key.Name})
	})
}

// RemoveClientKey deletes a key by fingerprint.
func (s *Store) RemoveClientKey(ctx context.Context, fingerprint, actor string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		result, err := tx.Exec(`DELETE FROM client_keys WHERE fingerprint = ?`, fingerprint)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return Audit(tx, s.unix(), actor, "key.remove", fingerprint, nil)
	})
}

// ClientKeys lists the client keys.
func (s *Store) ClientKeys(ctx context.Context) ([]ClientKey, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT fingerprint, public_key, name, kind, added_at FROM client_keys ORDER BY added_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ClientKey
	for rows.Next() {
		var k ClientKey
		if err = rows.Scan(&k.Fingerprint, &k.PublicKey, &k.Name, &k.Kind, &k.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// Meta returns a setting, or "" when it is not set.
func (s *Store) Meta(ctx context.Context, key string) (string, error) {
	var value string
	err := s.read.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

// SetMeta stores a setting.
func (s *Store) SetMeta(ctx context.Context, key, value, actor string) error {
	if key == "schema_version" {
		return fmt.Errorf("schema_version is not a setting")
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`,
			key, value); err != nil {
			return err
		}
		return Audit(tx, s.unix(), actor, "config.set", key, map[string]any{"value": value})
	})
}

// AuditEntry is one row of the audit log.
type AuditEntry struct {
	At     int64  `json:"at"`
	Actor  string `json:"actor"`
	Action string `json:"action"`
	Target string `json:"target"`
	Detail string `json:"detail"`
}

// AuditLog returns the newest entries first.
func (s *Store) AuditLog(ctx context.Context, limit int) ([]AuditEntry, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT at, actor, action, target, detail FROM audit ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		if err = rows.Scan(&e.At, &e.Actor, &e.Action, &e.Target, &e.Detail); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Record writes one audit entry on its own.
func (s *Store) Record(ctx context.Context, actor, action, target string, detail any) error {
	return s.Write(ctx, func(tx *sql.Tx) error { return Audit(tx, s.unix(), actor, action, target, detail) })
}
