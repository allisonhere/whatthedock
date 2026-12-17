package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/allisonhere/whatthedock/internal/config"
)

const refusedTunnelText = `error during connect: Get "http://%2Ftmp%2Fwhatthedock-remote-3.sock/v1.51/containers/json?all=1": read unix @->/tmp/whatthedock-remote-3.sock: read: connection reset by peer`

// A tunnel whose remote end refuses the socket (the remote user isn't in the
// docker group, or the host runs Podman and Remote socket is still the
// Docker default) surfaces from the Docker client as a bare "connection
// reset by peer" on the local tunnel socket. That tells the user nothing, so
// it gets an explanation.
func TestFriendlyDockerErrorExplainsRefusedTunnel(t *testing.T) {
	got := friendlyDockerError(errors.New(refusedTunnelText))
	for _, want := range []string{"remote socket refused", "Remote socket", "podman/podman.sock", "docker group"} {
		if !strings.Contains(got, want) {
			t.Fatalf("friendlyDockerError = %q, want it to mention %q", got, want)
		}
	}

	// An unrelated reset, with no tunnel socket in it, is left as it was.
	plain := errors.New("read tcp 10.0.0.1:1234->10.0.0.2:2375: connection reset by peer")
	if got := friendlyDockerError(plain); got != plain.Error() {
		t.Fatalf("friendlyDockerError(unrelated reset) = %q, want it untouched", got)
	}
}

// A refused tunnel is explained with the sockets the remote host has, so a
// Podman host left on /var/run/docker.sock gets the exact path to set.
func TestExplainRefusedTunnelNamesRemoteSockets(t *testing.T) {
	system := config.System{ID: "test", Kind: "ssh", SSHHost: "server", RemoteSocket: "/var/run/docker.sock", LocalSocket: "/tmp/whatthedock-remote-3.sock"}
	cases := []struct {
		name   string
		output string
		want   []string
	}{
		{
			name:   "podman host",
			output: "ok /run/user/1000/podman/podman.sock\n",
			want:   []string{"/var/run/docker.sock doesn't exist", "set the system's Remote socket to /run/user/1000/podman/podman.sock"},
		},
		{
			name:   "docker socket not permitted",
			output: "denied /var/run/docker.sock\ndenied /var/run/docker.sock\n",
			want:   []string{"can't open /var/run/docker.sock", "docker group"},
		},
		{
			name:   "socket with nothing behind it",
			output: "ok /var/run/docker.sock\n",
			want:   []string{"nothing answered on /var/run/docker.sock"},
		},
		{
			name:   "no socket at all",
			output: "",
			want:   []string{"no Docker or Podman socket was found", "podman.socket"},
		},
	}
	orig := sshRun
	t.Cleanup(func() { sshRun = orig })
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sshRun = func(context.Context, config.System, string, string) ([]byte, error) {
				return []byte(tc.output), nil
			}
			got := friendlyDockerError(explainRefusedTunnel(context.Background(), system, errors.New(refusedTunnelText)))
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Fatalf("message = %q, want it to contain %q", got, want)
				}
			}
		})
	}
}

// When the lookup itself fails, or the error isn't a refused tunnel, the
// original error comes back untouched.
func TestExplainRefusedTunnelKeepsOtherErrors(t *testing.T) {
	system := config.System{ID: "test", Kind: "ssh", SSHHost: "server", RemoteSocket: "/var/run/docker.sock"}
	orig := sshRun
	t.Cleanup(func() { sshRun = orig })
	calls := 0
	sshRun = func(context.Context, config.System, string, string) ([]byte, error) {
		calls++
		return nil, errors.New("Permission denied (publickey)")
	}

	refused := errors.New(refusedTunnelText)
	if got := explainRefusedTunnel(context.Background(), system, refused); got != refused {
		t.Fatalf("explainRefusedTunnel with failed lookup = %v, want the original error", got)
	}
	other := errors.New("no route to host")
	if got := explainRefusedTunnel(context.Background(), system, other); got != other {
		t.Fatalf("explainRefusedTunnel(other) = %v, want it untouched", got)
	}
	local := config.System{ID: "local", Kind: "local"}
	if got := explainRefusedTunnel(context.Background(), local, refused); got != refused {
		t.Fatalf("explainRefusedTunnel(local system) = %v, want it untouched", got)
	}
	if calls != 1 {
		t.Fatalf("remote lookups = %d, want only the refused SSH tunnel to look", calls)
	}
}
