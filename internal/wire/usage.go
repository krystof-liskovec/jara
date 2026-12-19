package wire

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"time"
)

// The providers' usage limits belong to the logins the CP holds, so the CP
// answers for them: Codex's live from its token keeper, Claude Code's from
// the newest report a session sent, since Claude Code reports usage only
// while it runs a turn.
const (
	MethodUsageRead   = "usage.read"   // machine → CP; answers a usage.Report
	MethodUsageReport = "usage.report" // machine → CP; UsageReportParams
)

// UsageReportParams is a Claude Code usage report a session saw:
// {"rateLimits":…, "observedAt":unix seconds}.
type UsageReportParams struct {
	Claude json.RawMessage `json:"claude"`
}

// MachineUsage asks this machine's socket (CredentialSocketEnv), and
// through it the CP, for the usage limits of the CP's logins.
func MachineUsage() (json.RawMessage, error) {
	return askMachine(map[string]string{"action": MethodUsageRead}, "usage", 2*time.Minute)
}

// ReportClaudeUsage passes a Claude Code usage report to the CP.
func ReportClaudeUsage(report json.RawMessage) error {
	_, err := askMachine(map[string]any{"action": MethodUsageReport, "usage": report}, "usage", 30*time.Second)
	return err
}

// askMachine sends request to this machine's socket and returns the
// answer's field key, or its "error".
func askMachine(request any, key string, timeout time.Duration) (json.RawMessage, error) {
	socket := os.Getenv(CredentialSocketEnv)
	if socket == "" {
		return nil, errors.New("this session runs on no machine of a control plane")
	}
	return askSocket(socket, request, key, timeout)
}

func askSocket(socket string, request any, key string, timeout time.Duration) (json.RawMessage, error) {
	conn, err := net.DialTimeout("unix", socket, 5*time.Second)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if err = WriteJSONLine(conn, request); err != nil {
		return nil, err
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	var answer map[string]json.RawMessage
	if err = json.Unmarshal(line, &answer); err != nil {
		return nil, err
	}
	if raw, ok := answer["error"]; ok {
		var message string
		_ = json.Unmarshal(raw, &message)
		return nil, errors.New(message)
	}
	return answer[key], nil
}
