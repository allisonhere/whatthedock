package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseVersion(t *testing.T) {
	tests := []struct {
		in                  string
		major, minor, patch int
		ok                  bool
	}{
		{"v1.2.3", 1, 2, 3, true},
		{"1.2.3", 1, 2, 3, true},
		{"v0.1.0", 0, 1, 0, true},
		{"", 0, 0, 0, false},
		{"v1.2", 0, 0, 0, false},
		{"v1.2.3.4", 0, 0, 0, false},
		{"not-a-version", 0, 0, 0, false},
	}
	for _, tt := range tests {
		major, minor, patch, ok := parseVersion(tt.in)
		if major != tt.major || minor != tt.minor || patch != tt.patch || ok != tt.ok {
			t.Errorf("parseVersion(%q) = (%d,%d,%d,%v), want (%d,%d,%d,%v)", tt.in, major, minor, patch, ok, tt.major, tt.minor, tt.patch, tt.ok)
		}
	}
}

func TestSuggestNextVersion(t *testing.T) {
	tests := []struct{ latest, want string }{
		{"v0.1.0", "v0.1.1"},
		{"v1.9.9", "v1.9.10"},
		{"", "v0.1.0"},
		{"not-a-tag", "v0.1.0"},
	}
	for _, tt := range tests {
		if got := suggestNextVersion(tt.latest); got != tt.want {
			t.Errorf("suggestNextVersion(%q) = %q, want %q", tt.latest, got, tt.want)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int // sign only
	}{
		{"v1.0.0", "v0.9.9", 1},
		{"v0.9.9", "v1.0.0", -1},
		{"v1.2.3", "v1.2.3", 0},
		{"v1.10.0", "v1.9.0", 1}, // numeric, not lexicographic
	}
	for _, tt := range tests {
		got := compareVersions(tt.a, tt.b)
		sign := 0
		if got > 0 {
			sign = 1
		} else if got < 0 {
			sign = -1
		}
		if sign != tt.want {
			t.Errorf("compareVersions(%q, %q) sign = %d, want %d", tt.a, tt.b, sign, tt.want)
		}
	}
}

func TestReleaseBinaryName(t *testing.T) {
	name := releaseBinaryName("v1.2.3")
	if name == "" {
		t.Fatal("releaseBinaryName returned empty string")
	}
	const prefix = "whatthedock-v1.2.3-"
	if len(name) <= len(prefix) || name[:len(prefix)] != prefix {
		t.Fatalf("releaseBinaryName(%q) = %q, want prefix %q", "v1.2.3", name, prefix)
	}
}

func TestSignBinaryRoundTripsThroughVerify(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("a whatthedock release binary")

	sig, err := signBinary(hex.EncodeToString(priv), data)
	if err != nil {
		t.Fatalf("signBinary() error = %v", err)
	}
	if !ed25519.Verify(pub, data, sig) {
		t.Fatal("signBinary() produced a signature that doesn't verify against the matching public key")
	}
}

func TestSignBinaryRejectsMalformedHexKey(t *testing.T) {
	if _, err := signBinary("not-hex", []byte("data")); err == nil {
		t.Fatal("signBinary() error = nil, want an error for non-hex input")
	}
}

func TestSignBinaryRejectsWrongLengthKey(t *testing.T) {
	if _, err := signBinary(hex.EncodeToString([]byte("too short")), []byte("data")); err == nil {
		t.Fatal("signBinary() error = nil, want an error for a wrong-length key")
	}
}

// TestLoadSigningKeyPrefersEnvVarOverFile checks precedence: an explicit
// export always wins over the local file, even when both are present —
// e.g. CI, or a deliberate one-off override.
func TestLoadSigningKeyPrefersEnvVarOverFile(t *testing.T) {
	t.Setenv(signingKeyEnvVar, "env-key-value")
	writeTempSigningKeyFile(t, "file-key-value")

	got, err := loadSigningKey()
	if err != nil {
		t.Fatalf("loadSigningKey() error = %v", err)
	}
	if got != "env-key-value" {
		t.Fatalf("loadSigningKey() = %q, want the env var value even though the file also exists", got)
	}
}

// TestLoadSigningKeyFallsBackToFile checks the whole point of this
// feature: with no env var set, a release still finds the key from the
// local gitignored file instead of requiring it to be exported.
func TestLoadSigningKeyFallsBackToFile(t *testing.T) {
	t.Setenv(signingKeyEnvVar, "")
	writeTempSigningKeyFile(t, "file-key-value")

	got, err := loadSigningKey()
	if err != nil {
		t.Fatalf("loadSigningKey() error = %v", err)
	}
	if got != "file-key-value" {
		t.Fatalf("loadSigningKey() = %q, want the file's content", got)
	}
}

func TestLoadSigningKeyErrorsWhenNeitherIsSet(t *testing.T) {
	t.Setenv(signingKeyEnvVar, "")
	os.Remove(signingKeyFile) // in case a previous test left it behind
	if _, err := loadSigningKey(); err == nil {
		t.Fatal("loadSigningKey() error = nil, want an error when neither the env var nor the file is set")
	}
}

func writeTempSigningKeyFile(t *testing.T, content string) {
	t.Helper()
	if err := os.WriteFile(signingKeyFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(signingKeyFile) })
}

