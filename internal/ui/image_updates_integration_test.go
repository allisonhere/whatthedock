package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/docker"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	"github.com/opencontainers/go-digest"
	"gopkg.in/yaml.v3"
)

func TestComposeDockerImageReplacementIntegration(t *testing.T) {
	if os.Getenv("WTD_IMAGEUPDATE_INTEGRATION") != "1" {
		t.Skip("set WTD_IMAGEUPDATE_INTEGRATION=1 and configure a disposable Docker daemon")
	}
	socket := os.Getenv("WTD_TEST_DOCKER_HOST")
	oldRef, newRef := os.Getenv("WTD_TEST_OLD_IMAGE"), os.Getenv("WTD_TEST_NEW_IMAGE")
	if socket == "" || oldRef == "" || newRef == "" || socket == "unix:///var/run/docker.sock" || socket == "npipe:////./pipe/docker_engine" {
		t.Fatal("supply a non-default disposable daemon and two preloaded image references")
	}
	system := config.System{ID: "integration", Kind: "local", DockerHost: socket}
	provider, err := docker.NewProvider(system.ID, "Disposable Docker", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = provider.Close() })
	backend := imageDeploymentBackend{Backend: provider, provider: provider, system: system}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	dir := t.TempDir()
	base, override := filepath.Join(dir, "compose.yml"), filepath.Join(dir, "override.yml")
	project := "wtd-image-update-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	service := map[string]any{"image": oldRef, "command": []string{"sh", "-c", "sleep 90"}, "volumes": []string{"/data"}}
	doc, err := yaml.Marshal(map[string]any{"services": map[string]any{"web": service, "unrelated": service}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(base, doc, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(override, []byte("services:\n  web:\n    environment:\n      TEST_COMPOSE_OVERRIDE: present\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	files := []string{base, override}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		_, _ = runDockerComposeOutput(cleanup, system, project, files, "down", "--volumes")
	})
	if _, err := runDockerComposeOutput(ctx, system, project, files, "up", "--detach", "--pull", "never", "--no-build", "--scale", "web=2"); err != nil {
		t.Fatal(err)
	}
	// Get the replacement image's exact Docker ID without pulling it.
	get := func(ref string) digest.Digest {
		targetProject := project + "-target"
		// A stopped throwaway container resolves the second preloaded image.
		resource, err := provider.CreateContainer(ctx, app.ContainerCreateSpec{Name: targetProject, Image: ref, Command: []string{"true"}})
		if err != nil {
			t.Fatal(err)
		}
		defer provider.RemoveContainer(ctx, resource, true)
		ctr, err := provider.Container(ctx, resource)
		if err != nil {
			t.Fatal(err)
		}
		return digest.Digest(ctr.ImageID)
	}
	target := get(newRef)
	plan, err := backend.PrepareUpdate(ctx, imageupdates.Plan{System: system.ID, Project: project, Service: "web"})
	if err != nil || plan.Block != "" || len(plan.Members) != 2 || plan.Members[0].Image == target {
		t.Fatalf("prepare two replicas: block=%q err=%v members=%d", plan.Block, err, len(plan.Members))
	}
	neighbors, err := backend.UpdateMembers(ctx, imageupdates.Plan{Project: project, Service: "unrelated"})
	if err != nil || len(neighbors) != 1 {
		t.Fatal("unrelated service is missing")
	}
	plan.Check.Remote.Configuration = target
	oldTag := imageupdates.RetentionRepository + ":" + project
	if err := provider.RetainImage(ctx, plan.Members[0].Image, oldTag); err != nil {
		t.Fatal(err)
	}
	defer provider.ReleaseImage(ctx, oldTag)
	verify := func(id digest.Digest) {
		t.Helper()
		members, err := backend.UpdateMembers(ctx, plan)
		if err != nil || len(members) != 2 {
			t.Fatal("Compose replica count changed")
		}
		for i, member := range members {
			if member.ImageID != id.String() || !member.IsRunning() || len(member.Mounts) != 1 || member.Mounts[0].Name != plan.Members[i].Mounts[0].Name {
				t.Fatalf("replica %d has unexpected image, state or volume", i)
			}
		}
		actual, err := backend.UpdateMembers(ctx, imageupdates.Plan{Project: project, Service: "unrelated"})
		if err != nil || len(actual) != 1 || actual[0].ID != neighbors[0].ID {
			t.Fatal("unrelated service was recreated")
		}
	}
	change, err := backend.ApplyUpdate(ctx, plan, target.String(), target, project)
	if err != nil {
		if change.Undo != nil {
			_ = change.Undo(ctx)
		}
		t.Fatal(err)
	}
	verify(target)
	rollback, err := backend.ApplyUpdate(ctx, plan, oldTag, plan.Members[0].Image, fmt.Sprintf("%s-rollback", project))
	if err != nil {
		if rollback.Undo != nil {
			_ = rollback.Undo(ctx)
		}
		t.Fatal(err)
	}
	verify(plan.Members[0].Image)
}
