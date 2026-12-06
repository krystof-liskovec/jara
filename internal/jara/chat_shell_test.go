package jara

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestChatShellDoesNotWaitForBackgroundChildren(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	started := time.Now()
	result := runChatShell(context.Background(), t.TempDir(), "echo hi; sleep 30 &")
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("shell waited %v for a background child", elapsed)
	}
	if result.ExitCode != 0 || result.Error != "" || !strings.Contains(result.Output, "hi") {
		t.Fatalf("result = %+v", result)
	}
}

func TestChatShellTimeoutStopsTheProcessGroup(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	started := time.Now()
	result := runChatShell(ctx, t.TempDir(), "sleep 30 & sleep 30")
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("canceled shell took %v", elapsed)
	}
	if result.ExitCode != -1 || !strings.Contains(result.Error, "timed out") {
		t.Fatalf("result = %+v", result)
	}
}
