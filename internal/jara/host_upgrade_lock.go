package jara

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// hostUpgradeLockPath is the lock the client takes beside the deployment
// root: ~/.jara-deploy-NAME.upgrade.lock for both the guided .jara-deploy-NAME
// directory and the legacy jara-deploy-NAME one.
func hostUpgradeLockPath(root string) string {
	base := strings.TrimPrefix(filepath.Base(root), ".")
	return filepath.Join(filepath.Dir(root), "."+base+".upgrade.lock")
}

func checkHostUpgradeLock(root string) error {
	_, err := os.Stat(hostUpgradeLockPath(root))
	if err == nil {
		return fmt.Errorf("Jara deployment upgrade is in progress; retry after it finishes")
	}
	if !os.IsNotExist(err) {
		return err
	}
	return nil
}
