package registry

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	oci "github.com/opencontainers/image-spec/specs-go/v1"
)

type manifestTransport func(*http.Request) *http.Response

func (f manifestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }

func manifestResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestResolveIndexAndSanitizeConfigWithoutLayers(t *testing.T) {
	config := `{"os":"linux","architecture":"arm64","config":{"Labels":{"org.opencontainers.image.version":"v2","org.opencontainers.image.description":"hi\u001b]52;hidden\u0007"}}}`
	confID := digest.FromString(config)
	child := fmt.Sprintf(`{"schemaVersion":2,"config":{"digest":%q}}`, confID)
	childID := digest.FromString(child)
	index := fmt.Sprintf(`{"schemaVersion":2,"manifests":[{"digest":%q,"platform":{"os":"linux","architecture":"arm64","variant":"v8"}}]}`, childID)
	client := Client{HTTP: &http.Client{Transport: manifestTransport(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/v2/app/manifests/latest":
			return manifestResponse(200, index)
		case "/v2/app/manifests/" + childID.String():
			return manifestResponse(200, child)
		case "/v2/app/blobs/" + confID.String():
			return manifestResponse(200, config)
		default:
			t.Fatalf("unexpected request %s", r.URL.Path)
			return nil
		}
	})}}
	ref, _ := ParseReference("registry.example:5000/app")
	got, err := client.Resolve(t.Context(), ref, oci.Platform{OS: "linux", Architecture: "arm64"})
	if err != nil || got.Root != digest.FromString(index) || got.PlatformManifest != childID || got.Configuration != confID ||
		got.Metadata["version"] != "v2" || strings.ContainsAny(got.Metadata["description"], "\x1b\x07") {
		t.Fatalf("manifest=%+v err=%v", got, err)
	}
}

func TestManifestChallengeDoesNotSendLoginToUnrelatedIssuer(t *testing.T) {
	client := Client{
		Login: func(string) (string, string, bool) { return "user", "secret", true },
		HTTP: &http.Client{Transport: manifestTransport(func(r *http.Request) *http.Response {
			if r.Header.Get("Authorization") != "" {
				t.Fatal("credential forwarded")
			}
			if r.URL.Host == "auth.example" {
				return manifestResponse(429, "secret")
			}
			response := manifestResponse(401, "secret")
			response.Header.Set("WWW-Authenticate", `Bearer realm="https://auth.example/token"`)
			return response
		})},
	}
	ref, _ := ParseReference("registry.example/app")
	if _, err := client.Resolve(t.Context(), ref, oci.Platform{}); err != ErrRateLimit {
		t.Fatalf("got %v", err)
	}
}

func TestNormalizedRegistryReference(t *testing.T) {
	for ref, want := range map[string]string{
		"nginx": "docker.io/library/nginx:latest", "registry-1.docker.io/nginx:edge": "docker.io/library/nginx:edge",
		"registry.example:5000/team/nginx": "registry.example:5000/team/nginx:latest",
	} {
		got, err := ParseReference(ref)
		if err != nil || got.String() != want {
			t.Fatalf("%q = %q (%v), want %q", ref, got.String(), err, want)
		}
	}
}

func TestRegistryBasicAndBearerAuthentication(t *testing.T) {
	for _, scheme := range []string{"basic", "bearer"} {
		t.Run(scheme, func(t *testing.T) {
			config := `{"os":"linux","architecture":"amd64"}`
			conf := digest.FromString(config)
			manifest := fmt.Sprintf(`{"schemaVersion":2,"config":{"digest":%q}}`, conf)
			basicAuth := "Basic dXNlcjpzZWNyZXQ="
			client := Client{Login: func(host string) (string, string, bool) { return "user", "secret", host == "registry.example" },
				HTTP: &http.Client{Transport: manifestTransport(func(req *http.Request) *http.Response {
					if req.URL.Path == "/token" {
						if req.Header.Get("Authorization") != basicAuth || req.URL.Query().Get("scope") != "repository:team/app:pull" {
							t.Error("expected only scoped token credentials")
						}
						return manifestResponse(200, `{"access_token":"registry-token"}`)
					}
					want := basicAuth
					if scheme == "bearer" {
						want = "Bearer registry-token"
					}
					if req.Header.Get("Authorization") != want {
						r := manifestResponse(401, "body secret is never surfaced")
						r.Header.Set("WWW-Authenticate", `Basic realm="test"`)
						if scheme == "bearer" {
							r.Header.Set("WWW-Authenticate", `Bearer realm="https://registry.example/token",scope="repository:elsewhere:push"`)
						}
						return r
					}
					if strings.Contains(req.URL.Path, "/blobs/") {
						return manifestResponse(200, config)
					}
					return manifestResponse(200, manifest)
				})}}
			ref, _ := ParseReference("registry.example/team/app")
			got, err := client.Resolve(t.Context(), ref, oci.Platform{OS: "linux", Architecture: "amd64"})
			if err != nil || got.Configuration != conf {
				t.Fatalf("resolution failed: %v", err)
			}
		})
	}
}

func TestRegistryRejectsDigestMismatch(t *testing.T) {
	client := Client{HTTP: &http.Client{Transport: manifestTransport(func(*http.Request) *http.Response {
		return manifestResponse(200, `{"schemaVersion":2}`)
	})}}
	ref, _ := ParseReference("registry.example/app@" + digest.FromString("approved").String())
	if _, err := client.Resolve(t.Context(), ref, oci.Platform{OS: "linux", Architecture: "amd64"}); err != ErrUnavailable {
		t.Fatalf("digest mismatch: %v", err)
	}
}
