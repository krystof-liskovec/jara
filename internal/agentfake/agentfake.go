// Package agentfake turns a test binary into fake agent CLIs: with
// JARA_FAKE_AGENT=1 it acts as `claude` (stream-json, or a one-shot side
// question) or `codex app-server`, logging what it received to JARA_FAKE_LOG.
// Test suites call ServeIfRequested from TestMain.
package agentfake

import (
	"bufio"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ServeIfRequested runs the fake agent the arguments ask for and exits when
// JARA_FAKE_AGENT=1; otherwise it returns.
func ServeIfRequested() {
	if os.Getenv("JARA_FAKE_AGENT") != "1" {
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("fake-agent " + cmp.Or(os.Getenv("JARA_FAKE_AGENT_VERSION"), "0.0.0"))
		os.Exit(0)
	}
	if slices.Contains(os.Args, "--no-session-persistence") && slices.Contains(os.Args, "--input-format") {
		fakeClaudeModels()
	} else if slices.Contains(os.Args, "--no-session-persistence") {
		question, _ := io.ReadAll(os.Stdin)
		Log("claude-btw", strings.Join(os.Args[1:], " ")+"|"+string(question))
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "result", "result": "claude btw: " + string(question)})
	} else if slices.Contains(os.Args, "--input-format") {
		fakeClaude()
	} else {
		fakeCodex()
	}
	os.Exit(0)
}

func Log(kind, text string) {
	file, err := os.OpenFile(os.Getenv("JARA_FAKE_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer file.Close()
	data, _ := json.Marshal(map[string]string{"kind": kind, "text": text})
	fmt.Fprintf(file, "%s\n", data)
}

// fakeClaudeModels introduces itself as Claude Code does, with its models.
func fakeClaudeModels() {
	_, _ = io.ReadAll(os.Stdin)
	Log("claude-models", "")
	model := func(value, resolved string, efforts ...string) any {
		return map[string]any{"value": value, "resolvedModel": resolved, "supportedEffortLevels": efforts}
	}
	models := []any{model("default", "claude-opus-5-6", "low", "medium", "high", "xhigh", "max"),
		model("opus", "claude-opus-5-6", "low", "medium", "high", "xhigh", "max"), model("haiku", "claude-haiku-5-5", "low", "medium", "high"),
		model("claude-opus-5-6", "claude-opus-5-6", "low"), model("claude-opus-5-5", "claude-opus-5-5", "low", "medium", "high", "max"),
		model("claude-haiku-4-5-20251001", "claude-haiku-4-5-20251001")}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success",
		"request_id": "jara-models", "response": map[string]any{"models": models}}})
}

