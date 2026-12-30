// Package watch is the headless `whatthedock watch` service: it follows
// every configured Docker system, notifies about container problems and new
// image updates, and deploys updates for containers opted into automatic
// updates through the same verified path the TUI uses.
package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	"github.com/allisonhere/whatthedock/internal/notify"
	"github.com/allisonhere/whatthedock/internal/registry"
	"github.com/allisonhere/whatthedock/internal/systems"
	"github.com/allisonhere/whatthedock/internal/ui"
	"github.com/allisonhere/whatthedock/internal/vulnscan"
)

// Deps are the watcher's connections to the outside world, replaceable in
// tests.
type Deps struct {
	SettingsPath string
	LoadSettings func(path string) (config.Settings, error)
	Connect      func(context.Context, config.System) (app.Provider, error)
	// CheckImages runs a read-only registry check. Defaults to a per-session
	// imageupdates.Checker.
	CheckImages func(context.Context, app.Provider, []domain.Container, imageupdates.Options) map[domain.ResourceID]imageupdates.Result
	// Deploy prepares and runs plans through the verified engine.
	Deploy func(context.Context, app.Provider, config.System, config.Settings, []imageupdates.Plan) []imageupdates.Record
	// Notify sends one message using the current settings.
	Notify func(context.Context, config.NotificationSettings, notify.Message) error
	Log    func(format string, args ...any)
	Now    func() time.Time
	// Scanner finds the vulnerability scanner for a security round;
	// VulnCache keeps reports (shared with the TUI by default).
	Scanner   func() (vulnscan.Scanner, error)
	VulnCache *vulnscan.Cache
	// History is the deployment history held updates are recorded in, for
	// Image Updates to show. RegistryLogin supplies saved registry logins
	// for scanning update candidates.
	History       imageupdates.Store
	RegistryLogin registry.Login
}

