package jara

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const chatScheduleLimit = 50

type chatSchedule struct {
	ID        string    `json:"id"`
	ThreadID  string    `json:"threadId"`
	Prompt    string    `json:"prompt"`
	RunAt     time.Time `json:"runAt"`
	CreatedAt time.Time `json:"createdAt"`
	Status    string    `json:"status"`
	TurnID    string    `json:"turnId,omitempty"`
	Error     string    `json:"error,omitempty"`
	Queued    bool      `json:"queued,omitempty"` // a queued prompt, run when idle
	// Images are data URLs sent with the prompt, kept until it has run.
	Images []string `json:"images,omitempty"`
	// WaitUntil, when set, holds its conversation's prompts for a usage
	// limit; see chat_schedule_limits.go.
	WaitUntil time.Time `json:"waitUntil,omitzero"`
	// Limits counts the times this prompt met a usage limit, and Interrupted
	// says its turn had begun by then.
	Limits      int  `json:"limits,omitempty"`
	Interrupted bool `json:"interrupted,omitempty"`
	// Agent marks a follow-up the agent set itself, the Chain-th since the
	// user last wrote; see chat_schedule_later.go.
	Agent bool `json:"agent,omitempty"`
	Chain int  `json:"chain,omitempty"`
}

type chatScheduleManager struct {
	mu        sync.Mutex
	path      string
	jobs      []chatSchedule
	activeID  string
	requestID string
	onQueue   func([]byte) // broadcasts jara/queue/updated
	onPrompt  func([]byte) // broadcasts jara/prompt/started
	// onStart runs just before a prompt is sent, as request requestID, to
	// start a turn in thread.
	onStart func(thread, requestID string)
	limits  chatScheduleLimits
}

func newChatScheduleManager(path string) (*chatScheduleManager, error) {
	m := &chatScheduleManager{path: path}
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("schedule store is not a regular file")
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil, readErr
		}
		if err = json.Unmarshal(data, &m.jobs); err != nil {
			return nil, fmt.Errorf("read scheduled prompts: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	changed := false
	for i := range m.jobs {
		if m.jobs[i].Status == "running" {
			m.jobs[i].Status = "failed"
			m.jobs[i].Error = "Jara restarted while this prompt was running; check the conversation before scheduling it again."
			m.jobs[i].TurnID = ""
			changed = true
		}
	}
	if changed {
		if err := m.saveLocked(); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func (m *chatScheduleManager) handleClientRequest(method string, params json.RawMessage, currentThread string) (any, error) {
	switch method {
	case "jara/schedule/create":
		var request struct {
			ThreadID string    `json:"threadId"`
			Prompt   string    `json:"prompt"`
			RunAt    time.Time `json:"runAt"`
		}
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, fmt.Errorf("invalid schedule request: %w", err)
		}
		if request.ThreadID == "" || request.ThreadID != currentThread {
			return nil, fmt.Errorf("the conversation changed; retry /schedule in this conversation")
		}
		job, err := m.add(request.ThreadID, request.Prompt, request.RunAt)
		if err != nil {
			return nil, err
		}
		m.userWrote(currentThread)
		return map[string]any{"schedule": job}, nil
	case "jara/schedule/list":
		return map[string]any{"schedules": m.list(currentThread)}, nil
	case "jara/schedule/cancel":
		var request struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, fmt.Errorf("invalid schedule cancellation: %w", err)
		}
		job, err := m.cancel(request.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"schedule": job}, nil
	default:
		if chatLaterRequest(method) {
			return m.handleLaterRequest(method, params, currentThread)
		}
		if chatQueueRequest(method) {
			return m.handleQueueRequest(method, params, currentThread)
		}
		return nil, fmt.Errorf("unsupported Jara schedule operation")
	}
}

func (m *chatScheduleManager) add(threadID, prompt string, runAt time.Time) (chatSchedule, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return chatSchedule{}, fmt.Errorf("scheduled prompt cannot be empty")
	}
	if len(prompt) > maxBackgroundPrompt {
		return chatSchedule{}, fmt.Errorf("scheduled prompt exceeds 64 KiB")
	}
	now := time.Now()
	if !runAt.After(now) || runAt.After(now.AddDate(1, 0, 0)) {
		return chatSchedule{}, fmt.Errorf("schedule time must be in the future and within one year")
	}
	job := chatSchedule{
		ID: newChatScheduleID(), ThreadID: threadID,
		Prompt: prompt, RunAt: runAt, CreatedAt: now, Status: "pending",
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	pending := 0
	for _, existing := range m.jobs {
		if existing.Status == "pending" && !existing.Queued {
			pending++
		}
	}
	if pending >= chatScheduleLimit {
		return chatSchedule{}, fmt.Errorf("this workspace already has %d pending scheduled prompts", chatScheduleLimit)
	}
	m.pruneFinishedLocked()
	m.jobs = append(m.jobs, job)
	if err := m.saveLocked(); err != nil {
		m.jobs = m.jobs[:len(m.jobs)-1]
		return chatSchedule{}, err
	}
	return job, nil
}

func (m *chatScheduleManager) list(threadID string) []chatSchedule {
	m.mu.Lock()
	defer m.mu.Unlock()
	var jobs []chatSchedule
	for _, job := range m.jobs {
		if !job.Queued && (threadID == "" || job.ThreadID == threadID) {
			jobs = append(jobs, job)
		}
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].RunAt.Before(jobs[j].RunAt) })
	return jobs
}

