package jara

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/machine"
)

// /undo and /redo restore the workspace's files. The session records the
// working tree as a checkpoint commit (internal/checkpoint: tracked and
// untracked files that are not ignored) right before each turn of the
// conversation starts, keeps it under refs/jara/undo/, and lists it in
// <session>.undo.json with the turn it preceded. It keeps a private index
// of its own (jara-undo), apart from the machine's checkpoints.

const (
	chatUndoPrivateIndex = "jara-undo"
	chatUndoRefs         = "refs/jara/undo/"
	chatUndoRedoRef      = chatUndoRefs + "redo"
	chatUndoKeep         = 50              // turns remembered per session
	chatUndoMatchWindow  = 2 * time.Minute // a turn/start to its turn/started
)

// chatUndoPoint is the working tree recorded at one moment.
type chatUndoPoint struct {
	Thread string `json:"thread,omitempty"`
	Turn   string `json:"turn,omitempty"` // the turn it preceded, once started
	Commit string `json:"commit"`
	Head   string `json:"head,omitempty"`
	Ref    string `json:"ref"`
	At     int64  `json:"at"` // Unix milliseconds
	// After is the tree /undo left behind, for a redo point: /redo
	// refuses to overwrite files changed since.
	After string `json:"after,omitempty"`
}

type chatUndoRecord struct {
	Turns []chatUndoPoint `json:"turns"`
	Redo  *chatUndoPoint  `json:"redo,omitempty"`
}

// chatUndo keeps one session's undo points.
type chatUndo struct {
	mu             sync.Mutex
	path           string
	cwd, workspace string
}

var chatUndos sync.Map // the session's undo file → *chatUndo

func chatUndoFor(paths chatDaemonPaths, cwd, workspace string) *chatUndo {
	path := strings.TrimSuffix(paths.state, ".json") + ".undo.json"
	undo, _ := chatUndos.LoadOrStore(path, &chatUndo{path: path, cwd: cwd, workspace: workspace})
	return undo.(*chatUndo)
}

// noteChatTurnStart records the files before a window's prompt starts a
// turn in thread (or the conversation).
func noteChatTurnStart(paths chatDaemonPaths, state *chatDaemonState, stateMu *sync.Mutex, thread string) {
	stateMu.Lock()
	cwd, workspace := state.CWD, state.WorkspaceID
	if thread == "" {
		thread = state.Conversation
	}
	stateMu.Unlock()
	chatUndoFor(paths, cwd, workspace).beforeTurn(thread)
}

