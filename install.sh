#!/bin/sh
set -eu

install_with_docker() {
  docker run --rm \
    --user "$(id -u):$(id -g)" \
    --volume "$PWD:/src" \
    --volume "$install_bin_dir:/out" \
    --workdir /src \
    --env HOME=/tmp/jara-home \
    --env GOPATH=/tmp/jara-gopath \
    --env GOCACHE=/tmp/jara-go-cache \
    --env GOMODCACHE=/tmp/jara-go-mod \
    golang:1.27.3-bookworm \
    sh -c 'mkdir -p "$HOME" && JARA_INSTALL_BIN_DIR=/out JARA_INSTALL_NO_RELOAD=1 ./install.sh'
}

build_and_install() {
  install_tmp_dir=$(mktemp -d "${TMPDIR:-/tmp}/jara-install.XXXXXX")
  trap 'rm -rf "$install_tmp_dir"' EXIT
  JARA_DEPLOY_BUNDLE_OUTPUT="$install_tmp_dir/deploy_bundle.tar.gz" \
    JARA_DEPLOY_STAMP_OUTPUT="$install_tmp_dir/build_stamp.json" \
    JARA_DEPLOY_OVERLAY_OUTPUT="$install_tmp_dir/overlay.json" \
    go generate ./internal/jara
  GOBIN="$install_bin_dir" go install -overlay="$install_tmp_dir/overlay.json" ./cmd/jara
}

install_bin_dir=${JARA_INSTALL_BIN_DIR:-"$HOME/.local/bin"}
mkdir -p "$install_bin_dir"
install_bin_dir=$(cd "$install_bin_dir" && pwd) # Docker mounts need an absolute path
if command -v go >/dev/null 2>&1; then
  build_and_install
elif command -v docker >/dev/null 2>&1; then
  echo 'Go is not installed; building Jara in Docker with Go 1.27.3.' >&2
  install_with_docker
else
  echo 'Go 1.27.3+ is required. Install Go or Docker, then rerun ./install.sh.' >&2
  exit 1
fi

# A running daemon keeps the old binary until it restarts; reload restarts it
# once no session is busy, and otherwise says what to wait for.
if [ -z "${JARA_INSTALL_NO_RELOAD:-}" ]; then
  "$install_bin_dir/jara" daemon reload || echo 'Could not restart the Jara daemon; run jara daemon reload later.' >&2
fi