func (m *chatScheduleManager) cancel(id string) (chatSchedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.jobs {
		if m.jobs[i].ID != id {
			continue
		}
		if m.jobs[i].Status != "pending" {
			return chatSchedule{}, fmt.Errorf("schedule %s is %s and cannot be canceled", id, m.jobs[i].Status)
		}
		m.jobs[i].Status = "canceled"
		if err := m.saveLocked(); err != nil {
			m.jobs[i].Status = "pending"
			return chatSchedule{}, err
		}
		return m.jobs[i], nil
	}
	return chatSchedule{}, fmt.Errorf("no scheduled prompt has ID %s", id)
}

func (m *chatScheduleManager) cancelPending() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	changed := false
	for i := range m.jobs {
		if m.jobs[i].Status == "pending" {
			m.jobs[i].Status = "canceled"
			changed = true
		}
	}
	if changed {
		return m.saveLocked()
	}
	return nil
}

func (m *chatScheduleManager) hasPending() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, job := range m.jobs {
		if job.Status == "pending" || job.Status == "running" {
			return true
		}
	}
	return false
}

func (m *chatScheduleManager) running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeID != ""
}

func (m *chatScheduleManager) startDue(input io.Writer, inputMu *sync.Mutex, busy func() bool) error {
	if busy() {
		return nil
	}
	m.mu.Lock()
	if m.activeID != "" {
		m.mu.Unlock()
		return nil
	}
	now := time.Now()
	index := -1
	for i := range m.jobs {
		if m.jobs[i].Status == "pending" && m.heldLocked(m.jobs[i].ThreadID) == nil && !m.jobs[i].RunAt.After(now) && (index < 0 || m.jobs[i].RunAt.Before(m.jobs[index].RunAt)) {
			index = i
		}
	}
	if index < 0 {
		m.mu.Unlock()
		return nil
	}
	job := &m.jobs[index]
	job.Status = "running"
	job.Error = ""
	m.activeID = job.ID
	m.requestID = "jara-schedule-start-" + job.ID
	message, err := json.Marshal(map[string]any{
		"id": m.requestID, "method": "turn/start",
		"params": map[string]any{
			"threadId": job.ThreadID,
			"input":    chatPromptInput(job.sentPrompt(), job.Images),
			"summary":  "concise",
		},
	})
	if err == nil {
		err = m.saveLocked()
	}
	requestID, queued, thread := m.requestID, job.Queued, job.ThreadID
	started, _ := json.Marshal(map[string]any{"method": "jara/prompt/started", "params": map[string]any{"threadId": job.ThreadID, "prompt": job.shownPrompt()}})
	if err != nil {
		job.Status = "failed"
		job.Error = err.Error()
		m.activeID, m.requestID = "", ""
		_ = m.saveLocked()
		m.mu.Unlock()
		return err
	}
	m.mu.Unlock()
	if queued {
		m.notifyQueue() // it left the queue
	}
	inputMu.Lock()
	if busy() {
		inputMu.Unlock()
		return m.deferStart(requestID)
	}
	if m.onStart != nil {
		m.onStart(thread, requestID) // before the turn's own events can arrive
	}
	if m.onPrompt != nil {
		// Windows show it as the user's prompt. It goes out before the
		// request so turn/started cannot overtake it and give its turn ID to
		// the previous prompt.
		m.onPrompt(started)
	}
	_, err = input.Write(append(message, '\n'))
	inputMu.Unlock()
	if err != nil {
		m.finishFailed(requestID, err.Error())
	}
	return err
}

func (m *chatScheduleManager) deferStart(requestID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if requestID != m.requestID {
		return nil
	}
	if job := m.activeJobLocked(); job != nil {
		job.Status = "pending"
		job.Error = ""
	}
	m.activeID, m.requestID = "", ""
	return m.saveLocked()
}

