package deploy

import (
	"regexp"
	"testing"
)

func TestWorkerImageRevision(t *testing.T) {
	a, b := WorkerImageRevision(), WorkerImageRevision()
	if a != b || !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(a) {
		t.Fatalf("revision %q, then %q", a, b)
	}
}
