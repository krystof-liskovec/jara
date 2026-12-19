package controlplane

import (
	"log"
	"os"
	"path/filepath"
	"slices"
)

// keepBackups is how many store backups the supervisor keeps.
const keepBackups = 5

// pruneHome removes the installed releases that current, previous and
// pending do not name, and all but the newest keepBackups backups (and the
// one a rollback would use). The supervisor runs it while no server runs.
func pruneHome(home string, logger *log.Logger) {
	keep := []string{readVersion(home, "current"), readVersion(home, "previous"), readVersion(home, "pending")}
	entries, _ := os.ReadDir(versionsDir(home))
	for _, e := range entries {
		if !e.IsDir() || slices.Contains(keep, e.Name()) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(versionsDir(home), e.Name())); err != nil {
			logger.Printf("remove the old version %s: %v", e.Name(), err)
			continue
		}
		logger.Printf("removed the old version %s", e.Name())
	}

	dir := filepath.Join(home, "backups")
	entries, _ = os.ReadDir(dir)
	var backups []string // oldest first: their names begin with the time
	for _, e := range entries {
		if e.IsDir() {
			backups = append(backups, e.Name())
		}
	}
	slices.Sort(backups)
	rollback := lastBackup(home)
	for _, name := range backups[:max(0, len(backups)-keepBackups)] {
		path := filepath.Join(dir, name)
		if path == rollback {
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			logger.Printf("remove the old backup %s: %v", name, err)
			continue
		}
		logger.Printf("removed the old backup %s", name)
	}
}
