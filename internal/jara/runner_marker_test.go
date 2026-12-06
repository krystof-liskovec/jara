package jara

import (
	"strconv"
	"sync"
	"testing"
)

// Concurrent marker updates (the link marking the session lost while a
// checkpoint records its sequence) must not erase each other's changes.
func TestLocalRunnerMarkerUpdatesDoNotLoseChanges(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	const writers = 20
	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := updateLocalRunnerMarker("local-abc", func(m *localRunnerMarker) {
				if m.Versions == nil {
					m.Versions = map[string]string{}
				}
				m.Versions[strconv.Itoa(i)] = "v"
				m.Lost = m.Lost || i == 0
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	marker := loadLocalRunnerMarker("local-abc")
	if len(marker.Versions) != writers || !marker.Lost {
		t.Fatalf("marker kept %d of %d updates, lost=%v", len(marker.Versions), writers, marker.Lost)
	}
}
