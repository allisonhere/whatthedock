package imageupdates

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/registry"
	"github.com/opencontainers/go-digest"
	oci "github.com/opencontainers/image-spec/specs-go/v1"
)

type deploymentBackend struct {
	current                                    domain.Container
	manifest                                   registry.Manifest
	downloaded                                 bool
	pulled, applied, undid                     int
	badPull, badHealth, wrongContent, starting bool
	retained                                   map[string]digest.Digest
	containerd                                 bool // image IDs are manifest digests
	undoFails                                  bool
	applying                                   func(operation string)
	pull                                       func(context.Context) error
	replacing                                  func()
}

func (b *deploymentBackend) UpdateInventory(context.Context, domain.ResourceID) (Inventory, error) {
	return Inventory{}, nil
}
func (b *deploymentBackend) UpdateSystemIdentity(context.Context) (string, error) {
	return "test-daemon", nil
}
func (b *deploymentBackend) ResolveUpdate(_ context.Context, ref registry.Reference, _ oci.Platform) (registry.Manifest, error) {
	if ref.Digest != b.manifest.PlatformManifest {
		return registry.Manifest{}, errors.New("must resolve immutable manifest")
	}
	if b.wrongContent {
		return registry.Manifest{PlatformManifest: ref.Digest, Configuration: digest.FromString("different build")}, nil
	}
	return b.manifest, nil
}
func (b *deploymentBackend) PrepareUpdate(_ context.Context, plan Plan) (Plan, error) {
	return plan, nil
}
func (b *deploymentBackend) PullUpdate(ctx context.Context, _ Plan, _ func(app.PullProgress)) error {
	b.pulled++
	if b.pull != nil {
		return b.pull(ctx)
	}
	if b.badPull {
		return errors.New("registry denied access to secret-token")
	}
	b.downloaded = true
	return nil
}
func (b *deploymentBackend) EnsureImage(_ context.Context, ref string, id digest.Digest) error {
	target := b.manifest.Configuration
	if b.containerd {
		target = b.manifest.PlatformManifest
	}
	if b.retained[ref] == id || b.downloaded && target == id {
		return nil
	}
	return errors.New("image unavailable")
}
func (b *deploymentBackend) RetainImage(_ context.Context, id digest.Digest, ref string) error {
	b.retained[ref] = id
	return nil
}
func (b *deploymentBackend) ReleaseImage(_ context.Context, ref string) error {
	delete(b.retained, ref)
	return nil
}
func (b *deploymentBackend) ApplyUpdate(ctx context.Context, _ Plan, _ string, id digest.Digest, operation string) (Change, error) {
	b.applied++
	if b.applying != nil {
		b.applying(operation)
	}
	if b.replacing != nil {
		b.replacing()
	}
	if err := ctx.Err(); err != nil {
		return Change{}, err
	}
	old := b.current
	b.current.ImageID = id.String()
	b.current.Labels = map[string]string{OperationLabel: operation}
	if b.badHealth {
		b.current.Health = domain.HealthUnhealthy
	}
	if b.starting {
		b.current.Health = domain.HealthStarting
	}
	return Change{Undo: func(context.Context) error {
		if b.undoFails {
			return errors.New("undo failed")
		}
		b.current = old
		b.undid++
		return nil
	}}, nil
}
func (b *deploymentBackend) UpdateMembers(context.Context, Plan) ([]domain.Container, error) {
	return []domain.Container{b.current}, nil
}

func deploymentFixture(t *testing.T, running bool) (*deploymentBackend, Engine, Plan) {
	t.Helper()
	ref, _ := registry.ParseReference("example.com/app:stable")
	old, target := digest.FromString("previous"), digest.FromString("approved")
	id := domain.ResourceID{Host: "test", ID: "container"}
	mounts := []domain.Mount{{Type: "volume", Name: "immutable-volume-name", Destination: "/data", ReadWrite: true}}
	previous := domain.Container{ID: id, Name: "app", ImageID: old.String(), State: domain.StateStopped, Mounts: mounts, HealthCheck: &domain.HealthCheck{Test: []string{"CMD", "true"}}}
	if running {
		previous.State, previous.Health = domain.StateRunning, domain.HealthHealthy
	}
	manifest := registry.Manifest{Root: digest.FromString("index"), PlatformManifest: digest.FromString("manifest"), Configuration: target}
	backend := &deploymentBackend{current: previous, manifest: manifest, retained: map[string]digest.Digest{}}
	plan := Plan{System: "host", Daemon: "test-daemon", Name: previous.Name, Check: Result{Reference: ref, Remote: manifest, State: Available},
		Members: []Member{{ID: id, Name: previous.Name, Image: old, Running: running, Mounts: mounts}}, Data: []byte(`{"configuration":"private configuration"}`)}
	engine := Engine{Backend: backend, Store: Store{Directory: t.TempDir()}, Options: DeploymentOptions{HealthTimeout: 20 * time.Millisecond, AutoRollback: true}}
	return backend, engine, plan
}

