package docker

import (
	"net"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/docker/docker/api/types"
)

func TestPodmanSocketCandidates(t *testing.T) {
	got := PodmanSocketCandidates(1000, "/tmp/xdg")
	want := []string{"/tmp/xdg/podman/podman.sock", "/run/user/1000/podman/podman.sock", "/run/podman/podman.sock"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	got = PodmanSocketCandidates(1000, "/run/user/1000")
	want = []string{"/run/user/1000/podman/podman.sock", "/run/podman/podman.sock"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("duplicate runtime dir: got %v, want %v", got, want)
	}
	got = PodmanSocketCandidates(0, "")
	want = []string{"/run/podman/podman.sock"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("root: got %v, want %v", got, want)
	}
}

func TestResolvePodmanHost(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.sock")
	live := filepath.Join(dir, "live.sock")
	ln, err := net.Listen("unix", live)
	if err != nil {
		t.Skip("unix sockets unavailable:", err)
	}
	defer ln.Close()

	if got := resolvePodmanHost([]string{missing, live}); got != "unix://"+live {
		t.Fatalf("got %q, want first live socket", got)
	}
	// With nothing live, fall back to the first candidate so connection
	// errors name a concrete, fixable path instead of Docker's default.
	if got := resolvePodmanHost([]string{missing}); got != "unix://"+missing {
		t.Fatalf("got %q, want fallback to first candidate", got)
	}
}

func TestResolveHostPassesThroughNonAlias(t *testing.T) {
	for _, host := range []string{"", "unix:///var/run/docker.sock", "tcp://h:2375"} {
		if got := ResolveHost(host); got != host {
			t.Fatalf("ResolveHost(%q) = %q", host, got)
		}
	}
	if got := ResolveHost(" Podman "); got == "podman" || got == "" {
		t.Fatalf("alias not resolved: %q", got)
	}
}

func TestEngineVersion(t *testing.T) {
	docker := types.Version{Version: "28.5.2", Components: []types.ComponentVersion{{Name: "Engine", Version: "28.5.2"}}}
	if got := engineVersion(docker); got != "28.5.2" {
		t.Fatalf("docker: got %q", got)
	}
	podman := types.Version{Version: "6.2.1", Components: []types.ComponentVersion{{Name: "Podman Engine", Version: "6.2.1"}}}
	if got := engineVersion(podman); got != "Podman 6.2.1" {
		t.Fatalf("podman: got %q", got)
	}
	if !IsPodmanVersion("Podman 6.2.1") || IsPodmanVersion("28.5.2") {
		t.Fatal("IsPodmanVersion mismatch")
	}
}

func TestResolvePodmanHostSkipsStaleSocket(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "stale.sock")
	ln, err := net.Listen("unix", stale)
	if err != nil {
		t.Skip("unix sockets unavailable:", err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close() // socket file remains with nobody listening, like a stopped podman.socket
	live := filepath.Join(dir, "live.sock")
	ln2, err := net.Listen("unix", live)
	if err != nil {
		t.Fatal(err)
	}
	defer ln2.Close()
	if got := resolvePodmanHost([]string{stale, live}); got != "unix://"+live {
		t.Fatalf("got %q, want the live socket", got)
	}
}
