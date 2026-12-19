package cpstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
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

// CheckpointWAL moves what the write-ahead log of the store in dir holds
// into the database and empties it, so the database file alone is the
// store: the supervisor does it before it backs up a stopped store. It
// does not migrate, so it works on a store of any version.
func CheckpointWAL(dir string) error {
	path := filepath.Join(dir, "cp.db")
	if _, err := os.Stat(path); err != nil {
		return err
	}
	q := url.Values{}
	q.Set("mode", "rw")
	q.Add("_pragma", "busy_timeout(5000)")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return err
	}
	var busy, logged, moved int
	err = db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logged, &moved)
	if err == nil && busy != 0 {
		err = errors.New("the database is in use")
	}
	return errors.Join(err, db.Close())
}
