package machine

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"krystof.liskovec/jara/internal/agentrouter"
	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/wire"
)

// Jara1 reads what Jara 1 kept on this machine; cmd/jara sets it.
var Jara1 struct {
	// Settings returns the shared MCP servers and the Git identity, and
	// the servers left out because Jara 1 limited them to some places.
	Settings func() (wire.SessionConfig, []string, error)
	// Folders lists the folders Jara 1 attached to its remotes.
	Folders func() []string
}

// ImportSettings sends this client's settings to the control plane.
func ImportSettings(dir string, c wire.SessionConfig) (wire.ImportResult, error) {
	var result wire.ImportResult
	err := uiCall(dir, localRequest{Action: wire.UISettings, Settings: &c}, &result)
	return result, err
}

// jara1Folders lists the Git checkouts Jara 1 worked in on this machine:
// the folders it attached to remotes and those its conversations ran in.
func jara1Folders() []string {
	var paths []string
	if Jara1.Folders != nil {
		paths = Jara1.Folders()
	}
	for _, id := range agentrouter.ThreadIDs() {
		if t := agentrouter.LoadThread(id); t != nil && len(t.Turns) > 0 {
			paths = append(paths, t.CWD)
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, path := range paths {
		top, err := checkpoint.Git(path, "rev-parse", "--show-toplevel")
		if err != nil || seen[top] {
			continue
		}
		seen[top] = true
		out = append(out, top)
	}
	sort.Strings(out)
	return out
}

// importCommand is `jara client import`: Jara 1's settings, and its folders
// (or those named) with their conversations, as workspaces.
func importCommand(dir string, args []string) error {
	f := flag.NewFlagSet("jara client import", flag.ContinueOnError)
	dryRun := f.Bool("dry-run", false, "only list what would be imported")
	if err := f.Parse(args); err != nil {
		return err
	}
	paths := f.Args()
	if len(paths) == 0 {
		paths = jara1Folders()
	}
	added := map[string]bool{}
	for _, a := range folders(dir) {
		added[a.Path] = true
	}
	if Jara1.Settings != nil {
		settings, skipped, err := Jara1.Settings()
		if err != nil {
			return fmt.Errorf("read Jara 1's settings: %w", err)
		}
		if *dryRun {
			fmt.Printf("Settings: %d MCP servers, Git identity %q\n", len(settings.MCPServers), settings.GitName)
		} else {
			result, err := ImportSettings(dir, settings)
			if err != nil {
				return err
			}
			fmt.Printf("MCP servers: %d added, %d the control plane already had.\n", len(result.Added), len(result.Kept))
			if result.GitName != "" {
				fmt.Printf("Git identity: %s.\n", result.GitName)
			}
		}
		for _, name := range skipped {
			fmt.Printf("MCP server %s was limited to some places; add it with jara cp mcp add if workspaces need it.\n", name)
		}
	}
	failed := 0
	for _, path := range paths {
		abs, err := filepath.Abs(path)
		if err == nil {
			if top, gitErr := checkpoint.Git(abs, "rev-parse", "--show-toplevel"); gitErr == nil {
				abs = top
			}
		}
		switch {
		case err != nil:
		case added[abs]:
			fmt.Printf("%s: already a workspace\n", abs)
			continue
		case *dryRun:
			fmt.Printf("%s: would be added, with %d conversations\n", abs, len(v1Conversations(abs, false)))
			continue
		}
		if err == nil {
			var a Added
			if a, err = Add(dir, AddOptions{Path: abs}); err == nil {
				fmt.Printf("%s: added as %s, with %d conversations\n", abs, a.Name, a.Imported)
				continue
			}
		}
		failed++
		fmt.Fprintf(os.Stderr, "%s: %v\n", path, err)
	}
	if len(paths) == 0 {
		fmt.Println("No Jara 1 folders found here; name them: jara client import PATH...")
	}
	if failed > 0 {
		return fmt.Errorf("%d folders were not imported; importing them again continues", failed)
	}
	return nil
}
