package jara

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"time"

	"krystof.liskovec/jara/internal/machine"
)

// offerClientRelease offers the release the control plane names for this
// client, when it joined one; "no" holds the offer back for a day.
func offerClientRelease(dir string, in *bufio.Reader, out io.Writer, now time.Time, update func(string, io.Writer) error) error {
	c, err := machine.Load(dir)
	if err != nil || c.Role != "client" {
		return nil
	}
	p, ok := machine.AvailableUpdate(dir)
	if !ok {
		return nil
	}
	check := loadUpdateCheck()
	key := "control-plane:" + p.Version
	if check.Snoozed[key] > now.Unix() {
		return nil
	}
	yes, err := askUpdateYes(in, out, fmt.Sprintf("Jara %s is available from your control plane. Install it now?", p.Version), true)
	if errors.Is(err, io.EOF) {
		fmt.Fprintln(out)
		return nil
	}
	if err != nil {
		return err
	}
	if !yes {
		if check.Snoozed == nil {
			check.Snoozed = map[string]int64{}
		}
		check.Snoozed[key] = now.Add(updateSnooze).Unix()
		saveUpdateCheck(check)
		return nil
	}
	return update(dir, out)
}