func fakeClaude() {
	Log("claude-args", strings.Join(os.Args[1:], " "))
	logClaudeLogin()
	out := json.NewEncoder(os.Stdout)
	emit := func(v any) { _ = out.Encode(v) }
	text := func(s string) {
		emit(map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_start", "content_block": map[string]any{"type": "text"}}})
		emit(map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": s}}})
		emit(map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_stop"}})
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 8<<20)
	next := func() map[string]any {
		if !scanner.Scan() {
			os.Exit(0)
		}
		var message map[string]any
		_ = json.Unmarshal(scanner.Bytes(), &message)
		return message
	}
	continuations := 0
	for {
		message := next()
		switch message["type"] {
		case "control_request":
			request := message["request"].(map[string]any)
			Log("claude-control", fmt.Sprint(request["subtype"], " ", request["model"], request["mode"]))
			emit(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": message["request_id"]}})
			continue
		case "user":
		default:
			continue
		}
		content := message["message"].(map[string]any)["content"].([]any)
		prompt := content[0].(map[string]any)["text"].(string)
		Log("claude-prompt", prompt)
		if len(content) > 1 {
			Log("claude-image", fmt.Sprint(content[1].(map[string]any)["source"].(map[string]any)["media_type"]))
		}
		switch {
		case strings.Contains(prompt, "EDIT"):
			input := map[string]any{"file_path": "/w/app.txt", "old_string": "beta", "new_string": "BETA"}
			emit(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Edit", "input": input}}}})
			emit(map[string]any{"type": "control_request", "request_id": "perm-1", "request": map[string]any{"subtype": "can_use_tool", "tool_name": "Edit", "input": input, "tool_use_id": "toolu_1", "description": "app.txt"}})
			var answer map[string]any
			for answer == nil || answer["type"] != "control_response" {
				answer = next()
			}
			behavior := answer["response"].(map[string]any)["response"].(map[string]any)["behavior"]
			Log("claude-permission", fmt.Sprint(behavior))
			result := map[string]any{"filePath": "/w/app.txt", "structuredPatch": []any{map[string]any{"oldStart": 1, "oldLines": 2, "newStart": 1, "newLines": 2, "lines": []string{" alpha", "-beta", "+BETA"}}}}
			emit(map[string]any{"type": "user", "message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": "updated"}}}, "tool_use_result": result})
			text("edited")
			emit(map[string]any{"type": "result", "subtype": "success"})
		case strings.Contains(prompt, "ASK"):
			input := map[string]any{"questions": []any{
				map[string]any{"question": "Which database?", "header": "DB", "multiSelect": false, "options": []any{map[string]any{"label": "Postgres", "description": "relational"}, map[string]any{"label": "SQLite"}}},
				map[string]any{"question": "Which extras?", "header": "Extras", "multiSelect": true, "options": []any{map[string]any{"label": "Cache"}, map[string]any{"label": "Search"}}},
			}}
			emit(map[string]any{"type": "control_request", "request_id": "ask-1", "request": map[string]any{"subtype": "can_use_tool", "tool_name": "AskUserQuestion", "input": input, "tool_use_id": "toolu_ask"}})
			var answer map[string]any
			for answer == nil || answer["type"] != "control_response" {
				answer = next()
			}
			encoded, _ := json.Marshal(answer["response"].(map[string]any)["response"])
			Log("claude-question", string(encoded))
			text("answered")
			emit(map[string]any{"type": "result", "subtype": "success"})
		case strings.Contains(prompt, "SUBAGENT"):
			Log("claude-forward-subagents", os.Getenv("CLAUDE_CODE_FORWARD_SUBAGENT_TEXT"))
			parent := "toolu_task"
			emit(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": parent, "name": "Task",
				"input": map[string]any{"description": "Find tests", "prompt": "List the test files", "subagent_type": "Explore"}}}}})
			emit(map[string]any{"type": "user", "parent_tool_use_id": parent, "message": map[string]any{"content": "List the test files"}})
			emit(map[string]any{"type": "assistant", "parent_tool_use_id": parent, "agent_id": "a1b2", "message": map[string]any{"content": []any{
				map[string]any{"type": "text", "text": "Looking for tests."},
				map[string]any{"type": "tool_use", "id": "toolu_ls", "name": "Bash", "input": map[string]any{"command": "ls *_test.go"}}}}})
			emit(map[string]any{"type": "user", "parent_tool_use_id": parent, "message": map[string]any{"content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "toolu_ls", "content": "a_test.go"}}}})
			emit(map[string]any{"type": "user", "message": map[string]any{"content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": parent, "content": "Found a_test.go\nagentId: a1b2"}}}})
			text("one test file")
			emit(map[string]any{"type": "result", "subtype": "success"})
		case strings.Contains(prompt, "LIMIT"):
			emit(map[string]any{"type": "rate_limit_event", "rate_limit_info": map[string]any{"status": "rejected", "resetsAt": time.Now().Add(2 * time.Hour).Unix(), "rateLimitType": "five_hour",
				"unifiedWindows": map[string]any{"five_hour": map[string]any{"utilization": 1.0, "status": "rejected", "resetsAt": time.Now().Add(2 * time.Hour).Unix()}}}})
			emit(map[string]any{"type": "result", "subtype": "success", "is_error": true, "result": "You've hit your limit · resets 5pm"})
		case strings.Contains(prompt, "RESET"):
			emit(map[string]any{"type": "rate_limit_event", "rate_limit_info": map[string]any{"status": "allowed", "rateLimitType": "five_hour",
				"unifiedWindows": map[string]any{"five_hour": map[string]any{"utilization": 0.1, "status": "allowed", "resetsAt": time.Now().Add(5 * time.Hour).Unix()}}}})
			text("back")
			emit(map[string]any{"type": "result", "subtype": "success"})
		case strings.Contains(prompt, "SLOW"):
			text("working")
			for {
				m := next()
				if m["type"] == "control_request" && m["request"].(map[string]any)["subtype"] == "interrupt" {
					Log("claude-control", "interrupt")
					emit(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true})
					break
				}
			}
		case strings.Contains(prompt, "Continue working toward the goal."):
			continuations++
			reply := "step " + fmt.Sprint(continuations)
			if continuations >= 2 {
				reply += "\nGOAL COMPLETE: all done"
			}
			emit(map[string]any{"type": "system", "subtype": "thinking_tokens", "estimated_tokens": 120})
			text(reply)
			emit(map[string]any{"type": "result", "subtype": "success", "usage": map[string]any{"input_tokens": 10, "output_tokens": 5}})
		default:
			emit(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{}, "usage": map[string]any{"input_tokens": 100, "cache_read_input_tokens": 900, "output_tokens": 10}}})
			text("claude: " + LastLine(prompt))
			emit(map[string]any{"type": "result", "subtype": "success", "modelUsage": map[string]any{"claude-x": map[string]any{"contextWindow": 400000}}})
		}
	}
}

