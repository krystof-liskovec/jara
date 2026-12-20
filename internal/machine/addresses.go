package machine

import (
	"log"
	"slices"
	"strings"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/wire"
)

// adoptAddresses takes the control plane's addresses as this machine's own.
// The one the link runs through stays last while it is not among them: a
// machine keeps the way it reached the control plane until it has linked
// through one of the new addresses, so a wrong one cannot cut it off.
func adoptAddresses(dir, machineID string, offered []string, via string, logger *log.Logger) {
	var addresses []string
	for _, address := range offered {
		address = strings.TrimSpace(address)
		if _, _, err := wire.SplitAddress(address); err == nil && !slices.Contains(addresses, address) {
			addresses = append(addresses, address)
		}
	}
	if len(addresses) == 0 {
		return
	}
	if via != "" && !slices.Contains(addresses, via) {
		addresses = append(addresses, via)
	}
	c, err := Load(dir)
	if err != nil || c.MachineID != machineID || slices.Equal(c.Addresses, addresses) {
		return
	}
	// The pinned host keys first: a saved address must always be known.
	if err = fsutil.WritePrivateFile(knownHostsPath(dir), []byte(wire.KnownHosts(addresses, c.HostKeys))); err != nil {
		logger.Printf("save the control plane's addresses: %v", err)
		return
	}
	previous := c.Addresses
	c.Addresses = addresses
	if err = save(dir, c); err != nil {
		logger.Printf("save the control plane's addresses: %v", err)
		return
	}
	logger.Printf("the control plane's addresses changed from %s to %s", strings.Join(previous, ", "), strings.Join(addresses, ", "))
}

// currentAddresses are the saved addresses of machine id, or fallback when
// they cannot be read or this machine joined elsewhere since.
func currentAddresses(dir, machineID string, fallback []string) []string {
	if c, err := Load(dir); err == nil && c.MachineID == machineID {
		return c.Addresses
	}
	return fallback
}
