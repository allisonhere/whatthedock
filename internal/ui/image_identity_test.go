package ui

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/opencontainers/go-digest"
	oci "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	"github.com/allisonhere/whatthedock/internal/registry"
	"github.com/allisonhere/whatthedock/internal/vulnscan"
)

// identityBackend is a Compose service with one replica on a daemon whose
// image IDs are what the test says.
type identityBackend struct {
	imageupdates.Backend
	app.Provider
	replica domain.Container
}

func (b *identityBackend) EnsureImage(context.Context, string, digest.Digest) error { return nil }
func (b *identityBackend) Snapshot(context.Context) (domain.Snapshot, error) {
	return domain.BuildSnapshot(domain.Host{ID: "test"}, []domain.Container{b.replica}, time.Now()), nil
}
func (b *identityBackend) Container(context.Context, domain.ResourceID) (domain.Container, error) {
	return b.replica, nil
}

func TestComposeRollbackAndRecoveryMatchEitherImageStore(t *testing.T) {
	remote := registry.Manifest{Root: digest.FromString("index"), PlatformManifest: digest.FromString("manifest"), Configuration: digest.FromString("configuration")}
	previous := digest.FromString("previous")
	resolved := `{"services":{"web":{"image":"example.org/app:stable"}}}`
	for _, tc := range []struct {
		name            string
		running, target digest.Digest
		matches         bool
	}{
		{"classic store", remote.Configuration, remote.Configuration, true},
		{"containerd store", remote.PlatformManifest, remote.PlatformManifest, true},
		{"containerd store, older record", remote.PlatformManifest, remote.Configuration, true},
		{"replaced by something else", digest.FromString("other"), remote.Configuration, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &identityBackend{replica: domain.Container{
				ID: domain.ResourceID{Host: "test", ID: "updated"}, Name: "stack-web-1", ImageID: tc.running.String(), State: domain.StateRunning,
				Labels:  map[string]string{imageupdates.OperationLabel: "update"},
				Compose: domain.ComposeRef{Project: "stack", Service: "web"},
			}}
			old := imageComposeOutput
			t.Cleanup(func() { imageComposeOutput = old })
			imageComposeOutput = func(_ context.Context, _ config.System, _ string, _ composeUpdateConfig, _ string, args ...string) ([]byte, error) {
				if args[0] == "up" {
					fake.replica.ImageID = previous.String()
				}
				return []byte(resolved), nil
			}
			data, _ := json.Marshal(composeUpdateConfig{Files: []string{"/srv/compose.yml"}, Directory: "/srv", Hash: fmt.Sprintf("%x", sha256.Sum256([]byte(resolved)))})
			plan := imageupdates.Plan{
				Project: "stack", Service: "web", OriginalReference: "example.org/app:stable", Data: data,
				Check:   imageupdates.Result{Remote: remote},
				Members: []imageupdates.Member{{ID: domain.ResourceID{Host: "test", ID: "original"}, Name: "stack-web-1", Image: previous, Running: true}},
			}
			backend := imageDeploymentBackend{Backend: fake, provider: fake, system: config.System{Kind: "local"}}
			updated := fake.replica
			if _, err := backend.ApplyUpdate(t.Context(), plan, previous.String(), previous, "rollback"); (err == nil) != tc.matches {
				t.Errorf("rollback: %v", err)
			}
			fake.replica = updated
			if err := backend.RecoverInterruptedUpdate(t.Context(), imageupdates.Record{ID: "update", Plan: plan, Target: tc.target}); (err == nil) != tc.matches {
				t.Errorf("recovery: %v", err)
			}
		})
	}
}

func TestImageHoldLookupMatchesEitherImageStore(t *testing.T) {
	remote := registry.Manifest{PlatformManifest: digest.FromString("manifest"), Configuration: digest.FromString("configuration")}
	model := testModelWithSelectedContainer()
	plan := imageupdates.Plan{System: model.imageSystemKey(), Name: "web", Check: imageupdates.Result{Remote: remote}}
	held := imageupdates.NewHeldRecord(plan, "introduces 1 critical vulnerability", imageupdates.HoldDetail{}, time.Now())
	model.imageUpdates.history = []imageupdates.Record{held}
	if _, ok := model.imageHoldRecord("web", "", "", remote.Configuration); !ok {
		t.Fatal("hold not found")
	}
	// Any later deployment of that candidate supersedes the hold, whichever
	// digest its record has as the target.
	for _, target := range []digest.Digest{remote.Configuration, remote.PlatformManifest} {
		deployed := imageupdates.Record{Plan: plan, Target: target, Result: imageupdates.Failed}
		model.imageUpdates.history = []imageupdates.Record{deployed, held}
		if _, ok := model.imageHoldRecord("web", "", "", remote.Configuration); ok {
			t.Errorf("target %s: hold still shown after a deployment", target)
		}
	}
}

// platformProvider reports a container's platform the way a daemon does.
type platformProvider struct {
	*fakeProvider
	platform oci.Platform
	err      error
}

func (p platformProvider) UpdateInventory(context.Context, domain.ResourceID) (imageupdates.Inventory, error) {
	return imageupdates.Inventory{Platform: p.platform}, p.err
}
func (p platformProvider) ResolveUpdate(context.Context, registry.Reference, oci.Platform) (registry.Manifest, error) {
	return registry.Manifest{}, nil
}

func TestRemoteScanUsesTheRunningPlatform(t *testing.T) {
	arm := oci.Platform{OS: "linux", Architecture: "arm64", Variant: "v8"}
	for _, tc := range []struct {
		name   string
		err    error
		source vulnscan.Source
		want   string
	}{
		{"known", nil, vulnscan.SourceRegistry, "linux/arm64"},
		{"inventory fails", errors.New("daemon busy"), vulnscan.SourceDaemon, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scanner := &stubScanner{}
			model := vulnTestModel(t, scanner)
			model.connectedSystem = config.System{ID: "remote", Name: "remote", Kind: "ssh", LocalSocket: "/tmp/tunnel.sock"}
			model.registryLogin = nil
			fake := newFakeProvider()
			fake.images = []domain.Image{{ID: domain.ResourceID{Host: "local", ID: "sha256:abc123"}, RepoDigests: []string{"radarr@sha256:index"}}}
			model.provider = platformProvider{fake, arm, tc.err}
			drainAll(t, model, model.scanContainersCmd([]domain.Container{*model.selected}, true, false))
			if len(scanner.targets) != 1 || scanner.targets[0].Source != tc.source || scanner.targets[0].Platform != tc.want {
				t.Fatalf("targets %+v, want one %s scan with platform %q", scanner.targets, tc.source, tc.want)
			}
		})
	}
}