func LastLine(s string) string {
	lines := strings.Split(s, "\n")
	return lines[len(lines)-1]
}

func fakeCodex() {
	Log("codex-start", strings.Join(os.Args[1:], " ")+"|git="+os.Getenv("GIT_AUTHOR_NAME")+" <"+os.Getenv("GIT_AUTHOR_EMAIL")+">")
	if n := os.Getenv("GIT_CONFIG_COUNT"); n != "" {
		var count int
		_, _ = fmt.Sscan(n, &count)
		for i := range count {
			Log("codex-git-config", os.Getenv(fmt.Sprint("GIT_CONFIG_KEY_", i))+"="+os.Getenv(fmt.Sprint("GIT_CONFIG_VALUE_", i)))
		}
	}
	out := json.NewEncoder(os.Stdout)
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 8<<20)
	threads := 0
	for scanner.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(scanner.Bytes(), &m)
		if len(m.ID) == 0 || m.Method == "" {
			continue
		}
		reply := func(result any) { _ = out.Encode(map[string]any{"id": m.ID, "result": result}) }
		var params map[string]any
		_ = json.Unmarshal(m.Params, &params)
		switch m.Method {
		case "initialize":
			reply(map[string]any{})
		case "account/read": // as the CP's token keeper
			if refresh, _ := params["refreshToken"].(bool); refresh {
				Log("codex-keeper-refresh", writeKeeperLogin("keeper-refreshed"))
			}
			if os.Getenv("JARA_FAKE_CODEX_SIGNED_OUT") == "1" {
				reply(map[string]any{"account": nil, "requiresOpenaiAuth": true})
				continue
			}
			reply(map[string]any{"account": map[string]any{"type": "chatgpt"}})
		case "account/login/start":
			Log("codex-login", fmt.Sprint(params["type"], "|", params["accessToken"], "|", params["chatgptAccountId"]))
			reply(map[string]any{"type": params["type"]})
		case "model/list":
			reply(map[string]any{"data": []any{map[string]any{"id": "gpt-x", "model": "gpt-x", "displayName": "GPT X"}}, "nextCursor": nil})
		case "thread/start":
			Log("codex-thread-start", fmt.Sprint(params["cwd"], "|", params["sandbox"], "|", params["approvalPolicy"]))
			threads++
			id := fmt.Sprintf("codex-thread-%d", threads)
			if os.Getenv("JARA_FAKE_UNIQUE_THREADS") == "1" { // unique across processes, like real Codex
				id = fmt.Sprintf("codex-thread-%d-%d", os.Getpid(), threads)
			}
			if rollouts() {
				id = fmt.Sprintf("%08x-0000-4000-8000-%012x", os.Getpid(), threads)
				appendRollout(id, map[string]any{"type": "session_meta", "cwd": params["cwd"]}, true)
			}
			reply(map[string]any{"thread": map[string]any{"id": id, "cwd": params["cwd"], "turns": []any{}}, "model": "gpt-x"})
		case "thread/resume":
			if failure := os.Getenv("JARA_FAKE_CODEX_RESUME_ERROR"); failure != "" {
				_ = out.Encode(map[string]any{"id": m.ID, "error": map[string]any{"code": -32600, "message": failure}})
				continue
			}
			if id, _ := params["threadId"].(string); rollouts() && rolloutPath(id) == "" {
				_ = out.Encode(map[string]any{"id": m.ID, "error": map[string]any{"code": -32600, "message": "no rollout found for thread id " + id}})
				continue
			}
			reply(map[string]any{"thread": map[string]any{"id": params["threadId"], "turns": []any{}}, "model": "gpt-x"})
		case "thread/fork":
			Log("codex-fork", fmt.Sprint(params["threadId"], "|", params["ephemeral"], "|", params["sandbox"]))
			fork := map[string]any{"id": "codex-fork", "ephemeral": true, "turns": []any{}}
			_ = out.Encode(map[string]any{"method": "thread/started", "params": map[string]any{"thread": fork}})
			reply(map[string]any{"thread": fork, "model": "gpt-x"})
		case "config/read":
			reply(map[string]any{"config": map[string]any{"model": os.Getenv("JARA_FAKE_CODEX_MODEL")}})
		case "config/value/write":
			Log("codex-config", fmt.Sprint(params["keyPath"], "=", params["value"]))
			reply(map[string]any{})
		case "thread/revert":
			Log("codex-revert", fmt.Sprint(params["threadId"], "|", params["beforeTurnId"]))
			reply(map[string]any{"thread": map[string]any{"id": params["threadId"]}})
		case "thread/unsubscribe":
			Log("codex-unsubscribe", fmt.Sprint(params["threadId"]))
			reply(map[string]any{})
		case "account/rateLimits/read":
			Log("codex-ratelimits", string(m.Params))
			reply(map[string]any{"rateLimits": map[string]any{"primary": map[string]any{"usedPercent": 5, "windowDurationMins": 300, "resetsAt": 1}}})
		case "thread/goal/set":
			_, marker := params["jaraDriver"]
			Log("codex-goal", fmt.Sprint(params["threadId"], "|", params["objective"], "|", params["status"], "|marker=", marker))
			reply(map[string]any{"goal": params})
		case "thread/list":
			reply(map[string]any{"data": []any{map[string]any{"id": "codex-thread-1", "cwd": "/w"}, map[string]any{"id": "codex-thread-2", "cwd": "/w"}, map[string]any{"id": "codex-other", "cwd": "/w"}}, "nextCursor": nil})
		case "turn/start":
			text := params["input"].([]any)[0].(map[string]any)["text"].(string)
			Log("codex-turn", fmt.Sprint(params["threadId"], "|", text))
			if _, marked := params["jaraSubagent"]; marked {
				Log("codex-subagent-marker", "forwarded")
			}
			thread := params["threadId"]
			answer := "codex: " + LastLine(text)
			if id, _ := thread.(string); rollouts() {
				answer += fmt.Sprintf(" (turn %d)", appendRollout(id, map[string]any{"type": "turn", "text": text}, false))
			}
			reply(map[string]any{"turn": map[string]any{"id": "ct"}})
			if strings.Contains(text, "[expired]") { // the provider refused the token
				refreshCodexToken(out, scanner)
			}
			if strings.Contains(text, "[slow]") { // a long turn, for runner hand-over tests
				_ = out.Encode(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": thread, "turn": map[string]any{"id": "ct"}}})
				time.Sleep(20 * time.Second)
			}
			for _, n := range []map[string]any{
				{"method": "turn/started", "params": map[string]any{"threadId": thread, "turn": map[string]any{"id": "ct"}}},
				{"method": "item/completed", "params": map[string]any{"threadId": thread, "item": map[string]any{"id": "m", "type": "agentMessage", "text": answer}}},
				{"method": "turn/completed", "params": map[string]any{"threadId": thread, "turn": map[string]any{"id": "ct", "status": "completed"}}},
			} {
				_ = out.Encode(n)
			}
		default:
			_ = out.Encode(map[string]any{"id": m.ID, "error": map[string]any{"message": "unsupported " + m.Method}})
		}
	}
}

