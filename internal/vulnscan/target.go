package vulnscan

import (
	"context"
	"errors"
	"strings"

	"github.com/allisonhere/whatthedock/internal/registry"
	oci "github.com/opencontainers/image-spec/specs-go/v1"
)

// Scanner is what the UI drives; Trivy is the real one, tests use a fake.
type Scanner interface {
	Info(ctx context.Context) (Info, error)
	Scan(ctx context.Context, target Target, progress func(Progress)) (Report, error)
}

// Image is what WhatTheDock knows about an image it wants scanned.
type Image struct {
	ID          string   // sha256:…
	Name        string   // nginx:alpine
	RepoDigests []string // nginx@sha256:…
	// Platform is the platform that runs (see PlatformName), from the
	// daemon. A registry copy may hold several, so without it only the
	// daemon's own copy is scanned.
	Platform string
}

// PlatformName is p in the form the scanner takes. arm64's only variant is
// left out because many image indexes don't list it, and it wouldn't match.
func PlatformName(p oci.Platform) string {
	if p.OS == "" || p.Architecture == "" {
		return ""
	}
	name := p.OS + "/" + p.Architecture
	if p.Variant != "" && !(p.Architecture == "arm64" && p.Variant == "v8") {
		name += "/" + p.Variant
	}
	return name
}

// configID is the image's configuration digest, or "" when the daemon doesn't
// tell: Docker's containerd store uses the manifest or index digest as the
// image ID, which then is also one of the repository digests.
func (img Image) configID() string {
	for _, rd := range img.RepoDigests {
		if _, dgst, ok := strings.Cut(rd, "@"); ok && dgst == img.ID {
			return ""
		}
	}
	return img.ID
}

// Where describes the system the image lives on.
type Where struct {
	// DockerHost is the socket WhatTheDock talks to: the local daemon, or
	// the local end of an SSH tunnel.
	DockerHost string
	// Remote is set for SSH systems: reading through the daemon would stream
	// the whole image over SSH, so a registry pull by digest comes first.
	Remote bool
	// Login supplies saved registry credentials.
	Login registry.Login
}

// Targets lists the ways to reach an image, best first.
//
// A local image is read from the daemon by ID: it's exactly what runs, and
// nothing is downloaded. On an SSH system the registry copy by digest comes
// first (same content, fetched directly to this machine), and the tunnel is
// the fallback for images that aren't in any registry.
func Targets(img Image, where Where) []Target {
	daemonRef := img.ID
	if daemonRef == "" {
		daemonRef = img.Name
	}
	daemon := Target{Ref: daemonRef, Source: SourceDaemon, DockerHost: where.DockerHost, Image: img.Name, ImageID: img.ID}
	if !where.Remote || img.Platform == "" {
		return []Target{daemon}
	}
	var out []Target
	for _, rd := range orderedDigests(img) {
		host, _ := registry.SplitRef(rd)
		t := Target{Ref: rd, Source: SourceRegistry, Image: img.Name, ImageID: img.ID, Platform: img.Platform, ConfigID: img.configID()}
		if where.Login != nil {
			if user, pass, ok := where.Login(registry.LoginHost(host)); ok {
				t.Username, t.Password = user, pass
			}
		}
		out = append(out, t)
	}
	return append(out, daemon)
}

// orderedDigests puts the digest from the image's own repository first.
func orderedDigests(img Image) []string {
	wantHost, wantRepo := registry.SplitRef(img.Name)
	var first, rest []string
	for _, rd := range img.RepoDigests {
		name, dgst, ok := strings.Cut(rd, "@")
		if !ok || !strings.HasPrefix(dgst, "sha256:") {
			continue
		}
		host, repo := registry.SplitRef(name)
		if registry.LoginHost(host) == registry.LoginHost(wantHost) && repo == wantRepo {
			first = append(first, rd)
		} else {
			rest = append(rest, rd)
		}
	}
	return append(first, rest...)
}

// ScanImage tries each target in turn until one works. A registry that
// refuses or doesn't have the image falls through to the next way; the last
// error is returned when none work.
func ScanImage(ctx context.Context, s Scanner, targets []Target, progress func(Progress)) (Report, error) {
	if len(targets) == 0 {
		return Report{}, errors.New("nothing to scan")
	}
	var last error
	for _, t := range targets {
		r, err := s.Scan(ctx, t, progress)
		if err == nil {
			return r, nil
		}
		if ctx.Err() != nil || errors.Is(err, ErrNoScanner) {
			return Report{}, err
		}
		last = err
		if progress != nil && t.Source == SourceRegistry {
			progress(Progress{Stage: StagePreparing, Note: "the registry copy wasn't available (" + err.Error() + "); trying the next way"})
		}
	}
	return Report{}, last
}

// UpdateTarget is the scan of an image update's exact candidate: the
// platform manifest digest the update would deploy, pulled from the
// registry. imageID is the candidate's configuration digest, used as the
// cache key. ok is false when the digest isn't known, so the exact candidate
// can't be scanned.
func UpdateTarget(repository, manifest, imageID, label string, login registry.Login) (Target, bool) {
	if repository == "" || !strings.HasPrefix(manifest, "sha256:") || imageID == "" {
		return Target{}, false
	}
	t := Target{Ref: repository + "@" + manifest, Source: SourceRegistry, Image: label, ImageID: imageID, ConfigID: imageID}
	if login != nil {
		host, _ := registry.SplitRef(repository)
		if user, pass, ok := login(registry.LoginHost(host)); ok {
			t.Username, t.Password = user, pass
		}
	}
	return t, true
}
