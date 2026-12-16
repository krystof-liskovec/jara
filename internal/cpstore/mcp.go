package cpstore

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"

	"krystof.liskovec/jara/internal/wire"
)

// MCPEntry names a server the CP defines, without its settings.
type MCPEntry struct {
	Scope     string `json:"scope,omitempty"` // a workspace's ID, or "" for every session
	Name      string `json:"name"`
	Kind      string `json:"kind"` // command or url
	UpdatedAt int64  `json:"updated_at"`
}

// SetMCPServer adds or replaces a server, in scope "" or a workspace's.
func (s *Store) SetMCPServer(ctx context.Context, scope, name string, server wire.MCPServer, actor string) error {
	if err := wire.ValidateMCPServer(name, server); err != nil {
		return err
	}
	plain, err := json.Marshal(server)
	if err != nil {
		return err
	}
	aead, err := s.aead()
	if err != nil {
		return err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return err
	}
	sealed := aead.Seal(nil, nonce, plain, []byte("mcp:"+scope+":"+name))
	return s.Write(ctx, func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM mcp_servers WHERE scope = ? AND name != ?`, scope, name).Scan(&count); err != nil {
			return err
		}
		if count >= wire.MCPServerLimit {
			return fmt.Errorf("at most %d MCP servers are allowed", wire.MCPServerLimit)
		}
		if _, err := tx.Exec(`INSERT INTO mcp_servers (scope, name, ciphertext, nonce, updated_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (scope, name) DO UPDATE SET ciphertext = excluded.ciphertext, nonce = excluded.nonce,
			updated_at = excluded.updated_at`, scope, name, sealed, nonce, s.unix()); err != nil {
			return err
		}
		return Audit(tx, s.unix(), actor, "mcp.set", name, map[string]any{"scope": scope})
	})
}

// RemoveMCPServer removes a server; ErrNotFound when there is none.
func (s *Store) RemoveMCPServer(ctx context.Context, scope, name, actor string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		result, err := tx.Exec(`DELETE FROM mcp_servers WHERE scope = ? AND name = ?`, scope, name)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return Audit(tx, s.unix(), actor, "mcp.remove", name, map[string]any{"scope": scope})
	})
}

// MCPServers lists every server the CP defines, without settings.
func (s *Store) MCPServers(ctx context.Context) ([]MCPEntry, error) {
	servers, err := s.mcpServers(ctx, `SELECT scope, name, ciphertext, nonce, updated_at FROM mcp_servers ORDER BY scope, name`)
	if err != nil {
		return nil, err
	}
	out := make([]MCPEntry, 0, len(servers))
	for _, sv := range servers {
		kind := "command"
		if sv.server.URL != "" {
			kind = "url"
		}
		out = append(out, MCPEntry{Scope: sv.scope, Name: sv.name, Kind: kind, UpdatedAt: sv.updatedAt})
	}
	return out, nil
}

// SessionMCPServers returns the servers a workspace's session gets: the
// global ones, then the workspace's own, which win on a name.
func (s *Store) SessionMCPServers(ctx context.Context, workspace string) (map[string]wire.MCPServer, error) {
	servers, err := s.mcpServers(ctx, `SELECT scope, name, ciphertext, nonce, updated_at FROM mcp_servers
		WHERE scope = '' OR scope = ? ORDER BY scope != '', name`, workspace)
	if err != nil || len(servers) == 0 {
		return nil, err
	}
	out := map[string]wire.MCPServer{}
	for _, sv := range servers {
		out[sv.name] = sv.server
	}
	return out, nil
}

type storedMCP struct {
	scope, name string
	updatedAt   int64
	server      wire.MCPServer
}

func (s *Store) mcpServers(ctx context.Context, query string, args ...any) ([]storedMCP, error) {
	rows, err := s.read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	aead, err := s.aead()
	if err != nil {
		return nil, err
	}
	var out []storedMCP
	for rows.Next() {
		var sv storedMCP
		var sealed, nonce []byte
		if err = rows.Scan(&sv.scope, &sv.name, &sealed, &nonce, &sv.updatedAt); err != nil {
			return nil, err
		}
		plain, err := aead.Open(nil, nonce, sealed, []byte("mcp:"+sv.scope+":"+sv.name))
		if err != nil {
			return nil, fmt.Errorf("decrypt MCP server %s: %w", sv.name, err)
		}
		if err = json.Unmarshal(plain, &sv.server); err != nil {
			return nil, err
		}
		out = append(out, sv)
	}
	return out, rows.Err()
}
