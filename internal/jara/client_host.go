package jara

import (
	"context"
	"fmt"
	"os"

	"krystof.liskovec/jara/internal/agentrouter"
	"krystof.liskovec/jara/internal/machine"
	"krystof.liskovec/jara/internal/wire"
)

// ClientHost runs a client's workspaces in the user's own folders, the ones
// jara client add recorded, with v1's local runner daemon under the
// control plane's lease. It stops, reports and attaches like WorkerHost.
type ClientHost struct{ WorkerHost }

func (ClientHost) folder(workspace string) (machine.Added, error) {
	f, ok := machine.Folder(machine.Dir(), workspace)
	if !ok {
		return f, fmt.Errorf("this client has no folder for workspace %s; add one with jara client add", workspace)
	}
	if info, err := os.Stat(f.Path); err != nil || !info.IsDir() {
		return f, fmt.Errorf("the folder of workspace %s, %s, is gone", f.Name, f.Path)
	}
	return f, nil
}

// Prepare says where the folder is; the machine restores the checkpoint
// into it, setting aside work there that the checkpoint lacks.
func (h ClientHost) Prepare(_ context.Context, p wire.PrepareParams) (wire.PrepareResult, error) {
	f, err := h.folder(p.Workspace)
	if err != nil {
		return wire.PrepareResult{}, err
	}
	return wire.PrepareResult{Path: f.Path, AppliedSeq: p.CheckpointSeq}, nil
}

// Start starts the folder's session daemon, or keeps a running one.
func (h ClientHost) Start(_ context.Context, p wire.StartParams) error {
	f, err := h.folder(p.Workspace)
	if err != nil {
		return err
	}
	if err = os.Setenv(agentrouter.PortableThreadsEnv, "1"); err != nil {
		return err
	}
	if err = writeSessionConfig(p.Workspace, p.Session); err != nil {
		return err
	}
	q := Request{UserInterface: "jara", ID: p.Workspace, Root: f.Path, Runner: "client", Epoch: p.Epoch,
		Conversation: p.Conversation, Continue: p.Note, Headless: true}
	if p.Agent != "" {
		q.Runtime, q.AgentExplicit = p.Agent, true
	}
	conn, err := startLocalRunnerDaemon(q)
	if err != nil {
		return err
	}
	return conn.Close()
}
