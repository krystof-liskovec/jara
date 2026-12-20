package machine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/wire"
)

// A client that joins another control plane with jara join --replace takes
// its folders along: its daemon stops their sessions instead of handing
// them to the previous control plane's workers, jara join exports each
// from the previous control plane into the machine directory and leaves
// it with them named, which removes them there, and the daemon imports
// them into the new control plane at its first link, each folder becoming
// the first checkpoint. Joining the same control plane again only moves
// their home to the new machine.

// moveTimeout bounds exporting the folders and leaving.
var moveTimeout = 10 * time.Minute

func movingDir(dir string) string { return filepath.Join(dir, "moving") }

// movingPath is a workspace's export the daemon imports. jara join keeps it
// at stagedPath until the previous control plane removed the workspace,
// so it is never on two control planes.
func movingPath(dir, workspace string) string {
	return filepath.Join(movingDir(dir), workspace+".jsonl")
}

func stagedPath(dir, workspace string) string {
	return filepath.Join(movingDir(dir), workspace+".export")
}

// waitPath marks a folder whose session the daemon stopped to take it along,
// until jara join has exported it, or left it on the previous control plane.
func waitPath(dir, workspace string) string { return filepath.Join(movingDir(dir), workspace+".wait") }

// markMoving marks workspace as being taken along (waitPath).
func markMoving(dir, workspace string) {
	if os.MkdirAll(movingDir(dir), 0700) == nil {
		_ = os.WriteFile(waitPath(dir, workspace), nil, 0600)
	}
}

