package machine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/wire"
)

// WorkPaths are where the session daemon keeps workspace's waiting work:
// its queued and scheduled prompts, and its /crunch task (package jara's
// chatDaemonPathSet, which a test there checks).
func WorkPaths(workspace string) (schedules, crunch string) {
	base := filepath.Join(fsutil.DataRoot(), "chat", workspace)
	return base + ".schedules.json", base + ".crunch.json"
}

// readWork reads workspace's waiting work and counts what still waits.
func readWork(workspace string) (wire.WorkFiles, int) {
	schedulesPath, crunchPath := WorkPaths(workspace)
	var files wire.WorkFiles
	pending := 0
	if data, err := os.ReadFile(schedulesPath); err == nil && json.Valid(data) {
		files.Schedules = data
		var jobs []struct {
			Status string `json:"status"`
		}
		_ = json.Unmarshal(data, &jobs)
		for _, job := range jobs {
			if job.Status == "pending" || job.Status == "running" {
				pending++
			}
		}
	}
	if data, err := os.ReadFile(crunchPath); err == nil && json.Valid(data) && !bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		files.Crunch = data
		var job struct {
			Status string `json:"status"`
		}
		_ = json.Unmarshal(data, &job)
		switch job.Status {
		case "pending", "running", "waitingUsage", "checkingGoal", "resumingGoal", "stopping":
			pending++
		}
	}
	return files, pending
}

// writeWork makes workspace's waiting work what the control plane gave,
// before its session starts; work left from an earlier lease here goes.
func writeWork(workspace string, files wire.WorkFiles) error {
	schedulesPath, crunchPath := WorkPaths(workspace)
	if err := os.MkdirAll(filepath.Dir(schedulesPath), 0700); err != nil {
		return err
	}
	for path, data := range map[string]json.RawMessage{schedulesPath: files.Schedules, crunchPath: files.Crunch} {
		if len(data) == 0 {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		if err := fsutil.WritePrivateFile(path, data); err != nil {
			return err
		}
	}
	return nil
}

// syncWork sends workspace's waiting work to the control plane when it
// changed since it was last sent: files, when read already (read), or what
// is on disk.
func (c *checkpointer) syncWork(ctx context.Context, workspace string, epoch int64, files wire.WorkFiles, read bool) {
	if c == nil {
		return
	}
	control := c.control.Load()
	if control == nil {
		return
	}
	if !read {
		files, _ = readWork(workspace)
	}
	key, _ := json.Marshal(files)
	c.mu.Lock()
	same := c.workSent[workspace] == string(key)
	c.mu.Unlock()
	if same {
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err := control.Call(callCtx, wire.MethodWorkPut, wire.WorkParams{Workspace: workspace, Epoch: epoch, Files: files}, nil)
	cancel()
	if err != nil {
		c.logger.Printf("workspace %s: send the waiting work: %v", workspace, err)
		return
	}
	c.mu.Lock()
	c.workSent[workspace] = string(key)
	c.mu.Unlock()
}

// workGiven records the work the control plane gave as sent.
func (c *checkpointer) workGiven(workspace string, files wire.WorkFiles) {
	if c == nil {
		return
	}
	key, _ := json.Marshal(files)
	c.mu.Lock()
	c.workSent[workspace] = string(key)
	c.mu.Unlock()
}
