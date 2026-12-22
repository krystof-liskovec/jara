package cpstore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"
)

// A conversation's native session files and its router record are stored
// as machines upload them, with the workspace's path replaced by a
// placeholder, so any machine can install them at its own path. A file only
// grows by whole lines; a delta that does not continue the stored copy is
// refused with ErrRepair, and the machine sends the file whole.

// NativeFile is one native session file of a conversation.
type NativeFile struct {
	Workspace    string `json:"workspace"`
	Conversation string `json:"conversation"`
	Agent        string `json:"agent"`
	BackendID    string `json:"backend_id"`
	RelPath      string `json:"rel_path,omitempty"` // a Codex rollout's path under CODEX_HOME
	Length       int64  `json:"length"`
	Epoch        int64  `json:"epoch"`
	UpdatedAt    int64  `json:"updated_at"`
	// Uploading is the machine that has more of the file to send; until it
	// did, the stored copy is only its start.
	Uploading string `json:"uploading,omitempty"`
}

// TailSize is how many bytes before a delta's offset are compared.
const TailSize = 64

// ErrRepair says a native delta does not continue the stored copy.
var ErrRepair = errors.New("the delta does not continue the stored native file")

var nativeNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

var nativeLocks sync.Map

func (s *Store) nativeDir(conversation string) string {
	return filepath.Join(s.dir, "native", conversation)
}

// NativePath is where a native file's stored copy is.
func (s *Store) NativePath(f NativeFile) string {
	return filepath.Join(s.nativeDir(f.Conversation), f.Agent+"-"+f.BackendID+".jsonl")
}

// RecordPath is where a conversation's router record is.
func (s *Store) RecordPath(conversation string) string {
	return filepath.Join(s.nativeDir(conversation), "record.json")
}

func nativeOK(f NativeFile) error {
	if !ConversationIDOK(f.Conversation) || !nativeNameRE.MatchString(f.Agent) || !nativeNameRE.MatchString(f.BackendID) {
		return fmt.Errorf("invalid native file %s/%s/%s", f.Conversation, f.Agent, f.BackendID)
	}
	return nil
}

func (s *Store) lockNative(conversation string) func() {
	lock, _ := nativeLocks.LoadOrStore(s.dir+"\x00"+conversation, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	return lock.(*sync.Mutex).Unlock
}

// NativeFiles lists a workspace's native files.
func (s *Store) NativeFiles(ctx context.Context, workspace string) ([]NativeFile, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT workspace, conversation, agent, backend_id, rel_path, length, epoch, updated_at, uploading
		FROM native_files WHERE workspace = ? ORDER BY conversation, agent, backend_id`, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []NativeFile
	for rows.Next() {
		var f NativeFile
		if err = rows.Scan(&f.Workspace, &f.Conversation, &f.Agent, &f.BackendID, &f.RelPath, &f.Length, &f.Epoch, &f.UpdatedAt, &f.Uploading); err != nil {
			return nil, err
		}
		list = append(list, f)
	}
	return list, rows.Err()
}

// nativeLength returns the stored length of f, and whether f belongs to
// another workspace.
func (s *Store) nativeLength(ctx context.Context, f NativeFile) (int64, error) {
	var workspace string
	var length int64
	err := s.read.QueryRowContext(ctx, `SELECT workspace, length FROM native_files WHERE conversation = ? AND agent = ? AND backend_id = ?`,
		f.Conversation, f.Agent, f.BackendID).Scan(&workspace, &length)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err == nil && workspace != f.Workspace {
		return 0, fmt.Errorf("conversation %s belongs to another workspace", f.Conversation)
	}
	return length, err
}

// AppendNative stores data at offset of f for machine holding f.Workspace's
// lease at epoch. Offset 0 replaces the stored copy; any other offset must
// equal the stored length, and tail must equal the stored copy's last bytes
// (at most TailSize). It returns the stored length. f.Uploading is kept with
// the file.
func (s *Store) AppendNative(ctx context.Context, machine string, epoch int64, f NativeFile, offset int64, tail []byte, data []byte) (int64, error) {
	if err := nativeOK(f); err != nil {
		return 0, err
	}
	defer s.lockNative(f.Conversation)()
	if err := s.checkHolder(ctx, f.Workspace, machine, epoch); err != nil {
		return 0, err
	}
	length, err := s.nativeLength(ctx, f)
	if err != nil {
		return 0, err
	}
	path := s.NativePath(f)
	if offset != 0 {
		if offset != length {
			return length, ErrRepair
		}
		have, err := readTail(path, length)
		if err != nil || !bytes.Equal(have, tail) {
			return length, ErrRepair
		}
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return length, err
	}
	if err = writeAt(path, offset, data); err != nil {
		return length, err
	}
	f.Length, f.Epoch, f.UpdatedAt = offset+int64(len(data)), epoch, s.unix()
	err = s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := holds(tx, f.Workspace, machine, epoch); err != nil {
			return err
		}
		return putNativeFile(tx, f)
	})
	if err != nil {
		return length, err
	}
	return f.Length, nil
}

func putNativeFile(tx *sql.Tx, f NativeFile) error {
	_, err := tx.Exec(`INSERT INTO native_files (workspace, conversation, agent, backend_id, rel_path, length, epoch, updated_at, uploading)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (conversation, agent, backend_id) DO UPDATE SET
		rel_path = excluded.rel_path, length = excluded.length, epoch = excluded.epoch, updated_at = excluded.updated_at,
		uploading = excluded.uploading`,
		f.Workspace, f.Conversation, f.Agent, f.BackendID, f.RelPath, f.Length, f.Epoch, f.UpdatedAt, f.Uploading)
	return err
}

// SetRecord stores a conversation's router record.
func (s *Store) SetRecord(ctx context.Context, machine string, epoch int64, workspace, conversation string, record []byte) error {
	if !ConversationIDOK(conversation) {
		return fmt.Errorf("invalid conversation id %q", conversation)
	}
	defer s.lockNative(conversation)()
	if err := s.checkHolder(ctx, workspace, machine, epoch); err != nil {
		return err
	}
	if c, err := s.Conversation(ctx, conversation); err == nil && c.Workspace != workspace {
		return fmt.Errorf("conversation %s belongs to another workspace", conversation)
	}
	path := s.RecordPath(conversation)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return writeAtomic(path, record)
}

func (s *Store) checkHolder(ctx context.Context, workspace, machine string, epoch int64) error {
	lease, err := s.Lease(ctx, workspace)
	if err != nil || !lease.Active() || lease.Machine != machine || lease.Epoch != epoch {
		return ErrStaleEpoch
	}
	return nil
}

// readTail reads the last TailSize bytes of the first length bytes of path.
func readTail(path string, length int64) ([]byte, error) {
	if length == 0 {
		return []byte{}, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	start := max(0, length-TailSize)
	buf := make([]byte, length-start)
	if _, err = file.ReadAt(buf, start); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf, nil
}

// writeAt writes data at offset, cutting the file there first, and syncs.
func writeAt(path string, offset int64, data []byte) error {
	if offset == 0 {
		return writeAtomic(path, data)
	}
	file, err := os.OpenFile(path, os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err = file.Truncate(offset); err == nil {
		if _, err = file.WriteAt(data, offset); err == nil {
			err = file.Sync()
		}
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return err
}

func writeAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}
