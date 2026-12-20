package controlplane

import (
	"flag"
	"io"
	"path/filepath"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/termout"
)

func releasesCommand(home string, args []string) error {
	if len(args) != 0 {
		return termout.Usage("jara-cp release")
	}
	a, err := Admin(home, AdminRequest{Command: "releases"})
	if err != nil {
		return err
	}
	out := termout.Stdout()
	if a.Value != "" {
		out.Info("Workers run %s.", a.Value)
		out.Hint("Pin a version with `jara-cp config set codex-version|claude-version VERSION`")
		out.Info("")
	}
	if len(a.Releases) == 0 {
		out.Info("No releases published.")
		out.Hint("Publish one with `jara-cp release publish VERSION BINARY`")
		if len(a.Updates) == 0 {
			return nil
		}
	}
	table := out.Table("VERSION", "PUBLISHED", "PLATFORMS")
	for _, r := range a.Releases {
		platforms := ""
		for i, artifact := range r.Artifacts {
			if i > 0 {
				platforms += ", "
			}
			platforms += artifact.OS + "/" + artifact.Arch
		}
		table.Row(r.Version, time.Unix(r.PublishedAt, 0).Format("2006-01-02 15:04"), platforms)
	}
	if len(a.Releases) > 0 {
		table.Flush()
	}
	if len(a.Updates) == 0 {
		return nil
	}
	names := map[string]string{}
	if m, err := Admin(home, AdminRequest{Command: "machines"}); err == nil {
		for _, machine := range m.Machines {
			names[machine.ID] = machine.Name
		}
	}
	out.Info("")
	table = out.Table("WORKER", "VERSION", "UPDATE", "SINCE", "REASON")
	for _, u := range a.Updates {
		table.Row(or(names[u.Machine], u.Machine), u.Version, u.State,
			time.Unix(u.UpdatedAt, 0).Format("2006-01-02 15:04"), u.Reason)
	}
	table.Flush()
	return nil
}

// tellResult prints what the control plane answered, one line a mark: a
// warning where something failed.
func tellResult(value string) {
	out := termout.Stdout()
	for _, line := range strings.Split(value, "\n") {
		switch line = strings.TrimSpace(line); {
		case line == "":
		case strings.Contains(line, "failed"):
			out.Warn("%s", line)
		default:
			out.Success("%s", line)
		}
	}
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func releaseCommand(home string, args []string) error {
	usage := termout.Usage("jara-cp release [publish VERSION BINARY [--arch amd64|arm64] | retry | force WORKER]")
	if len(args) == 0 {
		return releasesCommand(home, nil)
	}
	switch args[0] {
	case "publish":
		flags := flag.NewFlagSet("jara-cp release publish", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		arch := flags.String("arch", "", "the binary's architecture (default: this machine's)")
		var positional []string
		for rest := args[1:]; ; {
			if err := flags.Parse(rest); err != nil {
				return usage
			}
			if flags.NArg() == 0 {
				break
			}
			positional, rest = append(positional, flags.Arg(0)), flags.Args()[1:]
		}
		if len(positional) != 2 {
			return usage
		}
		binary, err := filepath.Abs(positional[1])
		if err != nil {
			return err
		}
		if _, err = Admin(home, AdminRequest{Command: "release-publish", Target: positional[0], Value: binary, Key: *arch}); err != nil {
			return err
		}
		out := termout.Stdout()
		out.Success("Published %s", positional[0])
		out.Hint("Workers update to it one at a time; follow them with `jara-cp release`")
		return nil
	case "retry", "force":
		request := AdminRequest{Command: "release-" + args[0]}
		if args[0] == "force" && len(args) == 2 {
			request.Target = args[1]
		} else if len(args) != 1 || args[0] == "force" {
			return usage
		}
		a, err := Admin(home, request)
		if err != nil {
			return err
		}
		tellResult(a.Value)
		return nil
	}
	return usage
}

// agentsUpdateCommand is jara-cp update [AGENT VERSION].
func agentsUpdateCommand(home string, args []string) error {
	request := AdminRequest{Command: "agents-update"}
	switch len(args) {
	case 0:
	case 2:
		request.Key, request.Value = args[0], args[1]
	default:
		return termout.Usage("jara-cp update [codex|claude VERSION]")
	}
	termout.Stdout().Info("Looking for newer agent versions; fetching one takes a minute or two…")
	a, err := Admin(home, request)
	tellResult(a.Value)
	return err
}

// gcCommand is jara-cp gc [WORKSPACE]: it thins old checkpoints and
// compacts the mirrors now.
func gcCommand(home string, args []string) error {
	if len(args) > 1 {
		return termout.Usage("jara-cp gc [WORKSPACE]")
	}
	request := AdminRequest{Command: "gc"}
	if len(args) == 1 {
		request.Key = args[0]
	}
	a, err := Admin(home, request)
	tellResult(a.Value)
	return err
}
