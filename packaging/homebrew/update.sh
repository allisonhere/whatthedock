#!/usr/bin/env bash
# Fill packaging/homebrew/whatthedock.rb's version and sha256s from a
# published release's checksums file.  Usage: packaging/homebrew/update.sh v0.1.41
set -euo pipefail
tag=${1:?usage: $0 vX.Y.Z}
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp); trap 'rm -f "$tmp"' EXIT
curl -fsSL -o "$tmp" "https://github.com/allisonhere/whatthedock/releases/download/$tag/whatthedock-$tag-checksums.txt"
python3 - "$here/whatthedock.rb" "$tag" "$tmp" <<'PY'
import re, sys
f, tag, sums = sys.argv[1:]
table = {}
for line in open(sums):
    parts = line.split()
    if len(parts) == 2:
        table[parts[1]] = parts[0]
lines = open(f).read().split("\n")
url_re = re.compile(r'whatthedock-v#\{version\}-(\w+)-(\w+)"')
pending = None
for i, line in enumerate(lines):
    if re.match(r'\s*version "', line):
        lines[i] = re.sub(r'version "[^"]*"', 'version "%s"' % tag.lstrip("v"), line)
    m = url_re.search(line)
    if m:
        pending = "whatthedock-%s-%s-%s" % (tag, m.group(1), m.group(2))
    elif pending and re.match(r'\s*sha256 "', line):
        if pending not in table:
            sys.exit("update.sh: %s missing from checksums" % pending)
        lines[i] = re.sub(r'sha256 "[^"]*"', 'sha256 "%s"' % table[pending], line)
        pending = None
open(f, "w").write("\n".join(lines))
PY
echo "update.sh: whatthedock.rb updated to $tag" >&2
