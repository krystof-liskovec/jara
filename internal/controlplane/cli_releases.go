package controlplane

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"text/tabwriter"
	"time"
)

func releasesCommand(home string, args []string) error {
	if len(args) != 0 {
		return fmt.Errorf("use jara cp releases")
	}
	a, err := Admin(home, AdminRequest{Command: "releases"})
	if err != nil {
		return err
	}
	if len(a.Releases) == 0 {
		fmt.Println("No releases published: jara cp release publish VERSION BINARY")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "VERSION\tPUBLISHED\tPLATFORMS")
	for _, r := range a.Releases {
		platforms := ""
		for i, artifact := range r.Artifacts {
			if i > 0 {
				platforms += ", "
			}
			platforms += artifact.OS + "/" + artifact.Arch
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", r.Version, time.Unix(r.PublishedAt, 0).Format("2006-01-02 15:04"), platforms)
	}
	if err = w.Flush(); err != nil || len(a.Updates) == 0 {
		return err
	}
	names := map[string]string{}
	if m, err := Admin(home, AdminRequest{Command: "machines"}); err == nil {
		for _, machine := range m.Machines {
			names[machine.ID] = machine.Name
		}
	}
	fmt.Println()
	w = tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "WORKER\tVERSION\tUPDATE\tSINCE\tREASON")
	for _, u := range a.Updates {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", or(names[u.Machine], u.Machine), u.Version, u.State,
			time.Unix(u.UpdatedAt, 0).Format("2006-01-02 15:04"), u.Reason)
	}
	return w.Flush()
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func releaseCommand(home string, args []string) error {
	usage := fmt.Errorf("use jara cp release publish VERSION BINARY [--arch amd64|arm64], or jara cp release retry")
	if len(args) == 0 {
		return usage
	}
	switch args[0] {
	case "publish":
		flags := flag.NewFlagSet("jara cp release publish", flag.ContinueOnError)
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
		fmt.Printf("Published %s. Workers update to it one at a time; follow it with jara cp releases.\n", positional[0])
		return nil
	case "retry":
		if len(args) != 1 {
			return usage
		}
		a, err := Admin(home, AdminRequest{Command: "release-retry"})
		if err != nil {
			return err
		}
		fmt.Println(a.Value)
		return nil
	}
	return usage
}
