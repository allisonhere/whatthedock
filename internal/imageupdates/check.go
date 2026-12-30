// Package imageupdates checks and deploys Docker image updates independently of
// the terminal UI. A daemon's image ID is the configuration digest in Docker's
// classic store and Podman, but a manifest or index digest in Docker's
// containerd store, so IDs are compared with a registry image through
// registry.Manifest, never directly.
package imageupdates

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/registry"
	"github.com/opencontainers/go-digest"
	oci "github.com/opencontainers/image-spec/specs-go/v1"
)

type State string

const (
	Unchecked      State = "Unchecked"
	Checking       State = "Checking"
	Current        State = "Up to date"
	Available      State = "Update available"
	Downloaded     State = "Downloaded"
	Pinned         State = "Digest pinned"
	Local          State = "Locally built or untagged"
	Ignored        State = "Ignored"
	Authentication State = "Authentication required"
	RateLimited    State = "Rate limited"
	Unavailable    State = "Registry unavailable"
	Unsupported    State = "Unsupported image reference"
	Unknown        State = "Unknown"
)

type Result struct {
	RunningVersion     string
	Container          domain.ResourceID
	OriginalReference  string
	Reference          registry.Reference
	RunningID, LocalID digest.Digest
	RunningDigest      digest.Digest // Set only when a single matching repository digest is known.
	Remote             registry.Manifest
	Platform           oci.Platform
	Attempted, Checked time.Time
	State              State
	Failure            State
	Ignore             string
}

func (r Result) Eligible() bool { return r.State == Available || r.State == Downloaded }

type Inventory struct {
	OriginalReference  string
	RunningVersion     string
	LocallyBuilt       bool
	RunningID, LocalID digest.Digest
	// RunningManifest is the platform manifest the container runs, when the
	// daemon reports one (containerd image store). An index digest changes
	// when any platform is rebuilt; this only when this platform is.
	RunningManifest digest.Digest
	RepoDigests     []string
	Platform        oci.Platform
}

type Source interface {
	UpdateInventory(context.Context, domain.ResourceID) (Inventory, error)
	ResolveUpdate(context.Context, registry.Reference, oci.Platform) (registry.Manifest, error)
}

type Policy struct {
	Images, Containers, Digests map[string]bool
}

type Options struct {
	Concurrency            int
	Force                  bool
	Timeout, CacheLifetime time.Duration
	Policy                 Policy
}

type cacheKey struct {
	ref, os, arch, variant, version string
}

type cachedManifest struct {
	manifest registry.Manifest
	checked  time.Time
}

type resolution struct {
	entry cachedManifest
	err   error
	done  chan struct{}
}

// Checker is scoped to one provider connection, including its authentication.
type Checker struct {
	source  Source
	mutex   sync.Mutex
	cache   map[cacheKey]cachedManifest
	pending map[cacheKey]*resolution
}

func NewChecker(source Source) *Checker {
	return &Checker{source: source, cache: make(map[cacheKey]cachedManifest), pending: make(map[cacheKey]*resolution)}
}

func (c *Checker) Check(ctx context.Context, containers []domain.Container, options Options) map[domain.ResourceID]Result {
	if options.Timeout <= 0 {
		options.Timeout = 15 * time.Second
	}
	workers := min(len(containers), max(1, min(options.Concurrency, 32)))
	results := make(map[domain.ResourceID]Result, len(containers))
	var mutex sync.Mutex
	batch := make(map[cacheKey]*resolution)
	resolve := func(ctx context.Context, ref registry.Reference, platform oci.Platform) (cachedManifest, error) {
		key := manifestKey(ref, platform)
		mutex.Lock()
		if existing := batch[key]; existing != nil {
			mutex.Unlock()
			select {
			case <-ctx.Done():
				return cachedManifest{}, ctx.Err()
			case <-existing.done:
				return existing.entry, existing.err
			}
		}
		entry := &resolution{done: make(chan struct{})}
		batch[key] = entry
		mutex.Unlock()
		entry.entry, entry.err = c.resolve(ctx, ref, platform, options.CacheLifetime, options.Force)
		close(entry.done)
		return entry.entry, entry.err
	}
	var wait sync.WaitGroup
	for worker := range workers {
		wait.Go(func() {
			for i := worker; i < len(containers) && ctx.Err() == nil; i += workers {
				request, cancel := context.WithTimeout(ctx, options.Timeout)
				result := c.checkOne(request, containers[i], options.Policy, resolve)
				cancel()
				mutex.Lock()
				results[result.Container] = result
				mutex.Unlock()
			}
		})
	}
	wait.Wait()
	return results
}