func TestDeployChecksReviewedDigestAndSafePullFailure(t *testing.T) {
	for _, tc := range []struct {
		name  string
		set   func(*deploymentBackend)
		pulls int
	}{
		{"pull error", func(b *deploymentBackend) { b.badPull = true }, 1},
		{"wrong immutable digest", func(b *deploymentBackend) { b.wrongContent = true }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, engine, plan := deploymentFixture(t, true)
			tc.set(b)
			initial := b.current.ImageID
			outcomes := engine.Batch(t.Context(), []Plan{plan, plan})
			if outcomes[0].Result != Failed || outcomes[1].Result != Unattempted || b.pulled != tc.pulls ||
				b.applied != 0 || len(b.retained) != 0 || b.current.ImageID != initial || strings.Contains(outcomes[0].Failure, "secret-token") {
				t.Fatalf("results=%+v pull=%d apply=%d", outcomes, b.pulled, b.applied)
			}
			saved, err := engine.Store.Load(outcomes[0].ID)
			if err != nil || len(saved.Plan.Data) > 0 {
				t.Fatalf("unexpected sensitive data in failed pre-mutation record: %v", err)
			}
		})
	}
}

func TestDeployAndRollbackPreserveOriginalStateAndVolume(t *testing.T) {
	for _, running := range []bool{true, false} {
		backend, engine, plan := deploymentFixture(t, running)
		result := engine.Batch(t.Context(), []Plan{plan})[0]
		if result.Result != Succeeded || !result.CanRollback(time.Now()) || backend.current.ImageID != result.Target.String() || result.Plan.Data != nil {
			t.Fatalf("deploy: %+v", result)
		}
		path := filepath.Join(engine.Store.Directory, result.ID+".json")
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("history permissions: %v, %v", info, err)
		}
		saved, err := engine.Store.Load(result.ID)
		if err != nil || !strings.Contains(string(saved.Plan.Data), "private configuration") || backend.retained[saved.Retained] != plan.Members[0].Image {
			t.Fatalf("rollback was not saved: %v", err)
		}
		restored := engine.Rollback(t.Context(), saved)
		if restored.Result != Succeeded || backend.current.ImageID != plan.Members[0].Image.String() || backend.current.IsRunning() != running ||
			backend.current.Mounts[0].Name != "immutable-volume-name" {
			t.Fatalf("rollback: %+v", restored)
		}
		saved, err = engine.Store.Load(result.ID)
		if err != nil || saved.CanRollback(time.Now()) || len(saved.Plan.Data) != 0 {
			t.Fatalf("stale rollback eligibility: %v", err)
		}
	}
}

func TestFailedHealthAndTimeoutRecover(t *testing.T) {
	for _, starting := range []bool{true, false} {
		b, engine, plan := deploymentFixture(t, true)
		b.starting, b.badHealth = starting, !starting
		result := engine.Batch(t.Context(), []Plan{plan})[0]
		if result.Result != Recovered || b.undid != 1 || b.current.ImageID != plan.Members[0].Image.String() ||
			starting && !strings.Contains(result.Failure, "timed out") {
			t.Fatalf("health failure: %+v", result)
		}
	}
}

func TestCancellationBoundary(t *testing.T) {
	t.Run("download", func(t *testing.T) {
		b, engine, plan := deploymentFixture(t, true)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		b.pull = func(ctx context.Context) error { cancel(); return ctx.Err() }
		results := engine.Batch(ctx, []Plan{plan, plan})
		if results[0].Result != Skipped || results[1].Result != Unattempted || b.applied != 0 || len(b.retained) != 0 {
			t.Fatalf("cancellation: %+v", results)
		}
	})
	t.Run("replacement", func(t *testing.T) {
		b, engine, plan := deploymentFixture(t, true)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		b.replacing = cancel
		results := engine.Batch(ctx, []Plan{plan, plan})
		if results[0].Result != Succeeded || results[1].Result != Unattempted || b.applied != 1 {
			t.Fatalf("cancellation: %+v", results)
		}
	})
}

func TestConcurrentUpdateStoreLock(t *testing.T) {
	store := Store{Directory: t.TempDir()}
	unlock, err := store.Lock("daemon")
	if err != nil {
		t.Fatal(err)
	}
	if second, err := store.Lock("daemon"); err == nil {
		second()
		t.Fatal("overlapping lock acquired")
	}
	unlock()
	third, err := store.Lock("daemon")
	if err != nil {
		t.Fatal(err)
	}
	third()
}

