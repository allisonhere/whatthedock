#!/usr/bin/env bash
# Render packaging/homebrew/whatthedock.rb.in into a concrete formula for one
# release. Checksums must come from the release's whatthedock-<tag>-checksums.txt.
#
#   render-formula.sh --version v1.2.3 --checksums FILE --output PATH
set -euo pipefail

TEMPLATE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/whatthedock.rb.in"
version="" checksums="" output=""
while [ $# -gt 0 ]; do
  case "$1" in
    --version)   version="${2:?--version needs a value}"; shift 2 ;;
    --checksums) checksums="${2:?--checksums needs a value}"; shift 2 ;;
    --template)  TEMPLATE="${2:?--template needs a value}"; shift 2 ;;
    --output)    output="${2:?--output needs a value}"; shift 2 ;;
    *) echo "render-formula.sh: unknown argument '$1'" >&2; exit 2 ;;
  esac
done
[ -n "$version" ] && [ -n "$checksums" ] && [ -n "$output" ] ||
  { echo "usage: render-formula.sh --version vX.Y.Z --checksums FILE --output PATH" >&2; exit 2; }
plain="${version#v}"
[[ "$plain" =~ ^[0-9]+(\.[0-9]+)*$ ]] || { echo "render-formula.sh: '$version' is not a release version" >&2; exit 1; }
tag="v$plain"

sha_for() { awk -v want="$1" '$2 == want || $2 == "*" want { print $1; exit }' "$checksums"; }
args=(-e "s|@VERSION@|$plain|g")
for target in darwin-amd64 darwin-arm64 linux-amd64 linux-arm64; do
  sha=$(sha_for "whatthedock-$tag-$target")
  if [[ ! "$sha" =~ ^[0-9a-f]{64}$ ]]; then
    echo "render-formula.sh: no valid sha256 for whatthedock-$tag-$target in $checksums" >&2
    exit 1
  fi
  placeholder="@SHA256_$(printf '%s' "$target" | tr 'a-z-' 'A-Z_')@"
  args+=(-e "s|$placeholder|$sha|g")
done

rendered=$(sed "${args[@]}" "$TEMPLATE")
if printf '%s' "$rendered" | grep -q '@[A-Z0-9_]\+@'; then
  echo "render-formula.sh: unresolved placeholders remain:" >&2
  printf '%s' "$rendered" | grep -o '@[A-Z0-9_]\+@' | sort -u >&2
  exit 1
fi
mkdir -p "$(dirname "$output")"
printf '%s\n' "$rendered" > "$output"
