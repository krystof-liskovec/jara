// Package fsutil holds file helpers shared by Jara's packages.
package fsutil

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
)

func WriteJSON(p string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	return WritePrivateFile(p, append(b, '\n'))
}

// WritePrivateFile replaces p atomically with data readable only by its owner.
// The data reaches the disk before the rename, and the rename before it
// returns, so a crash or power loss leaves either the old or the new file,
// never an empty one.
func WritePrivateFile(p string, data []byte) error {
	return writeFileAtomic(p, data, 0600)
}

// ReplaceFile atomically rewrites a file another program owns, like an
// agent's settings. A symlinked file, as dotfile managers make, has its
// target rewritten and stays a link; the file keeps its permissions, and a
// new one is readable only by its owner.
func ReplaceFile(p string, data []byte) error {
	target, err := filepath.EvalSymlinks(p)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		target = p
	}
	perm := os.FileMode(0600)
	if info, err := os.Stat(target); err == nil {
		perm = info.Mode().Perm()
	}
	return writeFileAtomic(target, data, perm)
}

func writeFileAtomic(p string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(p)
	f, err := os.CreateTemp(dir, ".jara-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(perm); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), p); err != nil {
		return err
	}
	return syncDir(dir)
}

// syncDir makes a rename in dir durable. Windows cannot sync a directory;
// its renames are journaled by NTFS.
func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = d.Sync()
	if e := d.Close(); err == nil {
		err = e
	}
	return err
}

func DataRoot() string {
	if p := os.Getenv("JARA_DATA"); p != "" {
		return p
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".local", "share", "jara")
}
