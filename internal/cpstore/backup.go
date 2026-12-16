package cpstore

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

// CopyTo writes a consistent copy of the store's database to dir, which
// must not hold one yet.
func (s *Store) CopyTo(ctx context.Context, dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	_, err := s.read.ExecContext(ctx, `VACUUM INTO ?`, filepath.Join(dir, "cp.db"))
	return err
}

// Check opens the store in dir, migrating it, and checks its integrity: what
// a new version runs on a copy before it is trusted with the real store.
func Check(dir string) error {
	s, err := Open(dir)
	if err != nil {
		return err
	}
	defer s.Close()
	var result string
	if err = s.read.QueryRow(`PRAGMA integrity_check`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("integrity check: %s", result)
	}
	return nil
}