// TestRunAutoRefusesDirtyWorkingTree checks the one safety rail -auto has
// in place of the interactive path's human looking at screenVersion: a
// dirty tree is a hard failure, checked (and failed) before
// runReleaseCmd's real build/sign/tag/push/publish steps ever run — this
// test would hang or touch real git/GitHub state if that ordering were
// wrong, since isDirty is stubbed to true and nothing else in this test
// is.
func TestRunAutoRefusesDirtyWorkingTree(t *testing.T) {
	original := isDirty
	defer func() { isDirty = original }()
	isDirty = func() bool { return true }

	err := runAuto("v9.9.9", true)
	if err == nil {
		t.Fatal("runAuto() error = nil, want a refusal for a dirty working tree")
	}
	if !strings.Contains(err.Error(), "dirty") {
		t.Fatalf("runAuto() error = %q, want it to mention the dirty tree", err.Error())
	}
}

// TestTagExistsDistinguishesKnownFromUnknownTags backs the regression test
// below — tagExists is what screenVersion's "enter" handler and runAuto
// use to catch a tag collision before Build/Sign run for nothing.
func TestTagExistsDistinguishesKnownFromUnknownTags(t *testing.T) {
	initTestRepo(t)
	if err := os.WriteFile("f.txt", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runCmd("git", "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := runCmd("git", "commit", "-q", "-m", "initial"); err != nil {
		t.Fatal(err)
	}
	if _, err := runCmd("git", "tag", "v0.1.4"); err != nil {
		t.Fatal(err)
	}

	if !tagExists("v0.1.4") {
		t.Fatal("tagExists(\"v0.1.4\") = false, want true — it was just created")
	}
	if tagExists("v0.1.24") {
		t.Fatal("tagExists(\"v0.1.24\") = true, want false — it was never created")
	}
}

// TestRunAutoRefusesExistingTag is the regression test for a real failure:
// runAuto (and, via the same tagExists check, the interactive version
// screen) used to only discover a tag collision at the Tag step itself —
// after Build and Sign had already run — surfacing as a bare "fatal: tag
// 'vX.Y.Z' already exists" with no earlier, clearer signal. A hand-typed
// or -version-overridden value landing on an already-released version
// (the version input field only supports backspace-from-end/append-at-end
// editing, easy to overshoot) is now caught immediately.
func TestRunAutoRefusesExistingTag(t *testing.T) {
	initTestRepo(t)
	if err := os.WriteFile("f.txt", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runCmd("git", "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := runCmd("git", "commit", "-q", "-m", "initial"); err != nil {
		t.Fatal(err)
	}
	if _, err := runCmd("git", "tag", "v0.1.4"); err != nil {
		t.Fatal(err)
	}

	err := runAuto("v0.1.4", true)
	if err == nil {
		t.Fatal("runAuto() error = nil, want a refusal for an already-existing tag")
	}
	if !strings.Contains(err.Error(), "v0.1.4") || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("runAuto() error = %q, want it to name the conflicting tag", err.Error())
	}
}

// initTestRepo creates and cd's into (t.Chdir) a fresh git repo for
// gitStatusShort/commitAll to run against — both shell out to git in the
// process's current directory (runCmd, like every other git call in this
// package), so there's no lower-level way to inject a target dir.
func initTestRepo(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		if _, err := runCmd("git", args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
}

func TestGitStatusShortListsUntrackedAndModifiedFiles(t *testing.T) {
	initTestRepo(t)
	if err := os.WriteFile("new.txt", []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := gitStatusShort()
	if len(got) != 1 || !strings.Contains(got[0], "new.txt") {
		t.Fatalf("gitStatusShort() = %#v, want one line mentioning new.txt", got)
	}
}

func TestGitStatusShortEmptyForCleanTree(t *testing.T) {
	initTestRepo(t)
	if got := gitStatusShort(); got != nil {
		t.Fatalf("gitStatusShort() = %#v, want nil for a clean tree", got)
	}
}

func TestCommitAllStagesAndCommitsEverything(t *testing.T) {
	initTestRepo(t)
	if err := os.WriteFile("new.txt", []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := commitAll("add new.txt"); err != nil {
		t.Fatalf("commitAll() error = %v", err)
	}
	if got := gitStatusShort(); got != nil {
		t.Fatalf("gitStatusShort() after commit = %#v, want nil (tree clean)", got)
	}
	subject, err := runCmd("git", "log", "-1", "--pretty=format:%s")
	if err != nil {
		t.Fatal(err)
	}
	if subject != "add new.txt" {
		t.Fatalf("last commit subject = %q, want %q", subject, "add new.txt")
	}
}

func TestGenKeyPrintsMatchingKeypair(t *testing.T) {
	var buf bytes.Buffer
	if err := genKey(&buf); err != nil {
		t.Fatalf("genKey() error = %v", err)
	}
	out := buf.String()

	var pubHex, privHex string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case len(line) == hex.EncodedLen(ed25519.PublicKeySize) && pubHex == "":
			pubHex = line
		case strings.HasPrefix(line, "export "+signingKeyEnvVar+"="):
			privHex = strings.TrimPrefix(line, "export "+signingKeyEnvVar+"=")
		}
	}
	if pubHex == "" || privHex == "" {
		t.Fatalf("genKey() output missing public/private key lines:\n%s", out)
	}

	pub, err := hex.DecodeString(pubHex)
	if err != nil {
		t.Fatalf("printed public key isn't valid hex: %v", err)
	}
	priv, err := hex.DecodeString(privHex)
	if err != nil {
		t.Fatalf("printed private key isn't valid hex: %v", err)
	}
	sig := ed25519.Sign(ed25519.PrivateKey(priv), []byte("check"))
	if !ed25519.Verify(ed25519.PublicKey(pub), []byte("check"), sig) {
		t.Fatal("genKey() printed a public/private key pair that don't match each other")
	}
}

// TestSigningKeyPreflightRejectsMismatchedKey checks the preflight refuses to
// start a release when the configured key can't match the app's baked
// verifier — an unrelated generated key never can.
func TestSigningKeyPreflightRejectsMismatchedKey(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(signingKeyEnvVar, hex.EncodeToString(priv))

	err = signingKeyPreflightErr()
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("signingKeyPreflightErr() = %v, want a key/verifier mismatch error", err)
	}
}

func TestSigningKeyPreflightRejectsMalformedKey(t *testing.T) {
	t.Setenv(signingKeyEnvVar, "not-hex")
	if err := signingKeyPreflightErr(); err == nil {
		t.Fatal("signingKeyPreflightErr() = nil, want a malformed-key error")
	}
}

// TestSigningKeyPreflightAcceptsTheRepoKey is the invariant #1 fixed: when the
// local signing key is present, it must match the public key baked into
// internal/update. Skipped where there's no key (CI), which is exactly the
// environment that can't cut a release anyway.
func TestSigningKeyPreflightAcceptsTheRepoKey(t *testing.T) {
	// The test's working directory is this package, not the repo root where
	// the key file lives when a release actually runs.
	data, err := os.ReadFile(filepath.Join("..", "..", signingKeyFile))
	if err != nil {
		t.Skip("no local signing key present")
	}
	t.Setenv(signingKeyEnvVar, strings.TrimSpace(string(data)))
	if err := signingKeyPreflightErr(); err != nil {
		t.Fatalf("signingKeyPreflightErr() = %v, want nil for the repo's own key", err)
	}
}

func TestReleaseTargetsCoverPackagedPlatforms(t *testing.T) {
	want := map[string]bool{"linux/amd64": true, "linux/arm64": true, "darwin/amd64": true, "darwin/arm64": true}
	for _, tg := range releaseTargets {
		delete(want, tg.goos+"/"+tg.goarch)
		if got := targetBinaryName("v1.2.3", tg); got != "whatthedock-v1.2.3-"+tg.goos+"-"+tg.goarch {
			t.Fatalf("targetBinaryName = %q", got)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing targets: %v", want)
	}
	if len(releasePlanSteps("v1.2.3")) != 5 {
		t.Fatal("plan must stay 5 steps to match runReleaseCmd indices")
	}
}

func TestWriteChecksums(t *testing.T) {
	dir := t.TempDir()
	f := dir + "/whatthedock-v1-linux-amd64"
	if err := os.WriteFile(f, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := dir + "/sums.txt"
	if err := writeChecksums(out, []string{f}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(out)
	want := "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad  whatthedock-v1-linux-amd64\n"
	if string(got) != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
