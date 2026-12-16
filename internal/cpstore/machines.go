package cpstore

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
)

// Roles a machine can have.
const (
	RoleWorker = "worker"
	RoleClient = "client"
)

// NameRE is what machine names may look like.
var NameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ErrNotFound is returned when a record does not exist.
var ErrNotFound = errors.New("not found")

// Machine is a worker or a client known to the control plane.
type Machine struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Role           string            `json:"role"`
	Labels         []string          `json:"labels"`
	KeyFingerprint string            `json:"key_fingerprint"`
	PublicKey      string            `json:"public_key"`
	JoinedAt       int64             `json:"joined_at"`
	RevokedAt      int64             `json:"revoked_at,omitempty"`
	State          string            `json:"state"`
	LastSeen       int64             `json:"last_seen"`
	LinkVersion    int               `json:"link_version"`
	JaraVersion    string            `json:"jara_version"`
	Agents         map[string]string `json:"agents"`
	OS             string            `json:"os"`
	Arch           string            `json:"arch"`
	Capabilities   map[string]any    `json:"capabilities,omitempty"`
}

// ImageOutdated says whether the machine runs in a worker image older than
// its Jara expects: its hello reports both.
func (m Machine) ImageOutdated() bool {
	have, _ := m.Capabilities["worker_image"].(string)
	want, _ := m.Capabilities["worker_image_wanted"].(string)
	return have != "" && want != "" && have != want
}

// Invite is a live invitation: its key may run `jara _join` until it expires.
type Invite struct {
	ID        string   `json:"id"`
	PublicKey string   `json:"public_key"`
	Role      string   `json:"role"`
	Name      string   `json:"name"`
	Labels    []string `json:"labels"`
	CreatedAt int64    `json:"created_at"`
	ExpiresAt int64    `json:"expires_at"`
}

// ValidRole reports whether role is a machine role.
func ValidRole(role string) bool { return role == RoleWorker || role == RoleClient }

func newID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

func jsonText(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}

// Audit records an action in the audit log, inside tx.
func Audit(tx *sql.Tx, at int64, actor, action, target string, detail any) error {
	if detail == nil {
		detail = map[string]any{}
	}
	_, err := tx.Exec(`INSERT INTO audit (at, actor, action, target, detail) VALUES (?, ?, ?, ?, ?)`,
		at, actor, action, target, jsonText(detail))
	return err
}

// CreateInvite stores an invitation.
func (s *Store) CreateInvite(ctx context.Context, invite Invite, actor string) error {
	if !ValidRole(invite.Role) {
		return fmt.Errorf("invalid role %q", invite.Role)
	}
	if invite.Labels == nil {
		invite.Labels = []string{}
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO invites (id, public_key, role, name, labels, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, invite.ID, invite.PublicKey, invite.Role, invite.Name,
			jsonText(invite.Labels), invite.CreatedAt, invite.ExpiresAt); err != nil {
			return err
		}
		return Audit(tx, s.unix(), actor, "invite.create", invite.ID, map[string]any{"role": invite.Role, "name": invite.Name})
	})
}

// Invites lists the invitations that have not expired.
func (s *Store) Invites(ctx context.Context) ([]Invite, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT id, public_key, role, name, labels, created_at, expires_at
		FROM invites WHERE expires_at > ? ORDER BY created_at`, s.unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Invite
	for rows.Next() {
		var i Invite
		var labels string
		if err = rows.Scan(&i.ID, &i.PublicKey, &i.Role, &i.Name, &labels, &i.CreatedAt, &i.ExpiresAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(labels), &i.Labels)
		out = append(out, i)
	}
	return out, rows.Err()
}

// CancelInvite deletes an invitation.
func (s *Store) CancelInvite(ctx context.Context, id, actor string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		result, err := tx.Exec(`DELETE FROM invites WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return Audit(tx, s.unix(), actor, "invite.cancel", id, nil)
	})
}

// JoinRequest is what a joining machine says about itself.
type JoinRequest struct {
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
}

