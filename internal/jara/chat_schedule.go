package jara

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
)

const chatScheduleUsage = "Usage: /schedule in DURATION PROMPT | /schedule at TIME PROMPT | /schedule (the menu) | /schedule cancel ID | /schedule agents [on|off]\nExamples: /schedule in 30m summarize the open issues; /schedule at 9:00 check the deployment; /schedule at tomorrow 2pm …\n"

func isChatScheduleCommand(line string) bool {
	return line == "/schedule" || strings.HasPrefix(line, "/schedule ") || strings.HasPrefix(line, "/schedule\t")
}

func chatScheduleRequest(method string) bool {
	switch method {
	case "jara/schedule/create", "jara/schedule/list", "jara/schedule/cancel":
		return true
	default:
		return chatLaterRequest(method)
	}
}

func (u *chatUI) runChatScheduleCommand(line string) error {
	if !u.persistentSession {
		u.print("Scheduled prompts require a persistent Jara session.\n" + chatScheduleUsage + u.schedulePrompt())
		return nil
	}
	args := strings.TrimSpace(strings.TrimPrefix(line, "/schedule"))
	if args == "" && chatUIIsInteractive(u) {
		return u.requestWithAction("jara/schedule/list", map[string]any{}, "menu")
	}
	if args == "" || args == "list" {
		return u.requestWithAction("jara/schedule/list", map[string]any{}, "list")
	}
	if strings.HasPrefix(args, "cancel ") || strings.HasPrefix(args, "cancel\t") {
		id := strings.TrimSpace(args[len("cancel"):])
		if id == "" || strings.ContainsAny(id, " \t\r\n") {
			u.print(chatScheduleUsage + u.schedulePrompt())
			return nil
		}
		return u.requestWithAction("jara/schedule/cancel", map[string]string{"id": id}, "cancel")
	}
	if word, set, _ := strings.Cut(strings.Join(strings.Fields(args), " "), " "); word == "agents" && (set == "" || set == "on" || set == "off") {
		return u.requestWithAction(chatLaterAgentsMethod, map[string]string{"set": set}, "agents")
	}
	mode, rest, ok := takeChatScheduleToken(args)
	if !ok {
		u.print(chatScheduleUsage + u.schedulePrompt())
		return nil
	}
	var runAt time.Time
	var prompt string
	switch mode {
	case "in":
		var value string
		value, prompt, _ = takeChatScheduleToken(rest)
		duration, valid := parseChatScheduleIn(value)
		if !valid || duration > 365*24*time.Hour {
			u.print("Give a positive duration up to a year, such as 30m, 1h30m or 2d.\n" + chatScheduleUsage + u.schedulePrompt())
			return nil
		}
		runAt = time.Now().Add(duration)
	case "at":
		var valid bool
		if runAt, prompt, valid = parseChatScheduleAt(rest, time.Now()); !valid {
			u.print("Give a time such as 9:00, 2pm, tomorrow 9am or 2026-11-06 09:00.\n" + u.schedulePrompt())
			return nil
		}
	default:
		u.print(chatScheduleUsage + u.schedulePrompt())
		return nil
	}
	if prompt = strings.TrimSpace(prompt); prompt == "" {
		u.print("Add the prompt to send after the time.\n" + chatScheduleUsage + u.schedulePrompt())
		return nil
	}
	if !u.threadReady || u.thread == "" {
		u.print("No conversation is open. Use /resume ID or /new first.\n" + u.schedulePrompt())
		return nil
	}
	if len(prompt) > maxBackgroundPrompt {
		u.print("Scheduled prompt exceeds 64 KiB.\n" + u.schedulePrompt())
		return nil
	}
	return u.requestWithAction("jara/schedule/create", map[string]any{
		"threadId": u.thread,
		"prompt":   prompt,
		"runAt":    runAt,
	}, "create")
}

func takeChatScheduleToken(value string) (string, string, bool) {
	value = strings.TrimLeftFunc(value, unicode.IsSpace)
	if value == "" {
		return "", "", false
	}
	for index, r := range value {
		if unicode.IsSpace(r) {
			return value[:index], strings.TrimSpace(value[index:]), true
		}
	}
	return value, "", false
}

func (u *chatUI) schedulePrompt() string {
	if u.composing {
		return "Compose> "
	}
	return "You> "
}

func (u *chatUI) acceptChatScheduleResponse(message appMessage, action string) error {
	var response struct {
		Schedule  chatSchedule   `json:"schedule"`
		Schedules []chatSchedule `json:"schedules"`
		On        bool           `json:"on"` // agents may set follow-ups
	}
	if err := json.Unmarshal(message.Result, &response); err != nil {
		return err
	}
	var output string
	switch action {
	case "menu", "menu-refresh":
		u.scheduled = response.Schedules
		if action == "menu" {
			u.pickerRequested = "schedule"
		}
		return nil
	case "menu-cancel": // the menu shows the list without it
		return u.requestWithAction("jara/schedule/list", map[string]any{}, "menu-refresh")
	case "create":
		output = fmt.Sprintf("Scheduled %s for %s.\nPrompt: %s\n", response.Schedule.ID, response.Schedule.RunAt.Local().Format("2006-01-02 15:04 MST"), compactScheduledPrompt(response.Schedule.Prompt))
	case "agents":
		output = "Agents may not set follow-ups in this workspace. /schedule agents on allows it.\n"
		if response.On {
			output = "Agents may set themselves a follow-up in this workspace. /schedule agents off stops that and cancels the waiting one.\n"
		}
	case "cancel":
		output = "Canceled scheduled prompt " + response.Schedule.ID + ".\n"
	case "list":
		if len(response.Schedules) == 0 {
			output = "No scheduled prompts.\n"
		} else {
			var b strings.Builder
			for _, job := range response.Schedules {
				fmt.Fprintf(&b, "%s  %s  %s  %s\n", job.ID, job.Status, job.RunAt.Local().Format("2006-01-02 15:04 MST"), job.byAgent()+compactScheduledPrompt(job.Prompt))
				if job.Status == "pending" && !job.WaitUntil.IsZero() {
					b.WriteString("  Waiting: " + chatQueueWaits(job.WaitUntil, time.Now()) + "\n")
				}
				if job.Error != "" {
					fmt.Fprintf(&b, "  Error: %s\n", job.Error)
				}
			}
			output = b.String()
		}
	default:
		return fmt.Errorf("unknown scheduled prompt action %q", action)
	}
	u.print("\n" + output + u.schedulePrompt())
	return nil
}

func compactScheduledPrompt(prompt string) string {
	prompt = strings.Join(strings.Fields(prompt), " ")
	runes := []rune(prompt)
	if len(runes) > 96 {
		return string(runes[:93]) + "..."
	}
	return prompt
}
