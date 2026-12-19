package machine

import (
	"slices"
	"strings"
	"testing"
)

// The link is compressed and relies on its own pings, not SSH keepalives.
func TestSSHArgsCompressWithoutKeepalives(t *testing.T) {
	args := sshArgs("cp.test:2222", "cp", "/k", "/known")
	if !slices.Contains(args, "Compression=yes") {
		t.Fatalf("no compression: %v", args)
	}
	for _, a := range args {
		if strings.HasPrefix(a, "ServerAlive") {
			t.Fatalf("SSH keepalives: %v", args)
		}
	}
	if args[len(args)-1] != "cp.test" || !slices.Contains(args, "2222") {
		t.Fatalf("destination: %v", args)
	}
}
