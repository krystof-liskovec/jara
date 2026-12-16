package machine

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/wire"
)

// updateSnooze is how long "no" holds back the offer of one release.
const updateSnooze = 24 * time.Hour

func snoozePath(dir, version string) string {
	return filepath.Join(dir, "release-snoozed-"+strings.NewReplacer("/", "_", "..", "_").Replace(version))
}

// offerUpdate asks, at the start of jara on a client, whether to install
// the release its control plane offers; "no" holds that release back for a
// day. It returns whether the release was installed.
func offerUpdate(dir string, in io.Reader, out io.Writer, now time.Time) (bool, error) {
	p, ok := AvailableUpdate(dir)
	if !ok {
		return false, nil
	}
	if info, err := os.Stat(snoozePath(dir, p.Version)); err == nil && now.Sub(info.ModTime()) < updateSnooze {
		return false, nil
	}
	fmt.Fprintf(out, "Jara %s is available from your control plane. Install it now? [Y/n] ", p.Version)
	answer, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && answer == "" {
		fmt.Fprintln(out)
		return false, nil
	}
	if answer = strings.ToLower(strings.TrimSpace(answer)); answer != "" && answer != "y" && answer != "yes" {
		_ = fsutil.WritePrivateFile(snoozePath(dir, p.Version), nil)
		return false, nil
	}
	if err = UpdateClient(dir, out); err != nil {
		return false, err
	}
	return true, nil
}

func agentPinsPath(dir string) string { return filepath.Join(dir, "agent-pins.json") }

// saveAgentPins keeps the agent versions the control plane pins, which a
// client only compares its own with.
func saveAgentPins(dir string, pins map[string]string) {
	if len(pins) == 0 {
		_ = os.Remove(agentPinsPath(dir))
		return
	}
	if data, err := json.Marshal(pins); err == nil {
		_ = fsutil.WritePrivateFile(agentPinsPath(dir), data)
	}
}

// noteOldAgents tells, at most once a day for each pin, about this
// client's agent CLIs that are older than the control plane's pins.
// A client's agents are its owner's to update.
func noteOldAgents(dir string, out io.Writer, now time.Time) {
	data, err := os.ReadFile(agentPinsPath(dir))
	pins := map[string]string{}
	if err != nil || json.Unmarshal(data, &pins) != nil || len(pins) == 0 {
		return
	}
	for _, agent := range slices.Sorted(mapKeys(pins)) {
		pin := pins[agent]
		snooze := snoozePath(dir, "agent-"+agent+"-"+pin)
		if info, err := os.Stat(snooze); err == nil && now.Sub(info.ModTime()) < updateSnooze {
			continue
		}
		path, ok := agentBinary(agent)
		if !ok {
			continue
		}
		if have := agentVersion(path); olderVersion(have, pin) {
			fmt.Fprintf(out, "Your %s is %s; your control plane's workers run %s (npm install --global %s@%s).\n",
				agent, have, pin, wire.AgentPackages[agent], pin)
			_ = fsutil.WritePrivateFile(snooze, nil)
		}
	}
}

// olderVersion says whether version a is older than b, comparing their
// numbers; a version it cannot read is not older.
func olderVersion(a, b string) bool {
	numbers := func(v string) []int {
		v, _, _ = strings.Cut(v, "-")
		var out []int
		for _, part := range strings.Split(v, ".") {
			n, err := strconv.Atoi(part)
			if err != nil {
				return nil
			}
			out = append(out, n)
		}
		return out
	}
	x, y := numbers(a), numbers(b)
	if x == nil || y == nil {
		return false
	}
	return slices.Compare(x, y) < 0
}
