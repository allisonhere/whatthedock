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

## Quick path

```sh
./release.sh                      # cut the release; on the done screen press a (AUR) and/or h (Homebrew)
./publish.sh all vX.Y.Z           # or publish later: aur | homebrew | all, add --dry-run to preview
./release.sh -auto -aur -homebrew # unattended release, then both packages (each still asks before pushing)
```

## 1. Cut the release

```sh
./release.sh                    # same as go run ./cmd/release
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
./publish.sh aur vX.Y.Z --dry-run   # render + show the diff, push nothing
./publish.sh aur vX.Y.Z             # same, then asks before pushing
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

## 3. Homebrew tap (`allisonhere/homebrew-tap`)

`packaging/homebrew/` follows the AUR layout: `whatthedock.rb.in` is the
template, and `render-formula.sh` fills the version and the four platform
sha256s from the release's checksums file, refusing to write if any are
missing.

```sh
./publish.sh homebrew vX.Y.Z --dry-run
./publish.sh homebrew vX.Y.Z
```

The script renders `Formula/whatthedock.rb` into a fresh clone of the tap,
checks it with `ruby -c` when Ruby is installed, shows the diff, and pushes
only after you confirm. The first time, it offers to create the public tap
repo with `gh`.

Users install it with:

```sh
brew install allisonhere/tap/whatthedock
```

The macOS binaries are not notarized, and nobody has tested them on a Mac
yet. Homebrew installs them fine. If a user downloads one directly in a
browser, it may need `xattr -d com.apple.quarantine`.