func (d *Deps) defaults() {
	if d.LoadSettings == nil {
		d.LoadSettings = config.LoadSettings
	}
	if d.Notify == nil {
		d.Notify = sendNotification
	}
	if d.Deploy == nil {
		d.Deploy = deployPlans(ui.ImageUpdateStore(d.SettingsPath))
	}
	if d.Log == nil {
		d.Log = func(string, ...any) {}
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Scanner == nil {
		d.Scanner = defaultScanner
	}
	if d.VulnCache == nil {
		d.VulnCache = defaultVulnCache(d.SettingsPath)
	}
	if d.History == (imageupdates.Store{}) {
		d.History = ui.ImageUpdateStore(d.SettingsPath)
	}
	if d.RegistryLogin == nil {
		d.RegistryLogin = systems.RegistryLoginFor
	}
}

// Headless reports whether a system can be watched without a person
// present: password-prompt SSH systems can't authenticate unattended.
func Headless(system config.System) bool {
	return !(system.Kind == "ssh" && system.SSHAuth == "password")
}

// Run watches systems until ctx ends. Each system has its own reconnect
// loop, so one unreachable host doesn't affect the others.
func Run(ctx context.Context, deps Deps, systems []config.System) error {
	deps.defaults()
	if len(systems) == 0 {
		return errors.New("no systems to watch")
	}
	state, err := loadState(statePath(deps.SettingsPath))
	if err != nil {
		deps.Log("watch: %v (starting with empty state)", err)
	}
	var wg sync.WaitGroup
	for _, system := range systems {
		wg.Add(1)
		go func(system config.System) {
			defer wg.Done()
			(&systemWatcher{deps: deps, system: system, state: state}).run(ctx)
		}(system)
	}
	wg.Wait()
	return nil
}

type systemWatcher struct {
	deps   Deps
	system config.System
	state  *state
	// unreachable marks an outage already notified, so a host that stays
	// down produces one alert, not one per retry.
	unreachable bool
	// scannerMissingLogged stops a missing Trivy being logged every round.
	scannerMissingLogged bool
}

func (w *systemWatcher) settings() config.Settings {
	settings, err := w.deps.LoadSettings(w.deps.SettingsPath)
	if err != nil {
		w.deps.Log("watch: reading settings: %v", err)
	}
	return settings
}

func (w *systemWatcher) notify(ctx context.Context, kind string, msg notify.Message) {
	settings := w.settings().Notifications
	switch kind {
	case "problem":
		if settings.MuteProblems {
			return
		}
	case "update":
		if settings.MuteUpdates {
			return
		}
	case "autoupdate":
		if settings.MuteAutoUpdates {
			return
		}
	}
	msg.Kind = kind
	w.deps.Log("notify [%s] %s: %s", kind, msg.Title, msg.Body)
	if !settings.Configured() {
		return
	}
	sendCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := w.deps.Notify(sendCtx, settings, msg); err != nil {
		w.deps.Log("watch: notification failed: %v", err)
	}
}

const (
	firstBackoff = 5 * time.Second
	pingTimeout  = 15 * time.Second
	// steadySession is how long a session must last to count as a recovered
	// connection. One that ends sooner keeps the backoff growing.
	steadySession = time.Minute
)

// connect opens the system and checks that its daemon answers: a client for a
// stopped daemon, or a tunnel to one, opens without an error.
func (w *systemWatcher) connect(ctx context.Context) (app.Provider, error) {
	provider, err := w.deps.Connect(ctx, w.system)
	if err != nil {
		return nil, err
	}
	pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	if err := provider.Ping(pingCtx); err != nil {
		_ = provider.Close()
		return nil, err
	}
	return provider, nil
}

func (w *systemWatcher) run(ctx context.Context) {
	backoff := firstBackoff
	for ctx.Err() == nil {
		provider, err := w.connect(ctx)
		if ctx.Err() != nil {
			if err == nil {
				_ = provider.Close()
			}
			return
		}
		if err != nil {
			w.deps.Log("watch %s: connect: %v", w.system.Name, err)
			if !w.unreachable {
				w.unreachable = true
				w.notify(ctx, "problem", notify.Message{Title: "Can't reach " + w.system.Name, Body: err.Error(), Priority: notify.High})
			}
		} else {
			if w.unreachable {
				w.unreachable = false
				w.notify(ctx, "problem", notify.Message{Title: w.system.Name + " is reachable again"})
			}
			w.deps.Log("watch %s: connected", w.system.Name)
			started := time.Now()
			w.session(ctx, provider)
			_ = provider.Close()
			if time.Since(started) >= steadySession {
				backoff = firstBackoff
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 5*time.Minute)
	}
}

// session follows one connection until its event stream ends. It returns only
// when its workers have: the caller closes the provider and may exit, which
// must not happen in the middle of a deployment. Cancelling stops them except
// for a replacement in progress, which the engine finishes or recovers.
func (w *systemWatcher) session(ctx context.Context, provider app.Provider) {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	events, err := provider.Events(ctx)
	if err != nil {
		w.deps.Log("watch %s: events: %v", w.system.Name, err)
		return
	}
	check := w.deps.CheckImages
	if check == nil {
		check = newRegistryCheck()
	}
	det := newDetector(w.system.Name, w.deps.Now)
	verified := make(chan dieResult, 16)
	var checking sync.Mutex
	runCheck := func() {
		if !checking.TryLock() {
			return
		}
		workers.Go(func() {
			defer checking.Unlock()
			w.checkImages(ctx, provider, check)
		})
	}
	// First check shortly after connecting, then on the configured interval
	// (re-read each time, so Settings changes apply without a restart).
	nextCheck := time.NewTimer(time.Minute)
	defer nextCheck.Stop()
	// Security rounds: a few minutes in, then hourly; each round only
	// rescans images whose report is a day old or predates the database.
	var scanning sync.Mutex
	nextScan := time.NewTimer(3 * time.Minute)
	defer nextScan.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-events:
			if !ok {
				w.deps.Log("watch %s: event stream ended", w.system.Name)
				return
			}
			alerts, verify := det.Observe(e)
			w.sendAlerts(ctx, alerts)
			if verify {
				workers.Go(func() {
					select {
					case <-ctx.Done():
						return
					case <-time.After(dieVerifyDelay):
					}
					inspectCtx, stop := context.WithTimeout(ctx, 10*time.Second)
					ctr, err := provider.Container(inspectCtx, e.ID)
					stop()
					select {
					case verified <- dieResult{e, ctr, err}:
					case <-ctx.Done():
					}
				})
			}
		case result := <-verified:
			// DieVerified runs here, on the session goroutine, because the
			// detector's maps aren't safe for concurrent use.
			w.sendAlerts(ctx, det.DieVerified(result.event, result.container, result.err))
		case <-nextCheck.C:
			runCheck()
			nextCheck.Reset(w.settings().ImageUpdates.CheckInterval())
		case <-nextScan.C:
			if scanning.TryLock() {
				workers.Go(func() {
					defer scanning.Unlock()
					w.scanRunning(ctx, provider)
				})
			}
			nextScan.Reset(time.Hour)
		}
	}
}

