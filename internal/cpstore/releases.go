package cpstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

// Artifact is one file of a release: the Jara binary for a platform.
type Artifact struct {
	Name   string `json:"name"` // jara-<os>-<arch>
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Release is a published version of Jara that machines update to.
type Release struct {
	Version     string     `json:"version"`
	PublishedAt int64      `json:"published_at"`
	Artifacts   []Artifact `json:"artifacts"`
}

// ArtifactFor is the release's artifact for a platform.
func (r Release) ArtifactFor(os, arch string) (Artifact, bool) {
	for _, a := range r.Artifacts {
		if a.OS == os && a.Arch == arch {
			return a, true
		}
	}
	return Artifact{}, false
}

// VersionRE is what a release version may look like.
var VersionRE = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,63}$`)

// ReleaseDir is where a release's artifacts are kept.
func (s *Store) ReleaseDir(version string) string { return filepath.Join(s.dir, "releases", version) }

// AddArtifact records an artifact of release version, whose file is in
// ReleaseDir already, publishing the release if it is new. A release
// published later is the newer one.
func (s *Store) AddArtifact(ctx context.Context, version string, a Artifact, actor string) error {
	if !VersionRE.MatchString(version) {
		return fmt.Errorf("invalid version %q", version)
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		r := Release{Version: version, PublishedAt: s.unix()}
		var manifest string
		err := tx.QueryRow(`SELECT published_at, manifest FROM releases WHERE version = ?`, version).Scan(&r.PublishedAt, &manifest)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		_ = json.Unmarshal([]byte(manifest), &r.Artifacts)
		kept := r.Artifacts[:0]
		for _, old := range r.Artifacts {
			if old.Name != a.Name {
				kept = append(kept, old)
			}
		}
		r.Artifacts = append(kept, a)
		if _, err = tx.Exec(`INSERT INTO releases (version, published_at, manifest) VALUES (?, ?, ?)
			ON CONFLICT (version) DO UPDATE SET manifest = excluded.manifest`, version, r.PublishedAt, jsonText(r.Artifacts)); err != nil {
			return err
		}
		return Audit(tx, s.unix(), actor, "release.publish", version, a)
	})
}

// Releases lists the releases, newest first.
func (s *Store) Releases(ctx context.Context) ([]Release, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT version, published_at, manifest FROM releases ORDER BY published_at DESC, rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Release
	for rows.Next() {
		var r Release
		var manifest string
		if err = rows.Scan(&r.Version, &r.PublishedAt, &manifest); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(manifest), &r.Artifacts)
		out = append(out, r)
	}
	return out, rows.Err()
}

// Update states of a machine.
const (
	UpdateDraining   = "draining"
	UpdateInstalling = "installing"
	UpdateDone       = "done"
	UpdateFailed     = "failed"
)

// MachineUpdate is where a machine's update to a release stands.
type MachineUpdate struct {
	Machine   string `json:"machine"`
	Version   string `json:"version"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
	UpdatedAt int64  `json:"updated_at"`
}

// SetUpdate records where machine's update to version stands.
func (s *Store) SetUpdate(ctx context.Context, machine, version, state, reason string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		now := s.unix()
		if _, err := tx.Exec(`INSERT INTO machine_updates (machine, version, state, reason, updated_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (machine) DO UPDATE SET version = excluded.version, state = excluded.state,
			reason = excluded.reason, updated_at = excluded.updated_at`, machine, version, state, reason, now); err != nil {
			return err
		}
		if state == UpdateDone || state == UpdateFailed {
			return Audit(tx, now, "control-plane", "machine.update", machine, map[string]string{"version": version, "state": state, "reason": reason})
		}
		return nil
	})
}

// Updates lists the machines' updates.
func (s *Store) Updates(ctx context.Context) ([]MachineUpdate, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT machine, version, state, reason, updated_at FROM machine_updates ORDER BY updated_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MachineUpdate
	for rows.Next() {
		var u MachineUpdate
		if err = rows.Scan(&u.Machine, &u.Version, &u.State, &u.Reason, &u.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// RetryUpdates forgets the failed updates to version, so the rollout
// tries those machines again.
func (s *Store) RetryUpdates(ctx context.Context, version string) (int64, error) {
	var n int64
	err := s.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM machine_updates WHERE version = ? AND state = ?`, version, UpdateFailed)
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		return Audit(tx, s.unix(), "owner", "release.retry", version, nil)
	})
	return n, err
}

// DeleteRelease forgets release version and removes its artifacts.
func (s *Store) DeleteRelease(ctx context.Context, version string) error {
	if !VersionRE.MatchString(version) {
		return fmt.Errorf("invalid version %q", version)
	}
	err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM releases WHERE version = ?`, version); err != nil {
			return err
		}
		return Audit(tx, s.unix(), "control-plane", "release.delete", version, nil)
	})
	if err != nil {
		return err
	}
	return os.RemoveAll(s.ReleaseDir(version))
}