func (c *Checker) checkOne(ctx context.Context, container domain.Container, policy Policy, resolve func(context.Context, registry.Reference, oci.Platform) (cachedManifest, error)) Result {
	result := Result{Container: container.ID, State: Unknown, Attempted: time.Now()}
	inv, err := c.source.UpdateInventory(ctx, container.ID)
	if err != nil {
		result.Failure = Unknown
		return result
	}
	result.OriginalReference, result.RunningVersion = inv.OriginalReference, inv.RunningVersion
	result.RunningID, result.LocalID, result.Platform = inv.RunningID, inv.LocalID, inv.Platform
	if policy.Containers[ContainerPolicyKey(container)] {
		result.State, result.Ignore = Ignored, "Container"
		return result
	}
	if inv.OriginalReference == "" || inv.OriginalReference == "<none>:<none>" ||
		inv.OriginalReference == inv.RunningID.String() || inv.RunningID.Validate() == nil && inv.OriginalReference == inv.RunningID.Encoded() {
		result.State = Local
		return result
	}
	ref, err := registry.ParseReference(inv.OriginalReference)
	if err != nil {
		result.State = Unsupported
		return result
	}
	result.Reference = ref
	for _, known := range inv.RepoDigests {
		other, err := registry.ParseReference(known)
		if err != nil || other.RepositoryName() != ref.RepositoryName() || other.Digest == "" {
			continue
		}
		if result.RunningDigest != "" && result.RunningDigest != other.Digest {
			result.RunningDigest = ""
			break
		}
		result.RunningDigest = other.Digest
	}
	if policy.Images[ref.String()] || policy.Images[ref.RepositoryName()] {
		result.State, result.Ignore = Ignored, "Image"
		return result
	}
	if ref.Digest != "" {
		result.State = Pinned
		return result
	}
	if inv.LocallyBuilt {
		result.State = Local
		return result
	}
	if inv.RunningID.Validate() != nil || inv.Platform.OS == "" || inv.Platform.Architecture == "" {
		result.Failure = Unknown
		return result
	}
	entry, err := resolve(ctx, ref, inv.Platform)
	if err != nil {
		switch {
		case errors.Is(err, registry.ErrAuthRequired), errors.Is(err, registry.ErrAuthFailed):
			result.State = Authentication
		case errors.Is(err, registry.ErrRateLimit):
			result.State = RateLimited
		case errors.Is(err, registry.ErrNotFound) && len(inv.RepoDigests) == 0:
			result.State = Local
		case errors.Is(err, registry.ErrPlatform), errors.Is(err, context.Canceled):
			result.State = Unknown
		default:
			result.State = Unavailable
		}
		result.Failure = result.State
		return result
	}
	result.Remote, result.Checked = entry.manifest, entry.checked
	switch {
	case result.Remote.Matches(result.RunningID), result.Remote.Matches(inv.RunningManifest):
		result.State = Current
	case policy.Digests[ref.RepositoryName()+"@"+result.Remote.PlatformManifest.String()]:
		result.State, result.Ignore = Ignored, "Digest"
	case result.Remote.Matches(result.LocalID) || c.hasLocalImage(ctx, result.Remote):
		result.State = Downloaded
	default:
		result.State = Available
	}
	return result
}

func (c *Checker) resolve(ctx context.Context, ref registry.Reference, platform oci.Platform, lifetime time.Duration, force bool) (cachedManifest, error) {
	key := manifestKey(ref, platform)
	c.mutex.Lock()
	if entry, ok := c.cache[key]; ok && !force && time.Since(entry.checked) < lifetime {
		c.mutex.Unlock()
		return entry, nil
	}
	if pending := c.pending[key]; pending != nil {
		c.mutex.Unlock()
		select {
		case <-ctx.Done():
			return cachedManifest{}, ctx.Err()
		case <-pending.done:
			if errors.Is(pending.err, context.Canceled) && ctx.Err() == nil {
				return c.resolve(ctx, ref, platform, lifetime, force)
			}
			return pending.entry, pending.err
		}
	}
	pending := &resolution{done: make(chan struct{})}
	c.pending[key] = pending
	c.mutex.Unlock()

	manifest, err := c.source.ResolveUpdate(ctx, ref, platform)
	entry := cachedManifest{manifest, time.Now()}
	c.mutex.Lock()
	delete(c.pending, key)
	if err == nil && lifetime > 0 {
		if len(c.cache) >= 4096 {
			clear(c.cache)
		}
		c.cache[key] = entry
	}
	pending.entry, pending.err = entry, err
	close(pending.done)
	c.mutex.Unlock()
	return entry, err
}

func manifestKey(ref registry.Reference, platform oci.Platform) cacheKey {
	variant := platform.Variant
	if variant == "" && platform.Architecture == "arm64" {
		variant = "v8"
	}
	if variant == "" && platform.Architecture == "amd64" {
		variant = "v1"
	}
	return cacheKey{ref.String(), platform.OS, platform.Architecture, variant, platform.OSVersion}
}

func (c *Checker) hasLocalImage(ctx context.Context, remote registry.Manifest) bool {
	local, ok := c.source.(imageEnsurer)
	if !ok {
		return false
	}
	_, found := localImage(ctx, local, remote, "")
	return found
}

type imageEnsurer interface {
	EnsureImage(context.Context, string, digest.Digest) error
}

// localImage returns the ID the daemon knows the approved image by. ref is
// where to look for it; empty looks it up by the ID itself. The index digest
// isn't tried: it can resolve to another platform.
func localImage(ctx context.Context, daemon imageEnsurer, approved registry.Manifest, ref string) (digest.Digest, bool) {
	for _, id := range approved.ImageIDs() {
		lookup := ref
		if lookup == "" {
			lookup = id.String()
		}
		if id.Validate() == nil && daemon.EnsureImage(ctx, lookup, id) == nil {
			return id, true
		}
	}
	return "", false
}

// ContainerPolicyKey is the "<system>/<container>" form used by the
// ignored-containers policy (settings "Ignored containers").
func ContainerPolicyKey(container domain.Container) string {
	return string(container.ID.Host) + "/" + container.DisplayName()
}
