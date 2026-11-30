package imageupdates

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

var ErrNotesUnavailable = errors.New("Release notes unavailable")

type ReleaseNotes struct{ Title, Body, URL string }

type ReleaseNotesProvider interface {
	Find(context.Context, map[string]string) (ReleaseNotes, error)
}

type GitHubReleases struct{ HTTP *http.Client }

var (
	githubPath = regexp.MustCompile(`^/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	fullCommit = regexp.MustCompile(`^[a-fA-F0-9]{40}$`)
)

func (g GitHubReleases) Find(ctx context.Context, metadata map[string]string) (ReleaseNotes, error) {
	source, err := url.Parse(metadata["source"])
	version, revision := metadata["version"], metadata["revision"]
	if err != nil || source.Scheme != "https" || source.Host != "github.com" || source.User != nil || source.RawQuery != "" ||
		source.Fragment != "" || !fullCommit.MatchString(revision) || version == "" || len(version) > 128 {
		return ReleaseNotes{}, ErrNotesUnavailable
	}
	repo := strings.TrimSuffix(strings.TrimSuffix(source.Path, "/"), ".git")
	if !githubPath.MatchString(repo) || strings.Contains(repo, "/../") || strings.HasSuffix(repo, "/..") {
		return ReleaseNotes{}, ErrNotesUnavailable
	}
	client := http.Client{}
	if g.HTTP != nil {
		client = *g.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.Jar = nil
	candidates := []string{version}
	if !strings.HasPrefix(version, "v") {
		candidates = append(candidates, "v"+version)
	}
	for _, tag := range candidates {
		base := "https://api.github.com/repos" + repo
		var release struct {
			Tag   string `json:"tag_name"`
			Name  string
			Body  string
			Draft bool
		}
		if releaseRequest(ctx, &client, base+"/releases/tags/"+url.PathEscape(tag), &release) != nil ||
			release.Tag != tag || release.Draft || strings.TrimSpace(release.Body) == "" {
			continue
		}
		var commit struct{ SHA string }
		if releaseRequest(ctx, &client, base+"/commits/"+url.PathEscape(tag), &commit) != nil || !strings.EqualFold(commit.SHA, revision) {
			continue
		}
		return ReleaseNotes{Title: notesText(release.Name), Body: notesText(release.Body), URL: "https://github.com" + repo + "/releases/tag/" + url.PathEscape(tag)}, nil
	}
	return ReleaseNotes{}, ErrNotesUnavailable
}

func releaseRequest(ctx context.Context, client *http.Client, address string, result any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return ErrNotesUnavailable
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	response, err := client.Do(request)
	if err != nil {
		return ErrNotesUnavailable
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return ErrNotesUnavailable
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, result) != nil {
		return ErrNotesUnavailable
	}
	return nil
}

func notesText(text string) string {
	text = ansi.Strip(text)
	text = strings.Map(func(r rune) rune {
		if r == '\n' {
			return r
		}
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ' '
		}
		return r
	}, text)
	if runes := []rune(text); len(runes) > 8000 {
		text = string(runes[:8000]) + "…"
	}
	return strings.TrimSpace(text)
}
