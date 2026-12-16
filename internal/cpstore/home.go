package cpstore

import (
	"context"
	"database/sql"
)

// SetHome makes client the workspace's home, or clears it ("").
func (s *Store) SetHome(ctx context.Context, workspace, client, actor string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE workspaces SET home_client = ?, away_from = '' WHERE id = ? AND deleted_at IS NULL`, client, workspace)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return Audit(tx, s.unix(), actor, "workspace.home", workspace, map[string]string{"home": client})
	})
}

// SetAway records that the workspace left its home client, which then
// gets it back; "" says it is home again.
func (s *Store) SetAway(ctx context.Context, workspace, client string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE workspaces SET away_from = ? WHERE id = ? AND home_client = ? OR id = ? AND ? = ''`,
			client, workspace, client, workspace, client)
		return err
	})
}

// Away lists the workspaces away from their home client.
func (s *Store) Away(ctx context.Context) ([]Workspace, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces
		WHERE deleted_at IS NULL AND away_from != '' AND away_from = home_client ORDER BY name`)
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
