package jara

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// continue_later lets the session's agent set itself a follow-up: a
// scheduled prompt in its conversation, such as "check the deploy in 20
// minutes". One waits at a time, and after chatLaterChain of them without a
// word from the user the agent has to stop.

const (
	chatLaterMethod       = "jara/schedule/later"
	chatLaterAgentsMethod = "jara/schedule/agents" // the user's setting
	chatLaterChain        = 10
	chatLaterMinutes      = 24 * 60
)

func chatLaterRequest(method string) bool {
	return method == chatLaterMethod || method == chatLaterAgentsMethod
}

func newChatScheduleID() string {
	id := make([]byte, 5)
	_, _ = rand.Read(id) // never fails
	return "sc-" + hex.EncodeToString(id)
}

// shownPrompt is the job's prompt as the agent and the windows get it: a
// follow-up says that the user did not write it.
func (job *chatSchedule) shownPrompt() string {
	if !job.Agent {
		return job.Prompt
	}
	return fmt.Sprintf("[Jara: this is the follow-up you set yourself at %s with continue_later. The user did not write it.]\n%s",
		job.CreatedAt.Local().Format("15:04"), job.Prompt)
}

func (job *chatSchedule) byAgent() string {
	if job.Agent {
		return "By the agent: "
	}
	return ""
}

func (m *chatScheduleManager) agentsFile() string {
	return strings.TrimSuffix(m.path, ".json") + ".agents.json"
}

func (m *chatScheduleManager) handleLaterRequest(method string, params json.RawMessage, thread string) (any, error) {
	var request struct {
		Prompt  string `json:"prompt"`
		Minutes int    `json:"minutes"`
		Set     string `json:"set"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, fmt.Errorf("invalid follow-up request: %w", err)
	}
	if method == chatLaterMethod {
		if !agentsMay(m.agentsFile()) {
			return nil, errors.New("the user turned follow-ups by agents off in this workspace; tell them what is left to check")
		}
		job, err := m.later(thread, request.Prompt, request.Minutes)
		return map[string]any{"schedule": job}, err
	}
	if request.Set != "" {
		if err := setAgentsMay(m.agentsFile(), request.Set == "on"); err != nil {
			return nil, err
		}
	}
	on := agentsMay(m.agentsFile())
	if !on {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.cancelLaterLocked("") > 0 {
			if err := m.saveLocked(); err != nil {
				return nil, err
			}
		}
	}
	return map[string]bool{"on": on}, nil
}

// later sets the agent's follow-up in thread, in place of one that waits.
func (m *chatScheduleManager) later(thread, prompt string, minutes int) (chatSchedule, error) {
	prompt = strings.TrimSpace(prompt)
	switch {
	case thread == "":
		return chatSchedule{}, errors.New("no conversation is open")
	case prompt == "":
		return chatSchedule{}, errors.New("say what to do then")
	case len(prompt) > maxBackgroundPrompt:
		return chatSchedule{}, errors.New("the prompt exceeds 64 KiB")
	case minutes < 1 || minutes > chatLaterMinutes:
		return chatSchedule{}, fmt.Errorf("in_minutes must be from 1 to %d", chatLaterMinutes)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	chain := 1
	for _, job := range m.jobs { // in the order they were set
		if !job.Agent || job.ThreadID != thread {
			continue
		}
		if chain = job.Chain + 1; job.Status == "pending" {
			chain = max(job.Chain, 1) // the new one takes its place
		}
	}
	if chain > chatLaterChain {
		return chatSchedule{}, fmt.Errorf("you followed up %d times without a word from the user; stop here and tell them where things stand", chatLaterChain)
	}
	before := slices.Clone(m.jobs)
	m.cancelLaterLocked(thread)
	m.pruneFinishedLocked()
	now := time.Now()
	job := chatSchedule{ID: newChatScheduleID(), ThreadID: thread, Prompt: prompt, RunAt: now.Add(time.Duration(minutes) * time.Minute),
		CreatedAt: now, Status: "pending", Agent: true, Chain: chain}
	m.jobs = append(m.jobs, job)
	if err := m.saveLocked(); err != nil {
		m.jobs = before
		return chatSchedule{}, err
	}
	return job, nil
}

// cancelLaterLocked cancels the waiting follow-ups in thread, or in every
// conversation, and counts them.
func (m *chatScheduleManager) cancelLaterLocked(thread string) int {
	count := 0
	for i := range m.jobs {
		if job := &m.jobs[i]; job.Agent && job.Status == "pending" && (thread == "" || job.ThreadID == thread) {
			job.Status = "canceled"
			count++
		}
	}
	return count
}

// userWrote starts the count of follow-ups in thread anew.
func (m *chatScheduleManager) userWrote(thread string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	changed := false
	for i := range m.jobs {
		if job := &m.jobs[i]; job.ThreadID == thread && job.Chain > 0 {
			job.Chain, changed = 0, true
		}
	}
	if changed {
		_ = m.saveLocked()
	}
}

func laterTool() map[string]any {
	return map[string]any{"name": "continue_later", "title": "Continue later",
		"description": "Set yourself a follow-up: after in_minutes, your prompt starts a new turn in this conversation, also when the user is away. " +
			"Use it to check on something that takes a while, such as a deploy, a CI run or a long job, instead of sleeping or polling; then end your turn, telling the user what you will check and when. " +
			fmt.Sprintf("One follow-up waits at a time: a new one replaces it. After %d without a word from the user you have to stop. ", chatLaterChain) +
			"Do not use it for work you can do now. The user sees it in /schedule and can cancel it.",
		"inputSchema": schema(map[string]any{
			"in_minutes": map[string]any{"type": "integer", "minimum": 1, "maximum": chatLaterMinutes, "description": "Minutes from now. Match it to how fast what you wait for changes."},
			"prompt":     map[string]any{"type": "string", "description": "What to do then: what to check, how, and what to do with each outcome."},
		}, "in_minutes", "prompt")}
}

func callLater(raw json.RawMessage) (string, error) {
	var args struct {
		Minutes int    `json:"in_minutes"`
		Prompt  string `json:"prompt"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	var result struct {
		Schedule chatSchedule `json:"schedule"`
	}
	if err := askSession(chatLaterMethod, map[string]any{"minutes": args.Minutes, "prompt": args.Prompt}, 30*time.Second, &result); err != nil {
		return "", err
	}
	return fmt.Sprintf("Follow-up %d of at most %d set for %s. It starts once this conversation is idle, so end your turn now.",
		result.Schedule.Chain, chatLaterChain, result.Schedule.RunAt.Local().Format("Mon 15:04")), nil
}
