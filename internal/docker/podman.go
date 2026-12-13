package docker

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
)

// PodmanHostAlias is the Docker host value that means "this machine's
// Podman API socket". Podman serves a Docker-compatible API, so the alias
// only has to resolve to a socket path; everything else (client, docker
// compose subprocesses, image updates) is unchanged.
const PodmanHostAlias = "podman"

// PodmanSocketCandidates returns local Podman API sockets in preference
// order: the rootless socket under the runtime dir, the conventional
// rootless path for uid, then the rootful socket.
func PodmanSocketCandidates(uid int, runtimeDir string) []string {
	var out []string
	add := func(path string) {
		for _, existing := range out {
			if existing == path {
				return
			}
		}
		out = append(out, path)
	}
	if runtimeDir != "" {
		add(filepath.Join(runtimeDir, "podman", "podman.sock"))
	}
	if uid > 0 {
		add(fmt.Sprintf("/run/user/%d/podman/podman.sock", uid))
	}
	add("/run/podman/podman.sock")
	return out
}

// ResolveHost expands PodmanHostAlias (case-insensitive) to a unix://
// socket URI and returns any other value unchanged.
//
// An empty value means "the default engine": normally Docker's socket, but
// on a Podman-only machine (no DOCKER_HOST, no answering Docker socket) it
// falls back to a live Podman socket so Podman users need no setup.
func ResolveHost(dockerHost string) string {
	if strings.TrimSpace(dockerHost) == "" {
		return defaultHost(os.Getenv("DOCKER_HOST"), defaultDockerSocket, PodmanSocketCandidates(os.Getuid(), os.Getenv("XDG_RUNTIME_DIR")))
	}
	if !IsPodmanAlias(dockerHost) {
		return dockerHost
	}
	return resolvePodmanHost(PodmanSocketCandidates(os.Getuid(), os.Getenv("XDG_RUNTIME_DIR")))
}

const defaultDockerSocket = "/var/run/docker.sock"

// defaultHost returns "" (let the Docker client use its defaults) unless
// DOCKER_HOST is unset, Docker's socket doesn't answer, and a Podman socket
// does. Docker always wins when both run.
func defaultHost(envHost, dockerSocket string, podmanCandidates []string) string {
	if envHost != "" || socketAnswers(dockerSocket) {
		return ""
	}
	for _, path := range podmanCandidates {
		if socketAnswers(path) {
			return "unix://" + path
		}
	}
	return ""
}

func socketAnswers(path string) bool {
	conn, err := net.DialTimeout("unix", path, 250*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// IsPodmanAlias reports whether dockerHost is the podman shorthand.
func IsPodmanAlias(dockerHost string) bool {
	return strings.EqualFold(strings.TrimSpace(dockerHost), PodmanHostAlias)
}

// resolvePodmanHost picks the first socket that accepts a connection. A
// stopped podman.socket leaves its socket file behind (systemd's default
// RemoveOnStop=no), so the file existing proves nothing. When none answers
// it still returns the first candidate, so the connection error names a
// concrete path the user can fix rather than silently hitting Docker.
func resolvePodmanHost(candidates []string) string {
	for _, path := range candidates {
		if conn, err := net.DialTimeout("unix", path, 250*time.Millisecond); err == nil {
			conn.Close()
			return "unix://" + path
		}
	}
	if len(candidates) == 0 {
		return ""
	}
	return "unix://" + candidates[0]
}

// engineVersion labels Podman daemons so users can tell which engine they
// are talking to; Docker versions are returned as-is.
func engineVersion(v types.Version) string {
	for _, component := range v.Components {
		if strings.EqualFold(component.Name, "Podman Engine") {
			return "Podman " + v.Version
		}
	}
	return v.Version
}

// IsPodmanVersion reports whether a ServerVersion result came from Podman.
func IsPodmanVersion(version string) bool {
	return strings.HasPrefix(version, "Podman ")
}
