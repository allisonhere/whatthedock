#!/bin/sh
# Installs the latest whatthedock GitHub release for your platform.
#
#   curl -fsSL https://raw.githubusercontent.com/allisonhere/whatthedock/main/scripts/install.sh | sh
#
# Override the install location with INSTALL_DIR (default: /usr/local/bin,
# falling back to ~/.local/bin if that isn't writable).
set -eu

repo="allisonhere/whatthedock"

# The release signing key: releasePublicKeyHex in internal/update/verify.go,
# as the base64 body of a PEM public key.
public_key="MCowBQYDK2VwAyEAHfftUd6j13ycnN2mtpgG6sdDjKK3j0x+Dtbnn824dEc="

# fail stops the install. Any version already installed is still in place.
fail() {
	echo "install: $1" >&2
	exit 1
}

os=$(uname -s)
case "$os" in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*)
		echo "install: unsupported OS '$os' (only Linux and macOS releases are published)" >&2
		exit 1
		;;
esac

arch=$(uname -m)
case "$arch" in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*)
		echo "install: unsupported architecture '$arch'" >&2
		exit 1
		;;
esac

echo "install: fetching latest release info..." >&2
release_json=$(curl -fsSL "https://api.github.com/repos/$repo/releases/latest") ||
	{
		echo "install: could not reach the GitHub API to find the latest release" >&2
		exit 1
	}

# Avoids a jq dependency: tag_name is always a top-level, single-line JSON
# string field in the releases API response.
tag=$(printf '%s' "$release_json" | grep -o '"tag_name": *"[^"]*"' | head -1 | sed 's/.*"\([^"]*\)"$/\1/')
if [ -z "$tag" ]; then
	echo "install: no published release found for $repo yet" >&2
	exit 1
fi

asset="whatthedock-$tag-$os-$arch"
release_url="https://github.com/$repo/releases/download/$tag"

install_dir=${INSTALL_DIR:-/usr/local/bin}
if [ ! -w "$install_dir" ] && [ -z "${INSTALL_DIR:-}" ]; then
	install_dir="$HOME/.local/bin"
fi
mkdir -p "$install_dir" || fail "could not create $install_dir"

# The new binary is staged next to the one it replaces, so the final mv is an
# atomic rename and nothing touches a working install until the download has
# been checked.
staged=
work=
cleanup() {
	[ -z "$staged" ] || rm -f "$staged"
	[ -z "$work" ] || rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
work=$(mktemp -d) || fail "could not create a temporary directory"
staged=$(mktemp "$install_dir/.whatthedock.XXXXXX") || fail "cannot write to $install_dir"

echo "install: downloading $asset ($tag)..." >&2
if ! curl -fsSL -o "$staged" "$release_url/$asset"; then
	echo "install: could not download $release_url/$asset" >&2
	fail "$os/$arch may not be published for $tag yet"
fi

# Every release binary has a raw ed25519 signature. Only OpenSSL 3 and later
# can check one from a shell; LibreSSL (macOS) and OpenSSL 1.x can't, so there
# the published checksum at least catches a damaged download.
checksum=
if command -v sha256sum >/dev/null 2>&1; then
	checksum="sha256sum"
elif command -v shasum >/dev/null 2>&1; then
	checksum="shasum -a 256"
fi
case "$(openssl version 2>/dev/null || true)" in
	"OpenSSL "[3-9].*)
		curl -fsSL -o "$work/sig" "$release_url/$asset.sig" ||
			fail "could not download the signature for $asset"
		printf '%s\n' "-----BEGIN PUBLIC KEY-----" "$public_key" "-----END PUBLIC KEY-----" >"$work/key.pem"
		openssl pkeyutl -verify -pubin -inkey "$work/key.pem" -rawin -in "$staged" -sigfile "$work/sig" >/dev/null 2>&1 ||
			fail "the signature of $asset does not match; not installing it"
		echo "install: signature verified" >&2
		;;
	*)
		if [ -n "$checksum" ]; then
			curl -fsSL -o "$work/sums" "$release_url/whatthedock-$tag-checksums.txt" ||
				fail "could not download the checksums for $tag"
			want=$(awk -v name="$asset" '$2 == name { print $1 }' "$work/sums")
			got=$($checksum <"$staged" | awk '{ print $1 }')
			if [ -z "$want" ] || [ "$want" != "$got" ]; then
				fail "the checksum of $asset does not match; not installing it"
			fi
			echo "install: checksum verified (checking the signature needs OpenSSL 3 or later)" >&2
		else
			echo "install: warning: no OpenSSL 3 or sha256 tool found; the download was not verified" >&2
		fi
		;;
esac

# stdin is redirected because under "curl | sh" it is the rest of this script.
chmod 755 "$staged"
version=$("$staged" --version </dev/null) || version=
case "$version" in
	"whatthedock $tag" | "whatthedock $tag "*) ;;
	*) fail "the downloaded binary does not run on this system; not installing it" ;;
esac

mv -f "$staged" "$install_dir/whatthedock" || fail "could not replace $install_dir/whatthedock"
staged=

echo "install: installed whatthedock $tag to $install_dir/whatthedock" >&2
case ":$PATH:" in
	*":$install_dir:"*) ;;
	*) echo "install: $install_dir is not on your PATH — add it, e.g. export PATH=\"$install_dir:\$PATH\"" >&2 ;;
esac

# Linux: add the app icon and a launcher entry. A release built before the
# subcommand existed would start the TUI instead of installing anything, so
# only run it if this binary knows it.
if [ "$os" = linux ] && grep -aq 'whatthedock install-desktop' "$install_dir/whatthedock"; then
	"$install_dir/whatthedock" install-desktop >&2 ||
		echo "install: could not add the launcher entry (whatthedock itself is installed)" >&2
fi

echo "$version"
