package jara

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/agentrouter"
	"krystof.liskovec/jara/internal/protocol"
	"krystof.liskovec/jara/internal/tui"
)

// checkpointedConversations lists the conversations devices checkpointed to
// this host for workspace id, as conversations in its checkout at path.
func checkpointedConversations(id, path string) []Conversation {
	paths, err := runnerPathSet(id)
	if err != nil {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(paths.threads, "*.json"))
	var conversations []Conversation
	for _, file := range files {
		if strings.HasPrefix(filepath.Base(file), ".") {
			continue // schedules and the crunch task
		}
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		var bundle runnerBundle
		var thread agentrouter.Thread
		if json.Unmarshal(data, &bundle) != nil || json.Unmarshal(bundle.Thread, &thread) != nil || bundle.ThreadID == "" {
			continue
		}
		c := Conversation{ID: bundle.ThreadID, CWD: path, Created: thread.Created, Updated: max(thread.Updated, bundle.At), Agent: protocol.AgentCodex}
		if n := len(thread.Segments); n > 0 && thread.Segments[n-1].Agent != "" {
			c.Agent = thread.Segments[n-1].Agent
		}
		for _, turn := range thread.Turns {
			if preview := strings.TrimSpace(turn.User); preview != "" {
				c.Preview = preview
				break
			}
		}
		conversations = append(conversations, c)
	}
	return conversations
}

func sortConversations(threads []Conversation) {
	sort.SliceStable(threads, func(a, b int) bool {
		return max(threads[a].Updated, threads[a].Created) > max(threads[b].Updated, threads[b].Created)
	})
}

// placeWorkspace moves workspace id to where a new conversation chosen in
// the launcher runs: this host, or a device (with its folder of the
// workspace). The conversation then opens through the host as usual, which
// routes it to whichever machine holds the workspace.
func placeWorkspace(id, place, folder string) error {
	paths, err := runnerPathSet(id)
	if err != nil {
		return err
	}
	lease, _, err := loadRunnerLease(paths, id)
	if err != nil {
		return err
	}
	if place == runnerHub {
		if lease.Owner == "" || !lease.online() {
			return nil // nobody, or an offline device: opening continues here
		}
		fmt.Fprintf(os.Stderr, "Asking %s to hand the workspace over…\n", lease.Owner)
		held := lease
		if lease = askRunnerToHandOver(paths, id, lease); lease.Owner != "" && lease.online() {
			// A busy device remembered the request and hands over when its
			// turn ends: wait for that, then start here.
			return waitForHandOver(paths, id, held)
		}
		return nil
	}
	if lease.Owner == place && lease.online() {
		return nil // already there
	}
	if folder == "" {
		return fmt.Errorf("%s has no folder for this workspace", place)
	}
	// The device claims the workspace as jara in its folder would; the
	// session stays running there when this first window closes.
	fmt.Fprintf(os.Stderr, "Starting the session on %s…\n", place)
	connection, _, err := connectHubDevice(place, folder, "")
	if err != nil {
		return fmt.Errorf("start on %s: %w", place, err)
	}
	_ = connection.encoder.Encode(map[string]any{"method": "jara/detach"})
	connection.close()
	return nil
}

// handOverPoll is how often a window waiting for a busy device checks it.
var handOverPoll = time.Second

// waitForHandOver waits until the device holding lease gives the workspace
// up (after its turn) or goes offline, showing what it is doing. Esc gives
// up waiting; the device still hands over after its turn.
func waitForHandOver(paths runnerPaths, id string, held runnerLease) error {
	check := func() (bool, string, error) {
		current, _, err := loadRunnerLease(paths, id)
		if err != nil {
			return false, "", err
		}
		if current.Owner != held.Owner || current.Epoch != held.Epoch || !current.online() {
			return true, "", nil
		}
		if current.Busy {
			return false, "A turn is running there; it hands the workspace over when the turn ends.", nil
		}
		return false, "Saving its last checkpoint…", nil
	}
	message := held.Owner + " is finishing its turn"
	if menuTerminal() {
		err := tui.Wait("New conversation", message, handOverPoll, check, tui.Options{})
		if errors.Is(err, tui.ErrQuit) {
			return ErrUIQuit
		}
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("stopped waiting; %s still hands the workspace over after its turn", held.Owner)
		}
		return err
	}
	fmt.Fprintf(os.Stderr, "%s; the new conversation starts here after it.\n", message)
	for {
		done, _, err := check()
		if done || err != nil {
			return err
		}
		time.Sleep(handOverPoll)
	}
}
