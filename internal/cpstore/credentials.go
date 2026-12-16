package cpstore

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Credential is a provider login the control plane holds. Secret is empty
// when the login lives elsewhere (Codex's token keeper keeps its own files).
type Credential struct {
	Provider  string `json:"provider"`
	Kind      string `json:"kind"`
	Account   string `json:"account,omitempty"`
	ExpiresAt int64  `json:"expires_at,omitempty"`
	UpdatedAt int64  `json:"updated_at"`
	Secret    []byte `json:"-"`
}

const secretKeyFile = "secret.key"

// secretKey returns the key that encrypts secrets at rest, creating it.
func secretKey(dir string) ([]byte, error) {
	path := filepath.Join(dir, secretKeyFile)
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, err
		}
		_, err = file.Write(key)
		if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
			return nil, err
		}
		return key, nil
	}
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("%s is damaged", path)
	}
	return key, nil
}

func (s *Store) aead() (cipher.AEAD, error) {
	key, err := secretKey(s.dir)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// SetCredential stores a provider's credential, encrypting its secret.
func (s *Store) SetCredential(ctx context.Context, c Credential, actor string) error {
	var nonce, sealed []byte
	if len(c.Secret) > 0 {
		aead, err := s.aead()
		if err != nil {
			return err
		}
		nonce = make([]byte, aead.NonceSize())
		if _, err = rand.Read(nonce); err != nil {
			return err
		}
		sealed = aead.Seal(nil, nonce, c.Secret, []byte(c.Provider))
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO credentials (provider, kind, account, ciphertext, nonce, expires_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (provider) DO UPDATE SET kind = excluded.kind,
			account = excluded.account, ciphertext = excluded.ciphertext, nonce = excluded.nonce,
			expires_at = excluded.expires_at, updated_at = excluded.updated_at`,
			c.Provider, c.Kind, c.Account, sealed, nonce, c.ExpiresAt, s.unix()); err != nil {
			return err
		}
		return Audit(tx, s.unix(), actor, "credential.set", c.Provider, map[string]any{"kind": c.Kind, "account": c.Account})
	})
}

// Credential returns a provider's credential with its secret decrypted.
func (s *Store) Credential(ctx context.Context, provider string) (Credential, error) {
	c := Credential{Provider: provider}
	var sealed, nonce []byte
	err := s.read.QueryRowContext(ctx, `SELECT kind, account, ciphertext, nonce, expires_at, updated_at FROM credentials
		WHERE provider = ?`, provider).Scan(&c.Kind, &c.Account, &sealed, &nonce, &c.ExpiresAt, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	if err != nil || len(sealed) == 0 {
		return c, err
	}
	aead, err := s.aead()
	if err != nil {
		return c, err
	}
	if c.Secret, err = aead.Open(nil, nonce, sealed, []byte(provider)); err != nil {
		return c, fmt.Errorf("decrypt the %s credential: %w", provider, err)
	}
	return c, nil
}

// Credentials lists the credentials, without secrets.
func (s *Store) Credentials(ctx context.Context) ([]Credential, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT provider, kind, account, expires_at, updated_at FROM credentials ORDER BY provider`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Credential
	for rows.Next() {
		var c Credential
		if err = rows.Scan(&c.Provider, &c.Kind, &c.Account, &c.ExpiresAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Lent is a provider login a machine was lent, and when it last was.
type Lent struct {
	Provider string `json:"provider"`
	At       int64  `json:"at"`
}

// LentTo lists the logins machine was lent, from the audit log.
func (s *Store) LentTo(ctx context.Context, machine string) ([]Lent, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT json_extract(detail, '$.provider'), MAX(at) FROM audit
		WHERE actor = ? AND action = 'credential.lease' GROUP BY 1 ORDER BY 1`, machine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Lent
	for rows.Next() {
		var l Lent
		if err = rows.Scan(&l.Provider, &l.At); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// RemoveCredential forgets a credential; ErrNotFound when there is none.
func (s *Store) RemoveCredential(ctx context.Context, provider, actor string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		result, err := tx.Exec(`DELETE FROM credentials WHERE provider = ?`, provider)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return Audit(tx, s.unix(), actor, "credential.remove", provider, nil)
	})
}
