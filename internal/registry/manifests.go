package registry

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/distribution/reference"
	"github.com/opencontainers/go-digest"
	oci "github.com/opencontainers/image-spec/specs-go/v1"
)

var (
	ErrNotFound    = errors.New("registry: image reference not found")
	ErrRateLimit   = errors.New("registry: rate limited")
	ErrUnavailable = errors.New("registry: request failed")
	ErrPlatform    = errors.New("registry: no unambiguous manifest for this platform")
	ErrReference   = errors.New("registry: unsupported image reference")
)

type Reference struct {
	Host, Repository, Tag string
	Digest                digest.Digest
}

func ParseReference(value string) (Reference, error) {
	if strings.TrimSpace(value) != value || strings.HasPrefix(value, "sha256:") || len(value) == 64 && digest.Digest("sha256:"+value).Validate() == nil {
		return Reference{}, ErrReference
	}
	name, err := reference.ParseNormalizedNamed(value)
	if err != nil {
		return Reference{}, ErrReference
	}
	host := LoginHost(reference.Domain(name))
	repo := reference.Path(name)
	if host == "docker.io" && !strings.Contains(repo, "/") {
		repo = "library/" + repo
	}
	result := Reference{Host: host, Repository: repo, Tag: "latest"}
	if tagged, ok := name.(reference.Tagged); ok {
		result.Tag = tagged.Tag()
	}
	if pinned, ok := name.(reference.Digested); ok {
		result.Digest = pinned.Digest()
	}
	return result, nil
}

func (r Reference) RepositoryName() string { return r.Host + "/" + r.Repository }
func (r Reference) String() string {
	if r.Digest != "" {
		return r.RepositoryName() + "@" + r.Digest.String()
	}
	return r.RepositoryName() + ":" + r.Tag
}

type Manifest struct {
	Root, PlatformManifest, Configuration digest.Digest
	Metadata                              map[string]string
}

// ImageIDs are the IDs a daemon may give this exact platform image once it is
// pulled by digest: the configuration digest in Docker's classic image store
// and Podman, the manifest digest in Docker's containerd image store.
func (m Manifest) ImageIDs() []digest.Digest {
	return []digest.Digest{m.Configuration, m.PlatformManifest}
}

// Matches reports whether a daemon's image ID names this image. The containerd
// store uses the index digest as the ID of an image pulled by tag.
func (m Manifest) Matches(id digest.Digest) bool {
	return id != "" && (id == m.Configuration || id == m.PlatformManifest || id == m.Root)
}

const (
	dockerManifest = "application/vnd.docker.distribution.manifest.v2+json"
	dockerIndex    = "application/vnd.docker.distribution.manifest.list.v2+json"
	manifestAccept = oci.MediaTypeImageManifest + ", " + oci.MediaTypeImageIndex + ", " + dockerManifest + ", " + dockerIndex
)

