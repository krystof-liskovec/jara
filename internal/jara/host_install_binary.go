package jara

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// A direct install runs this very binary on the host when both are the same
// platform. Otherwise it builds Jara for the host from the source bundled in
// this CLI, which needs Go here.

// hostPlatform maps `uname -s` and `uname -m` to Go's names.
func hostPlatform(system, machine string) (goos, goarch, goarm string, err error) {
	switch strings.ToLower(strings.TrimSpace(system)) {
	case "linux":
		goos = "linux"
	case "darwin":
		goos = "darwin"
	default:
		return "", "", "", fmt.Errorf("Jara runs directly only on Linux and macOS hosts, not %q", system)
	}
	switch strings.TrimSpace(machine) {
	case "x86_64", "amd64":
		goarch = "amd64"
	case "aarch64", "arm64":
		goarch = "arm64"
	case "armv7l", "armv7":
		goarch, goarm = "arm", "7"
	case "riscv64":
		goarch = "riscv64"
	default:
		return "", "", "", fmt.Errorf("unsupported host processor %q", machine)
	}
	return goos, goarch, goarm, nil
}

// hostBinary returns Jara for the host's platform, gzip-compressed.
func hostBinary(goos, goarch, goarm string, log io.Writer) ([]byte, error) {
	var binary []byte
	var err error
	if goos == runtime.GOOS && goarch == runtime.GOARCH && goarm == "" {
		var self string
		if self, err = os.Executable(); err == nil {
			binary, err = os.ReadFile(self)
		}
	} else {
		fmt.Fprintf(log, "Building Jara for %s/%s from the source bundled in this CLI...\n", goos, goarch)
		binary, err = crossBuildJara(goos, goarch, goarm)
	}
	if err != nil {
		return nil, err
	}
	var packed bytes.Buffer
	zipper, err := gzip.NewWriterLevel(&packed, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if _, err = zipper.Write(binary); err != nil {
		return nil, err
	}
	if err = zipper.Close(); err != nil {
		return nil, err
	}
	return packed.Bytes(), nil
}

// crossBuildJara builds the bundled source for another platform.
func crossBuildJara(goos, goarch, goarm string) ([]byte, error) {
	bundle := deploymentBundle()
	if len(bundle) == 0 {
		return nil, fmt.Errorf("this Jara build has no bundled source; install the host from a client built with install.sh")
	}
	if _, err := exec.LookPath("go"); err != nil {
		return nil, fmt.Errorf("the host is %s/%s, unlike this computer; building Jara for it needs Go here: %w", goos, goarch, err)
	}
	dir, err := os.MkdirTemp("", "jara-host-build-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err = extractBundle(bundle, dir); err != nil {
		return nil, fmt.Errorf("unpack the bundled source: %w", err)
	}
	out := filepath.Join(dir, "jara-host")
	build := exec.Command("go", "build", "-tags", "jara_server", "-trimpath", "-o", out, "./cmd/jara")
	build.Dir = dir
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch, "GOARM="+goarm)
	if output, e := build.CombinedOutput(); e != nil {
		return nil, fmt.Errorf("build Jara for %s/%s: %w: %s", goos, goarch, e, strings.TrimSpace(string(output)))
	}
	return os.ReadFile(out)
}

// extractBundle unpacks a deployment bundle into dir, refusing paths that
// would leave it.
func extractBundle(bundle []byte, dir string) error {
	unzipped, err := gzip.NewReader(bytes.NewReader(bundle))
	if err != nil {
		return err
	}
	archive := tar.NewReader(unzipped)
	for {
		header, err := archive.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.FromSlash(header.Name)
		if !filepath.IsLocal(name) {
			return fmt.Errorf("unsafe path %q in the bundle", header.Name)
		}
		target := filepath.Join(dir, name)
		switch header.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(target, 0700)
		case tar.TypeReg:
			if err = os.MkdirAll(filepath.Dir(target), 0700); err == nil {
				err = writeBundleFile(target, archive)
			}
		}
		if err != nil {
			return err
		}
	}
}

func writeBundleFile(target string, from io.Reader) error {
	file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, from)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return err
}
