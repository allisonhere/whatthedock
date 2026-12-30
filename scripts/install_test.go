package scripts

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

const goodBinary = "#!/bin/sh\necho 'whatthedock v9.9.9 commit abc'\n"

var publicKeyLine = regexp.MustCompile(`(?m)^public_key="([^"]*)"$`)

// ed25519SPKI is the fixed DER prefix of an ed25519 public key.
var ed25519SPKI, _ = hex.DecodeString("302a300506032b6570032100")

type release struct {
	binary, signed string // signed is what the signature and checksum cover
	opensslVersion string // non-empty stubs openssl with one reporting this
}

// install runs install.sh against a fake release, over an existing install,
// and returns the installed file, the script's output, and its error.
func install(t *testing.T, r release) (installed, output string, err error) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("install.sh supports Linux and macOS")
	}
	root := t.TempDir()
	bin, assets, dest := filepath.Join(root, "stubs"), filepath.Join(root, "assets"), filepath.Join(root, "dest")
	for _, dir := range []string{bin, assets, dest} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	asset := fmt.Sprintf("whatthedock-v9.9.9-%s-%s", runtime.GOOS, runtime.GOARCH)
	write(filepath.Join(assets, asset), r.binary)
	write(filepath.Join(assets, asset+".sig"), string(ed25519.Sign(priv, []byte(r.signed))))
	write(filepath.Join(assets, "whatthedock-v9.9.9-checksums.txt"), fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(r.signed)), asset))
	write(filepath.Join(dest, "whatthedock"), "old binary")

	write(filepath.Join(bin, "curl"), `#!/bin/sh
out=
while [ $# -gt 1 ]; do
	[ "$1" = -o ] && { out=$2; shift; }
	shift
done
case "$1" in
	*/releases/latest) echo '{"tag_name": "v9.9.9"}' ;;
	*) cp "`+assets+`/${1##*/}" "$out" 2>/dev/null || exit 22 ;;
esac
`)
	if r.opensslVersion != "" {
		write(filepath.Join(bin, "openssl"), "#!/bin/sh\necho '"+r.opensslVersion+"'\n")
	}

	script, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	testKey := base64.StdEncoding.EncodeToString(append(append([]byte{}, ed25519SPKI...), pub...))
	cmd := exec.Command("sh") // on stdin, as "curl | sh" runs it
	cmd.Stdin = strings.NewReader(publicKeyLine.ReplaceAllLiteralString(string(script), `public_key="`+testKey+`"`))
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "INSTALL_DIR="+dest, "HOME="+root)
	combined, runErr := cmd.CombinedOutput()

	entries, err := os.ReadDir(dest)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("install directory holds %v, want only whatthedock", entries)
	}
	data, err := os.ReadFile(filepath.Join(dest, "whatthedock"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data), string(combined), runErr
}

func requireOpenSSL3(t *testing.T) {
	t.Helper()
	version, _ := exec.Command("openssl", "version").Output()
	if !regexp.MustCompile(`^OpenSSL [3-9]\.`).Match(version) {
		t.Skip("needs OpenSSL 3 or later")
	}
}

func TestInstallReplacesTheBinaryWithAVerifiedDownload(t *testing.T) {
	for name, tc := range map[string]struct{ openssl, want string }{
		"signature": {"", "signature verified"},
		"checksum":  {"LibreSSL 3.3.6", "checksum verified"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.openssl == "" {
				requireOpenSSL3(t)
			}
			installed, output, err := install(t, release{binary: goodBinary, signed: goodBinary, opensslVersion: tc.openssl})
			if err != nil || installed != goodBinary || !strings.Contains(output, tc.want) {
				t.Fatalf("err = %v, installed = %q, want the new binary and %q:\n%s", err, installed, tc.want, output)
			}
		})
	}
}

// The old binary used to be overwritten before the new one was ever run.
func TestInstallKeepsTheOldBinaryWhenTheDownloadIsBad(t *testing.T) {
	broken := "#!/bin/sh\nexit 1\n"
	for name, tc := range map[string]struct {
		release release
		want    string
	}{
		"does not run":   {release{broken, broken, "LibreSSL 3.3.6"}, "does not run"},
		"empty":          {release{"", "", "LibreSSL 3.3.6"}, "does not run"},
		"wrong checksum": {release{goodBinary, "something else", "LibreSSL 3.3.6"}, "checksum"},
		"bad signature":  {release{goodBinary, "something else", ""}, "signature"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.release.opensslVersion == "" {
				requireOpenSSL3(t)
			}
			installed, output, err := install(t, tc.release)
			if err == nil || installed != "old binary" || !strings.Contains(output, tc.want) {
				t.Fatalf("err = %v, installed = %q, want a failure mentioning %q with the old binary kept:\n%s", err, installed, tc.want, output)
			}
		})
	}
}

// The installer carries its own copy of the release key. Rotating the key in
// the app alone would make every install fail.
func TestInstallerKeyMatchesTheAppsReleaseKey(t *testing.T) {
	script, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	verify, err := os.ReadFile("../internal/update/verify.go")
	if err != nil {
		t.Fatal(err)
	}
	appKey := regexp.MustCompile(`releasePublicKeyHex = "([0-9a-f]{64})"`).FindSubmatch(verify)
	scriptKey := publicKeyLine.FindSubmatch(script)
	if appKey == nil || scriptKey == nil {
		t.Fatal("release key not found in verify.go or install.sh")
	}
	raw, err := base64.StdEncoding.DecodeString(string(scriptKey[1]))
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(raw); got != hex.EncodeToString(ed25519SPKI)+string(appKey[1]) {
		t.Fatalf("install.sh key = %s, want verify.go's %s", got, appKey[1])
	}
}
