package machine

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/wire"
)

// Git host credentials live on the control plane. A linked machine adds a
// Git credential helper for HTTPS to everything it starts, through Git's
// GIT_CONFIG_* environment rather than any config file: the helper asks
// the machine's socket, and so the CP, for the host's credential when Git
// needs one. Helpers the machine's own Git configuration names run first.

// addGitHelper makes Git in this process and its children ask the CP.
func addGitHelper(dir string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	count, _ := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	helper := "!" + shellQuote(self) + " _git-credential " + shellQuote(socketPath(dir))
	for i := range count {
		if os.Getenv(fmt.Sprintf("GIT_CONFIG_VALUE_%d", i)) == helper {
			return nil // already added, by an earlier link in this process
		}
	}
	for name, value := range map[string]string{
		fmt.Sprintf("GIT_CONFIG_KEY_%d", count):   "credential.helper",
		fmt.Sprintf("GIT_CONFIG_VALUE_%d", count): helper,
		"GIT_CONFIG_COUNT":                        strconv.Itoa(count + 1),
	} {
		if err = os.Setenv(name, value); err != nil {
			return err
		}
	}
	return nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// GitCredential is `jara _git-credential SOCKET get|store|erase`, the
// helper Git runs. Only get answers; Git keeps nothing.
func GitCredential(args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("use jara _git-credential SOCKET get|store|erase")
	}
	request := map[string]string{}
	scanner := bufio.NewScanner(io.LimitReader(os.Stdin, 64<<10))
	for scanner.Scan() {
		if key, value, ok := strings.Cut(scanner.Text(), "="); ok {
			request[key] = value
		}
	}
	if args[1] != "get" || request["protocol"] != "https" || request["host"] == "" {
		return nil
	}
	c, err := borrowGitCredential(args[0], request["host"])
	if err != nil || c.Token == "" {
		return nil // Git goes on to ask elsewhere
	}
	if c.Username == "" {
		c.Username = "x-access-token" // what GitHub and GitLab accept with a token
	}
	if request["username"] != "" && request["username"] != c.Username {
		return nil
	}
	_, err = fmt.Printf("username=%s\npassword=%s\n", c.Username, c.Token)
	return err
}

func borrowGitCredential(socket, host string) (wire.Credential, error) {
	conn, err := net.DialTimeout("unix", socket, 5*time.Second)
	if err != nil {
		return wire.Credential{}, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Minute))
	params := wire.CredentialParams{Provider: wire.ProviderGit, Host: host}
	if err = wire.WriteJSONLine(conn, map[string]any{"action": wire.MethodCredentialLease, "credential": params}); err != nil {
		return wire.Credential{}, err
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return wire.Credential{}, err
	}
	var answer struct {
		Credential wire.Credential `json:"credential"`
	}
	return answer.Credential, json.Unmarshal(line, &answer)
}
