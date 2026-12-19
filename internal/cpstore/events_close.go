package cpstore

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

// A segment is open, NNNNNN.jsonl, while events are appended to it. It
// closes once full (segmentLimit, when appends move on to the next) or
// idle for SegmentIdle: it is compressed with zstd into NNNNNN.jsonl.zst,
// whose SHA-256 event_segments records, and the next append starts a new
// segment. Closing writes and syncs the .zst before it removes the .jsonl,
// and records it in the store last; every state a crash can leave is one
// readers accept (they read either form, the .jsonl first), and the next
// CloseSegments finishes it.

// SegmentIdle is how long an open segment waits for events before it closes.
const SegmentIdle = time.Hour

func compressedPath(dir string, number int) string { return segmentPath(dir, number) + ".zst" }

// segmentClosed says whether the segment has its compressed form.
func segmentClosed(dir string, number int) bool {
	_, err := os.Stat(compressedPath(dir, number))
	return err == nil
}

// openSegment opens a segment in either form, nil when it has none.
func openSegment(dir string, number int) (io.ReadCloser, error) {
	f, err := os.Open(segmentPath(dir, number))
	if err == nil {
		return f, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if f, err = os.Open(compressedPath(dir, number)); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	decoder, err := zstd.NewReader(bufio.NewReader(f), zstd.WithDecoderConcurrency(1))
	if err != nil {
		f.Close()
		return nil, err
	}
	return readCloser{decoder.IOReadCloser(), f}, nil
}

type readCloser struct {
	io.ReadCloser
	file *os.File
}

func (r readCloser) Close() error { r.ReadCloser.Close(); return r.file.Close() }

// CloseSegments closes the open segments that are full or idle for idle,
// and finishes closings a crash interrupted. It returns how many it closed.
func (s *Store) CloseSegments(ctx context.Context, idle time.Duration) (int, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT conversation, number FROM event_segments WHERE closed = 0`)
	if err != nil {
		return 0, err
	}
	type segment struct {
		conversation string
		number       int
	}
	var open []segment
	for rows.Next() {
		var g segment
		if err = rows.Scan(&g.conversation, &g.number); err != nil {
			rows.Close()
			return 0, err
		}
		open = append(open, g)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return 0, err
	}
	closed := 0
	var errs []error
	for _, g := range open {
		if ctx.Err() != nil {
			break
		}
		done, err := s.closeSegment(ctx, g.conversation, g.number, idle)
		if err != nil {
			errs = append(errs, fmt.Errorf("segment %d of %s: %w", g.number, g.conversation, err))
		} else if done {
			closed++
		}
	}
	return closed, errors.Join(errs...)
}

// closeSegment closes one segment when it is due, under its conversation's
// append lock.
func (s *Store) closeSegment(ctx context.Context, conversation string, number int, idle time.Duration) (bool, error) {
	if !ConversationIDOK(conversation) {
		return false, nil
	}
	lock, _ := eventLocks.LoadOrStore(s.dir+"\x00"+conversation, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()
	dir := s.eventDir(conversation)
	path := segmentPath(dir, number)
	if !segmentClosed(dir, number) {
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil // never written: nothing to close
		}
		if err != nil {
			return false, err
		}
		full := number < lastSegment(dir) || info.Size() >= segmentLimit
		if !full && time.Since(info.ModTime()) < idle {
			return false, nil
		}
		if err = trimTornLine(path); err != nil {
			return false, err
		}
		if err = compressFile(path, compressedPath(dir, number)); err != nil {
			return false, err
		}
	}
	sum, err := fileSHA256(compressedPath(dir, number))
	if err != nil {
		return false, err
	}
	if err = os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err = syncDir(dir); err != nil {
		return false, err
	}
	err = s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE event_segments SET closed = 1, sha256 = ?, path = ? WHERE conversation = ? AND number = ?`,
			sum, filepath.Base(compressedPath("", number)), conversation, number)
		return err
	})
	return err == nil, err
}

// compressFile writes src zstd-compressed to dst, synced, through a
// temporary file.
func compressFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	encoder, err := zstd.NewWriter(out, zstd.WithEncoderConcurrency(1))
	if err == nil {
		_, err = io.Copy(encoder, in)
		if closeErr := encoder.Close(); err == nil {
			err = closeErr
		}
	}
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return syncDir(filepath.Dir(dst))
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err = io.Copy(sum, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
