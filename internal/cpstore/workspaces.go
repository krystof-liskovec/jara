package cpstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

// Workspace kinds.
const (
	KindGit  = "git"
	KindCopy = "copy"
)

// Workspace is a project the control plane keeps.
type Workspace struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Origin     string   `json:"origin,omitempty"`
	Branch     string   `json:"branch,omitempty"`
	HomeClient string   `json:"home_client,omitempty"`
	Labels     []string `json:"labels,omitempty"` // placement requirements
	CreatedAt  int64    `json:"created_at"`
}

// WorkspaceIDRE matches the IDs workspaces get, which a client also gives
// one it adds while offline.
var WorkspaceIDRE = regexp.MustCompile(`^w[0-9a-f]{12}$`)

// NewWorkspaceID makes a workspace ID.
func NewWorkspaceID() string { return newID("w") }

// ErrExists is returned when a name is already taken.
var ErrExists = errors.New("already exists")

const workspaceColumns = `id, name, kind, origin, branch, home_client, labels, created_at`

func scanWorkspace(scan func(...any) error) (Workspace, error) {
	var w Workspace
	var labels string
	err := scan(&w.ID, &w.Name, &w.Kind, &w.Origin, &w.Branch, &w.HomeClient, &labels, &w.CreatedAt)
	if err == nil {
		_ = json.Unmarshal([]byte(labels), &w.Labels)
	}
	return w, err
}

// CreateWorkspace adds a workspace; w.ID and w.CreatedAt are filled in.
func (s *Store) CreateWorkspace(ctx context.Context, w Workspace, actor string) (Workspace, error) {
	if !NameRE.MatchString(w.Name) {
		return w, fmt.Errorf("invalid workspace name %q: use lowercase letters, digits and dashes", w.Name)
	}
	if w.Kind != KindGit && w.Kind != KindCopy {
		return w, fmt.Errorf("invalid workspace kind %q", w.Kind)
	}
	if w.Labels == nil {
		w.Labels = []string{}
	}
	switch {
	case w.ID == "":
		w.ID = newID("w")
	case !WorkspaceIDRE.MatchString(w.ID):
		return w, fmt.Errorf("invalid workspace ID %q", w.ID)
	}
	w.CreatedAt = s.unix()
	err := s.Write(ctx, func(tx *sql.Tx) error {
		var taken int
		if err := tx.QueryRow(`SELECT count(*) FROM workspaces WHERE name = ? AND deleted_at IS NULL`, w.Name).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			return fmt.Errorf("workspace %s: %w", w.Name, ErrExists)
		}
		if _, err := tx.Exec(`INSERT INTO workspaces (`+workspaceColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			w.ID, w.Name, w.Kind, w.Origin, w.Branch, w.HomeClient, jsonText(w.Labels), w.CreatedAt); err != nil {
			return err
		}
		return Audit(tx, w.CreatedAt, actor, "workspace.create", w.ID, map[string]string{"name": w.Name, "origin": w.Origin})
	})
	return w, err
}

// Workspaces lists the workspaces that are not deleted, by name.
func (s *Store) Workspaces(ctx context.Context) ([]Workspace, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces
		WHERE deleted_at IS NULL ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Workspace
	for rows.Next() {
		w, err := scanWorkspace(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// Workspace returns a workspace that is not deleted, by ID or name.
func (s *Store) Workspace(ctx context.Context, idOrName string) (Workspace, error) {
	w, err := scanWorkspace(s.read.QueryRowContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces
		WHERE (id = ? OR name = ?) AND deleted_at IS NULL`, idOrName, idOrName).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrNotFound
	}
	return w, err
}

// SetWorkspacePath records where machine keeps workspace.
func (s *Store) SetWorkspacePath(ctx context.Context, workspace, machine, path string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO workspace_paths (workspace, machine, path) VALUES (?, ?, ?)
			ON CONFLICT (workspace, machine) DO UPDATE SET path = excluded.path`, workspace, machine, path)
		return err
	})
}

// WorkspacePaths maps machine IDs to where they keep workspace.
func (s *Store) WorkspacePaths(ctx context.Context, workspace string) (map[string]string, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT machine, path FROM workspace_paths WHERE workspace = ?`, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var machine, path string
		if err = rows.Scan(&machine, &path); err != nil {
			return nil, err
		}
		out[machine] = path
	}
	return out, rows.Err()
}

// ErrWorkspaceRunning refuses to delete a workspace whose session runs.
var ErrWorkspaceRunning = errors.New("the workspace runs; stop it first")

// DeleteWorkspace hides a workspace that does not run and frees its name;
// its conversations stay until retention removes them, its checkpoints go
// with its mirror (the control plane's removeMirror).
func (s *Store) DeleteWorkspace(ctx context.Context, idOrName, actor string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		var id, name string
		err := tx.QueryRow(`SELECT id, name FROM workspaces WHERE (id = ? OR name = ?) AND deleted_at IS NULL`,
			idOrName, idOrName).Scan(&id, &name)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var running int
		if err = tx.QueryRow(`SELECT count(*) FROM leases WHERE workspace = ? AND state IN ('preparing', 'running', 'draining')`,
			id).Scan(&running); err != nil {
			return err
		}
		if running > 0 {
			return ErrWorkspaceRunning
		}
		now := s.unix()
		if _, err = tx.Exec(`UPDATE workspaces SET deleted_at = ?, name = name || '~' || id WHERE id = ?`, now, id); err != nil {
			return err
		}
		return Audit(tx, now, actor, "workspace.delete", id, map[string]string{"name": name})
	})
}
