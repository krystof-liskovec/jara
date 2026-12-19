package jara

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
)

// /test runs the workspace's test command in the session: the one given,
// else the one /test set remembered for the workspace (in
// <session>.test.json), else one found from the project's files.
const (
	chatTestTimeout   = 15 * time.Minute
	chatTestTailLines = 200
	chatTestTailBytes = 16 << 10
	chatTestKeepBytes = 256 << 10 // output kept while it runs: its end
)

type chatTestResult struct {
	Command    string `json:"command"`
	Source     string `json:"source"` // given, remembered, or the file it was found from
	ExitCode   int    `json:"exitCode"`
	Output     string `json:"output"` // its end: chatTestTailLines, chatTestTailBytes
	DurationMS int64  `json:"durationMs"`
	TimedOut   bool   `json:"timedOut,omitempty"`
	Error      string `json:"error,omitempty"` // it could not run
}

func (env chatWorkflowEnv) testFile() string {
	return strings.TrimSuffix(env.paths.state, ".json") + ".test.json"
}

type chatTestSetting struct {
	Command string `json:"command"`
}

func setChatTestCommand(file, command string) error {
	command = strings.TrimSpace(command)
	if command == "" {
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if len(command) > maxBackgroundPrompt {
		return errors.New("the test command exceeds 64 KiB")
	}
	return fsutil.WriteJSON(file, chatTestSetting{Command: command})
}

func rememberedChatTestCommand(file string) string {
	var setting chatTestSetting
	if data, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(data, &setting)
	}
	return strings.TrimSpace(setting.Command)
}

var chatMakeTestTarget = regexp.MustCompile(`(?m)^test\s*:`)

// detectChatTestCommand finds the test command from the project's files.
func detectChatTestCommand(dir string) (command, source string) {
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	read := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(dir, name))
		return string(data)
	}
	if exists("go.mod") {
		return "go test ./...", "go.mod"
	}
	if exists("package.json") {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		_ = json.Unmarshal([]byte(read("package.json")), &pkg)
		if test := pkg.Scripts["test"]; test != "" && !strings.Contains(test, "no test specified") {
			switch {
			case exists("pnpm-lock.yaml"):
				return "pnpm test", "package.json"
			case exists("yarn.lock"):
				return "yarn test", "package.json"
			}
			return "npm test", "package.json"
		}
	}
	if exists("Cargo.toml") {
		return "cargo test", "Cargo.toml"
	}
	for _, name := range []string{"pytest.ini", "conftest.py"} {
		if exists(name) {
			return "pytest", name
		}
	}
	for _, name := range []string{"pyproject.toml", "setup.cfg", "tox.ini"} {
		if strings.Contains(read(name), "pytest") {
			return "pytest", name
		}
	}
	for _, name := range []string{"GNUmakefile", "makefile", "Makefile"} {
		if chatMakeTestTarget.MatchString(read(name)) {
			return "make test", name
		}
	}
	return "", ""
}

func runChatTests(file, cwd, command string) (chatTestResult, error) {
	result := chatTestResult{Command: strings.TrimSpace(command), Source: "given"}
	if result.Command == "" {
		result.Command, result.Source = rememberedChatTestCommand(file), "remembered"
	}
	if result.Command == "" {
		result.Command, result.Source = detectChatTestCommand(cwd)
	}
	if result.Command == "" {
		return result, errors.New("no test command found (looked for go.mod, package.json, Cargo.toml, pytest and a Makefile test target); use /test COMMAND, or /test set COMMAND to remember one")
	}
	ctx, cancel := context.WithTimeout(context.Background(), chatTestTimeout)
	defer cancel()
	shell := strings.TrimSpace(os.Getenv("SHELL"))
	if shell == "" {
		shell = "/bin/sh"
	}
	cmd := exec.CommandContext(ctx, shell, "-lc", result.Command)
	cmd.Dir = cwd
	killChatProcessGroupOnCancel(cmd)
	cmd.WaitDelay = 2 * time.Second
	output := &chatTailBuffer{limit: chatTestKeepBytes}
	cmd.Stdout, cmd.Stderr = output, output
	started := time.Now()
	err := cmd.Run()
	result.DurationMS = time.Since(started).Milliseconds()
	result.Output = chatTestTail(output.String())
	var exitErr *exec.ExitError
	switch {
	case ctx.Err() != nil:
		result.ExitCode, result.TimedOut = -1, true
	case err == nil || errors.Is(err, exec.ErrWaitDelay):
	case errors.As(err, &exitErr):
		result.ExitCode = exitErr.ExitCode()
	default:
		result.ExitCode, result.Error = -1, err.Error()
	}
	return result, nil
}

// chatTestTail is the end of a test run's output that the agent is shown.
func chatTestTail(output string) string {
	lines := strings.Split(strings.TrimRight(output, "\n"), "\n")
	if len(lines) > chatTestTailLines {
		lines = lines[len(lines)-chatTestTailLines:]
	}
	return trimChatTail(strings.Join(lines, "\n"), chatTestTailBytes, true)
}

// chatTailBuffer keeps the last limit bytes written to it.
type chatTailBuffer struct {
	mu    sync.Mutex
	limit int
	data  []byte
}

func (b *chatTailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if over := len(b.data) - b.limit; over > 0 {
		b.data = append(b.data[:0], b.data[over:]...)
	}
	return len(p), nil
}

func (b *chatTailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.data)
}