// rollouts makes the fake Codex keep rollout files under CODEX_HOME as real
// Codex does, and refuse to resume a thread whose rollout is missing.
func rollouts() bool { return os.Getenv("JARA_FAKE_ROLLOUTS") == "1" }

func codexHome() string {
	if home := os.Getenv("CODEX_HOME"); home != "" {
		return home
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

func rolloutPath(id string) string {
	matches, _ := filepath.Glob(filepath.Join(codexHome(), "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl"))
	if len(matches) == 0 {
		return ""
	}
	return matches[0]
}

// appendRollout adds a line to thread id's rollout, creating it when create
// is set, and returns how many turns it then holds.
func appendRollout(id string, line map[string]any, create bool) int {
	path := rolloutPath(id)
	if path == "" {
		if !create {
			return 0
		}
		path = filepath.Join(codexHome(), "sessions", "2026", "12", "16", "rollout-2026-12-16T00-00-00-"+id+".jsonl")
		_ = os.MkdirAll(filepath.Dir(path), 0700)
	}
	data, _ := json.Marshal(line)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return 0
	}
	_, _ = f.Write(append(data, '\n'))
	f.Close()
	all, _ := os.ReadFile(path)
	return strings.Count(string(all), `"type":"turn"`)
}

// logClaudeLogin logs the login Claude Code was given: a token on a file
// descriptor, or one in the environment.
func logClaudeLogin() {
	if fd := os.Getenv("CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR"); fd != "" {
		var n int
		_, _ = fmt.Sscan(fd, &n)
		token, _ := io.ReadAll(os.NewFile(uintptr(n), "token"))
		Log("claude-login", "fd|"+string(token))
	} else if token := os.Getenv("CLAUDE_CODE_OAUTH_TOKEN"); token != "" {
		Log("claude-login", "env|"+token)
	}
	if socket := os.Getenv("JARA_CREDENTIAL_SOCKET"); socket != "" {
		Log("claude-socket", socket)
	}
}

// refreshCodexToken asks the client for a new access token, as Codex does
// when the provider refuses the one it has, and logs the answer.
func refreshCodexToken(out *json.Encoder, scanner *bufio.Scanner) {
	_ = out.Encode(map[string]any{"id": "fake-refresh", "method": "account/chatgptAuthTokens/refresh", "params": map[string]any{"reason": "unauthorized"}})
	for scanner.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Result map[string]any  `json:"result"`
			Error  any             `json:"error"`
		}
		if json.Unmarshal(scanner.Bytes(), &m) != nil || string(m.ID) != `"fake-refresh"` {
			continue
		}
		Log("codex-refreshed", fmt.Sprint(m.Result["accessToken"], "|", m.Error != nil))
		return
	}
}

// writeKeeperLogin writes a ChatGPT login to CODEX_HOME/auth.json whose
// access token is a JWT named name, valid for 10 days, and returns it.
func writeKeeperLogin(name string) string {
	token := FakeJWT(name, time.Now().Add(240*time.Hour).Unix())
	data, _ := json.Marshal(map[string]any{"tokens": map[string]any{"access_token": token, "account_id": "acct-keeper"}})
	_ = os.MkdirAll(codexHome(), 0700)
	_ = os.WriteFile(filepath.Join(codexHome(), "auth.json"), data, 0600)
	return token
}

// FakeJWT is an unsigned JWT with subject name expiring at exp.
func FakeJWT(name string, exp int64) string {
	enc := base64.RawURLEncoding.EncodeToString
	payload, _ := json.Marshal(map[string]any{"sub": name, "exp": exp})
	return enc([]byte(`{"alg":"none"}`)) + "." + enc(payload) + ".sig"
}
