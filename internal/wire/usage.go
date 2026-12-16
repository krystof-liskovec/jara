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
	return askMachineUsage(map[string]string{"action": MethodUsageRead}, 2*time.Minute)
}

// ReportClaudeUsage passes a Claude Code usage report to the CP.
func ReportClaudeUsage(report json.RawMessage) error {
	_, err := askMachineUsage(map[string]any{"action": MethodUsageReport, "usage": report}, 30*time.Second)
	return err
}

func askMachineUsage(request any, timeout time.Duration) (json.RawMessage, error) {
	socket := os.Getenv(CredentialSocketEnv)
	if socket == "" {
		return nil, errors.New("this session runs on no machine of a control plane")
	}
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
	var answer struct {
		Usage json.RawMessage `json:"usage"`
		Error string          `json:"error"`
	}
	if err = json.Unmarshal(line, &answer); err != nil {
		return nil, err
	}
	if answer.Error != "" {
		return nil, errors.New(answer.Error)
	}
	return answer.Usage, nil
}
