package imageupdates

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/registry"
	"github.com/opencontainers/go-digest"
	oci "github.com/opencontainers/image-spec/specs-go/v1"
)

type checkSource struct {
	inventory Inventory
	manifest  registry.Manifest
	failure   error
	requests  atomic.Int32
}

func (s *checkSource) UpdateInventory(context.Context, domain.ResourceID) (Inventory, error) {
	return s.inventory, nil
}

func (s *checkSource) ResolveUpdate(context.Context, registry.Reference, oci.Platform) (registry.Manifest, error) {
	s.requests.Add(1)
	return s.manifest, s.failure
}

func TestCompareConfigurationDigestsAndDeduplicate(t *testing.T) {
	old, target := digest.FromString("old configuration"), digest.FromString("new configuration")
	source := &checkSource{
		inventory: Inventory{OriginalReference: "nginx", RunningID: old, LocalID: target, Platform: oci.Platform{OS: "linux", Architecture: "arm64"}},
		manifest:  registry.Manifest{Root: old, PlatformManifest: digest.FromString("manifest"), Configuration: target},
	}
	containers := []domain.Container{{ID: domain.ResourceID{Host: "local", ID: "a"}}, {ID: domain.ResourceID{Host: "local", ID: "b"}}}
	check := NewChecker(source)
	opts := Options{Concurrency: 1, CacheLifetime: time.Minute}
	for range 2 {
		for _, result := range check.Check(t.Context(), containers, opts) {
			if result.State != Downloaded {
				t.Fatalf("got %s, want downloaded", result.State)
			}
		}
	}
	if n := source.requests.Load(); n != 1 {
		t.Fatalf("resolved %d times", n)
	}
	source.failure = registry.ErrRateLimit
	opts.CacheLifetime = 0
	for _, result := range check.Check(t.Context(), containers, opts) {
		if result.State != RateLimited || !result.Checked.IsZero() {
			t.Fatalf("unexpected failure: %+v", result)
		}
	}
	if n := source.requests.Load(); n != 2 {
		t.Fatalf("resolved %d times", n)
	}
}

func TestPinnedAndLocalSkipRegistry(t *testing.T) {
	source := &checkSource{}
	container := domain.Container{ID: domain.ResourceID{Host: "local", ID: "a"}}
	for ref, want := range map[string]State{"nginx@" + digest.FromString("pinned").String(): Pinned, "<none>:<none>": Local, "https://registry/example": Unsupported} {
		source.inventory.OriginalReference = ref
		result := NewChecker(source).Check(t.Context(), []domain.Container{container}, Options{})[container.ID]
		if result.State != want || source.requests.Load() != 0 {
			t.Fatalf("%s: got %s, wanted %s without resolving", ref, result.State, want)
		}
	}
}

func TestCheckRefreshCacheExpiryAndLocalImages(t *testing.T) {
	old, target := digest.FromString("old"), digest.FromString("target")
	source := &checkSource{
		inventory: Inventory{OriginalReference: "ubuntu", RunningID: old, LocalID: old, Platform: oci.Platform{OS: "linux", Architecture: "amd64"}},
		manifest:  registry.Manifest{Configuration: target, PlatformManifest: digest.FromString("test manifest")},
	}
	ctr := domain.Container{ID: domain.ResourceID{Host: "test", ID: "one"}}
	checker := NewChecker(source)
	opts := Options{CacheLifetime: time.Minute}
	result := checker.Check(t.Context(), []domain.Container{ctr}, opts)[ctr.ID]
	if result.State != Available {
		t.Fatalf("initial check: %+v", result)
	}
	for key, entry := range checker.cache {
		entry.checked = time.Now().Add(-2 * time.Minute)
		checker.cache[key] = entry
	}
	_ = checker.Check(t.Context(), []domain.Container{ctr}, opts)
	if source.requests.Load() != 2 {
		t.Fatal("expired manifest was reused")
	}
	opts.Force = true
	_ = checker.Check(t.Context(), []domain.Container{ctr}, opts)
	if source.requests.Load() != 3 {
		t.Fatal("manual refresh did not bypass cache")
	}
	source.inventory.LocallyBuilt = true
	result = checker.Check(t.Context(), []domain.Container{ctr}, opts)[ctr.ID]
	if result.State != Local || source.requests.Load() != 3 {
		t.Fatalf("local build: %+v", result)
	}
}
