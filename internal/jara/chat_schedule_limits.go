package jara

import (
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"

	"krystof.liskovec/jara/internal/protocol"
)

// A prompt whose turn meets a usage limit goes back to waiting, and holds
// its conversation's other queued and scheduled prompts: each would only
// fail the same way. The session asks the agent when the limit resets, and
// again then; once it is over, the prompt continues where it stopped and
// the others follow. The hold is a job's WaitUntil, so it is kept with the
// jobs and moves with them to another machine.

// chatLimitRecheck is the least time between two questions about a limit,
// except when something shows it may be over.
const chatLimitRecheck = time.Minute

// chatLimitUnknown is the wait when the agent cannot say when it resets.
const chatLimitUnknown = 15 * time.Minute

type chatScheduleLimits struct {
	requestID string // the question the agent has not answered
	jobID     string // whose hold it is about
	askedAt   time.Time
	sequence  int
	told      time.Time // the reset the windows were told last
	changed   bool      // the windows' queue view is out of date
	notice    string
	onWait    func(message string) // tells the attached windows
}

type chatTurnFailure struct {
	Message        string          `json:"message"`
	CodexErrorInfo json.RawMessage `json:"codexErrorInfo"`
}

func (f *chatTurnFailure) usageLimit() bool {
	return f != nil && chatCrunchIsUsageLimit(f.CodexErrorInfo, f.Message)
}

// sentPrompt is what the job's turn is started with: its prompt, or for one
// a limit interrupted, the request to finish it.
func (job *chatSchedule) sentPrompt() string {
	if job.Interrupted {
		return crunchContinuationPrompt(chatCrunchJob{Prompt: job.shownPrompt()})
	}
	return job.shownPrompt()
}

// heldLocked is the job holding thread's prompts, or nil. A canceled job
// still holds the others.
func (m *chatScheduleManager) heldLocked(thread string) *chatSchedule {
	for i := range m.jobs {
		if m.jobs[i].ThreadID == thread && !m.jobs[i].WaitUntil.IsZero() {
			return &m.jobs[i]
		}
	}
	return nil
}

// holdLocked puts job back to waiting for the usage limit it met. The first
// time the agent is asked about it at once; when the agent sees no limit
// but the prompt meets it again, longer and longer after.
func (m *chatScheduleManager) holdLocked(job *chatSchedule) {
	job.Status, job.Error, job.TurnID = "pending", "", ""
	job.Limits++
	wait := time.Duration(0)
	if job.Limits > 1 {
		wait = min(chatLimitUnknown, chatLimitRecheck<<min(job.Limits-2, 10))
	}
	job.WaitUntil = time.Now().Add(wait)
	m.limits.changed = true
}

// limitMessageLocked follows what tells about usage limits: the answer to
// the session's question, changes of the limits or the model, and the turns
// the user starts.
func (m *chatScheduleManager) limitMessageLocked(message appMessage) {
	if m.limits.requestID != "" && message.Method == "" && string(message.ID) == quoteCrunchID(m.limits.requestID) {
		m.limitAnsweredLocked(message)
		return
	}
	switch message.Method {
	case "account/rateLimits/updated":
		if time.Since(m.limits.askedAt) < chatLimitRecheck {
			return
		}
		for i := range m.jobs {
			if m.jobs[i].Limits < 2 {
				m.recheckLocked(&m.jobs[i])
			}
		}
	case protocol.TurnSelectionUpdated: // another model may have another limit
		var update protocol.TurnSelectionUpdate
		if json.Unmarshal(message.Params, &update) == nil {
			m.recheckLocked(m.heldLocked(update.ThreadID))
		}
	case "turn/completed":
		var event struct {
			ThreadID string `json:"threadId"`
			Turn     struct {
				Status string           `json:"status"`
				Error  *chatTurnFailure `json:"error"`
			} `json:"turn"`
		}
		if m.activeID != "" || json.Unmarshal(message.Params, &event) != nil || event.ThreadID == "" {
			return // the running prompt's own turn is followed as such
		}
		held := m.heldLocked(event.ThreadID)
		switch {
		case held != nil && event.Turn.Status == "completed":
			m.recheckLocked(held)
		case held == nil && event.Turn.Error.usageLimit():
			// The user's turn met the limit: the prompts after it wait.
			for i := range m.jobs {
				if m.jobs[i].Status == "pending" && m.jobs[i].ThreadID == event.ThreadID {
					m.jobs[i].WaitUntil = time.Now()
					m.limits.changed = true
					_ = m.saveLocked()
					return
				}
			}
		}
	}
}

