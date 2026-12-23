package jara

import (
	"strconv"
	"strings"
	"time"
)

// /schedule takes times the way people say them: "in 30m", "in 2d",
// "at 9:00", "at 2pm", "at tomorrow 9am", "at 2026-11-06 09:00" or an
// RFC 3339 time. Bare /schedule opens a menu of the scheduled prompts,
// where Delete cancels one.

// parseChatScheduleIn reads a duration such as 30m, 1h30m or 2d.
func parseChatScheduleIn(value string) (time.Duration, bool) {
	if days, ok := strings.CutSuffix(value, "d"); ok {
		n, err := strconv.Atoi(days)
		return time.Duration(n) * 24 * time.Hour, err == nil && n > 0
	}
	duration, err := time.ParseDuration(value)
	return duration, err == nil && duration > 0
}

// parseChatScheduleAt reads the time at the start of rest and returns it
// with the prompt after it. A time of day without a date is the next one
// to come: today, or tomorrow once it has passed.
func parseChatScheduleAt(rest string, now time.Time) (at time.Time, prompt string, ok bool) {
	first, after, _ := takeChatScheduleToken(rest)
	second, afterSecond, _ := takeChatScheduleToken(after)
	if at, err := time.Parse(time.RFC3339, first); err == nil {
		return at, after, true
	}
	if day, err := time.ParseInLocation("2006-01-02", first, now.Location()); err == nil {
		if hour, minute, ok := parseChatClock(second); ok {
			return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, now.Location()), afterSecond, true
		}
		return time.Time{}, "", false
	}
	if strings.EqualFold(first, "tomorrow") {
		if hour, minute, ok := parseChatClock(second); ok {
			day := now.AddDate(0, 0, 1)
			return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, now.Location()), afterSecond, true
		}
		return time.Time{}, "", false
	}
	if hour, minute, ok := parseChatClock(first); ok {
		at := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
		if !at.After(now) {
			at = at.AddDate(0, 0, 1)
		}
		return at, after, true
	}
	return time.Time{}, "", false
}

// parseChatClock reads 9:00, 14:30, 9am, 2:30pm or 12pm.
func parseChatClock(value string) (hour, minute int, ok bool) {
	value = strings.ToLower(value)
	meridiem := ""
	for _, suffix := range []string{"am", "pm"} {
		if trimmed, found := strings.CutSuffix(value, suffix); found {
			value, meridiem = trimmed, suffix
		}
	}
	hours, minutes, hasMinutes := strings.Cut(value, ":")
	hour, err := strconv.Atoi(hours)
	if err != nil {
		return 0, 0, false
	}
	if hasMinutes {
		if minute, err = strconv.Atoi(minutes); err != nil || len(minutes) != 2 || minute > 59 {
			return 0, 0, false
		}
	} else if meridiem == "" {
		return 0, 0, false // a bare number is not a time
	}
	switch {
	case meridiem != "" && (hour < 1 || hour > 12):
		return 0, 0, false
	case meridiem == "am" && hour == 12:
		hour = 0
	case meridiem == "pm" && hour != 12:
		hour += 12
	}
	return hour, minute, hour >= 0 && hour < 24
}

func chatSchedulePickerChoices(u *chatUI, selected int) []chatCompletionChoice {
	if len(u.scheduled) == 0 {
		return []chatCompletionChoice{{Value: "No scheduled prompts", Description: "/schedule in 30m PROMPT or at 9:00 PROMPT · Esc closes"}}
	}
	choices := []chatCompletionChoice{{Value: "Scheduled prompts", Description: "Delete cancels one · Esc closes"}}
	for index, job := range u.scheduled {
		description := job.RunAt.Local().Format("Mon 15:04")
		if job.Status != "pending" {
			description += " · " + job.Status
		}
		if job.Status == "pending" && !job.WaitUntil.IsZero() {
			description += " · " + chatQueueWaits(job.WaitUntil, time.Now())
		}
		if job.Error != "" {
			description += " · " + compactChatSessionText(job.Error, 40)
		}
		choices = append(choices, chatCompletionChoice{Value: job.byAgent() + compactScheduledPrompt(job.Prompt), Description: description,
			Selected: index == selected, Index: index, Total: len(u.scheduled)})
	}
	return choices
}

// cancelScheduledEntry cancels the chosen scheduled prompt and keeps the
// menu open; the list comes back without it.
func (p *chatTerminalPicker) cancelScheduledEntry(u *chatUI) bool {
	if p.kind != "schedule" {
		return false
	}
	if p.selected < len(u.scheduled) && u.scheduled[p.selected].Status == "pending" {
		_ = u.requestWithAction("jara/schedule/cancel", map[string]string{"id": u.scheduled[p.selected].ID}, "menu-cancel")
	}
	return true
}
