package docker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNetworksSkipsUninspectableNetwork(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := r.URL.Path
		switch {
		case strings.HasSuffix(path, "/_ping"):
			w.Header().Set("API-Version", "1.45")
		case strings.HasSuffix(path, "/networks"):
			_, _ = w.Write([]byte(`[{"Id":"a","Name":"good"},{"Id":"b","Name":"gone"}]`))
		case strings.HasSuffix(path, "/networks/a"):
			_, _ = w.Write([]byte(`{"Id":"a","Name":"good","Driver":"bridge","IPAM":{"Config":[{"Subnet":"10.0.0.0/24"}]}}`))
		case strings.HasSuffix(path, "/networks/b"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"network b not found"}`))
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

	networks, err := p.Networks(context.Background())
	if err != nil {
		t.Fatalf("Networks() error = %v, want the uninspectable network skipped", err)
	}
	if len(networks) != 1 || networks[0].Name != "good" || networks[0].Subnet != "10.0.0.0/24" {
		t.Fatalf("networks = %+v, want only good", networks)
	}
}
