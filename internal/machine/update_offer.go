package machine

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/termout"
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
	termout.New(out).Ask("Jara %s is available from your control plane. Install it now? [Y/n]", p.Version)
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
