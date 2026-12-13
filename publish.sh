#!/usr/bin/env bash
# Publish a released WhatTheDock version to package managers.
#
#   ./publish.sh aur      vX.Y.Z [--dry-run]   # whatthedock-bin on the AUR
#   ./publish.sh homebrew vX.Y.Z [--dry-run]   # allisonhere/homebrew-tap
#   ./publish.sh all      vX.Y.Z [--dry-run]   # both, AUR first
#
# Run ./release.sh first: both packages read the release's checksums file.
# Each step shows its diff and asks before pushing. See docs/packaging.md.
set -euo pipefail
cd "$(dirname "$0")"

target=${1:-}
shift || true
case "$target" in
  aur)      exec bash packaging/aur/publish-aur.sh "$@" ;;
  homebrew) exec bash packaging/homebrew/publish-homebrew.sh "$@" ;;
  all)
    bash packaging/aur/publish-aur.sh "$@"
    exec bash packaging/homebrew/publish-homebrew.sh "$@"
    ;;
  *)
    sed -n '2,9p' "$0" >&2
    exit 2
    ;;
esac