func (m *chatScheduleManager) handleAppMessage(message appMessage) {
	m.mu.Lock()
	m.limitMessageLocked(message)
	m.promptMessageLocked(message)
	news := m.limits.takeNews()
	m.mu.Unlock()
	m.tellLimits(news)
}

// promptMessageLocked follows the turn of the running prompt.
func (m *chatScheduleManager) promptMessageLocked(message appMessage) {
	if m.activeID == "" {
		return
	}
	if len(message.ID) > 0 && message.Method == "" && string(message.ID) == fmt.Sprintf("%q", m.requestID) {
		job := m.activeJobLocked()
		if job == nil {
			return
		}
		if message.Error != nil {
			if chatCrunchIsUsageLimit(message.Error.Data, message.Error.Message) {
				m.holdLocked(job)
			} else {
				job.Status = "failed"
				job.Error = chatText(message.Error.Message)
			}
			m.activeID, m.requestID = "", ""
			_ = m.saveLocked()
			return
		}
		var response struct {
			Turn struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		if json.Unmarshal(message.Result, &response) != nil || response.Turn.ID == "" {
			job.Status = "failed"
			job.Error = "Codex did not return a turn ID"
			m.activeID, m.requestID = "", ""
			_ = m.saveLocked()
			return
		}
		job.TurnID = response.Turn.ID
		_ = m.saveLocked()
		return
	}
	if message.Method != "turn/started" && message.Method != "turn/completed" {
		return
	}
	var event struct {
		ThreadID string `json:"threadId"`
		Turn     struct {
			ID     string           `json:"id"`
			Status string           `json:"status"`
			Error  *chatTurnFailure `json:"error"`
		} `json:"turn"`
	}
	if json.Unmarshal(message.Params, &event) != nil {
		return
	}
	job := m.activeJobLocked()
	if job == nil {
		return
	}
	// The turn's events can arrive before the turn/start response names it.
	if job.TurnID == "" && m.requestID != "" && event.Turn.ID != "" && (event.ThreadID == "" || event.ThreadID == job.ThreadID) {
		job.TurnID = event.Turn.ID
	}
	if message.Method != "turn/completed" || job.TurnID == "" || job.TurnID != event.Turn.ID {
		return
	}
	switch {
	case event.Turn.Status == "completed":
		job.Status = "completed"
	case event.Turn.Error.usageLimit():
		job.Interrupted = true
		m.holdLocked(job)
	default:
		job.Status = "failed"
		job.Error = "scheduled turn ended with status " + event.Turn.Status
	}
	job.TurnID = ""
	m.activeID, m.requestID = "", ""
	_ = m.saveLocked()
}

func (m *chatScheduleManager) activeJobLocked() *chatSchedule {
	for i := range m.jobs {
		if m.jobs[i].ID == m.activeID {
			return &m.jobs[i]
		}
	}
	return nil
}

func (m *chatScheduleManager) finishFailed(requestID, detail string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if requestID != m.requestID {
		return
	}
	if job := m.activeJobLocked(); job != nil {
		job.Status = "failed"
		job.Error = chatText(detail)
	}
	m.activeID, m.requestID = "", ""
	_ = m.saveLocked()
}

// chatFinishedJobsKept bounds the finished prompts kept for /schedule list.
const chatFinishedJobsKept = 50

// pruneFinishedLocked drops all but the latest finished jobs, so the store
// does not grow with every prompt ever queued. Call it only where no pointer
// into m.jobs is held.
func (m *chatScheduleManager) pruneFinishedLocked() {
	finished := 0
	for _, job := range m.jobs {
		if job.Status != "pending" && job.Status != "running" {
			finished++
		}
	}
	drop := finished - chatFinishedJobsKept
	if drop <= 0 {
		return
	}
	kept := m.jobs[:0]
	for _, job := range m.jobs {
		if drop > 0 && job.Status != "pending" && job.Status != "running" {
			drop--
			continue
		}
		kept = append(kept, job)
	}
	clear(m.jobs[len(kept):])
	m.jobs = kept
}

func (m *chatScheduleManager) saveLocked() error {
	for i := range m.jobs {
		if m.jobs[i].Status != "pending" && m.jobs[i].Status != "running" {
			m.jobs[i].Images = nil // only waiting prompts need them
		}
	}
	data, err := json.MarshalIndent(m.jobs, "", "  ")
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(m.path), ".chat-schedules-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err = temp.Chmod(0600); err == nil {
		_, err = temp.Write(data)
	}
	if err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tempPath, m.path)
}
