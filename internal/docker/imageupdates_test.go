package docker

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/allisonhere/whatthedock/internal/imageupdates"
	containertypes "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/go-connections/nat"
	"github.com/opencontainers/go-digest"
)

func TestPreserveAnonymousVolumeIdentity(t *testing.T) {
	host := containertypes.HostConfig{
		Binds:  []string{"/anonymous:ro", "named:/named:ro"},
		Mounts: []mount.Mount{{Type: mount.TypeVolume, Target: "/explicit", VolumeOptions: &mount.VolumeOptions{NoCopy: true}}},
	}
	actual := []containertypes.MountPoint{
		{Type: mount.TypeVolume, Name: "anon-1", Destination: "/anonymous"},
		{Type: mount.TypeVolume, Name: "named", Destination: "/named"},
		{Type: mount.TypeVolume, Name: "anon-2", Destination: "/explicit", RW: true},
		{Type: mount.TypeVolume, Name: "image-defined", Destination: "/image", RW: true},
	}
	if err := preserveVolumeMounts(&host, actual); err != nil {
		t.Fatal(err)
	}
	if host.Binds[0] != "anon-1:/anonymous:ro,nocopy" || host.Binds[1] != "named:/named:ro,nocopy" ||
		host.Mounts[0].Source != "anon-2" || !host.Mounts[0].VolumeOptions.NoCopy || host.Mounts[1].Source != "image-defined" {
		t.Fatalf("incorrect mount mapping: %+v", host)
	}
}

func TestStandaloneDockerImageReplacementIntegration(t *testing.T) {
	if os.Getenv("WTD_IMAGEUPDATE_INTEGRATION") != "1" {
		t.Skip("set WTD_IMAGEUPDATE_INTEGRATION=1 and configure a disposable Docker daemon")
	}
	socket := os.Getenv("WTD_TEST_DOCKER_HOST")
	from, to := os.Getenv("WTD_TEST_OLD_IMAGE"), os.Getenv("WTD_TEST_NEW_IMAGE")
	if socket == "" || from == "" || to == "" || socket == "unix:///var/run/docker.sock" || socket == "npipe:////./pipe/docker_engine" {
		t.Fatal("supply a non-default disposable daemon and two preloaded image references")
	}
	provider, err := NewProvider("integration", "disposable Docker", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = provider.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	old, err := provider.cli.ImageInspect(ctx, from)
	if err != nil {
		t.Fatal(err)
	}
	target, err := provider.cli.ImageInspect(ctx, to)
	if err != nil || target.ID == old.ID {
		t.Fatal("second preloaded image must exist and differ from the first")
	}
	for _, running := range []bool{false, true} {
		name := strings.ReplaceAll(t.Name(), "/", "-") + strconv.FormatInt(time.Now().UnixNano(), 10)
		response, err := provider.cli.ContainerCreate(ctx, &containertypes.Config{Image: from, Cmd: []string{"sh", "-c", "sleep 60"}, Env: []string{"WTD_TEST_VALUE=preserved"}}, &containertypes.HostConfig{Binds: []string{"/test"}}, nil, nil, name)
		if err != nil {
			t.Fatal(err)
		}
		initial, err := provider.cli.ContainerInspect(ctx, response.ID)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			// Cleanup only the names and anonymous volume created by this test.
			recovery, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			for _, container := range []string{name, response.ID, "whatthedock-original-" + name, "whatthedock-replacement-" + name, "whatthedock-original-" + name + "-rollback", "whatthedock-replacement-" + name + "-rollback"} {
				_ = provider.cli.ContainerRemove(recovery, container, containertypes.RemoveOptions{Force: true})
			}
			if len(initial.Mounts) > 0 {
				_ = provider.cli.VolumeRemove(recovery, initial.Mounts[0].Name, false)
			}
		})
		if running {
			if err := provider.StartContainer(ctx, FromInspect(provider.host.ID, initial).ID); err != nil {
				t.Fatal(err)
			}
		}
		plan, err := provider.PrepareUpdate(ctx, imageupdates.Plan{Members: []imageupdates.Member{{ID: FromInspect(provider.host.ID, initial).ID}}})
		if err != nil || plan.Block != "" {
			t.Fatalf("prepare: %s %v", plan.Block, err)
		}
		plan.Check.Remote.Configuration = digest.Digest(target.ID)
		if !json.Valid(plan.Data) {
			t.Fatal("invalid captured Docker configuration")
		}
		change, err := provider.ApplyUpdate(ctx, plan, target.ID, digest.Digest(target.ID), name)
		if err != nil {
			if change.Undo != nil {
				_ = change.Undo(ctx)
			}
			t.Fatal(err)
		}
		verify := func(expected string) {
			ctr, err := provider.cli.ContainerInspect(ctx, name)
			if err != nil {
				t.Fatal(err)
			}
			if ctr.Image != expected || ctr.State.Running != running || ctr.Mounts[0].Name != initial.Mounts[0].Name ||
				!strings.Contains(strings.Join(ctr.Config.Env, " "), "WTD_TEST_VALUE=preserved") {
				t.Fatal("image, state, mount or environment changed unexpectedly")
			}
		}
		verify(target.ID)
		if err := change.Finish(ctx); err != nil {
			t.Fatal(err)
		}
		rollback, err := provider.ApplyUpdate(ctx, plan, old.ID, digest.Digest(old.ID), name+"-rollback")
		if err != nil {
			if rollback.Undo != nil {
				_ = rollback.Undo(ctx)
			}
			t.Fatal(err)
		}
		verify(old.ID)
		if err := rollback.Finish(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPreserveAllocatedPorts(t *testing.T) {
	host := containertypes.HostConfig{PublishAllPorts: true, PortBindings: nat.PortMap{
		"80/tcp": {{HostIP: "127.0.0.1", HostPort: "0"}},
		"90/tcp": {{HostPort: "4090"}},
	}}
	preservePublishedPorts(&host, nat.PortMap{
		"80/tcp": {{HostIP: "127.0.0.1", HostPort: "4080"}},
		"90/tcp": {{HostIP: "0.0.0.0", HostPort: "4090"}},
		"91/udp": {{HostIP: "::", HostPort: "4091"}},
	})
	for port, expected := range map[nat.Port]string{"80/tcp": "4080", "90/tcp": "4090", "91/udp": "4091"} {
		if got := host.PortBindings[port]; len(got) != 1 || got[0].HostPort != expected {
			t.Errorf("%s: %v", port, got)
		}
	}
}
