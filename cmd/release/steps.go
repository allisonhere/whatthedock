package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/update"
)

// releasePlanSteps returns the checklist shown on screenConfirm/screenRunning
// — must list the same steps, in the same order, that runReleaseCmd actually
// executes.
func releasePlanSteps(version string) []stepStatus {
	labels := []string{
		fmt.Sprintf("Build %d binaries (%s)", len(releaseTargets), targetList()),
		"Sign binaries + write " + checksumsName(version),
		"Tag " + version,
		"Push tag to origin",
		"Publish GitHub release",
	}
	steps := make([]stepStatus, len(labels))
	for i, l := range labels {
		steps[i] = stepStatus{label: l}
	}
	return steps
}

// releaseTarget is one GOOS/GOARCH pair a release publishes a binary for.
type releaseTarget struct{ goos, goarch string }

// releaseTargets is every platform a release ships. Asset names follow
// update.AssetName's whatthedock-<tag>-<os>-<arch> scheme, so the
// self-updater on each platform finds its own binary unchanged.
var releaseTargets = []releaseTarget{
	{"linux", "amd64"},
	{"linux", "arm64"},
	{"darwin", "amd64"},
	{"darwin", "arm64"},
}

func targetList() string {
	parts := make([]string, len(releaseTargets))
	for i, t := range releaseTargets {
		parts[i] = t.goos + "/" + t.goarch
	}
	return strings.Join(parts, ", ")
}

// releaseBinaryName is the asset name for the host platform (kept for the
// existing test and for parity with update.AssetName).
func releaseBinaryName(version string) string {
	return targetBinaryName(version, releaseTarget{runtime.GOOS, runtime.GOARCH})
}

func targetBinaryName(version string, t releaseTarget) string {
	return fmt.Sprintf("whatthedock-%s-%s-%s", version, t.goos, t.goarch)
}

// checksumsName is the sha256 manifest uploaded alongside the binaries
// (sha256sum format) — consumed by packaging/aur/update.sh and
// packaging/homebrew/update.sh.
func checksumsName(version string) string {
	return fmt.Sprintf("whatthedock-%s-checksums.txt", version)
}

// writeChecksums writes "<sha256>  <basename>" lines for paths to outPath,
// the format `sha256sum -c` accepts.
func writeChecksums(outPath string, paths []string) error {
	var b strings.Builder
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%x  %s\n", sha256.Sum256(data), filepath.Base(p))
	}
	return os.WriteFile(outPath, []byte(b.String()), 0o644)
}

// runReleaseCmd runs every release step in order on its own goroutine (this
// closure already runs off the Bubble Tea event loop's goroutine, the same
// as every other long-running tea.Cmd in this codebase), sending a
// stepEvent before and after each step into events. It stops at the first
// error rather than continuing partway through a broken release.
func runReleaseCmd(version string, dryRun bool, events chan stepEvent) tea.Cmd {
	return func() tea.Msg {
		defer close(events)
		plan := releasePlanSteps(version)
		var binPaths, sigPaths []string
		for _, t := range releaseTargets {
			bp := "dist/" + targetBinaryName(version, t)
			binPaths = append(binPaths, bp)
			sigPaths = append(sigPaths, bp+".sig")
		}
		sumsPath := "dist/" + checksumsName(version)

		run := func(index int, fn func() (string, error)) bool {
			label := plan[index].label
			events <- stepEvent{index: index, label: label, starting: true}
			out, err := fn()
			events <- stepEvent{index: index, label: label, output: out, err: err}
			return err == nil
		}

		ok := run(0, func() (string, error) {
			var outs []string
			for i, t := range releaseTargets {
				out, err := buildBinary(version, t, binPaths[i])
				if err != nil {
					return out, fmt.Errorf("%s/%s: %w", t.goos, t.goarch, err)
				}
				outs = append(outs, binPaths[i])
			}
			return strings.Join(outs, "\n"), nil
		})
		if !ok {
			events <- stepEvent{done: true}
			return nil
		}

		// Signing runs for real even in a dry run — like the build itself,
		// it's a local, non-destructive step (nothing pushed or published),
		// so a dry run doubles as a safe way to confirm the signing key is
		// set up correctly before ever touching git or GitHub. No key set
		// is a hard failure either way: this repo never publishes an
		// unsigned release (see internal/update/verify.go — the app
		// refuses to install one).
		ok = run(1, func() (string, error) {
			for i := range binPaths {
				if _, err := signReleaseBinary(binPaths[i], sigPaths[i]); err != nil {
					return "", err
				}
			}
			if err := writeChecksums(sumsPath, append(append([]string{}, binPaths...), sigPaths...)); err != nil {
				return "", err
			}
			return strings.Join(append(append([]string{}, sigPaths...), sumsPath), "\n"), nil
		})
		if !ok {
			events <- stepEvent{done: true}
			return nil
		}

		ok = run(2, func() (string, error) {
			if dryRun {
				return "(dry run) git tag " + version, nil
			}
			return runCmd("git", "tag", version)
		})
		if !ok {
			events <- stepEvent{done: true}
			return nil
		}

		ok = run(3, func() (string, error) {
			if dryRun {
				return "(dry run) git push origin " + version, nil
			}
			return runCmd("git", "push", "origin", version)
		})
		if !ok {
			events <- stepEvent{done: true}
			return nil
		}

		run(4, func() (string, error) {
			args := []string{"release", "create", version}
			args = append(args, binPaths...)
			args = append(args, sigPaths...)
			args = append(args, sumsPath, "--title", version, "--generate-notes")
			if dryRun {
				return "(dry run) gh " + strings.Join(args, " "), nil
			}
			return runCmd("gh", args...)
		})

		events <- stepEvent{done: true}
		return nil
	}
}

