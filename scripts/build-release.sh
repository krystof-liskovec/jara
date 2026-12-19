#!/bin/sh
# Builds the Jara release binaries for every platform into dist/:
# dist/jara-linux-amd64 and dist/jara-linux-arm64, stamped with VERSION
# (default: deploy/version.sh, the Git commit). Install them on a control plane without Docker
# as /usr/local/lib/jara/jara-linux-* and its own as /usr/local/bin/jara.
set -eu
cd "$(dirname "$0")/.."
version=$(JARA_RELEASE=${1:-} sh deploy/version.sh)
mkdir -p dist
for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath \
    -ldflags "-s -w -X krystof.liskovec/jara/internal/buildinfo.release=$version" \
    -o "dist/jara-linux-$arch" ./cmd/jara
done
echo "Built Jara $version in dist/."
