package jara

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"
)

// Helpers the chat tests drive the interface with: an agent process on a
// pipe (the session daemon reaches its router the same way) and the loop on
// plain input and output.

func startChatServer(binary string, args []string, stderr io.Writer) (*appConnection, error) {
	cmd := exec.Command(binary, args...)
	cmd.Stderr = stderr
	isolateChatProcess(cmd)
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		input.Close()
		return nil, err
	}
	return newAppConnection(cmd, input, output), nil
}

func chatLoop(c *appConnection, input io.Reader, output io.Writer, cwd, id string) error {
	return chatLoopWithOptions(c, input, output, chatLoopOptions{cwd: cwd, id: id})
}

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = write
	done := make(chan string)
	go func() { data, _ := io.ReadAll(read); done <- string(data) }()
	runErr := fn()
	os.Stdout = original
	write.Close()
	return <-done, runErr
}

// sendChatDaemonControl waits for jara/ready before sending a control
// message, so the daemon has registered the client and will read it.
func sendChatDaemonControl(socket, method string) error {
	conn, err := net.DialTimeout("unix", socket, 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err = bufio.NewReader(conn).ReadString('\n'); err != nil {
		return err
	}
	if err = json.NewEncoder(conn).Encode(map[string]string{"method": method}); err != nil {
		return err
	}
	_, err = conn.Read(make([]byte, 1)) // returns once the daemon closes the client
	if err != nil && err.Error() != "EOF" {
		return err
	}
	return nil
}
