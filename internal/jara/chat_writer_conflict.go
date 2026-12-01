package jara

import "strings"

// chatWriterConflict reports Codex's rejection of a thread another process
// still writes to.
func chatWriterConflict(detail string) bool {
	return strings.Contains(strings.ToLower(detail), "active writer")
}

const chatWriterConflictHint = "Another Codex process still has this conversation open. Close its Codex terminal, " +
	"or if none is open, stop Codex's shared background server on the host with `codex app-server daemon stop`.\n"