// Resolve reads manifests and the small image configuration blob. It never
// requests a layer. Each immutable descriptor is verified against its bytes.
func (c Client) Resolve(ctx context.Context, ref Reference, platform oci.Platform) (Manifest, error) {
	host := ref.Host
	if isDockerHub(host) {
		host = hubRegistryHost
	}
	base := "https://" + host + "/v2/" + ref.Repository
	auth := ""
	target := ref.Tag
	if ref.Digest != "" {
		target = ref.Digest.String()
	}
	body, root, err := c.manifestDocument(ctx, base+"/manifests/"+target, manifestAccept, ref, &auth, ref.Digest)
	if err != nil {
		return Manifest{}, err
	}
	var doc struct {
		SchemaVersion int
		MediaType     string
		Config        oci.Descriptor
		Manifests     []oci.Descriptor
		Annotations   map[string]string
	}
	if json.Unmarshal(body, &doc) != nil || doc.SchemaVersion != 2 {
		return Manifest{}, ErrUnavailable
	}
	meta := map[string]string{}
	copyMetadata(meta, doc.Annotations)
	platformDigest := root
	if doc.Manifests != nil || doc.MediaType == oci.MediaTypeImageIndex || doc.MediaType == dockerIndex {
		desc, err := platformDescriptor(doc.Manifests, platform)
		if err != nil {
			return Manifest{}, err
		}
		copyMetadata(meta, desc.Annotations)
		body, platformDigest, err = c.manifestDocument(ctx, base+"/manifests/"+desc.Digest.String(), manifestAccept, ref, &auth, desc.Digest)
		if err != nil {
			return Manifest{}, err
		}
		doc.Config = oci.Descriptor{}
		doc.Annotations = nil
		doc.Manifests = nil
		if json.Unmarshal(body, &doc) != nil || doc.SchemaVersion != 2 || doc.Manifests != nil {
			return Manifest{}, ErrUnavailable
		}
		copyMetadata(meta, doc.Annotations)
	}
	if doc.Config.Digest.Validate() != nil {
		return Manifest{}, ErrUnavailable
	}
	config, _, err := c.manifestDocument(ctx, base+"/blobs/"+doc.Config.Digest.String(), "", ref, &auth, doc.Config.Digest)
	if err != nil {
		return Manifest{}, err
	}
	var image struct {
		oci.Image
		Variant   string `json:"variant"`
		OSVersion string `json:"os.version"`
	}
	if json.Unmarshal(config, &image) != nil {
		return Manifest{}, ErrPlatform
	}
	// A single manifest may omit the variant. An index supplies it in its
	// descriptor, whose digest has already been verified above.
	if image.Variant == "" && platformDigest != root {
		image.Variant = platform.Variant
	}
	if !platformMatches(platform, oci.Platform{OS: image.OS, Architecture: image.Architecture, Variant: image.Variant, OSVersion: image.OSVersion}) {
		return Manifest{}, ErrPlatform
	}
	labels := map[string]string{}
	copyMetadata(labels, image.Config.Labels)
	if image.Created != nil && labels["created"] == "" {
		labels["created"] = image.Created.Format("2006-01-02T15:04:05Z07:00")
	}
	for key, value := range labels {
		if meta[key] == "" {
			meta[key] = value
		}
	}
	return Manifest{Root: root, PlatformManifest: platformDigest, Configuration: doc.Config.Digest, Metadata: meta}, nil
}

func platformDescriptor(list []oci.Descriptor, want oci.Platform) (oci.Descriptor, error) {
	var found oci.Descriptor
	for _, candidate := range list {
		if candidate.Platform == nil || !platformMatches(want, *candidate.Platform) || candidate.Digest.Validate() != nil {
			continue
		}
		if found.Digest != "" && found.Digest != candidate.Digest {
			return oci.Descriptor{}, ErrPlatform
		}
		found = candidate
	}
	if found.Digest == "" {
		return oci.Descriptor{}, ErrPlatform
	}
	return found, nil
}

func platformMatches(a, b oci.Platform) bool {
	return a.OS != "" && a.Architecture != "" && a.OS == b.OS && a.Architecture == b.Architecture &&
		normalizedVariant(a) == normalizedVariant(b) &&
		(a.OSVersion == "" || b.OSVersion == "" || a.OSVersion == b.OSVersion)
}

func normalizedVariant(p oci.Platform) string {
	if p.Variant == "" {
		switch p.Architecture {
		case "arm64":
			return "v8"
		case "amd64":
			return "v1"
		}
	}
	return p.Variant
}

func copyMetadata(dst, annotations map[string]string) {
	for _, field := range []string{"version", "source", "revision", "created", "vendor", "description", "documentation", "licenses"} {
		if value := SanitizeMetadata(annotations["org.opencontainers.image."+field]); value != "" {
			dst[field] = value
		}
	}
}

func SanitizeMetadata(value string) string {
	value = ansi.Strip(value)
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ' '
		}
		return r
	}, value)
	if chars := []rune(value); len(chars) > 512 {
		value = string(chars[:512])
	}
	return strings.TrimSpace(value)
}

