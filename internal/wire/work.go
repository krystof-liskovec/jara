package wire

import "encoding/json"

// MethodWorkPut stores a workspace's waiting work on the CP (machine → CP).
const MethodWorkPut = "work.put"

// WorkFiles is a workspace's waiting work as the session daemon keeps it:
// its queued and scheduled prompts, and its /crunch task. Empty means none.
type WorkFiles struct {
	Schedules json.RawMessage `json:"schedules,omitempty"`
	Crunch    json.RawMessage `json:"crunch,omitempty"`
}

// WorkParams is a workspace's waiting work under the lease at Epoch.
type WorkParams struct {
	Workspace string    `json:"workspace"`
	Epoch     int64     `json:"epoch"`
	Files     WorkFiles `json:"files"`
}
