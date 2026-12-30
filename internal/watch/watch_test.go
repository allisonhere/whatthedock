package watch

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/opencontainers/go-digest"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	"github.com/allisonhere/whatthedock/internal/notify"
	"github.com/allisonhere/whatthedock/internal/registry"
)

// fakeProvider implements only what the watcher calls; the embedded nil
// interface panics if anything else is used.
type fakeProvider struct {
	app.Provider
	events     chan domain.ContainerEvent
	containers []domain.Container
	inspect    domain.Container
	pingErr    error
	closed     func()
}

func (f *fakeProvider) Ping(context.Context) error { return f.pingErr }
func (f *fakeProvider) Host() domain.Host          { return domain.Host{ID: "local", Name: "local"} }
func (f *fakeProvider) Events(context.Context) (<-chan domain.ContainerEvent, error) {
	return f.events, nil
}
func (f *fakeProvider) Snapshot(context.Context) (domain.Snapshot, error) {
	return domain.BuildSnapshot(f.Host(), f.containers, time.Now()), nil
}
func (f *fakeProvider) Container(context.Context, domain.ResourceID) (domain.Container, error) {
	return f.inspect, nil
}
func (f *fakeProvider) Close() error {
	if f.closed != nil {
		f.closed()
	}
	return nil
}

type sink struct {
	mu   sync.Mutex
	msgs []notify.Message
}

func (s *sink) send(_ context.Context, _ config.NotificationSettings, msg notify.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgs = append(s.msgs, msg)
	return nil
}

func (s *sink) kinds() map[string][]notify.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string][]notify.Message{}
	for _, m := range s.msgs {
		out[m.Kind] = append(out[m.Kind], m)
	}
	return out
}

func testWatcher(t *testing.T, settings config.Settings, out *sink) *systemWatcher {
	t.Helper()
	settings.Notifications.WebhookURL = "https://example.invalid/hook"
	deps := Deps{
		SettingsPath: t.TempDir() + "/settings.json",
		LoadSettings: func(string) (config.Settings, error) { return settings, nil },
		Notify:       out.send,
	}
	deps.defaults()
	st, _ := loadState("")
	return &systemWatcher{deps: deps, system: config.System{ID: "local", Name: "local", Kind: "local"}, state: st}
}

func available(id domain.ResourceID, manifest string) imageupdates.Result {
	return imageupdates.Result{Container: id, State: imageupdates.Available, Remote: registry.Manifest{PlatformManifest: digest.Digest(manifest)}}
}

func TestCheckImagesNotifiesNewVersionsOnceAndDeploysAutoContainers(t *testing.T) {
	web := domain.Container{ID: domain.ResourceID{Host: "local", ID: "w"}, Name: "web", State: domain.StateRunning}
	db := domain.Container{ID: domain.ResourceID{Host: "local", ID: "d"}, Name: "db", State: domain.StateRunning}
	provider := &fakeProvider{containers: []domain.Container{web, db}}
	var settings config.Settings
	settings.ImageUpdates.AutoUpdateContainers = "local/web"
	out := &sink{}
	w := testWatcher(t, settings, out)
	var deployed [][]string
	w.deps.Deploy = func(_ context.Context, _ app.Provider, _ config.System, _ config.Settings, plans []imageupdates.Plan) []imageupdates.Record {
		var names []string
		var records []imageupdates.Record
		for _, p := range plans {
			names = append(names, p.Name)
			records = append(records, imageupdates.Record{Plan: p, Result: imageupdates.Succeeded})
		}
		deployed = append(deployed, names)
		return records
	}
	manifest := "sha256:" + strings.Repeat("a", 64)
	check := func(context.Context, app.Provider, []domain.Container, imageupdates.Options) map[domain.ResourceID]imageupdates.Result {
		return map[domain.ResourceID]imageupdates.Result{web.ID: available(web.ID, manifest), db.ID: available(db.ID, manifest)}
	}

	w.checkImages(context.Background(), provider, check)
	w.checkImages(context.Background(), provider, check)

	got := out.kinds()
	if len(got["update"]) != 1 || got["update"][0].Body != "db" {
		t.Fatalf("update notifications = %+v, want one listing only db (web is auto-updated)", got["update"])
	}
	if len(deployed) != 2 || len(deployed[0]) != 1 || deployed[0][0] != "web" {
		t.Fatalf("deployed = %v, want only web each check", deployed)
	}
	if len(got["autoupdate"]) != 2 || !strings.Contains(got["autoupdate"][0].Title, "successful: web") {
		t.Fatalf("autoupdate notifications = %+v", got["autoupdate"])
	}

	newer := "sha256:" + strings.Repeat("b", 64)
	w.checkImages(context.Background(), provider, func(context.Context, app.Provider, []domain.Container, imageupdates.Options) map[domain.ResourceID]imageupdates.Result {
		return map[domain.ResourceID]imageupdates.Result{db.ID: available(db.ID, newer)}
	})
	if got := out.kinds()["update"]; len(got) != 2 {
		t.Fatalf("a newer version should notify again: %+v", got)
	}
}

