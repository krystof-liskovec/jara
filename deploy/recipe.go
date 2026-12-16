// Package deploy carries the worker image's recipe, so every Jara binary
// knows which image it belongs with.
package deploy

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"slices"
)

// The files the worker image's runtime layer is made of. A change to any
// of them is an image change; the Jara binary itself is updated as a
// release instead.
//
//go:embed worker/Dockerfile worker/entrypoint.sh codex-launcher.sh claude-launcher.sh mise.toml profile.sh seccomp/codex.json
var workerRecipe embed.FS

// WorkerImageRevision is a short fingerprint of the worker image's recipe.
func WorkerImageRevision() string {
	var names []string
	_ = fs.WalkDir(workerRecipe, ".", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, path)
		}
		return err
	})
	slices.Sort(names)
	sum := sha256.New()
	for _, name := range names {
		data, _ := workerRecipe.ReadFile(name)
		sum.Write([]byte(name + "\x00"))
		sum.Write(data)
		sum.Write([]byte{0})
	}
	return hex.EncodeToString(sum.Sum(nil))[:12]
}
