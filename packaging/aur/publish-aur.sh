#!/usr/bin/env bash
# Publish whatthedock-bin to the AUR for a released tag.
# Ported from TideMail's deploy.sh "Publish AUR" step.
#
#   packaging/aur/publish-aur.sh v0.2.0            # render, show diff, confirm, push
#   packaging/aur/publish-aur.sh v0.2.0 --dry-run  # render and show, never push
#
# 1. Reads binary checksums from the release's whatthedock-<tag>-checksums.txt
#    (the files users download, never a local build).
# 2. Hashes LICENSE, the icons and the desktop entry at the tag, which is what
#    the PKGBUILD's raw.githubusercontent URLs serve.
# 3. Clones the AUR repo and picks pkgrel: 1 for a new pkgver, the published
#    pkgrel if nothing changed, one more if the package changed at the same
#    version.
# 4. Renders PKGBUILD + .SRCINFO, shows the diff, and pushes only after you
#    confirm.
set -euo pipefail

PKGNAME=whatthedock-bin
REPO=allisonhere/whatthedock
AUR_REMOTE="ssh://aur@aur.archlinux.org/${PKGNAME}.git"
PROJECT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# name:path pairs hashed at the tag; names match render-pkgbuild.sh flags.
TAG_FILES=(license:LICENSE icon256:assets/icon-256.png icon512:assets/icon-512.png desktop:packaging/linux/whatthedock.desktop)

version="" dry_run=0
for arg in "$@"; do
  case "$arg" in
    --dry-run) dry_run=1 ;;
    -h|--help) sed -n '2,17p' "$0"; exit 0 ;;
    v*) version=$arg ;;
    *) echo "publish-aur.sh: unknown argument '$arg'" >&2; exit 2 ;;
  esac
done
[ -n "$version" ] || { echo "usage: $0 vX.Y.Z [--dry-run]" >&2; exit 2; }
pkgver="${version#v}"
[[ "$pkgver" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "publish-aur.sh: $version is not a release tag" >&2; exit 1; }
for tool in gh git makepkg sha256sum; do
  command -v "$tool" >/dev/null || { echo "publish-aur.sh: $tool is required" >&2; exit 1; }
done

say() { printf '%s\n' "$*"; }
work=$(mktemp -d "${TMPDIR:-/tmp}/${PKGNAME}-XXXXXX")
keep_work=0
cleanup() { [ "$keep_work" -eq 1 ] || rm -rf "$work"; }
trap cleanup EXIT

# tag_file_sha256 hashes one file's blob at the tag. Piping git straight into
# sha256sum would hide a missing file and hash empty input (e3b0c442…), a
# digest that looks real and publishes a PKGBUILD nobody can build.
tag_file_sha256() {
  local tmp="$work/tagfile"
  if ! git -C "$PROJECT_DIR" show "${version}:$1" > "$tmp" 2>/dev/null || [ ! -s "$tmp" ]; then
    return 1
  fi
  sha256sum "$tmp" | cut -d' ' -f1
}

sums="whatthedock-${version}-checksums.txt"
x86_asset="whatthedock-${version}-linux-amd64"
arm_asset="whatthedock-${version}-linux-arm64"
gh release download "$version" --repo "$REPO" -p "$sums" -O "$work/checksums" ||
  { echo "publish-aur.sh: could not download $sums for $version (releases before multi-platform builds have none)" >&2; exit 1; }
sha_for() { awk -v want="$1" '$2 == want || $2 == "*" want { print $1; exit }' "$work/checksums"; }
sha_x86=$(sha_for "$x86_asset")
sha_arm=$(sha_for "$arm_asset")
[ -n "$sha_x86" ] && [ -n "$sha_arm" ] || { echo "publish-aur.sh: $sums does not list both Linux binaries" >&2; exit 1; }

git -C "$PROJECT_DIR" fetch --quiet --tags origin 2>/dev/null || true
render_args=(--version "$version" --sha256-x86_64 "$sha_x86" --sha256-aarch64 "$sha_arm")
for entry in "${TAG_FILES[@]}"; do
  name=${entry%%:*} path=${entry#*:}
  sha=$(tag_file_sha256 "$path") || { echo "publish-aur.sh: no $path at $version; the tag must carry it" >&2; exit 1; }
  render_args+=("--sha256-$name" "$sha")
  say "  $path at $version  $sha"
done
say "  x86_64  $x86_asset  $sha_x86"
say "  aarch64 $arm_asset  $sha_arm"

repo_dir="$work/aur"
if git clone --quiet "$AUR_REMOTE" "$repo_dir" 2>/dev/null; then
  [ -f "$repo_dir/PKGBUILD" ] || say "$PKGNAME is not on the AUR yet; this will create it"
else
  say "could not clone $PKGNAME; starting a fresh repository"
  git init --quiet "$repo_dir"
  git -C "$repo_dir" remote add origin "$AUR_REMOTE"
fi
old_ver=$(grep -m1 '^pkgver=' "$repo_dir/PKGBUILD" 2>/dev/null | cut -d= -f2 || true)
old_rel=$(grep -m1 '^pkgrel=' "$repo_dir/PKGBUILD" 2>/dev/null | cut -d= -f2 || true)

render() {
  bash "$PROJECT_DIR/packaging/aur/render-pkgbuild.sh" "${render_args[@]}" --pkgrel "$1" --output "$repo_dir/PKGBUILD"
  (cd "$repo_dir" && makepkg --printsrcinfo > .SRCINFO)
  git -C "$repo_dir" add -N PKGBUILD .SRCINFO 2>/dev/null || true
}

pkgrel=1
[ -n "$old_ver" ] && [ "$old_ver" = "$pkgver" ] && pkgrel=${old_rel:-1}
render "$pkgrel"
if [ -n "$old_ver" ] && [ "$old_ver" = "$pkgver" ]; then
  if git -C "$repo_dir" diff --quiet -- PKGBUILD .SRCINFO; then
    say "the AUR already has $PKGNAME ${pkgver}-${pkgrel}; nothing to publish"
    exit 0
  fi
  pkgrel=$((pkgrel + 1))
  say "same pkgver, changed package; bumping pkgrel to $pkgrel"
  render "$pkgrel"
fi

say ""
say "$PKGNAME ${pkgver}-${pkgrel} would be published${old_ver:+ (replacing ${old_ver}-${old_rel:-1})}:"
git -C "$repo_dir" --no-pager diff --no-color -- PKGBUILD .SRCINFO | grep -E '^[+-]' | grep -vE '^[+-]{3}' | head -40 || true

if [ "$dry_run" -eq 1 ]; then
  keep_work=1
  say ""
  say "dry run: nothing pushed. Rendered package kept at $repo_dir"
  exit 0
fi
read -r -p "Push $PKGNAME ${pkgver}-${pkgrel} to the AUR? [y/N] " answer
if [[ ! "$answer" =~ ^[Yy]$ ]]; then
  keep_work=1
  say "not pushed. The rendered package is at $repo_dir"
  exit 1
fi

git -C "$repo_dir" add PKGBUILD .SRCINFO
msg="Update to ${pkgver}-${pkgrel}"
[ -z "$old_ver" ] && msg="Add $PKGNAME ${pkgver}-${pkgrel}"
git -C "$repo_dir" commit --quiet -m "$msg"
git -C "$repo_dir" push origin HEAD:master
say "published $PKGNAME ${pkgver}-${pkgrel}: https://aur.archlinux.org/packages/$PKGNAME"
