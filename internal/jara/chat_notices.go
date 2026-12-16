package jara

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
)

// chatNotice leaves message for the windows on workspace's session.
func chatNotice(workspace, message string) error {
	paths, err := chatDaemonPathSet(workspace)
	if err != nil {
		return err
	}
	line, err := json.Marshal(message)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(paths.notices, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// takeChatNotices returns and removes the notices left for the session.
func takeChatNotices(paths chatDaemonPaths) []string {
	taken := paths.notices + ".taken"
	if os.Rename(paths.notices, taken) != nil {
		return nil
	}
	defer os.Remove(taken)
	f, err := os.Open(taken)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var message string
		if json.Unmarshal(scanner.Bytes(), &message) == nil && strings.TrimSpace(message) != "" {
			out = append(out, message)
		}
	}
	return out
}
