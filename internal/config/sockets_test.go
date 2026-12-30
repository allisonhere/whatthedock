package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sshSocket(system System) string {
	system.Kind = "ssh"
	return NormalizeSystems(Settings{Systems: []System{system}}).Systems[0].LocalSocket
}

// A tunnel can outlive its system. One ID pointed at another endpoint must
// not land on the socket still forwarding to the first.
func TestDefaultLocalSocketDependsOnTheEndpoint(t *testing.T) {
	base := System{ID: "remote-1", SSHHost: "a", SSHUser: "me", SSHPort: "22", RemoteSocket: "/run/docker.sock"}
	if sshSocket(base) != sshSocket(base) {
		t.Fatal("the same endpoint got two sockets, so its tunnel is never reused")
	}
	seen := map[string]bool{sshSocket(base): true}
	for name, change := range map[string]func(*System){
		"id":     func(s *System) { s.ID = "remote-2" },
		"host":   func(s *System) { s.SSHHost = "b" },
		"user":   func(s *System) { s.SSHUser = "you" },
		"port":   func(s *System) { s.SSHPort = "2222" },
		"remote": func(s *System) { s.RemoteSocket = "/run/podman/podman.sock" },
	} {
		changed := base
		change(&changed)
		socket := sshSocket(changed)
		if seen[socket] {
			t.Errorf("changing the %s reuses socket %q", name, socket)
		}
		seen[socket] = true
	}
	base.LocalSocket = "/tmp/whatthedock-remote-1.sock"
	if got := sshSocket(base); got != base.LocalSocket {
		t.Errorf("saved LocalSocket became %q, want %q", got, base.LocalSocket)
	}
}

func TestTunnelSocketDirIsPerUserAndFitsASocketPath(t *testing.T) {
	short, err := os.MkdirTemp("/tmp", "wtd")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(short) })
	long := filepath.Join(short, strings.Repeat("x", 90))
	if err := os.Mkdir(long, 0o700); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", short)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(short, ".cache"))
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", short)
	if got, want := TunnelSocketDir(), filepath.Join(short, "whatthedock", "tunnels"); got != want {
		t.Errorf("with a runtime directory: %q, want %q", got, want)
	}
	for _, runtimeDir := range []string{"", filepath.Join(short, "missing"), long} {
		t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
		if got, want := TunnelSocketDir(), filepath.Join(cache, "whatthedock", "tunnels"); got != want {
			t.Errorf("XDG_RUNTIME_DIR=%q: %q, want the cache %q", runtimeDir, got, want)
		}
	}
	t.Setenv("HOME", long)
	t.Setenv("XDG_CACHE_HOME", long)
	if got := sshSocket(System{ID: "a", SSHHost: "a"}); len(got) > maxSocketPath {
		t.Errorf("socket path %q is %d bytes, want at most %d", got, len(got), maxSocketPath)
	}
}
