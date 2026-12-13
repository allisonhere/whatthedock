package whatthedock

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testSHAx86     = "0a602f190553bacfc34206c0d7c5787d22963a8a9610550de5837ca195055412"
	testSHAarm     = "59c5ed07b258a193e5c090878b9f4abbf8953798183db3761886697cbb3fdfbb"
	testSHALicense = "7ded3abde5f4be92306e0ee24c6db97b1825e4eaa1b8fd473669c521f5a409dd"
	testSHAIcon256 = "3c1f6e0a9d2b4c5e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a8b7c6d5e"
	testSHAIcon512 = "4d2f7e1b0a3c5d6e9f8a7b6c5d4e3f2a1b0c9d8e7f6a5b4c3d2e1f0a9b8c7d6e"
	testSHADesktop = "8e2d4c6a1b3f5e7d9c0a2b4d6f8e1a3c5b7d9f0e2a4c6b8d1f3e5a7c9b0d2f4a"
)

func renderPKGBUILD(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "PKGBUILD")
	cmd := exec.Command("bash", append([]string{"packaging/aur/render-pkgbuild.sh", "--output", out}, args...)...)
	combined, err := cmd.CombinedOutput()
	if err != nil {
		return "", string(combined), err
	}
	rendered, readErr := os.ReadFile(out)
	if readErr != nil {
		t.Fatalf("rendered PKGBUILD missing: %v\n%s", readErr, combined)
	}
	return string(rendered), string(combined), nil
}

func validRenderArgs() []string {
	return []string{
		"--version", "v0.2.0",
		"--pkgrel", "1",
		"--sha256-x86_64", testSHAx86,
		"--sha256-aarch64", testSHAarm,
		"--sha256-license", testSHALicense,
		"--sha256-icon256", testSHAIcon256,
		"--sha256-icon512", testSHAIcon512,
		"--sha256-desktop", testSHADesktop,
	}
}

func TestRenderPKGBUILDFillsEveryPlaceholder(t *testing.T) {
	rendered, out, err := renderPKGBUILD(t, validRenderArgs()...)
	if err != nil {
		t.Fatalf("render failed: %v\n%s", err, out)
	}
	// pacman rejects a pkgver carrying the tag's leading "v".
	for _, want := range []string{"pkgver=0.2.0", "pkgrel=1", testSHAx86, testSHAarm, testSHALicense, testSHAIcon256, testSHAIcon512, testSHADesktop,
		// Download URLs keep the "v" because that is the git tag and asset name.
		"/releases/download/v$pkgver/whatthedock-v$pkgver-linux-amd64",
		"/releases/download/v$pkgver/whatthedock-v$pkgver-linux-arm64",
		"/raw/v$pkgver/packaging/linux/whatthedock.desktop",
		"/usr/share/applications/whatthedock.desktop",
		"/usr/share/icons/hicolor/256x256/apps/whatthedock.png",
		"# Maintainer: Allie Bayless <drbayless@gmail.com>",
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("rendered PKGBUILD missing %q", want)
		}
	}
	if strings.Contains(rendered, "@PKG") || strings.Contains(rendered, "@SHA256") {
		t.Errorf("unresolved placeholder remains:\n%s", rendered)
	}
}

// makepkg must accept the rendered file; .SRCINFO is generated from it.
func TestRenderedPKGBUILDPassesMakepkg(t *testing.T) {
	if _, err := exec.LookPath("makepkg"); err != nil {
		t.Skip("makepkg not installed")
	}
	rendered, out, err := renderPKGBUILD(t, validRenderArgs()...)
	if err != nil {
		t.Fatalf("render failed: %v\n%s", err, out)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "PKGBUILD"), []byte(rendered), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("makepkg", "--printsrcinfo")
	cmd.Dir = dir
	srcinfo, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("makepkg rejected the PKGBUILD: %v\n%s", err, srcinfo)
	}
	if !strings.Contains(string(srcinfo), "pkgbase = whatthedock-bin") || !strings.Contains(string(srcinfo), "sha256sums_aarch64 = "+testSHAarm) {
		t.Fatalf(".SRCINFO = %s", srcinfo)
	}
}

