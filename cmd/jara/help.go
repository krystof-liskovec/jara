package main

import (
	"slices"
	"strings"

	"krystof.liskovec/jara/internal/machine"
	"krystof.liskovec/jara/internal/termout"
)

// helped answers `jara COMMAND … --help` with the command's part of the
// usage, without running it: most commands take no flags, and `jara update
// --help` would otherwise update.
func helped(args []string) bool {
	if !slices.Contains(args[1:], "--help") && !slices.Contains(args[1:], "-h") {
		return false
	}
	if args[0] == "worker" {
		return machine.WorkerCommand([]string{"help"}) == nil
	}
	text := commandUsage(args[0])
	if text == "" {
		return false
	}
	termout.Stdout().Help(text)
	return true
}

// commandUsage is the usage's entries for command, "" when it has none.
func commandUsage(command string) string {
	var out strings.Builder
	mine := false
	for _, line := range strings.SplitAfter(usage, "\n") {
		switch rest, entry := strings.CutPrefix(line, "  jara "); {
		case entry:
			names, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
			mine = !strings.HasPrefix(rest, " ") && slices.Contains(strings.Split(names, "|"), command)
		case !strings.HasPrefix(line, "   "): // a heading or a blank line
			mine = false
		}
		if mine {
			out.WriteString(line)
		}
	}
	return out.String()
}