// Join redeems an invitation: it deletes the invitation first, so a code
// works once, then records the machine. A name in use gets a number.
func (s *Store) Join(ctx context.Context, inviteID string, request JoinRequest, fingerprint string) (Machine, error) {
	var m Machine
	err := s.Write(ctx, func(tx *sql.Tx) error {
		var invite Invite
		var labels string
		err := tx.QueryRow(`DELETE FROM invites WHERE id = ? RETURNING role, name, labels, expires_at`, inviteID).
			Scan(&invite.Role, &invite.Name, &labels, &invite.ExpiresAt)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("the invitation was used or cancelled")
		}
		if err != nil {
			return err
		}
		if invite.ExpiresAt <= s.unix() {
			return fmt.Errorf("the invitation expired")
		}
		_ = json.Unmarshal([]byte(labels), &invite.Labels)
		name := invite.Name
		if name == "" {
			name = request.Name
		}
		if !NameRE.MatchString(name) {
			name = "machine"
		}
		if name, err = freeName(tx, name); err != nil {
			return err
		}
		m = Machine{ID: newID("m-"), Name: name, Role: invite.Role, Labels: invite.Labels, KeyFingerprint: fingerprint,
			PublicKey: request.PublicKey, JoinedAt: s.unix(), State: "offline", OS: request.OS, Arch: request.Arch}
		if m.Labels == nil {
			m.Labels = []string{}
		}
		if _, err = tx.Exec(`INSERT INTO machines (id, name, role, labels, key_fingerprint, public_key, joined_at, os, arch)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, m.ID, m.Name, m.Role, jsonText(m.Labels), m.KeyFingerprint,
			m.PublicKey, m.JoinedAt, m.OS, m.Arch); err != nil {
			return fmt.Errorf("record the machine: %w", err)
		}
		return Audit(tx, s.unix(), m.ID, "machine.join", m.ID, map[string]any{"invite": inviteID, "name": m.Name, "role": m.Role})
	})
	return m, err
}

// freeName returns name, or name-2, name-3… when it is taken.
func freeName(tx *sql.Tx, name string) (string, error) {
	for n := 1; n < 1000; n++ {
		candidate := name
		if n > 1 {
			suffix := "-" + strconv.Itoa(n)
			candidate = name[:min(len(name), 63-len(suffix))] + suffix
		}
		var taken int
		if err := tx.QueryRow(`SELECT count(*) FROM machines WHERE name = ?`, candidate).Scan(&taken); err != nil {
			return "", err
		}
		if taken == 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no free name for %q", name)
}

const machineColumns = `id, name, role, labels, key_fingerprint, public_key, joined_at, coalesce(revoked_at, 0),
	state, last_seen, link_version, jara_version, agents, os, arch, capabilities`

func scanMachine(scan func(...any) error) (Machine, error) {
	var m Machine
	var labels, agents, capabilities string
	err := scan(&m.ID, &m.Name, &m.Role, &labels, &m.KeyFingerprint, &m.PublicKey, &m.JoinedAt, &m.RevokedAt,
		&m.State, &m.LastSeen, &m.LinkVersion, &m.JaraVersion, &agents, &m.OS, &m.Arch, &capabilities)
	if err != nil {
		return m, err
	}
	_ = json.Unmarshal([]byte(labels), &m.Labels)
	_ = json.Unmarshal([]byte(agents), &m.Agents)
	_ = json.Unmarshal([]byte(capabilities), &m.Capabilities)
	return m, nil
}

// Machines lists every machine, revoked ones included, by name.
func (s *Store) Machines(ctx context.Context) ([]Machine, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT `+machineColumns+` FROM machines ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Machine
	for rows.Next() {
		m, err := scanMachine(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Machine returns one machine by ID or name.
func (s *Store) Machine(ctx context.Context, idOrName string) (Machine, error) {
	m, err := scanMachine(s.read.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines
		WHERE id = ? OR name = ?`, idOrName, idOrName).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}