func TestDeployAndRollbackWithContainerdImageIDs(t *testing.T) {
	b, engine, plan := deploymentFixture(t, true)
	b.containerd = true
	result := engine.Batch(t.Context(), []Plan{plan})[0]
	if result.Result != Succeeded || result.Target != b.manifest.PlatformManifest {
		t.Fatalf("deploy: %+v", result)
	}
	saved, err := engine.Store.Load(result.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restored := engine.Rollback(t.Context(), saved); restored.Result != Succeeded || b.current.ImageID != plan.Members[0].Image.String() {
		t.Fatalf("rollback: %+v", restored)
	}
}

// Records written before Target followed the daemon's image ID hold the
// configuration digest there, whatever the container reports.
func TestRecordsWithConfigurationTargetStillMatch(t *testing.T) {
	remote := registry.Manifest{Root: digest.FromString("index"), PlatformManifest: digest.FromString("manifest"), Configuration: digest.FromString("configuration")}
	old := Record{Target: remote.Configuration, Plan: Plan{Check: Result{Remote: remote}}}
	current := old
	current.Target = remote.PlatformManifest
	for name, record := range map[string]Record{"old": old, "current": current} {
		if !record.Deployed(remote.Configuration.String()) || !record.Deployed(remote.PlatformManifest.String()) || record.Deployed("") || record.Deployed(digest.FromString("other").String()) {
			t.Errorf("%s record: wrong image match", name)
		}
		if !record.ForCandidate(remote.Configuration) || record.ForCandidate("") {
			t.Errorf("%s record: wrong candidate match", name)
		}
	}
	rollback := Record{Target: digest.FromString("previous"), Plan: old.Plan}
	if rollback.ForCandidate(remote.Configuration) {
		t.Error("a rollback away from the candidate counts as deploying it")
	}
}

func TestRollbackJournalsBeforeReplacingAndDropsConfiguration(t *testing.T) {
	b, engine, plan := deploymentFixture(t, true)
	deployed, err := engine.Store.Load(engine.Batch(t.Context(), []Plan{plan})[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	b.current.ID.ID = "updated container"
	updated := b.current
	var journal Record
	b.applying = func(operation string) {
		if journal, err = engine.Store.Load(operation); err != nil {
			t.Fatalf("no journal before the workload is replaced: %v", err)
		}
	}
	result := engine.Rollback(t.Context(), deployed)
	if result.Result != Succeeded {
		t.Fatalf("rollback: %+v", result)
	}
	member := journal.Plan.Members[0]
	if journal.Result != Pending || !journal.CanRollback(time.Now()) || len(journal.Plan.Data) == 0 || journal.Target != plan.Members[0].Image ||
		member.ID != updated.ID || member.Image.String() != updated.ImageID || !member.Running {
		t.Fatalf("journal can't restore the updated container: %+v", journal)
	}
	saved, err := engine.Store.Load(result.ID)
	if err != nil || len(saved.Plan.Data) != 0 || saved.CanRollback(time.Now()) || b.retained[RetentionRepository+":"+result.ID] != "" {
		t.Fatalf("completed rollback kept its journal: %+v, %v", saved, err)
	}

	// The same journal, had the app died there, undoes the rollback.
	if err := engine.Store.Save(journal); err != nil {
		t.Fatal(err)
	}
	b.retained[journal.Retained] = member.Image
	b.applying = nil
	if undone := engine.Rollback(t.Context(), journal); undone.Result != Succeeded || b.current.ImageID != updated.ImageID {
		t.Fatalf("undoing the interrupted rollback: %+v", undone)
	}
}

func TestRollbackKeepsJournalOnlyWhileRecoveryIsNeeded(t *testing.T) {
	for _, undoFails := range []bool{true, false} {
		b, engine, plan := deploymentFixture(t, true)
		deployed, _ := engine.Store.Load(engine.Batch(t.Context(), []Plan{plan})[0].ID)
		b.badHealth, b.undoFails = true, undoFails
		result := engine.Rollback(t.Context(), deployed)
		saved, err := engine.Store.Load(result.ID)
		if err != nil || result.Plan.Data != nil {
			t.Fatalf("result=%+v err=%v", result, err)
		}
		if kept := len(saved.Plan.Data) > 0; kept != undoFails || saved.CanRollback(time.Now()) != undoFails {
			t.Fatalf("undo fails=%v: journal kept=%v, record %+v", undoFails, kept, saved)
		}
	}
}