// observeChatUndoTurn links a started turn of the conversation to the
// point recorded before it; a turn the session started itself (a queued
// or scheduled prompt) is recorded now.
func observeChatUndoTurn(paths chatDaemonPaths, message appMessage, state *chatDaemonState, stateMu *sync.Mutex) {
	if message.Method != "turn/started" {
		return
	}
	var started struct {
		ThreadID string `json:"threadId"`
		Turn     struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if json.Unmarshal(message.Params, &started) != nil || started.Turn.ID == "" {
		return
	}
	stateMu.Lock()
	cwd, workspace, conversation := state.CWD, state.WorkspaceID, state.Conversation
	stateMu.Unlock()
	if started.ThreadID == "" {
		started.ThreadID = conversation
	} else if started.ThreadID != conversation {
		return // a subagent's turn
	}
	chatUndoFor(paths, cwd, workspace).turnStarted(started.ThreadID, started.Turn.ID)
}

// repo is the checkout the session works in: a client's copied folder
// keeps its Git directory apart.
func (u *chatUndo) repo() (checkpoint.Repo, bool) {
	if u.cwd == "" {
		return checkpoint.Repo{}, false
	}
	if u.workspace != "" {
		if f, ok := machine.Folder(machine.Dir(), u.workspace); ok && f.GitDir != "" &&
			(u.cwd == f.Path || strings.HasPrefix(u.cwd, f.Path+string(os.PathSeparator))) {
			return checkpoint.Repo{Root: f.Path, GitDir: f.GitDir, Private: chatUndoPrivateIndex}, true
		}
	}
	repo := checkpoint.Repo{Root: u.cwd, Private: chatUndoPrivateIndex}
	if _, err := repo.Git("rev-parse", "--git-dir"); err != nil {
		return checkpoint.Repo{}, false
	}
	return repo, true
}

func (u *chatUndo) load() chatUndoRecord {
	var record chatUndoRecord
	if data, err := os.ReadFile(u.path); err == nil {
		_ = json.Unmarshal(data, &record)
	}
	return record
}

func (u *chatUndo) save(record chatUndoRecord) {
	_ = fsutil.WriteJSON(u.path, record)
}

// take records the working tree under a new ref.
func (u *chatUndo) take(repo checkpoint.Repo, ref, message string) (chatUndoPoint, checkpoint.Snapshot, error) {
	s, err := repo.Take(message)
	if err != nil {
		return chatUndoPoint{}, s, err
	}
	if ref == "" {
		ref = fmt.Sprintf("%s%d", chatUndoRefs, time.Now().UnixNano())
	}
	if _, err = repo.Git("update-ref", ref, s.Commit); err != nil {
		return chatUndoPoint{}, s, err
	}
	return chatUndoPoint{Commit: s.Commit, Head: s.Head, Ref: ref, At: time.Now().UnixMilli()}, s, nil
}

func (u *chatUndo) beforeTurn(thread string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	repo, ok := u.repo()
	if !ok {
		return
	}
	point, _, err := u.take(repo, "", "Jara: before a turn")
	if err != nil {
		return
	}
	point.Thread = thread
	record := u.load()
	// A prompt that never started a turn leaves a point nothing refers to.
	if n := len(record.Turns); n > 0 && record.Turns[n-1].Turn == "" && record.Turns[n-1].Thread == thread {
		_, _ = repo.Git("update-ref", "-d", record.Turns[n-1].Ref)
		record.Turns = record.Turns[:n-1]
	}
	u.add(repo, &record, point)
}

func (u *chatUndo) turnStarted(thread, turn string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	record := u.load()
	for i := len(record.Turns) - 1; i >= 0; i-- {
		point := &record.Turns[i]
		if point.Turn == turn {
			return
		}
		if point.Turn == "" && point.Thread == thread && time.Since(time.UnixMilli(point.At)) < chatUndoMatchWindow {
			point.Turn = turn
			u.save(record)
			return
		}
	}
	repo, ok := u.repo()
	if !ok {
		return
	}
	point, _, err := u.take(repo, "", "Jara: before a turn")
	if err != nil {
		return
	}
	point.Thread, point.Turn = thread, turn
	u.add(repo, &record, point)
}

// add appends point, forgets the oldest points past chatUndoKeep, and
// drops the redo point: a new turn's changes are not to be overwritten.
func (u *chatUndo) add(repo checkpoint.Repo, record *chatUndoRecord, point chatUndoPoint) {
	record.Turns = append(record.Turns, point)
	for len(record.Turns) > chatUndoKeep {
		_, _ = repo.Git("update-ref", "-d", record.Turns[0].Ref)
		record.Turns = record.Turns[1:]
	}
	if record.Redo != nil {
		_, _ = repo.Git("update-ref", "-d", record.Redo.Ref)
		record.Redo = nil
	}
	u.save(*record)
}

// chatUndoRequest asks to restore the files before turn (the thread's
// latest when empty), or with Redo as they were before the last /undo.
type chatUndoRequest struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
	Redo     bool   `json:"redo"`
	Force    bool   `json:"force"`
}

type chatUndoResult struct {
	Restored  []string `json:"restored"` // written from the checkpoint
	Removed   []string `json:"removed"`  // added since, so deleted
	HeadMoved bool     `json:"headMoved,omitempty"`
}

func (u *chatUndo) restore(request chatUndoRequest) (chatUndoResult, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	repo, ok := u.repo()
	if !ok {
		return chatUndoResult{}, errors.New("this workspace is not a Git checkout, so Jara keeps no file checkpoints for it")
	}
	record := u.load()
	var target chatUndoPoint
	if request.Redo {
		if record.Redo == nil {
			return chatUndoResult{}, errors.New("nothing to redo: /redo works after /undo, until the next turn starts")
		}
		target = *record.Redo
	} else {
		found := false
		for i := len(record.Turns) - 1; i >= 0 && !found; i-- {
			point := record.Turns[i]
			if request.TurnID != "" && point.Turn == request.TurnID ||
				request.TurnID == "" && (request.ThreadID == "" || point.Thread == request.ThreadID) {
				target, found = point, true
			}
		}
		if !found {
			return chatUndoResult{}, errors.New("no checkpoint was recorded before that turn; Jara records one as each turn starts in this session")
		}
	}
	now, err := repo.Look()
	if err != nil {
		return chatUndoResult{}, err
	}
	if request.Redo && target.After != "" && now.Tree != target.After && !request.Force {
		return chatUndoResult{}, errors.New("files changed since /undo, and /redo would overwrite them; /redo force puts the files back anyway")
	}
	var before checkpoint.Snapshot
	if !request.Redo {
		// Kept so /redo can come back here.
		if before, err = repo.Commit(now, "Jara: before /undo"); err != nil {
			return chatUndoResult{}, err
		}
	}
	result, err := restoreChatUndoPoint(repo, target.Commit, now.Tree)
	if err != nil {
		return result, err
	}
	result.HeadMoved = target.Head != now.Head
	if request.Redo {
		_, _ = repo.Git("update-ref", "-d", chatUndoRedoRef)
		record.Redo = nil
	} else {
		after, lookErr := repo.Look()
		if _, refErr := repo.Git("update-ref", chatUndoRedoRef, before.Commit); refErr == nil && lookErr == nil {
			record.Redo = &chatUndoPoint{Commit: before.Commit, Head: before.Head, Ref: chatUndoRedoRef, At: time.Now().UnixMilli(), After: after.Tree}
		}
	}
	u.save(record)
	return result, nil
}
