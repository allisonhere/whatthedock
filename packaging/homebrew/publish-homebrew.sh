#!/usr/bin/env bash
# Publish the whatthedock formula to the allisonhere/homebrew-tap tap.
#
#   packaging/homebrew/publish-homebrew.sh v0.2.0            # render, show diff, confirm, push
#   packaging/homebrew/publish-homebrew.sh v0.2.0 --dry-run  # render and show, never push
#
# Reads checksums from the release's whatthedock-<tag>-checksums.txt, renders
# Formula/whatthedock.rb into a clone of the tap, shows the diff, and pushes
# only after you confirm. If the tap repo doesn't exist yet, it offers to
# create it with gh.
set -euo pipefail

TAP=allisonhere/homebrew-tap
REPO=allisonhere/whatthedock
PROJECT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

version="" dry_run=0
for arg in "$@"; do
  case "$arg" in
    --dry-run) dry_run=1 ;;
    -h|--help) sed -n '2,11p' "$0"; exit 0 ;;
    v*) version=$arg ;;
    *) echo "publish-homebrew.sh: unknown argument '$arg'" >&2; exit 2 ;;
  esac
done
[ -n "$version" ] || { echo "usage: $0 vX.Y.Z [--dry-run]" >&2; exit 2; }
[[ "${version#v}" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "publish-homebrew.sh: $version is not a release tag" >&2; exit 1; }
for tool in gh git; do
  command -v "$tool" >/dev/null || { echo "publish-homebrew.sh: $tool is required" >&2; exit 1; }
done

work=$(mktemp -d "${TMPDIR:-/tmp}/whatthedock-tap-XXXXXX")
keep_work=0
cleanup() { [ "$keep_work" -eq 1 ] || rm -rf "$work"; }
trap cleanup EXIT

sums="whatthedock-${version}-checksums.txt"
gh release download "$version" --repo "$REPO" -p "$sums" -O "$work/checksums" ||
  { echo "publish-homebrew.sh: could not download $sums for $version (releases before multi-platform builds have none)" >&2; exit 1; }

tap_dir="$work/tap"
if ! gh repo clone "$TAP" "$tap_dir" -- --quiet 2>/dev/null; then
  if [ "$dry_run" -eq 1 ]; then
    echo "the tap $TAP doesn't exist yet; a real run would offer to create it"
    git init --quiet "$tap_dir"
  else
    read -r -p "The tap $TAP doesn't exist. Create it as a public repo? [y/N] " answer
    [[ "$answer" =~ ^[Yy]$ ]] || { echo "not created"; exit 1; }
    gh repo create "$TAP" --public --description "Homebrew formulae for allisonhere's tools" >/dev/null
    git init --quiet -b main "$tap_dir"
    git -C "$tap_dir" remote add origin "https://github.com/$TAP.git"
  fi
fi

formula="$tap_dir/Formula/whatthedock.rb"
bash "$PROJECT_DIR/packaging/homebrew/render-formula.sh" --version "$version" --checksums "$work/checksums" --output "$formula"
if command -v ruby >/dev/null; then
  ruby -c "$formula" >/dev/null
fi
git -C "$tap_dir" add -N Formula/whatthedock.rb 2>/dev/null || true
if git -C "$tap_dir" rev-parse --verify --quiet HEAD >/dev/null && git -C "$tap_dir" diff --quiet -- Formula/whatthedock.rb; then
  echo "the tap already has whatthedock ${version#v}; nothing to publish"
  exit 0
fi

echo "whatthedock ${version#v} would be published to $TAP:"
git -C "$tap_dir" --no-pager diff --no-color -- Formula/whatthedock.rb | grep -E '^[+-]' | grep -vE '^[+-]{3}' | head -40 || true

if [ "$dry_run" -eq 1 ]; then
  keep_work=1
  echo ""
  echo "dry run: nothing pushed. Rendered formula kept at $formula"
  exit 0
fi
read -r -p "Push whatthedock ${version#v} to $TAP? [y/N] " answer
if [[ ! "$answer" =~ ^[Yy]$ ]]; then
  keep_work=1
  echo "not pushed. The rendered formula is at $formula"
  exit 1
fi
git -C "$tap_dir" add Formula/whatthedock.rb
git -C "$tap_dir" commit --quiet -m "whatthedock ${version#v}"
git -C "$tap_dir" push --quiet origin HEAD
echo "published whatthedock ${version#v}: brew install $TAP/whatthedock" | sed 's|homebrew-tap/|tap/|'
