package jara

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// A folder is a local workspace: Jara runs its agent here without any remote.
// Attaching the folder to a remote later keeps the same session, so its
// conversations, queue and schedules carry over and reach the host with the
// first checkpoint.

// localWorkspaceID names the session of the folder root on this device.
func localWorkspaceID(root string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(root)))
	return "local-" + hex.EncodeToString(sum[:6])
}

// localSessionID returns the session ID for root. Sessions created before
// folders were keyed by path were named after their remote workspace; their
// files move to the folder's ID, unless that session still runs.
func localSessionID(root, remoteName, workspace string) (string, error) {
	id := localWorkspaceID(root)
	if remoteName == "" || workspace == "" {
		return id, nil
	}
	legacy := localRunnerID(remoteName, workspace)
	if chatDaemonRunning(legacy) {
		return legacy, nil
	}
	if err := adoptLegacySession(legacy, id); err != nil {
		return "", fmt.Errorf("move this folder's earlier session: %w", err)
	}
	return id, nil
}

func adoptLegacySession(legacy, id string) error {
	marker := localRunnerMarkerPath(legacy)
	if _, err := os.Stat(marker); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if _, err := os.Stat(localRunnerMarkerPath(id)); err == nil {
		return nil // the folder already has its own session
	}
	from, err := chatDaemonPathSet(legacy)
	if err != nil {
		return err
	}
	to, err := chatDaemonPathSet(id)
	if err != nil {
		return err
	}
	if data, readErr := os.ReadFile(from.state); readErr == nil {
		var state chatDaemonState
		if json.Unmarshal(data, &state) == nil {
			state.WorkspaceID, state.PID = id, 0
			if err = writeChatDaemonState(to, state); err != nil {
				return err
			}
		}
		_ = os.Remove(from.state)
	}
	for _, pair := range [][2]string{{from.schedules, to.schedules}, {from.crunch, to.crunch}, {from.log, to.log}, {marker, localRunnerMarkerPath(id)}} {
		if err = os.Rename(pair[0], pair[1]); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// startLocalOnlyRunner starts the session of a folder without a remote.
func startLocalOnlyRunner(q Request) (*appConnection, remoteChatServerReady, error) {
	resumed := applyDaemonResume(&q)
	if err := updateLocalRunnerMarker(q.ID, func(m *localRunnerMarker) { m.Root = q.Root }); err != nil {
		return nil, remoteChatServerReady{}, err
	}
	conn, err := startLocalRunnerDaemon(q)
	if err != nil {
		return nil, remoteChatServerReady{}, err
	}
	if resumed {
		dropDaemonResume(q.ID)
	}
	return readyLocalRunner(conn, "")
}

// hasUnsentThreads reports whether the host lacks a conversation of root.
func hasUnsentThreads(id, root string) bool {
	known := loadLocalRunnerMarker(id).Versions
	for thread, version := range workspaceThreadVersions(root) {
		if known[thread] != version {
			return true
		}
	}
	return false
}