type dieResult struct {
	event     domain.ContainerEvent
	container domain.Container
	err       error
}

func (w *systemWatcher) sendAlerts(ctx context.Context, alerts []Alert) {
	for _, a := range alerts {
		w.notify(ctx, "problem", notify.Message{Title: a.Title, Body: a.Body, Priority: a.Priority, Tags: []string{"warning"}})
	}
}

// checkImages runs one registry check, notifies about updates not seen
// before, and deploys the ones opted into automatic updates.
func (w *systemWatcher) checkImages(ctx context.Context, provider app.Provider, check func(context.Context, app.Provider, []domain.Container, imageupdates.Options) map[domain.ResourceID]imageupdates.Result) {
	snapshot, err := provider.Snapshot(ctx)
	if err != nil {
		w.deps.Log("watch %s: snapshot: %v", w.system.Name, err)
		return
	}
	containers := Containers(snapshot)
	settings := w.settings()
	results := check(ctx, provider, containers, settings.ImageUpdates.Options())
	auto := map[string]bool{}
	for _, key := range strings.Fields(settings.ImageUpdates.AutoUpdateContainers) {
		auto[key] = true
	}
	isAuto := func(ctr domain.Container) bool { return auto[imageupdates.ContainerPolicyKey(ctr)] }

	var fresh []string
	seen := map[string]bool{}
	for _, ctr := range containers {
		result := results[ctr.ID]
		if !result.Eligible() || isAuto(ctr) {
			continue
		}
		label := ctr.DisplayName()
		if ctr.Compose.Project != "" {
			label = ctr.Compose.Project + "/" + ctr.Compose.Service
		}
		if seen[label] {
			continue
		}
		seen[label] = true
		if w.state.markNotified(w.system.ID+"/"+label, result.Remote.PlatformManifest.String()) {
			fresh = append(fresh, label)
		}
	}
	if len(fresh) > 0 {
		sort.Strings(fresh)
		title := fmt.Sprintf("%d image update", len(fresh))
		if len(fresh) > 1 {
			title += "s"
		}
		w.notify(ctx, "update", notify.Message{Title: title + " on " + w.system.Name, Body: strings.Join(fresh, ", "), Tags: []string{"package"}})
		w.saveState()
	}

	result := func(ctr domain.Container) imageupdates.Result { return results[ctr.ID] }
	plans := ui.BuildImagePlans(ui.ImageSystemKey(provider, w.system), w.system.Name, containers, result, isAuto)
	// Held plans stop here: they never reach Deploy, so nothing is
	// pulled, stopped or recreated for them.
	plans = w.applyUpdatePolicy(ctx, provider, settings, plans)
	if len(plans) == 0 || ctx.Err() != nil {
		return
	}
	w.deps.Log("watch %s: auto-updating %d workload(s)", w.system.Name, len(plans))
	for _, record := range w.deps.Deploy(ctx, provider, w.system, settings, plans) {
		if ctx.Err() != nil && (record.Result == imageupdates.Skipped || record.Result == imageupdates.Unattempted) {
			continue // stopped before it began; the next check tries again
		}
		// A replacement finished while shutting down is still announced.
		w.notify(context.WithoutCancel(ctx), "autoupdate", autoUpdateMessage(w.system.Name, record))
	}
}

