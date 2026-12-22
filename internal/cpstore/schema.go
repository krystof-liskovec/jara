package cpstore

import (
	"database/sql"
	"fmt"
	"strconv"
)

// migrations brings a database from version i to i+1. They only ever grow:
// a released migration is never edited.
var migrations = []string{
	// 1: machines, invitations, keys and the audit log.
	`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
	CREATE TABLE audit (
		id INTEGER PRIMARY KEY,
		at INTEGER NOT NULL,
		actor TEXT NOT NULL,
		action TEXT NOT NULL,
		target TEXT NOT NULL DEFAULT '',
		detail TEXT NOT NULL DEFAULT '{}'
	);
	CREATE TABLE machines (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL UNIQUE,
		role TEXT NOT NULL CHECK (role IN ('worker', 'client')),
		labels TEXT NOT NULL DEFAULT '[]',
		key_fingerprint TEXT NOT NULL UNIQUE,
		public_key TEXT NOT NULL,
		joined_at INTEGER NOT NULL,
		revoked_at INTEGER,
		state TEXT NOT NULL DEFAULT 'offline',
		last_seen INTEGER NOT NULL DEFAULT 0,
		link_version INTEGER NOT NULL DEFAULT 0,
		jara_version TEXT NOT NULL DEFAULT '',
		agents TEXT NOT NULL DEFAULT '{}',
		capabilities TEXT NOT NULL DEFAULT '{}',
		os TEXT NOT NULL DEFAULT '',
		arch TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE invites (
		id TEXT PRIMARY KEY,
		public_key TEXT NOT NULL,
		role TEXT NOT NULL CHECK (role IN ('worker', 'client')),
		name TEXT NOT NULL DEFAULT '',
		labels TEXT NOT NULL DEFAULT '[]',
		created_at INTEGER NOT NULL,
		expires_at INTEGER NOT NULL
	);
	CREATE TABLE client_keys (
		fingerprint TEXT PRIMARY KEY,
		public_key TEXT NOT NULL,
		name TEXT NOT NULL,
		kind TEXT NOT NULL CHECK (kind IN ('owner', 'connect-only')),
		added_at INTEGER NOT NULL
	);`,
	// 2: provider credentials, encrypted with secret.key.
	`CREATE TABLE credentials (
		provider TEXT PRIMARY KEY,
		kind TEXT NOT NULL,
		account TEXT NOT NULL DEFAULT '',
		ciphertext BLOB,
		nonce BLOB,
		expires_at INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL
	);`,
	// 3: workspaces, where machines keep them, and leases.
	`CREATE TABLE workspaces (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL UNIQUE,
		kind TEXT NOT NULL CHECK (kind IN ('git', 'copy')),
		origin TEXT NOT NULL DEFAULT '',
		branch TEXT NOT NULL DEFAULT '',
		home_client TEXT NOT NULL DEFAULT '',
		labels TEXT NOT NULL DEFAULT '[]',
		created_at INTEGER NOT NULL,
		deleted_at INTEGER
	);
	CREATE TABLE workspace_paths (
		workspace TEXT NOT NULL REFERENCES workspaces (id),
		machine TEXT NOT NULL REFERENCES machines (id),
		path TEXT NOT NULL,
		cached_seq INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (workspace, machine)
	);
	CREATE TABLE leases (
		workspace TEXT PRIMARY KEY REFERENCES workspaces (id),
		machine TEXT NOT NULL REFERENCES machines (id),
		epoch INTEGER NOT NULL,
		state TEXT NOT NULL CHECK (state IN ('preparing', 'running', 'draining', 'released', 'lost')),
		granted_at INTEGER NOT NULL,
		renewed_at INTEGER NOT NULL,
		checkpoint_seq INTEGER NOT NULL DEFAULT 0,
		reason TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX leases_machine ON leases (machine, state);`,
	// 4: conversations and their event segments (the events are in files).
	`CREATE TABLE conversations (
		id TEXT PRIMARY KEY,
		workspace TEXT NOT NULL REFERENCES workspaces (id),
		title TEXT NOT NULL DEFAULT '',
		provider TEXT NOT NULL DEFAULT '',
		model TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL,
		last_seq INTEGER NOT NULL DEFAULT 0,
		last_epoch INTEGER NOT NULL DEFAULT 0,
		forked_from TEXT NOT NULL DEFAULT '',
		fork_seq INTEGER NOT NULL DEFAULT 0,
		archived INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX conversations_workspace ON conversations (workspace, updated_at);
	CREATE TABLE event_segments (
		conversation TEXT NOT NULL REFERENCES conversations (id),
		number INTEGER NOT NULL,
		first_seq INTEGER NOT NULL,
		last_seq INTEGER NOT NULL,
		path TEXT NOT NULL,
		closed INTEGER NOT NULL DEFAULT 0,
		sha256 TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (conversation, number)
	);`,
	// 5: checkpoints and native session files.
	`CREATE TABLE checkpoints (
		workspace TEXT NOT NULL,
		seq INTEGER NOT NULL,
		epoch INTEGER NOT NULL,
		machine TEXT NOT NULL,
		kind TEXT NOT NULL,
		ref TEXT NOT NULL,
		commit_id TEXT NOT NULL,
		tree TEXT NOT NULL,
		branch TEXT NOT NULL,
		head TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		PRIMARY KEY (workspace, seq)
	);
	CREATE TABLE native_files (
		workspace TEXT NOT NULL,
		conversation TEXT NOT NULL,
		agent TEXT NOT NULL,
		backend_id TEXT NOT NULL,
		rel_path TEXT NOT NULL,
		length INTEGER NOT NULL,
		epoch INTEGER NOT NULL,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (conversation, agent, backend_id)
	);
	CREATE INDEX native_files_workspace ON native_files (workspace);`,
	// 6: a workspace that left its home client returns there.
	`ALTER TABLE workspaces ADD COLUMN away_from TEXT NOT NULL DEFAULT '';`,
	// 7: a workspace's waiting work: queued and scheduled prompts, /crunch.
	`CREATE TABLE work (
		workspace TEXT PRIMARY KEY REFERENCES workspaces (id),
		schedules TEXT NOT NULL DEFAULT '',
		crunch TEXT NOT NULL DEFAULT '',
		epoch INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);`,
	// 8: releases, and where each machine's update to one stands.
	`CREATE TABLE releases (
		version TEXT PRIMARY KEY,
		published_at INTEGER NOT NULL,
		manifest TEXT NOT NULL
	);
	CREATE TABLE machine_updates (
		machine TEXT PRIMARY KEY REFERENCES machines (id),
		version TEXT NOT NULL,
		state TEXT NOT NULL CHECK (state IN ('draining', 'installing', 'done', 'failed')),
		reason TEXT NOT NULL DEFAULT '',
		updated_at INTEGER NOT NULL
	);`,
	// 9: MCP servers defined on the CP: global (scope '') or a workspace's.
	// A server's settings may hold secrets, so they are encrypted.
	`CREATE TABLE mcp_servers (
		scope TEXT NOT NULL,
		name TEXT NOT NULL,
		ciphertext BLOB NOT NULL,
		nonce BLOB NOT NULL,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (scope, name)
	);`,
	// 10: audit rows older than a year are deleted by time.
	`CREATE INDEX audit_at ON audit (at);`,
	// 11: interrupted work that waits for a worker, kept over a restart.
	`CREATE TABLE continuations (
		workspace TEXT PRIMARY KEY REFERENCES workspaces (id),
		note TEXT NOT NULL,
		epoch INTEGER NOT NULL,
		since INTEGER NOT NULL
	);`,
	// 12: whether a lease's session was last busy, for a restart; and the
	// machine that has more of a native file to upload, '' once it is whole.
	`ALTER TABLE leases ADD COLUMN busy INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE native_files ADD COLUMN uploading TEXT NOT NULL DEFAULT '';`,
}

// SchemaVersion is the schema this build writes.
func SchemaVersion() int { return len(migrations) }

func migrate(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	version := 0
	var exists int
	if err = tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'meta'`).Scan(&exists); err != nil {
		return err
	}
	if exists == 1 {
		var text string
		if err = tx.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&text); err != nil {
			return fmt.Errorf("read the schema version: %w", err)
		}
		if version, err = strconv.Atoi(text); err != nil {
			return fmt.Errorf("invalid schema version %q", text)
		}
	}
	if version > len(migrations) {
		return fmt.Errorf("the store has schema version %d, newer than this Jara (%d); upgrade Jara", version, len(migrations))
	}
	if version == len(migrations) {
		return nil
	}
	for _, statement := range migrations[version:] {
		if _, err = tx.Exec(statement); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`INSERT INTO meta (key, value) VALUES ('schema_version', ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, strconv.Itoa(len(migrations))); err != nil {
		return err
	}
	return tx.Commit()
}
