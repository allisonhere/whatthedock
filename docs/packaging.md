# Packaging & publishing

Each release (`go run ./cmd/release` or `./release.sh`) builds and uploads,
with `CGO_ENABLED=0`:

- `whatthedock-<tag>-{linux,darwin}-{amd64,arm64}`: the binaries
- `<binary>.sig`: an ed25519 signature for each, used by the self-updater
- `whatthedock-<tag>-checksums.txt`: sha256 for every binary and `.sig`, in `sha256sum -c` format

`scripts/install.sh` and the in-app updater pick
`whatthedock-<tag>-<os>-<arch>` for the platform they run on.

**Package-managed installs don't self-update.** A binary in `/usr/bin` (AUR,
distro packages) or a Homebrew Cellar turns the in-app updater off. Settings
shows "managed by your package manager", and a manual check prints the
command to run instead. Distro builds can set the command explicitly:

```sh
go build -ldflags "-X 'github.com/allisonhere/whatthedock/internal/update.UpdatesManagedExternally=sudo apt upgrade whatthedock'" ./cmd/whatthedock
```

## 1. Cut the release

```sh
go run ./cmd/release            # or ./release.sh for the unattended path
```

Check that the GitHub release has 4 binaries, 4 `.sig` files and the
checksums file. Package publishing needs the checksums file, so a release
from before multi-platform builds can't be packaged.

## 2. AUR (`whatthedock-bin`)

This uses the same layout as TideMail (`packaging/aur/`):

| File | Purpose |
| --- | --- |
| `PKGBUILD.in` | The template. Edit this, never a rendered `PKGBUILD`. |
| `render-pkgbuild.sh` | Fills version, `pkgrel` and checksums into the template, and refuses to write output if any placeholder is left. |
| `publish-aur.sh` | Renders and publishes for a released tag. |
| `../linux/whatthedock.desktop` | The desktop entry the package installs, fetched from the tag. |

Publish (your AUR SSH key is the same one tide and tidemail use):

```sh
packaging/aur/publish-aur.sh vX.Y.Z --dry-run   # render + show the diff, push nothing
packaging/aur/publish-aur.sh vX.Y.Z             # same, then asks before pushing
```

The script:

1. reads the binary checksums from the release's checksums file, never from a
   local build;
2. hashes `LICENSE`, both icons and the desktop entry at the tag;
3. clones the AUR repo and picks `pkgrel`: 1 for a new version, the published
   one if nothing changed (and stops there), one more if the package changed
   at the same version;
4. renders `PKGBUILD` and `.SRCINFO`, shows the diff, and pushes only after
   you confirm.

The first run creates the package. The AUR serves an empty repository for
any name, so only a pushed `PKGBUILD` makes it exist.

Render by hand:

```sh
bash packaging/aur/render-pkgbuild.sh --version vX.Y.Z --pkgrel 1 \
  --sha256-x86_64 <h> --sha256-aarch64 <h> --sha256-license <h> \
  --sha256-icon256 <h> --sha256-icon512 <h> --sha256-desktop <h> \
  --output /tmp/aur/PKGBUILD
cd /tmp/aur && makepkg --printsrcinfo > .SRCINFO && makepkg -f
```

`aur_pkgbuild_test.go` covers the renderer, including that `makepkg` accepts
its output.

## 3. Homebrew tap

One-time setup: create the public GitHub repo `allisonhere/homebrew-tap` and
add an empty `Formula/` directory to it.

For each release:

```sh
packaging/homebrew/update.sh vX.Y.Z  # fills version + the four sha256s
git clone https://github.com/allisonhere/homebrew-tap.git /tmp/tap   # first time
cp packaging/homebrew/whatthedock.rb /tmp/tap/Formula/whatthedock.rb
cd /tmp/tap && git add Formula/whatthedock.rb
git commit -m "whatthedock X.Y.Z" && git push
```

Users install it with:

```sh
brew install allisonhere/tap/whatthedock
```

The macOS binaries are not notarized, and nobody has tested them on a Mac
yet. Homebrew installs them fine. If a user downloads one directly in a
browser, it may need `xattr -d com.apple.quarantine`.
