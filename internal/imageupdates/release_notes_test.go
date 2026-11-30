package imageupdates

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type githubTransport func(*http.Request) *http.Response

func (t githubTransport) RoundTrip(req *http.Request) (*http.Response, error) { return t(req), nil }

func TestReleaseAssociationRequiresExactCommit(t *testing.T) {
	const revision = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, commit := range []string{revision, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"} {
		github := GitHubReleases{HTTP: &http.Client{Transport: githubTransport(func(req *http.Request) *http.Response {
			if req.URL.Host != "api.github.com" || req.Header.Get("Authorization") != "" {
				t.Errorf("unexpected release request: %v", req)
			}
			body := `{"tag_name":"v1.2.3","name":"App","body":"Changes\n\u001b[31mFixed a bug"}`
			if strings.Contains(req.URL.Path, "/commits/") {
				body = `{"sha":"` + commit + `"}`
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
		})}}
		notes, err := github.Find(t.Context(), map[string]string{"version": "v1.2.3", "revision": revision, "source": "https://github.com/example/app"})
		if commit == revision {
			if err != nil || notes.Body != "Changes\nFixed a bug" || !strings.HasSuffix(notes.URL, "/v1.2.3") {
				t.Fatalf("notes: %+v %v", notes, err)
			}
		} else if err != ErrNotesUnavailable {
			t.Fatalf("mismatched release associated: %+v", notes)
		}
	}
}
