package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/wire"
)

// Events written offline while the CP's line moved on become a fork there,
// but stay in this machine's journal, whose count then runs ahead of or
// beside the CP's line. When the conversation goes on here afterwards, its
// new events must continue the CP's line instead: Continue moves the forked
// ones out of the journal and numbers the rest from where that line ends.

const journalLockWait = 10 * time.Second

// lockJournal keeps a session's writes and Continue, which run in different
// processes, apart.
func lockJournal(dir string) (unlock func(), err error) {
	return fsutil.LockFile(filepath.Join(dir, "lock"), journalLockWait)
}

func forkedPath(dir, conversation string) string { return filepath.Join(dir, conversation+".forked") }

// AckFork records that the CP keeps conversation's events up to seq as a
// fork, not in the conversation itself.
func AckFork(root, workspace, conversation string, seq int64) error {
	if !validName(workspace) || !validName(conversation) {
		return fmt.Errorf("invalid journal name")
	}
	if err := writeInt(forkedPath(filepath.Join(root, workspace), conversation), seq); err != nil {
		return err
	}
	return Ack(root, workspace, conversation, seq)
}

// Forked is the last seq of conversation's events that are only in a fork,
// or 0.
func Forked(root, workspace, conversation string) int64 {
	if !validName(workspace) || !validName(conversation) {
		return 0
	}
	return readInt(forkedPath(filepath.Join(root, workspace), conversation))
}

// Continue makes conversation's events after the forked ones follow the
// CP's line, whose next seq is next. The journal as it was stays in aside.
// Interrupted, it leaves the old journal to be sent, forked and continued
// again: the CP takes a fork's events once.
func Continue(root, workspace, conversation string, next int64) error {
	if !validName(workspace) || !validName(conversation) || next < 1 {
		return fmt.Errorf("invalid journal name or seq")
	}
	dir := filepath.Join(root, workspace)
	unlock, err := lockJournal(dir)
	if err != nil {
		return err
	}
	defer unlock()
	path := filepath.Join(dir, conversation+".jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	forked, seq := readInt(forkedPath(dir, conversation)), next
	var out bytes.Buffer
	for _, line := range bytes.Split(data[:bytes.LastIndexByte(data, '\n')+1], []byte{'\n'}) {
		var e wire.Event
		if json.Unmarshal(line, &e) != nil || e.Seq <= forked {
			continue
		}
		e.Seq = seq
		seq++
		line, err := json.Marshal(e)
		if err != nil {
			return err
		}
		out.Write(append(line, '\n'))
	}
	aside := filepath.Join(dir, "aside")
	if err = os.MkdirAll(aside, 0700); err != nil {
		return err
	}
	stamp := time.Now().UTC().Format("20060102T150405.000")
	if err = fsutil.WritePrivateFile(filepath.Join(aside, conversation+"-"+stamp+".jsonl"), data); err != nil {
		return err
	}
	for _, name := range []string{".acked", ".base"} {
		if err = writeInt(filepath.Join(dir, conversation+name), next-1); err != nil {
			return err
		}
	}
	if err = os.Remove(forkedPath(dir, conversation)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return fsutil.ReplaceFile(path, out.Bytes())
}