func autoUpdateMessage(system string, record imageupdates.Record) notify.Message {
	name := record.Plan.Name
	if record.Plan.Project != "" {
		name = record.Plan.Project + "/" + record.Plan.Service
	}
	msg := notify.Message{Title: "Auto-update " + strings.ToLower(string(record.Result)) + ": " + name, Body: "on " + system}
	if record.Failure != "" {
		msg.Body = record.Failure + " (" + system + ")"
	}
	switch record.Result {
	case imageupdates.Succeeded:
		msg.Tags = []string{"white_check_mark"}
	case imageupdates.Failed, imageupdates.Recovered:
		msg.Priority, msg.Tags = notify.High, []string{"warning"}
	}
	return msg
}

func (w *systemWatcher) saveState() {
	if err := w.state.save(statePath(w.deps.SettingsPath)); err != nil {
		w.deps.Log("watch: saving state: %v", err)
	}
}

// Containers flattens a snapshot.
func Containers(snapshot domain.Snapshot) []domain.Container {
	var containers []domain.Container
	for _, project := range snapshot.Projects {
		for _, service := range project.Services {
			containers = append(containers, service.Containers...)
		}
	}
	return append(containers, snapshot.Standalone...)
}

func newRegistryCheck() func(context.Context, app.Provider, []domain.Container, imageupdates.Options) map[domain.ResourceID]imageupdates.Result {
	var checker *imageupdates.Checker
	return func(ctx context.Context, provider app.Provider, containers []domain.Container, options imageupdates.Options) map[domain.ResourceID]imageupdates.Result {
		source, ok := provider.(imageupdates.Source)
		if !ok {
			return nil
		}
		if checker == nil {
			checker = imageupdates.NewChecker(source)
		}
		return checker.Check(ctx, containers, options)
	}
}

// deployPlans returns the default Deploy: prepare (identity and running
// image checks), then the engine's verified batch with history in store.
func deployPlans(store imageupdates.Store) func(context.Context, app.Provider, config.System, config.Settings, []imageupdates.Plan) []imageupdates.Record {
	return func(ctx context.Context, provider app.Provider, system config.System, settings config.Settings, plans []imageupdates.Plan) []imageupdates.Record {
		backend, ok := ui.ImageDeploymentBackend(provider, system)
		if !ok {
			return nil
		}
		plans = ui.PrepareImagePlans(ctx, backend, plans)
		engine := imageupdates.Engine{Backend: backend, Store: store, Options: ui.ImageDeploymentOptions(settings.ImageUpdates, true)}
		return engine.Batch(ctx, plans)
	}
}

func sendNotification(ctx context.Context, settings config.NotificationSettings, msg notify.Message) error {
	sender, err := notify.New(settings.NotifyConfig())
	if err != nil {
		return err
	}
	return sender.Send(ctx, msg)
}

// state remembers which update versions were already announced, so a
// restart of the service doesn't repeat them.
type state struct {
	mu       sync.Mutex
	Notified map[string]string `json:"notifiedUpdates"`
	// Findings holds the vulnerability IDs already announced per
	// system/image (see security.go).
	Findings map[string][]string `json:"notifiedFindings,omitempty"`
}

func statePath(settingsPath string) string {
	if settingsPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settingsPath), "watch-state.json")
}

func loadState(path string) (*state, error) {
	s := &state{Notified: map[string]string{}}
	if path == "" {
		return s, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, s); err != nil {
		return &state{Notified: map[string]string{}}, err
	}
	if s.Notified == nil {
		s.Notified = map[string]string{}
	}
	return s, nil
}

// forget drops key, so the next markNotified for it is new again.
func (s *state) forget(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.Notified, key)
}

// markNotified records version for key and reports whether it is new.
func (s *state) markNotified(key, version string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Notified[key] == version {
		return false
	}
	s.Notified[key] = version
	return true
}

func (s *state) save(path string) error {
	if path == "" {
		return nil
	}
	s.mu.Lock()
	data, err := json.MarshalIndent(s, "", "  ")
	s.mu.Unlock()
	if err != nil {
		return err
	}
	// Each save gets its own temp file: several system watchers share one
	// state and save concurrently, so a fixed ".tmp" name races (one rename
	// steals the file the other is still writing).
	tmp, err := os.CreateTemp(filepath.Dir(path), ".watch-state-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}