// loadSigningKey checks signingKeyEnvVar first — unchanged precedence for
// anyone already exporting it (CI, a deliberate one-off override) — then
// falls back to signingKeyFile so a local release doesn't need
// re-exporting or re-pasting the key every time.
func loadSigningKey() (string, error) {
	if key := os.Getenv(signingKeyEnvVar); key != "" {
		return key, nil
	}
	data, err := os.ReadFile(signingKeyFile)
	if err != nil {
		return "", fmt.Errorf("%s is not set and %s doesn't exist — run `go run ./cmd/release -genkey` once, then either export %s or save the key to %s", signingKeyEnvVar, signingKeyFile, signingKeyEnvVar, signingKeyFile)
	}
	return strings.TrimSpace(string(data)), nil
}

// signReleaseBinary reads binPath, signs it with the private key from
// loadSigningKey, and writes the raw detached signature to sigPath.
func signReleaseBinary(binPath, sigPath string) (string, error) {
	key, err := loadSigningKey()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(binPath)
	if err != nil {
		return "", err
	}
	sig, err := signBinary(key, data)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(sigPath, sig, 0o644); err != nil {
		return "", err
	}
	return sigPath, nil
}

func buildBinary(version string, t releaseTarget, outPath string) (string, error) {
	if err := os.MkdirAll("dist", 0o755); err != nil {
		return "", err
	}
	commit, _ := runCmd("git", "rev-parse", "--short", "HEAD")
	commit = strings.TrimSpace(commit)
	date := time.Now().UTC().Format("2006-01-02")
	ldflags := fmt.Sprintf("-X main.version=%s -X main.commit=%s -X main.date=%s", version, commit, date)
	cmd := exec.Command("go", "build", "-buildvcs=false", "-ldflags", ldflags, "-o", outPath, "./cmd/whatthedock")
	cmd.Env = append(os.Environ(), "GOOS="+t.goos, "GOARCH="+t.goarch, "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func runCmd(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// currentBranch, isDirty, and latestTag gather repo state shown on
// screenVersion — run synchronously before the Bubble Tea program starts
// since they're fast, local, read-only git calls.
func currentBranch() string {
	out, err := runCmd("git", "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "?"
	}
	return out
}

// isDirty is a var (not a plain func) so runAuto's dirty-tree refusal is
// testable without shelling out to git in a real repo — see
// steps_test.go.
var isDirty = defaultIsDirty

func defaultIsDirty() bool {
	out, err := runCmd("git", "status", "--porcelain")
	return err == nil && out != ""
}

// gitStatusShort returns `git status --short`'s lines — shown on
// screenCommit so committing from inside the tool is as transparent as
// the rest of it (screenVersion already shows real commit log content
// rather than a bare prompt, screenConfirm shows the real step plan).
func gitStatusShort() []string {
	out, err := runCmd("git", "status", "--short")
	if err != nil || out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// commitAll stages everything (git add -A) and commits it with message —
// screenCommit's action once a message is typed. Not used by -auto:
// runAuto refuses a dirty tree outright rather than committing on a
// human's behalf with nothing reviewing the file list.
func commitAll(message string) error {
	if _, err := runCmd("git", "add", "-A"); err != nil {
		return err
	}
	_, err := runCmd("git", "commit", "-m", message)
	return err
}

func latestTag() string {
	out, err := runCmd("git", "tag", "--list", "v*")
	if err != nil || out == "" {
		return ""
	}
	tags := strings.Split(out, "\n")
	sort.Slice(tags, func(i, j int) bool { return compareVersions(tags[i], tags[j]) > 0 })
	return tags[0]
}

// tagExists reports whether version is already a tag in this repo. Checked
// before a release ever starts (screenVersion's "enter" handler, and
// runAuto) — the Tag step itself only discovers a collision after Build
// and Sign have already run, which is a slow, confusing way to find out a
// hand-typed or overridden version was wrong (the version-input field only
// supports backspace-from-end/append-at-end editing with no real cursor,
// so overshooting past the intended edit point and landing on an
// already-used version, e.g. typing over "v0.1.24" down to "v0.1.4", is an
// easy mistake to make without noticing).
func tagExists(version string) bool {
	_, err := runCmd("git", "rev-parse", "--verify", "-q", "refs/tags/"+version)
	return err == nil
}

// signingKeyPreflightErr verifies the configured signing key actually
// corresponds to the public key baked into internal/update, before a release
// ever starts. Without this, a rotated key whose companion public key wasn't
// updated (or vice versa) would build and sign successfully and only fail at
// install time on every user's machine, with the updater refusing the
// download. Returns nil when the key is present and matches.
func signingKeyPreflightErr() error {
	key, err := loadSigningKey()
	if err != nil {
		return err
	}
	matches, err := update.SigningKeyMatches(key)
	if err != nil {
		return err
	}
	if !matches {
		return fmt.Errorf("the configured signing key does not match internal/update/verify.go's releasePublicKeyHex — every installed app would reject this release. Update the key or the constant so they match")
	}
	return nil
}

// commitLog returns the last n "<short-sha> <subject>" lines, most recent
// first — shown on screenVersion so there's real repo content to look at
// the moment the tool opens, not just a bare version prompt.
func commitLog(n int) []string {
	out, err := runCmd("git", "log", fmt.Sprintf("-%d", n), "--pretty=format:%h %s")
	if err != nil || out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// commitsSince returns commitLog-style lines for every commit after ref
// (typically the latest tag) up to HEAD — what would actually go into this
// release. Falls back to commitLog if ref is empty (no prior tag yet).
func commitsSince(ref string, max int) []string {
	if ref == "" {
		return commitLog(max)
	}
	out, err := runCmd("git", "log", ref+"..HEAD", "--pretty=format:%h %s")
	if err != nil || out == "" {
		return nil
	}
	lines := strings.Split(out, "\n")
	if len(lines) > max {
		lines = lines[:max]
	}
	return lines
}

// diffStatSince returns the summary line of `git diff --stat` between ref
// and HEAD (e.g. "14 files changed, 823 insertions(+), 41 deletions(-)"),
// empty if ref is empty or there's no diff.
func diffStatSince(ref string) string {
	if ref == "" {
		return ""
	}
	out, err := runCmd("git", "diff", "--shortstat", ref+"..HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// suggestNextVersion bumps the patch component of latest ("v1.2.3" ->
// "v1.2.4"). Falls back to "v0.1.0" for anything that isn't a plain
// vMAJOR.MINOR.PATCH tag rather than guessing at a more elaborate scheme.
func suggestNextVersion(latest string) string {
	major, minor, patch, ok := parseVersion(latest)
	if !ok {
		return "v0.1.0"
	}
	return fmt.Sprintf("v%d.%d.%d", major, minor, patch+1)
}

func parseVersion(v string) (major, minor, patch int, ok bool) {
	v = strings.TrimPrefix(v, "v")
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return 0, 0, 0, false
	}
	nums := make([]int, 3)
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return 0, 0, 0, false
		}
		nums[i] = n
	}
	return nums[0], nums[1], nums[2], true
}

func compareVersions(a, b string) int {
	aMaj, aMin, aPatch, aOK := parseVersion(a)
	bMaj, bMin, bPatch, bOK := parseVersion(b)
	if !aOK || !bOK {
		return strings.Compare(a, b)
	}
	for _, pair := range [][2]int{{aMaj, bMaj}, {aMin, bMin}, {aPatch, bPatch}} {
		if pair[0] != pair[1] {
			return pair[0] - pair[1]
		}
	}
	return 0
}
