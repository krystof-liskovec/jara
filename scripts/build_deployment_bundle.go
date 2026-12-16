// Command build_deployment_bundle packs the source the installers send to a
// host (cmd, internal, deploy and the module files) into the archive the CLI
// embeds. ./install.sh runs it through go generate before it builds Jara.
package main

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const bundleRel = "internal/jara/deploy_bundle.tar.gz"

func main() {
	if len(os.Args) != 2 {
		fail("usage: go run scripts/build_deployment_bundle.go PROJECT_ROOT")
	}
	root, err := filepath.Abs(os.Args[1])
	if err != nil {
		fail(err.Error())
	}
	files := []string{".dockerignore", "go.mod", "go.sum", "scripts/build_deployment_bundle.go"}
	for _, dir := range []string{"cmd", "internal", "deploy"} {
		err = filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil || entry.IsDir() {
				return walkErr
			}
			if !entry.Type().IsRegular() {
				return fmt.Errorf("unsupported non-file deployment asset: %s", path)
			}
			rel, e := filepath.Rel(root, path)
			if e != nil {
				return e
			}
			rel = filepath.ToSlash(rel)
			// Local keys and environment files stay on this machine.
			local := strings.HasPrefix(rel, "deploy/.env") || strings.HasPrefix(rel, "deploy/authorized_keys")
			if !strings.HasSuffix(rel, "_test.go") && rel != bundleRel && !local {
				files = append(files, rel)
			}
			return nil
		})
		if err != nil {
			fail(err.Error())
		}
	}
	sort.Strings(files)
	bundlePath := os.Getenv("JARA_DEPLOY_BUNDLE_OUTPUT")
	if bundlePath == "" {
		bundlePath = filepath.Join(root, filepath.FromSlash(bundleRel))
	}
	if bundlePath, err = filepath.Abs(bundlePath); err != nil {
		fail(err.Error())
	}
	if err = writeBundle(root, files, bundlePath); err != nil {
		fail(err.Error())
	}
	// install.sh builds with an overlay, so the generated archive never
	// replaces the committed one in the working tree.
	if overlayPath := os.Getenv("JARA_DEPLOY_OVERLAY_OUTPUT"); overlayPath != "" {
		data, e := json.Marshal(struct {
			Replace map[string]string `json:"Replace"`
		}{Replace: map[string]string{filepath.Join(root, filepath.FromSlash(bundleRel)): bundlePath}})
		if e != nil {
			fail(e.Error())
		}
		if e = os.WriteFile(overlayPath, data, 0600); e != nil {
			fail(e.Error())
		}
	}
}

// writeBundle writes files as a reproducible gzip'd tar: fixed times and modes.
func writeBundle(root string, files []string, bundlePath string) error {
	if err := os.MkdirAll(filepath.Dir(bundlePath), 0700); err != nil {
		return err
	}
	output, err := os.Create(bundlePath)
	if err != nil {
		return err
	}
	defer output.Close()
	zipper, err := gzip.NewWriterLevel(output, gzip.BestCompression)
	if err != nil {
		return err
	}
	zipper.Header.ModTime = time.Unix(0, 0)
	archive := tar.NewWriter(zipper)
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		header := &tar.Header{Name: rel, Mode: 0644, Size: int64(len(data)), ModTime: time.Unix(0, 0), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
		if err = archive.WriteHeader(header); err != nil {
			return err
		}
		if _, err = archive.Write(data); err != nil {
			return err
		}
	}
	if err = archive.Close(); err != nil {
		return err
	}
	if err = zipper.Close(); err != nil {
		return err
	}
	return output.Close()
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, message)
	os.Exit(1)
}