// A bad value must fail loudly rather than publish a PKGBUILD that cannot build.
func TestRenderPKGBUILDRejectsInvalidInput(t *testing.T) {
	cases := map[string][]string{
		"non-numeric version": {"--version", "nightly"},
		"version with suffix": {"--version", "v0.2.0-rc1"},
		"zero pkgrel":         {"--pkgrel", "0"},
		"truncated sha":       {"--sha256-x86_64", "0a602f19"},
		"non-hex sha":         {"--sha256-aarch64", strings.Repeat("z", 64)},
		"empty-file sha":      {"--sha256-icon512", "e3b0c442"},
	}
	for name, override := range cases {
		t.Run(name, func(t *testing.T) {
			args := validRenderArgs()
			for i := 0; i < len(args); i += 2 {
				if args[i] == override[0] {
					args[i+1] = override[1]
				}
			}
			if _, out, err := renderPKGBUILD(t, args...); err == nil {
				t.Fatalf("render accepted invalid input %v:\n%s", override, out)
			}
		})
	}
}

func TestPackagingScriptsParse(t *testing.T) {
	for _, script := range []string{"publish.sh", "release.sh", "packaging/aur/render-pkgbuild.sh", "packaging/aur/publish-aur.sh", "packaging/homebrew/render-formula.sh", "packaging/homebrew/publish-homebrew.sh"} {
		if out, err := exec.Command("bash", "-n", script).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", script, err, out)
		}
	}
}

func writeChecksums(t *testing.T, tag string, skip string) string {
	t.Helper()
	var b strings.Builder
	for i, target := range []string{"darwin-amd64", "darwin-arm64", "linux-amd64", "linux-arm64"} {
		if target == skip {
			continue
		}
		name := "whatthedock-" + tag + "-" + target
		b.WriteString(strings.Repeat(string(rune('a'+i)), 64) + "  " + name + "\n")
		b.WriteString(strings.Repeat("f", 64) + "  " + name + ".sig\n")
	}
	path := filepath.Join(t.TempDir(), "checksums.txt")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRenderHomebrewFormula(t *testing.T) {
	out := filepath.Join(t.TempDir(), "whatthedock.rb")
	sums := writeChecksums(t, "v0.2.0", "")
	if combined, err := exec.Command("bash", "packaging/homebrew/render-formula.sh", "--version", "v0.2.0", "--checksums", sums, "--output", out).CombinedOutput(); err != nil {
		t.Fatalf("render failed: %v\n%s", err, combined)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	formula := string(data)
	for i, want := range []string{`version "0.2.0"`, strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), strings.Repeat("d", 64)} {
		if !strings.Contains(formula, want) {
			t.Errorf("formula missing %q (#%d)", want, i)
		}
	}
	// Each sha256 must sit under its own platform's URL, not a .sig's.
	if strings.Contains(formula, strings.Repeat("f", 64)) || strings.Contains(formula, "@SHA256") {
		t.Fatalf("formula has a signature hash or a leftover placeholder:\n%s", formula)
	}
	if strings.Index(formula, "darwin-arm64") > strings.Index(formula, strings.Repeat("b", 64)) {
		t.Fatal("darwin-arm64 checksum is not under the darwin-arm64 URL")
	}
	if _, err := exec.LookPath("ruby"); err == nil {
		if combined, err := exec.Command("ruby", "-c", out).CombinedOutput(); err != nil {
			t.Fatalf("ruby -c: %v\n%s", err, combined)
		}
	}
}

func TestRenderHomebrewFormulaRequiresEveryPlatform(t *testing.T) {
	out := filepath.Join(t.TempDir(), "whatthedock.rb")
	sums := writeChecksums(t, "v0.2.0", "darwin-arm64")
	if combined, err := exec.Command("bash", "packaging/homebrew/render-formula.sh", "--version", "v0.2.0", "--checksums", sums, "--output", out).CombinedOutput(); err == nil {
		t.Fatalf("render accepted checksums missing darwin-arm64:\n%s", combined)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("a formula was written despite the missing checksum")
	}
}
