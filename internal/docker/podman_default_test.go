package docker

import (
	"net"
	"path/filepath"
	"testing"
)

func listen(t *testing.T, path string) {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
}

func TestDefaultHostFallsBackToPodman(t *testing.T) {
	dir := t.TempDir()
	dockerSock := filepath.Join(dir, "docker.sock")
	podmanSock := filepath.Join(dir, "podman.sock")
	missing := filepath.Join(dir, "missing.sock")

	if got := defaultHost("", dockerSock, []string{missing}); got != "" {
		t.Fatalf("nothing running: got %q", got)
	}
	listen(t, podmanSock)
	if got := defaultHost("", dockerSock, []string{missing, podmanSock}); got != "unix://"+podmanSock {
		t.Fatalf("podman only: got %q", got)
	}
	if got := defaultHost("tcp://h:2375", dockerSock, []string{podmanSock}); got != "" {
		t.Fatalf("DOCKER_HOST set must win: got %q", got)
	}
	listen(t, dockerSock)
	if got := defaultHost("", dockerSock, []string{podmanSock}); got != "" {
		t.Fatalf("docker running must win: got %q", got)
	}
}