func TestStatePersistsAcrossRestarts(t *testing.T) {
	path := t.TempDir() + "/watch-state.json"
	s, _ := loadState(path)
	if !s.markNotified("local/db", "v1") {
		t.Fatal("first mark should be new")
	}
	if err := s.save(path); err != nil {
		t.Fatal(err)
	}
	reloaded, err := loadState(path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.markNotified("local/db", "v1") {
		t.Fatal("reloaded state forgot the notified version")
	}
}

func TestSessionAlertsUnexpectedDieAndRespectsMute(t *testing.T) {
	old := dieVerifyDelay
	dieVerifyDelay = 10 * time.Millisecond
	t.Cleanup(func() { dieVerifyDelay = old })

	for _, muted := range []bool{false, true} {
		var settings config.Settings
		settings.Notifications.MuteProblems = muted
		out := &sink{}
		w := testWatcher(t, settings, out)
		provider := &fakeProvider{events: make(chan domain.ContainerEvent), inspect: domain.Container{State: domain.StateExited, Status: "Exited (2)"}}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { w.session(ctx, provider); close(done) }()
		provider.events <- domain.ContainerEvent{ID: domain.ResourceID{Host: "local", ID: "c1"}, Action: "die", Name: "radarr"}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && len(out.kinds()["problem"]) == 0 && !muted {
			time.Sleep(5 * time.Millisecond)
		}
		if muted {
			time.Sleep(100 * time.Millisecond)
		}
		close(provider.events)
		<-done
		cancel()
		problems := out.kinds()["problem"]
		if muted && len(problems) != 0 {
			t.Fatalf("muted problems still notified: %+v", problems)
		}
		if !muted && (len(problems) != 1 || !strings.Contains(problems[0].Title, "radarr stopped unexpectedly")) {
			t.Fatalf("problems = %+v", problems)
		}
	}
}

func TestHeadlessSkipsPasswordPromptSystems(t *testing.T) {
	if Headless(config.System{Kind: "ssh", SSHAuth: "password"}) || !Headless(config.System{Kind: "ssh", SSHAuth: "keychain"}) || !Headless(config.System{Kind: "local"}) {
		t.Fatal("Headless classification wrong")
	}
}

func TestStateSaveConcurrentWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watch-state.json")
	s, _ := loadState(path)
	for i := 0; i < 64; i++ {
		s.markNotified(fmt.Sprintf("key-%d", i), "v")
	}
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				if err := s.save(path); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent save: %v", err)
	}
	if _, err := loadState(path); err != nil {
		t.Fatalf("state file unreadable after concurrent saves: %v", err)
	}
}

