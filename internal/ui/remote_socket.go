package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/systems"
)

// remoteSocketLookupTimeout bounds the one ssh round trip that looks for
// sockets on a host whose tunnel was refused.
const remoteSocketLookupTimeout = 10 * time.Second

// remoteSocket is a Docker or Podman API socket on an SSH system's host.
// usable reports whether the login user can write to it, which connecting
// needs.
type remoteSocket struct {
	path   string
	usable bool
}

// remoteSocketError is a refused SSH tunnel explained by the sockets the
// remote host actually has: a Remote socket left at the Docker default on a
// Podman host, or a Docker socket the remote user may not open.
type remoteSocketError struct {
	err        error
	configured string
	found      []remoteSocket
}

func (e *remoteSocketError) Error() string { return e.err.Error() }

func (e *remoteSocketError) Unwrap() error { return e.err }

func (e *remoteSocketError) message() string {
	var configured *remoteSocket
	var others []string
	for i, socket := range e.found {
		switch {
		case socket.path == e.configured:
			configured = &e.found[i]
		case socket.usable:
			others = append(others, socket.path)
		}
	}
	switch {
	case configured != nil && !configured.usable:
		msg := fmt.Sprintf("the remote user can't open %s; give them access (for Docker, add them to the docker group)", e.configured)
		if len(others) > 0 {
			msg += " or set the system's Remote socket to " + strings.Join(others, " or ")
		}
		return msg
	case configured != nil:
		return fmt.Sprintf("nothing answered on %s on the remote host; check its Docker or Podman service is running", e.configured)
	case len(others) > 0:
		return fmt.Sprintf("%s doesn't exist on the remote host; set the system's Remote socket to %s", e.configured, strings.Join(others, " or "))
	default:
		return fmt.Sprintf("%s doesn't exist on the remote host and no Docker or Podman socket was found there; start Docker, or for rootless Podman run systemctl --user enable --now podman.socket", e.configured)
	}
}

// isRefusedTunnel reports whether err is the Docker client's view of an SSH
// tunnel whose remote end refused to open the remote socket: ssh accepts the
// local connection, fails to open the forward, and drops it.
func isRefusedTunnel(err error) bool {
	text := err.Error()
	return strings.Contains(text, ".sock") && (strings.Contains(text, "connection reset by peer") || strings.HasSuffix(text, ": EOF"))
}

// explainRefusedTunnel looks on system's host for the socket a refused
// tunnel should point at. err comes back unchanged when it isn't a refused
// tunnel or the lookup itself fails.
func explainRefusedTunnel(ctx context.Context, system config.System, err error) error {
	if err == nil || system.Kind != "ssh" || !isRefusedTunnel(err) {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, remoteSocketLookupTimeout)
	defer cancel()
	found, lookupErr := findRemoteSockets(ctx, system)
	if lookupErr != nil {
		return err
	}
	return &remoteSocketError{err: err, configured: system.RemoteSocket, found: found}
}

// findRemoteSockets lists which of system's Remote socket and the usual
// Docker and Podman sockets exist on its host. $d is the login user's
// runtime directory, where rootless Docker and Podman put theirs.
func findRemoteSockets(ctx context.Context, system config.System) ([]remoteSocket, error) {
	script := `d="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"; for s in ` + systems.ShellQuote(system.RemoteSocket) +
		` /var/run/docker.sock "$d/docker.sock" "$d/podman/podman.sock" /run/podman/podman.sock; do` +
		` if [ -S "$s" ]; then if [ -w "$s" ]; then echo "ok $s"; else echo "denied $s"; fi; fi; done`
	output, err := sshRun(ctx, system, script, "")
	if err != nil {
		return nil, err
	}
	var found []remoteSocket
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		state, path, ok := strings.Cut(line, " ")
		if !ok || seen[path] {
			continue
		}
		seen[path] = true
		found = append(found, remoteSocket{path: path, usable: state == "ok"})
	}
	return found, nil
}