// moving says whether workspace is being taken along to the control plane.
func moving(dir, workspace string) bool {
	for _, path := range []string{movingPath(dir, workspace), waitPath(dir, workspace)} {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

// localImportMoved asks the daemon to bring the exports jara join kept.
const localImportMoved = "jara/import-moved"

// nudgeImport tells the daemon, if one runs, that exports wait.
func nudgeImport(dir string) {
	_, _ = wire.AskSocket(socketPath(dir), map[string]string{"action": localImportMoved}, 5*time.Second)
}

// waitsToBeTold says whether the control plane does not know workspace yet:
// added offline, or brought from another control plane; its events wait.
func (s *sessions) waitsToBeTold(workspace string) bool {
	return s.isPending(workspace) || moving(s.dir, workspace)
}

// moveResult is what became of this client's folders when it left.
type moveResult struct {
	Moved, Rehomed []string          // names
	Skipped        map[string]string // name: why it stays on the previous control plane
}

// moveAndLeave exports this client's folders from the control plane c,
// whose key and known hosts are in previousDir, and leaves it with them
// named: it removes the ones it exported, or keeps them at home on
// newMachine when that is a machine of its own.
func moveAndLeave(ctx context.Context, dir, previousDir string, c Config, newMachine string) (moveResult, error) {
	var failures []string
	for _, address := range c.Addresses {
		var result moveResult
		err := linkOnce(ctx, previousDir, c, address, moveTimeout, func(session *wire.Session, control *wire.Conn, welcome wire.Welcome) error {
			var err error
			result, err = exportAndLeave(ctx, dir, session, control, welcome, newMachine)
			return err
		})
		if err == nil {
			return result, nil
		}
		failures = append(failures, address+": "+err.Error())
	}
	return moveResult{}, errors.New(strings.Join(failures, "; "))
}

func exportAndLeave(ctx context.Context, dir string, session *wire.Session, control *wire.Conn, welcome wire.Welcome, newMachine string) (moveResult, error) {
	result := moveResult{Skipped: map[string]string{}}
	list := folders(dir)
	var exported []string
	if slices.Contains(welcome.Features, wire.FeatureWorkspaceMove) {
		for id, f := range list {
			if err := exportWorkspace(session, id, stagedPath(dir, id)); err != nil {
				result.Skipped[f.Name] = err.Error()
				continue
			}
			exported = append(exported, id)
		}
	} else if len(list) > 0 {
		for _, f := range list {
			result.Skipped[f.Name] = "the previous control plane cannot move workspaces"
		}
	}
	var left wire.LeaveResult
	err := control.Call(ctx, wire.MethodMachineLeave, wire.LeaveParams{Workspaces: exported, NewMachine: newMachine}, &left)
	for _, id := range exported {
		name := list[id].Name
		switch {
		case err == nil && slices.Contains(left.Moved, id):
			if renameErr := os.Rename(stagedPath(dir, id), movingPath(dir, id)); renameErr != nil {
				result.Skipped[name] = "removed from the previous control plane, but its export was lost: " + renameErr.Error()
				continue
			}
			result.Moved = append(result.Moved, name)
			continue // the daemon imports it
		case err == nil && slices.Contains(left.Rehomed, id):
			result.Rehomed = append(result.Rehomed, name)
		case err == nil:
			result.Skipped[name] = "the previous control plane kept it"
		}
		_ = os.Remove(stagedPath(dir, id))
	}
	for id := range list {
		_ = os.Remove(waitPath(dir, id))
	}
	slices.Sort(result.Moved)
	slices.Sort(result.Rehomed)
	return result, err
}

// exportWorkspace keeps the control plane's export of workspace at path.
func exportWorkspace(session *wire.Session, workspace, path string) error {
	stream, err := session.Open(wire.UIHeader{Type: wire.StreamUI, Action: wire.UIExport, Workspace: workspace})
	if err != nil {
		return err
	}
	defer stream.Close()
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(path+".part", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(path + ".part")
	in := bufio.NewReader(stream)
	var last struct {
		Kind    string `json:"kind"`
		Message string `json:"message"`
	}
	for {
		line, err := in.ReadBytes('\n')
		if errors.Is(err, io.EOF) && len(line) == 0 {
			break
		}
		if err != nil {
			file.Close()
			return fmt.Errorf("the export broke off: %w", err)
		}
		last.Kind = ""
		_ = json.Unmarshal(line, &last)
		if last.Kind == "error" {
			file.Close()
			return errors.New(last.Message)
		}
		if _, err = file.Write(line); err != nil {
			file.Close()
			return err
		}
	}
	if err = file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if last.Kind != "end" {
		return errors.New("the export broke off")
	}
	return os.Rename(path+".part", path)
}

// importMoved brings each workspace this client took along into the
// control plane, once linked: the export, then the folder as its first
// checkpoint. One that fails waits for the next link.
func (s *sessions) importMoved() {
	s.moveMu.Lock()
	defer s.moveMu.Unlock()
	entries, _ := os.ReadDir(movingDir(s.dir))
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".jsonl")
		if !ok {
			continue
		}
		f, ok := Folder(s.dir, id)
		if !ok {
			s.logger.Printf("workspace %s: its folder is no longer on this client; not bringing it", id)
			_ = os.Remove(movingPath(s.dir, id))
			continue
		}
		if err := s.importOne(f); err != nil {
			s.logger.Printf("workspace %s: bring it from the previous control plane: %v (at the next link)", f.Name, err)
		}
	}
}

func (s *sessions) importOne(f Added) error {
	granted, err := importExport(s.dir, movingPath(s.dir, f.Workspace))
	if err != nil {
		return err
	}
	if granted.Epoch != 0 { // 0: imported before
		if err = upload(s.dir, checkpoint.Repo{Root: f.Path, GitDir: f.GitDir}, granted); err != nil {
			var ignored struct{}
			release := &wire.CheckpointParams{Workspace: granted.Workspace, Epoch: granted.Epoch}
			_ = uiCall(s.dir, localRequest{Action: wire.UIRelease, Checkpoint: release}, &ignored)
			return fmt.Errorf("upload the folder: %w", err)
		}
		s.mu.Lock()
		s.epochs[f.Workspace] = max(s.epochs[f.Workspace], granted.Epoch)
		_ = s.save()
		s.mu.Unlock()
	}
	if err = os.Remove(movingPath(s.dir, f.Workspace)); err != nil {
		return err
	}
	if granted.Name != f.Name {
		_ = leaveNotice(s.dir, fmt.Sprintf("%s is called %s on the new control plane: the name was taken there.", f.Name, granted.Name))
		list := folders(s.dir)
		f.Name = granted.Name
		list[f.Workspace] = f
		_ = writeFolders(s.dir, list)
	}
	s.logger.Printf("workspace %s: brought from the previous control plane", granted.Name)
	return nil
}

// importExport sends the export at path to the control plane as a
// wire.UIImport, through this client's link, and reads its answer.
func importExport(dir, path string) (wire.AddResult, error) {
	file, err := os.Open(path)
	if err != nil {
		return wire.AddResult{}, err
	}
	defer file.Close()
	conn, err := dialLocal(dir, localRequest{Action: wire.UIImport})
	if err != nil {
		return wire.AddResult{}, err
	}
	defer conn.Close()
	// The control plane may refuse before it read everything.
	go func() { _, _ = io.Copy(conn, file) }()
	var granted wire.AddResult
	return granted, readUIAnswer(conn, &granted)
}