func TestSessionWaitsForDeploymentBeforeReturning(t *testing.T) {
	for _, how := range []string{"service stopped", "event stream ended"} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				web := domain.Container{ID: domain.ResourceID{Host: "local", ID: "w"}, Name: "web", State: domain.StateRunning}
				provider := &fakeProvider{containers: []domain.Container{web}, events: make(chan domain.ContainerEvent)}
				var settings config.Settings
				settings.ImageUpdates.AutoUpdateContainers = "local/web"
				out := &sink{}
				w := testWatcher(t, settings, out)
				w.deps.CheckImages = func(context.Context, app.Provider, []domain.Container, imageupdates.Options) map[domain.ResourceID]imageupdates.Result {
					return map[domain.ResourceID]imageupdates.Result{web.ID: available(web.ID, "sha256:"+strings.Repeat("a", 64))}
				}
				started, finished := make(chan struct{}), false
				w.deps.Deploy = func(ctx context.Context, _ app.Provider, _ config.System, _ config.Settings, plans []imageupdates.Plan) []imageupdates.Record {
					close(started)
					<-ctx.Done()
					time.Sleep(3 * time.Minute) // the replacement being completed
					finished = true
					return []imageupdates.Record{{Plan: plans[0], Result: imageupdates.Recovered}, {Plan: plans[0], Result: imageupdates.Unattempted}}
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan struct{})
				go func() { w.session(ctx, provider); close(done) }()
				<-started
				if how == "service stopped" {
					cancel()
				} else {
					close(provider.events)
				}
				<-done
				if !finished {
					t.Fatal("session returned in the middle of a deployment")
				}
				if got := out.kinds()["autoupdate"]; len(got) != 1 || !strings.Contains(got[0].Title, "rolled back") {
					t.Fatalf("notifications = %+v, want only the finished deployment", got)
				}
			})
		})
	}
}

// Connecting to a stopped local daemon succeeds; only a request shows it.
func TestRunTreatsUnansweredPingAsUnreachable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		out := &sink{}
		w := testWatcher(t, config.Settings{}, out)
		closed := 0
		provider := &fakeProvider{pingErr: errors.New("daemon isn't running"), closed: func() { closed++ }}
		connects := 0
		w.deps.Connect = func(context.Context, config.System) (app.Provider, error) { connects++; return provider, nil }
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		w.run(ctx)
		// Attempts at 0, 5, 15 and 35 seconds.
		if connects != 4 || closed != connects {
			t.Fatalf("connects=%d closed=%d, want 4 backed-off attempts, each closed", connects, closed)
		}
		if got := out.kinds()["problem"]; len(got) != 1 || !strings.Contains(got[0].Title, "Can't reach local") {
			t.Fatalf("problems = %+v, want one alert for the outage", got)
		}
	})
}

func TestRunKeepsBackingOffWhenSessionsEndAtOnce(t *testing.T) {
	for _, tc := range []struct {
		lasts time.Duration
		want  int
	}{
		{0, 4},                // at 0, 5, 15 and 35 seconds
		{2 * time.Minute, 10}, // every 2m5s: a real session resets the backoff
	} {
		synctest.Test(t, func(t *testing.T) {
			w := testWatcher(t, config.Settings{}, &sink{})
			w.deps.CheckImages = func(context.Context, app.Provider, []domain.Container, imageupdates.Options) map[domain.ResourceID]imageupdates.Result {
				return nil
			}
			connects := 0
			w.deps.Connect = func(context.Context, config.System) (app.Provider, error) {
				connects++
				events := make(chan domain.ContainerEvent)
				time.AfterFunc(tc.lasts, func() { close(events) })
				return &fakeProvider{events: events}, nil
			}
			limit := time.Minute
			if tc.lasts > 0 {
				limit = 20 * time.Minute
			}
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			w.run(ctx)
			if connects != tc.want {
				t.Fatalf("sessions of %s: %d connects in %s, want %d", tc.lasts, connects, limit, tc.want)
			}
		})
	}
}
