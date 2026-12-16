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
// jara client add recorded, with the same session daemon as WorkerHost. It stops, reports and attaches like WorkerHost.
type ClientHost struct{ WorkerHost }

func (ClientHost) folder(workspace string) (machine.Added, error) {
	f, ok := machine.Folder(machine.Dir(), workspace)
	if !ok {
		return f, fmt.Errorf("this client has no folder for workspace %s; add one with jara client add, or let it run any workspace: jara client serve on", workspace)
	}
	if info, err := os.Stat(f.Path); err != nil || !info.IsDir() {
		return f, fmt.Errorf("the folder of workspace %s, %s, is gone", f.Name, f.Path)
	}
	return f, nil
}

// asWorker says whether workspace runs here like on a worker: this client
// has no folder for it, and serves (jara client serve on).
func (ClientHost) asWorker(workspace string) bool {
	_, ok := machine.Folder(machine.Dir(), workspace)
	return !ok && machine.Serves(machine.Dir())
}

// Prepare says where the folder is; the machine restores the checkpoint
// into it, setting aside work there that the checkpoint lacks. A serving
// client prepares a workspace it has no folder for as a worker does.
func (h ClientHost) Prepare(ctx context.Context, p wire.PrepareParams) (wire.PrepareResult, error) {
	if h.asWorker(p.Workspace) {
		return h.WorkerHost.Prepare(ctx, p)
	}
	f, err := h.folder(p.Workspace)
	if err != nil {
		return wire.PrepareResult{}, err
	}
	return wire.PrepareResult{Path: f.Path, AppliedSeq: p.CheckpointSeq, Folder: true}, nil
}

// Start starts the folder's session daemon, or keeps a running one.
func (h ClientHost) Start(ctx context.Context, p wire.StartParams) error {
	if err := os.Setenv(agentrouter.PortableThreadsEnv, "1"); err != nil {
		return err
	}
	if h.asWorker(p.Workspace) {
		return h.WorkerHost.Start(ctx, p)
	}
	f, err := h.folder(p.Workspace)
	if err != nil {
		return err
	}
	if err = writeSessionConfig(p.Workspace, p.Session); err != nil {
		return err
	}
	return startSession(p, f.Path, f.Name)
}
