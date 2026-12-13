package docker

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeEngine answers /info with a fresh random-looking ID on every call, like
// a socket-activated podman.service that restarts between requests.
func fakeEngine(t *testing.T, podman bool, root string) *LocalProvider {
	t.Helper()
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.44")
		case strings.HasSuffix(r.URL.Path, "/info"):
			fmt.Fprintf(w, `{"ID":"id-%d","Name":"moya","DockerRootDir":%q}`, calls.Add(1), root)
		case strings.HasSuffix(r.URL.Path, "/version"):
			if podman {
				_, _ = w.Write([]byte(`{"Version":"6.2.1","Components":[{"Name":"Podman Engine","Version":"6.2.1"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"Version":"28.5.2","Components":[{"Name":"Engine","Version":"28.5.2"}]}`))
			}
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	for _, key := range []string{"DOCKER_HOST", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH", "DOCKER_API_VERSION"} {
		t.Setenv(key, "")
	}
	p, err := NewProvider("test", "test", "tcp://"+strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func TestPodmanSystemIdentitySurvivesServiceRestarts(t *testing.T) {
	p := fakeEngine(t, true, "/home/allie/.local/share/containers/storage")
	first, err := p.UpdateSystemIdentity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	second, err := p.UpdateSystemIdentity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if first == "" || first != second {
		t.Fatalf("identity changed across podman service restarts: %q then %q", first, second)
	}
	other := fakeEngine(t, true, "/home/bob/.local/share/containers/storage")
	if theirs, _ := other.UpdateSystemIdentity(context.Background()); theirs == first {
		t.Fatal("different rootless storage roots must not share an identity")
	}
}

func TestDockerSystemIdentityIsTheDaemonID(t *testing.T) {
	p := fakeEngine(t, false, "/var/lib/docker")
	id, err := p.UpdateSystemIdentity(context.Background())
	if err != nil || !strings.HasPrefix(id, "id-") {
		t.Fatalf("id = %q, err = %v; want Docker's own daemon ID", id, err)
	}
}
