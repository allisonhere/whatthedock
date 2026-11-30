package demo

import (
	"context"
	"errors"
	"strings"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	"github.com/allisonhere/whatthedock/internal/registry"
	"github.com/opencontainers/go-digest"
	oci "github.com/opencontainers/image-spec/specs-go/v1"
)

func (p *Provider) UpdateInventory(ctx context.Context, id domain.ResourceID) (imageupdates.Inventory, error) {
	ctr, err := p.Container(ctx, id)
	if err != nil || id.Host != p.host.ID {
		return imageupdates.Inventory{}, errors.New("unknown demo container")
	}
	ref, err := registry.ParseReference(ctr.Image)
	if err != nil {
		return imageupdates.Inventory{}, err
	}
	original := ctr.Image
	running := digest.Digest(ctr.ImageID)
	if running.Validate() != nil {
		running = digest.FromString("running " + ref.String())
	}
	target := demoManifest(ref).Configuration
	local := running
	switch id.ID {
	case "demo-sonarr":
		local = target
	case "demo-watchtower":
		original = ref.RepositoryName() + "@" + digest.FromString("pinned").String()
	}
	return imageupdates.Inventory{OriginalReference: original, RunningID: running, LocalID: local, Platform: oci.Platform{OS: "linux", Architecture: "amd64"}}, nil
}

func demoManifest(ref registry.Reference) registry.Manifest {
	id := digest.FromString("running " + ref.String())
	if ref.Repository == "jellyfin/jellyfin" || ref.Repository == "linuxserver/sonarr" || ref.Repository == "linuxserver/radarr" || ref.Repository == "library/nginx" {
		id = digest.FromString("target " + ref.String())
	}
	return registry.Manifest{Root: digest.FromString("index " + ref.String()), PlatformManifest: digest.FromString("manifest " + ref.String()), Configuration: id,
		Metadata: map[string]string{"vendor": "WhatTheDock demo", "description": "Simulated registry metadata"}}
}

func (p *Provider) ResolveUpdate(ctx context.Context, ref registry.Reference, _ oci.Platform) (registry.Manifest, error) {
	if err := ctx.Err(); err != nil {
		return registry.Manifest{}, err
	}
	if ref.Digest != "" {
		snapshot, _ := p.Snapshot(ctx)
		var containers []domain.Container
		containers = append(containers, snapshot.Standalone...)
		for _, project := range snapshot.Projects {
			for _, service := range project.Services {
				containers = append(containers, service.Containers...)
			}
		}
		for _, ctr := range containers {
			source, err := registry.ParseReference(ctr.Image)
			if err == nil && source.RepositoryName() == ref.RepositoryName() {
				manifest := demoManifest(source)
				if manifest.PlatformManifest == ref.Digest {
					manifest.Root = manifest.PlatformManifest
					return manifest, nil
				}
			}
		}
		return registry.Manifest{}, registry.ErrNotFound
	}
	switch ref.Repository {
	case "portainer/portainer-ce":
		return registry.Manifest{}, registry.ErrAuthRequired
	case "grafana/grafana":
		return registry.Manifest{}, registry.ErrRateLimit
	}
	return demoManifest(ref), nil
}

func (p *Provider) PrepareUpdate(ctx context.Context, plan imageupdates.Plan) (imageupdates.Plan, error) {
	if len(plan.Members) != 1 {
		plan.Block = "demo updates require one container"
		return plan, nil
	}
	ctr, err := p.Container(ctx, plan.Members[0].ID)
	if err != nil {
		return plan, err
	}
	inventory, err := p.UpdateInventory(ctx, ctr.ID)
	if err != nil {
		return plan, err
	}
	plan.Name, plan.OriginalReference = ctr.DisplayName(), inventory.OriginalReference
	plan.Members = []imageupdates.Member{{ID: ctr.ID, Name: ctr.DisplayName(), Image: inventory.RunningID, Running: ctr.IsRunning(), Mounts: ctr.Mounts, HealthCheck: true}}
	return plan, nil
}

func (p *Provider) PullUpdate(ctx context.Context, plan imageupdates.Plan, progress func(app.PullProgress)) error {
	if plan.Members[0].ID.ID == "demo-radarr" {
		return errors.New("simulated registry download failed")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	p.mu.Lock()
	if p.downloadedImages == nil {
		p.downloadedImages = map[digest.Digest]bool{}
	}
	p.downloadedImages[plan.Check.Remote.Configuration] = true
	p.mu.Unlock()
	if progress != nil {
		progress(app.PullProgress{Status: "Pull complete", ID: "demo-layer", LayersObserved: 1, LayersCompleted: 1})
	}
	return nil
}

func (p *Provider) EnsureImage(ctx context.Context, reference string, id digest.Digest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if strings.HasPrefix(reference, imageupdates.RetentionRepository+":") {
		if saved, ok := p.retainedImages[reference]; !ok || saved != id {
			return errors.New("simulated image identity mismatch")
		}
		return ctx.Err()
	}
	if p.downloadedImages[id] {
		return ctx.Err()
	}
	for _, ctr := range p.containers {
		ref, err := registry.ParseReference(ctr.Image)
		if err != nil {
			continue
		}
		if ctr.ImageID == id.String() || ctr.ID.ID == "demo-sonarr" && demoManifest(ref).Configuration == id {
			return ctx.Err()
		}
	}
	return errors.New("simulated image has not been downloaded")
}

func (p *Provider) RetainImage(ctx context.Context, id digest.Digest, reference string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.retainedImages == nil {
		p.retainedImages = map[string]digest.Digest{}
	}
	p.retainedImages[reference] = id
	return ctx.Err()
}

func (p *Provider) ReleaseImage(ctx context.Context, reference string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.retainedImages, reference)
	return ctx.Err()
}

func (p *Provider) ApplyUpdate(ctx context.Context, plan imageupdates.Plan, reference string, image digest.Digest, operation string) (imageupdates.Change, error) {
	if err := p.EnsureImage(ctx, reference, image); err != nil {
		return imageupdates.Change{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	id := plan.Members[0].ID.ID
	previous := p.containers[id]
	ctr := previous
	ctr.ImageID = image.String()
	ctr.Labels = map[string]string{}
	for key, value := range previous.Labels {
		ctr.Labels[key] = value
	}
	ctr.Labels[imageupdates.OperationLabel] = operation
	ctr.HealthCheck = &domain.HealthCheck{Test: []string{"CMD", "true"}}
	ctr.Health = domain.HealthHealthy
	ctr.Restarting = false
	ctr.RestartCount = 0
	p.containers[id] = ctr
	return imageupdates.Change{Undo: func(context.Context) error {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.containers[id] = previous
		return nil
	}}, nil
}

func (p *Provider) UpdateMembers(ctx context.Context, plan imageupdates.Plan) ([]domain.Container, error) {
	var members []domain.Container
	for _, member := range plan.Members {
		ctr, err := p.Container(ctx, member.ID)
		if err != nil {
			return nil, err
		}
		inventory, err := p.UpdateInventory(ctx, member.ID)
		if err != nil {
			return nil, err
		}
		ctr.ImageID = inventory.RunningID.String()
		members = append(members, ctr)
	}
	return members, nil
}

func (p *Provider) UpdateSystemIdentity(ctx context.Context) (string, error) {
	return "demo", ctx.Err()
}
