package docker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/allisonhere/whatthedock/internal/domain"
)

func TestEngineInfoReportsVersionImagesAndHostSize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.44")
		case strings.HasSuffix(r.URL.Path, "/info"):
			_, _ = w.Write([]byte(`{"Images":23,"NCPU":8,"MemTotal":34359738368}`))
		case strings.HasSuffix(r.URL.Path, "/version"):
			_, _ = w.Write([]byte(`{"Version":"6.2.1","Components":[{"Name":"Podman Engine","Version":"6.2.1"}]}`))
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

	got, err := p.EngineInfo(context.Background())
	want := domain.EngineInfo{Version: "Podman 6.2.1", Images: 23, CPUs: 8, MemTotal: 34359738368}
	if err != nil || got != want {
		t.Fatalf("EngineInfo = %+v, %v; want %+v", got, err, want)
	}
}
