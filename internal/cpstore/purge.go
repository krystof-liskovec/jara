package cpstore

import (
	"context"
	"database/sql"
	"errors"
	"os"
)

// ErrWorkspaceDeleted refuses data for a deleted workspace.
var ErrWorkspaceDeleted = errors.New("the workspace was deleted")

// notDeleted fails with ErrWorkspaceDeleted when workspace was deleted.
func notDeleted(tx *sql.Tx, workspace string) error {
	var deleted int
	err := tx.QueryRow(`SELECT count(*) FROM workspaces WHERE id = ? AND deleted_at IS NOT NULL`, workspace).Scan(&deleted)
	if err == nil && deleted > 0 {
		err = ErrWorkspaceDeleted
	}
	return err
}

// PurgeWorkspace removes what a deleted workspace kept: its conversations
// with their events and native session files, its checkpoint records, its
// waiting work and its MCP servers. Its row stays, hidden, for the audit
// log. It says how many conversations went; it does nothing for a
// workspace that was not deleted.
func (s *Store) PurgeWorkspace(ctx context.Context, workspace string) (int, error) {
	var conversations []string
	err := s.Write(ctx, func(tx *sql.Tx) error {
		conversations = nil
		var deleted int
		if err := tx.QueryRow(`SELECT count(*) FROM workspaces WHERE id = ? AND deleted_at IS NOT NULL`, workspace).Scan(&deleted); err != nil || deleted == 0 {
			return err
		}
		rows, err := tx.Query(`SELECT id FROM conversations WHERE workspace = ?
			UNION SELECT conversation FROM native_files WHERE workspace = ?`, workspace, workspace)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			conversations = append(conversations, id)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return err
		}
		for _, q := range []string{
			`DELETE FROM event_segments WHERE conversation IN (SELECT id FROM conversations WHERE workspace = ?)`,
			`DELETE FROM native_files WHERE workspace = ?`,
			`DELETE FROM conversations WHERE workspace = ?`,
			`DELETE FROM checkpoints WHERE workspace = ?`,
			`DELETE FROM work WHERE workspace = ?`,
			`DELETE FROM continuations WHERE workspace = ?`,
			`DELETE FROM mcp_servers WHERE scope = ?`,
		} {
			if _, err = tx.Exec(q, workspace); err != nil {
				return err
			}
		}
		if len(conversations) == 0 {
			return nil
		}
		return Audit(tx, s.unix(), "control-plane", "workspace.purge", workspace, map[string]int{"conversations": len(conversations)})
	})
	if err != nil {
		return 0, err
	}
	var errs []error
	for _, id := range conversations {
		if !ConversationIDOK(id) {
			continue
		}
		errs = append(errs, os.RemoveAll(s.eventDir(id)), os.RemoveAll(s.nativeDir(id)))
	}
	return len(conversations), errors.Join(errs...)
}