// recheckLocked asks about the limit job waits for at the next tick.
func (m *chatScheduleManager) recheckLocked(job *chatSchedule) {
	if now := time.Now(); job != nil && job.WaitUntil.After(now) {
		job.WaitUntil = now
	}
}

func (m *chatScheduleManager) limitAnsweredLocked(message appMessage) {
	id := m.limits.jobID
	m.limits.requestID, m.limits.jobID = "", ""
	for i := range m.jobs {
		job := &m.jobs[i]
		if job.ID != id || job.WaitUntil.IsZero() {
			continue
		}
		now := time.Now()
		blocked, reset, err := false, time.Time{}, error(nil)
		if message.Error == nil {
			blocked, reset, err = chatCrunchRateLimitState(message.Result, now)
		}
		switch {
		case message.Error != nil || err != nil:
			job.WaitUntil = now.Add(chatLimitUnknown)
		case blocked:
			job.WaitUntil = reset
			if reset.Sub(m.limits.told).Abs() > time.Minute {
				m.limits.told = reset
				m.limits.notice = "The usage limit is reached. This conversation's waiting prompts continue when it resets, in about " +
					chatLimitWait(reset.Sub(now)) + "."
			}
		default:
			job.WaitUntil = time.Time{}
		}
		m.limits.changed = true
		_ = m.saveLocked()
		return
	}
}

// chatLimitWait formats how long a limit lasts, in minutes: "2h 5m".
func chatLimitWait(d time.Duration) string {
	minutes := int((d + time.Minute - 1) / time.Minute)
	if minutes < 60 {
		return fmt.Sprintf("%dm", minutes)
	}
	if minutes < 48*60 {
		return fmt.Sprintf("%dh %dm", minutes/60, minutes%60)
	}
	return fmt.Sprintf("%d days", (minutes+12*60)/(24*60))
}

// checkLimits asks the agent about a limit whose wait is over, while
// prompts wait for it.
func (m *chatScheduleManager) checkLimits(input io.Writer, inputMu *sync.Mutex, busy func() bool) error {
	if busy() {
		return nil
	}
	m.mu.Lock()
	now := time.Now()
	if m.activeID != "" || m.limits.requestID != "" && now.Sub(m.limits.askedAt) < chatLimitRecheck {
		m.mu.Unlock()
		return nil
	}
	var held *chatSchedule
	for i := range m.jobs {
		if m.jobs[i].Status != "pending" {
			continue
		}
		if job := m.heldLocked(m.jobs[i].ThreadID); job != nil && !job.WaitUntil.After(now) {
			held = job
			break
		}
	}
	if held == nil {
		m.mu.Unlock()
		return nil
	}
	m.limits.sequence++
	id, thread := fmt.Sprintf("jara-schedule-limits-%d", m.limits.sequence), held.ThreadID
	m.limits.requestID, m.limits.jobID, m.limits.askedAt = id, held.ID, now
	m.mu.Unlock()
	return writeCrunchMessage(input, inputMu, map[string]any{"id": id, "method": "account/rateLimits/read",
		"params": map[string]any{"threadId": thread}}) // the router answers per agent
}

type chatLimitNews struct {
	changed bool
	notice  string
}

func (l *chatScheduleLimits) takeNews() chatLimitNews {
	news := chatLimitNews{l.changed, l.notice}
	l.changed, l.notice = false, ""
	return news
}

// tellLimits tells the windows; the caller does not hold mu.
func (m *chatScheduleManager) tellLimits(news chatLimitNews) {
	if news.changed {
		m.notifyQueue()
	}
	if news.notice != "" && m.limits.onWait != nil {
		m.limits.onWait(news.notice)
	}
}
