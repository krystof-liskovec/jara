#!/bin/sh
# Prints the version a build of Jara is named, which the control plane
# publishes to its machines; run it in the repository's root.
#   JARA_RELEASE, when set;
#   otherwise the Git commit (git describe: a tag, or the commit's hash),
#   with -dirty-<hash of the sources> when the sources differ from it;
#   without Git, src-<hash of the sources>.
# A change to the code always changes the name, so machines follow it.
set -eu
if [ -n "${JARA_RELEASE:-}" ]; then
  echo "$JARA_RELEASE"
  exit 0
fi
paths="cmd internal deploy go.mod go.sum"
git() { command git -c safe.directory='*' "$@"; }
# The files the binary is built from: tests and dotfiles aside, and in a
# Git checkout only those Git knows (not ignored ones).
files() {
  if [ -n "${in_git:-}" ]; then
    # shellcheck disable=SC2086
    git ls-files -co --exclude-standard -- $paths
  else
    # shellcheck disable=SC2086
    find $paths -type f
  fi | grep -v -e '_test\.go$' -e '/\.[^/]*$' | while read -r f; do
    [ -f "$f" ] && echo "$f"
  done | LC_ALL=C sort
}
sources() {
  files | xargs sha256sum | sha256sum | cut -c1-8
}
if git rev-parse --git-dir >/dev/null 2>&1; then
  in_git=1
  version=$(git describe --tags --always)
  # shellcheck disable=SC2086
  changed=$(git status --porcelain -- $paths ':(exclude)*_test.go' \
    ':(exclude)deploy/**/.*' ':(exclude)deploy/.*')
  if [ -n "$changed" ]; then
    version="$version-dirty-$(sources)"
  fi
  echo "$version"
else
  echo "src-$(sources)"
fi
