package systems

import (
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/allisonhere/whatthedock/internal/config"
)

func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "wtd")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestTunnelRefusesAnotherUsersLiveSocket(t *testing.T) {
	path := filepath.Join(shortTempDir(t), "docker.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	system := config.System{Kind: "ssh", SSHHost: "example", LocalSocket: path}
	if args, err := SSHCommandArgs(system); err != nil || args != nil {
		t.Fatalf("own live socket: args = %v, err = %v, want it reused", args, err)
	}

	ownedByCurrentUser = func(fs.FileInfo) bool { return false }
	t.Cleanup(func() { ownedByCurrentUser = config.OwnedByCurrentUser })
	if _, err := SSHCommandArgs(system); err == nil || !strings.Contains(err.Error(), "another user") {
		t.Fatalf("err = %v, want a refusal to use another user's socket", err)
	}
	if IsLiveSocket(path) || !ForeignSocket(path) {
		t.Fatal("another user's socket was reported as a live tunnel")
	}
}

func TestDefaultTunnelDirectoryIsPrivate(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", shortTempDir(t))
	dir := config.TunnelSocketDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := SSHCommandArgs(config.System{Kind: "ssh", SSHHost: "example"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Fatalf("%s permissions = %o, want 0700", dir, perm)
	}
}
