package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/wire"
)

// lastWhole is the highest seq among path's whole lines, and how many
// bytes it read.
func lastWhole(path string) (last, size int64, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, err
	}
	size = int64(len(data))
	data = data[:bytes.LastIndexByte(data, '\n')+1] // a torn line is no event
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		var e wire.Event
		if json.Unmarshal(line, &e) == nil && e.Seq > last {
			last = e.Seq
		}
	}
	return last, size, nil
}

// files lists workspace's journal files by conversation.
func files(root, workspace string) map[string]string {
	if !validName(workspace) {
		return nil
	}
	out := map[string]string{}
	matches, _ := filepath.Glob(filepath.Join(root, workspace, "*.jsonl"))
	for _, file := range matches {
		if conversation := strings.TrimSuffix(filepath.Base(file), ".jsonl"); validName(conversation) {
			out[conversation] = file
		}
	}
	return out
}

func acknowledged(dir, conversation string) int64 {
	return max64(readInt(filepath.Join(dir, conversation+".acked")), readInt(filepath.Join(dir, conversation+".base")))
}

// Settled says whether the CP acknowledged every event of workspace's
// journal here.
func Settled(root, workspace string) bool {
	dir := filepath.Join(root, workspace)
	for conversation, file := range files(root, workspace) {
		last, _, err := lastWhole(file)
		if err != nil || last > acknowledged(dir, conversation) {
			return false
		}
	}
	return true
}

// Compact empties the journal files of workspace's conversations that the
// CP acknowledged in full and that did not change for quiet: the CP has
// their events, and the quiet time leaves them to resend while a restore
// of the CP from a backup could still need them. Each file stays, empty,
// with its time, and the next event continues the count. No session may
// write the workspace's journal meanwhile.
func Compact(root, workspace string, quiet time.Duration) error {
	dir := filepath.Join(root, workspace)
	for conversation, file := range files(root, workspace) {
		info, err := os.Stat(file)
		if err != nil || info.Size() == 0 || time.Since(info.ModTime()) < quiet {
			continue
		}
		last, size, err := lastWhole(file)
		if err != nil || size != info.Size() || last > acknowledged(dir, conversation) {
			continue // written meanwhile, or not all acknowledged
		}
		base := filepath.Join(dir, conversation+".base")
		if last > readInt(base) {
			if err = writeInt(base, last); err != nil {
				return err
			}
		}
		if err = os.Truncate(file, 0); err != nil {
			return err
		}
		if err = os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
			return err
		}
	}
	return nil
}

// Remove deletes workspace's journal, except the events set aside for a
// repair.
func Remove(root, workspace string) error {
	if !validName(workspace) {
		return nil
	}
	dir := filepath.Join(root, workspace)
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	kept := false
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if e.Name() == "aside" {
			if inside, _ := os.ReadDir(path); len(inside) > 0 {
				kept = true
				continue
			}
		}
		if err = os.RemoveAll(path); err != nil {
			return err
		}
	}
	if !kept {
		return os.Remove(dir)
	}
	return nil
}
