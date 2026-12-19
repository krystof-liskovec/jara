// Package cpstore is the control plane's store: SQLite for metadata and
// indexes, plain files for append-heavy and bulky data. One process (`jara cp
// serve`) opens it, and every write goes through a single writer goroutine
// that commits the writes waiting together. See docs/v2/store.md.
package cpstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// Store is an open control plane store.
type Store struct {
	dir   string
	write *sql.DB // one connection, used only by the writer goroutine
	read  *sql.DB
	ops   chan writeOp
	done  chan struct{}
	// mu guards closing ops: writes send under the read lock, Close
	// closes under the write lock, so no write sends on a closed channel.
	mu     sync.RWMutex
	closed bool
	now    func() time.Time
}

type writeOp struct {
	fn     func(*sql.Tx) error
	result chan error
}

// ErrClosed is returned by writes after Close.
var ErrClosed = errors.New("the store is closed")

// Open opens or creates the store in dir and migrates it to the current
// schema.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "cp.db")
	dsn := func(readOnly bool) string {
		q := url.Values{}
		// journal_size_limit: a checkpoint truncates the WAL back to 64 MiB
		// after a burst of writes grew it, instead of keeping its peak size.
		for _, p := range []string{"journal_mode(WAL)", "synchronous(NORMAL)", "foreign_keys(ON)", "busy_timeout(5000)",
			"journal_size_limit(67108864)"} {
			q.Add("_pragma", p)
		}
		if readOnly {
			q.Set("mode", "ro")
		}
		return "file:" + path + "?" + q.Encode()
	}
	write, err := sql.Open("sqlite", dsn(false))
	if err != nil {
		return nil, err
	}
	write.SetMaxOpenConns(1)
	if err = migrate(write); err != nil {
		write.Close()
		return nil, fmt.Errorf("migrate the store: %w", err)
	}
	if err = os.Chmod(path, 0600); err != nil {
		write.Close()
		return nil, err
	}
	read, err := sql.Open("sqlite", dsn(true))
	if err != nil {
		write.Close()
		return nil, err
	}
	read.SetMaxOpenConns(8)
	s := &Store{dir: dir, write: write, read: read, ops: make(chan writeOp, 256), done: make(chan struct{}), now: time.Now}
	go s.writer()
	return s, nil
}

// Dir is the store's directory.
func (s *Store) Dir() string { return s.dir }

// Close stops the writer after the writes already queued and closes the
// database.
func (s *Store) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.ops)
	}
	s.mu.Unlock()
	<-s.done
	return errors.Join(s.read.Close(), s.write.Close())
}

// Write runs fn in a write transaction and returns once it is committed. fn
// may be committed together with other writes waiting at the same time; each
// runs in its own savepoint, so a failing fn rolls back only its own changes.
func (s *Store) Write(ctx context.Context, fn func(*sql.Tx) error) error {
	op := writeOp{fn: fn, result: make(chan error, 1)}
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return ErrClosed
	}
	select {
	case s.ops <- op: // the writer drains ops until Close, so this ends
	case <-ctx.Done():
		s.mu.RUnlock()
		return ctx.Err()
	}
	s.mu.RUnlock()
	return <-op.result
}

// writer commits the queued writes: it takes one, then every other write
// already waiting, and commits them in one transaction. Under load this
// batches many writes per commit without adding latency when idle.
func (s *Store) writer() {
	defer close(s.done)
	for op := range s.ops {
		batch := []writeOp{op}
	gather:
		for len(batch) < 512 {
			select {
			case next, ok := <-s.ops:
				if !ok {
					break gather
				}
				batch = append(batch, next)
			default:
				break gather
			}
		}
		s.commit(batch)
	}
}

func (s *Store) commit(batch []writeOp) {
	results := make([]error, len(batch))
	tx, err := s.write.Begin()
	if err == nil {
		for i, op := range batch {
			results[i] = runSavepoint(tx, op.fn)
		}
		err = tx.Commit()
	}
	for i, op := range batch {
		if err != nil {
			results[i] = err
		}
		op.result <- results[i]
	}
}

func runSavepoint(tx *sql.Tx, fn func(*sql.Tx) error) (err error) {
	if _, err = tx.Exec("SAVEPOINT op"); err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("store write panicked: %v", p)
		}
		if err != nil {
			_, _ = tx.Exec("ROLLBACK TO op")
		}
		_, _ = tx.Exec("RELEASE op")
	}()
	return fn(tx)
}

// Read returns the read-only database for queries.
func (s *Store) Read() *sql.DB { return s.read }

func (s *Store) unix() int64 { return s.now().Unix() }
