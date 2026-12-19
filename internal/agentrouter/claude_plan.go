package agentrouter

// Claude Code keeps its task list with the TodoWrite tool; the interface
// shows Codex's plan updates (turn/plan/updated), so the router reports
// each TodoWrite as one: the steps in order, each pending, inProgress or
// completed.

func claudeTodoPlan(input map[string]any) []map[string]any {
	todos, _ := input["todos"].([]any)
	plan := make([]map[string]any, 0, len(todos))
	for _, raw := range todos {
		todo, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		step := stringField(todo, "content", "activeForm")
		if step == "" {
			continue
		}
		status := "pending"
		switch stringField(todo, "status") {
		case "in_progress":
			status = "inProgress"
		case "completed":
			status = "completed"
		}
		plan = append(plan, map[string]any{"step": step, "status": status})
	}
	return plan
}

func (s *claudeSession) reportPlan(input map[string]any) {
	if s.turnID == "" {
		return
	}
	s.r.notify("turn/plan/updated", map[string]any{"threadId": s.thread.ID, "turnId": s.turnID, "explanation": nil, "plan": claudeTodoPlan(input)})
}

// claudeContextBreakdown is the context in Codex's token usage shape:
// input counts all prompt tokens, cached those read from the prompt cache.
// Claude Code reports no reasoning tokens apart from output.
func claudeContextBreakdown(total int64, usage claudeUsage) map[string]any {
	return map[string]any{"totalTokens": total, "inputTokens": usage.Input + usage.CacheRead + usage.CacheCreation,
		"cachedInputTokens": usage.CacheRead, "outputTokens": usage.Output}
}