func (c Client) manifestDocument(ctx context.Context, address, accept string, ref Reference, auth *string, expected digest.Digest) ([]byte, digest.Digest, error) {
	httpClient := *c.httpClient()
	httpClient.Jar = nil
	httpClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 4 || req.URL.Scheme != "https" || req.URL.User != nil {
			return http.ErrUseLastResponse
		}
		if req.URL.Host != via[0].URL.Host {
			// Only immutable config blobs may redirect to a CDN. Strip auth
			// even for a subdomain (net/http can forward it there).
			if accept != "" || !strings.Contains(via[0].URL.Path, "/blobs/") {
				return http.ErrUseLastResponse
			}
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
			req.Header.Del("Referer")
		}
		return nil
	}
	get := func() (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return nil, ErrUnavailable
		}
		req.Header.Set("Accept", accept)
		if *auth != "" {
			req.Header.Set("Authorization", *auth)
		}
		return httpClient.Do(req)
	}
	resp, err := get()
	if err != nil {
		return nil, "", registryRequestError(ctx)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		challenges := resp.Header.Values("WWW-Authenticate")
		resp.Body.Close()
		registryURL, _ := url.Parse(address)
		authorization, err := c.manifestAuth(ctx, httpClient, registryURL, ref, challenges)
		if err != nil {
			return nil, "", err
		}
		*auth = authorization
		resp, err = get()
		if err != nil {
			return nil, "", registryRequestError(ctx)
		}
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, "", ErrAuthRequired
	case http.StatusNotFound:
		return nil, "", ErrNotFound
	case http.StatusTooManyRequests:
		return nil, "", ErrRateLimit
	default:
		return nil, "", ErrUnavailable
	}
	const capBytes = 4 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, capBytes+1))
	if err != nil || len(body) > capBytes {
		return nil, "", registryRequestError(ctx)
	}
	actual := digest.Digest(fmt.Sprintf("sha256:%x", sha256.Sum256(body)))
	header := resp.Header.Get("Docker-Content-Digest")
	if expected != "" && expected != actual || header != "" && header != actual.String() {
		return nil, "", ErrUnavailable
	}
	return body, actual, nil
}

func registryRequestError(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return ErrUnavailable
}

func (c Client) manifestAuth(ctx context.Context, client http.Client, origin *url.URL, ref Reference, challenges []string) (string, error) {
	var user, pass string
	var saved bool
	if c.Login != nil {
		user, pass, saved = c.Login(ref.Host)
	}
	for _, challenge := range challenges {
		scheme, params := parseChallenge(challenge)
		if scheme == "basic" && saved {
			return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass)), nil
		}
		if scheme != "bearer" {
			continue
		}
		realm, err := url.Parse(params["realm"])
		if err != nil || realm.Scheme != "https" || realm.Host == "" || realm.User != nil {
			return "", ErrAuthRequired
		}
		useLogin := saved && trustedIssuer(ref.Host, origin, realm)
		client.CheckRedirect = refuseRedirect
		query := realm.Query()
		query.Set("scope", "repository:"+ref.Repository+":pull")
		query.Set("service", params["service"])
		realm.RawQuery = query.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
		if err != nil {
			return "", ErrAuthRequired
		}
		if useLogin {
			req.SetBasicAuth(user, pass)
		}
		resp, err := client.Do(req)
		if err != nil {
			return "", registryRequestError(ctx)
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			return "", ErrRateLimit
		}
		if resp.StatusCode != http.StatusOK {
			if resp.StatusCode >= 500 {
				return "", ErrUnavailable
			}
			return "", ErrAuthRequired
		}
		var token struct {
			Token       string
			AccessToken string `json:"access_token"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&token) != nil {
			return "", ErrAuthRequired
		}
		if token.Token == "" {
			token.Token = token.AccessToken
		}
		if token.Token != "" && strings.IndexFunc(token.Token, unicode.IsSpace) < 0 && strings.IndexFunc(token.Token, unicode.IsControl) < 0 {
			return "Bearer " + token.Token, nil
		}
	}
	return "", ErrAuthRequired
}
