package jara

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDetectChatTestCommand(t *testing.T) {
	for _, tc := range []struct {
		files map[string]string
		want  string
	}{
		{map[string]string{"go.mod": "module x\n", "Makefile": "test:\n"}, "go test ./..."},
		{map[string]string{"package.json": `{"scripts":{"test":"vitest"}}`}, "npm test"},
		{map[string]string{"package.json": `{"scripts":{"test":"vitest"}}`, "pnpm-lock.yaml": ""}, "pnpm test"},
		{map[string]string{"package.json": `{"scripts":{"test":"echo \"Error: no test specified\" && exit 1"}}`}, ""},
		{map[string]string{"Cargo.toml": "[package]\n"}, "cargo test"},
		{map[string]string{"pyproject.toml": "[tool.pytest.ini_options]\n"}, "pytest"},
		{map[string]string{"conftest.py": ""}, "pytest"},
		{map[string]string{"Makefile": "build:\n\tgo build\ntest: build\n\t./run\n"}, "make test"},
		{map[string]string{"Makefile": "build:\n\tgo build\n"}, ""},
	} {
		dir := t.TempDir()
		for name, text := range tc.files {
			writeTestFile(t, dir, name, text, time.Now())
		}
		if got, _ := detectChatTestCommand(dir); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.files, got, tc.want)
		}
	}
}

// The command given wins, then the remembered one, then the detected one;
// the output kept is its end.
func TestRunChatTests(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(t.TempDir(), "s.test.json")
	if _, err := runChatTests(file, dir, ""); err == nil || !strings.Contains(err.Error(), "/test set") {
		t.Fatalf("nothing to run: %v", err)
	}
	writeTestFile(t, dir, "Makefile", "test:\n\t@echo made\n", time.Now())
	if err := setChatTestCommand(file, "seq 1 500; echo boom; exit 3"); err != nil {
		t.Fatal(err)
	}
	result, err := runChatTests(file, dir, "")
	if err != nil || result.ExitCode != 3 || result.Source != "remembered" {
		t.Fatalf("remembered: %+v %v", result, err)
	}
	lines := strings.Split(result.Output, "\n")
	if len(lines) != chatTestTailLines || lines[len(lines)-1] != "boom" || lines[0] != "302" {
		t.Fatalf("tail %d lines, %q … %q", len(lines), lines[0], lines[len(lines)-1])
	}
	result, err = runChatTests(file, dir, "echo given")
	if err != nil || result.ExitCode != 0 || result.Output != "given" || result.Source != "given" {
		t.Fatalf("given: %+v %v", result, err)
	}
	if err := setChatTestCommand(file, ""); err != nil {
		t.Fatal(err)
	}
	if result, err = runChatTests(file, dir, ""); err != nil || result.Command != "make test" || result.Source != "Makefile" {
		t.Fatalf("detected: %+v %v", result, err)
	}
	if tail := chatTestTail(strings.Repeat("x", 40) + "\n" + strings.Repeat("y", chatTestTailBytes)); len(tail) > chatTestTailBytes+64 || !strings.HasPrefix(tail, "[…") {
		t.Fatalf("byte limit: %d %q", len(tail), tail[:20])
	}
}

// A failure goes to the agent as a prompt with the output; a pass is only
// reported; /test set remembers the command.
func TestChatTestCommand(t *testing.T) {
	var out, sent bytes.Buffer
	u := newChatCommandTestUI(&out, &sent)
	u.persistentSession, u.connected = true, true
	if _, err := u.line("/test"); err != nil || !strings.Contains(sent.String(), `"method":"jara/test"`) {
		t.Fatalf("request: %v %s", err, sent.String())
	}
	sent.Reset()
	if err := u.response(appMessage{ID: json.RawMessage(`1`), Result: json.RawMessage(`{"command":"go test ./...","source":"go.mod","exitCode":0,"durationMs":2100}`)}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Tests passed: `go test ./...` (from go.mod) in 2s.") || sent.Len() != 0 {
		t.Fatalf("pass: %q %s", out.String(), sent.String())
	}
	if _, err := u.line("/test go test ./x"); err != nil {
		t.Fatal(err)
	}
	sent.Reset()
	failure, _ := json.Marshal(chatTestResult{Command: "go test ./x", Source: "given", ExitCode: 1, Output: "--- FAIL: TestX\nwant 2, got 3\nFAIL\n"})
	if err := u.response(appMessage{ID: json.RawMessage(`2`), Result: failure}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Tests failed: `go test ./x` exited with status 1") ||
		!strings.Contains(sent.String(), `"method":"turn/start"`) || !strings.Contains(sent.String(), "want 2, got 3") ||
		!strings.Contains(sent.String(), "Find the cause and fix it") {
		t.Fatalf("failure: %q %s", out.String(), sent.String())
	}
	sent.Reset()
	u.busy = false
	if _, err := u.line("/test set make check"); err != nil || !strings.Contains(sent.String(), `"method":"jara/test/set"`) || !strings.Contains(sent.String(), `"command":"make check"`) {
		t.Fatalf("set: %v %s", err, sent.String())
	}
	u.busy = true
	out.Reset()
	if _, err := u.line("/test"); err != nil || !strings.Contains(out.String(), "A turn is running") {
		t.Fatalf("busy: %v %q", err, out.String())
	}
}
