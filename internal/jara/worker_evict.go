package jara

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Evict moves a workspace's checkout out of the way and deletes its
// record, so the next Prepare starts over from the control plane; it
// returns the moved checkout, for the machine to delete. Copies an earlier
// eviction left behind go first.
func (WorkerHost) Evict(workspace string) (string, error) {
	path, err := workerWorkspacePath(workspace)
	if err != nil {
		return "", err
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".evicted-*"))
	for _, dir := range left {
		_ = os.RemoveAll(dir)
	}
	if err = os.Remove(path + ".json"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if _, err = os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	trash := filepath.Join(filepath.Dir(path), fmt.Sprintf(".evicted-%s-%d", workspace, time.Now().UnixNano()))
	if err = os.Rename(path, trash); err != nil {
		return "", err
	}
	return trash, nil
}

// Evict refuses: a client's folders are its owner's, and Jara never
// deletes them.
func (ClientHost) Evict(string) (string, error) {
	return "", errors.New("a client keeps its workspaces")
}
