package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/domain"
)

// drainCmds runs cmd (unpacking tea.BatchMsg) and feeds every resulting
// message back through Update.
func drainCmds(t *testing.T, model Model, cmd tea.Cmd) Model {
	t.Helper()
	msg := runCmd(t, cmd)
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			if c != nil {
				model = drainCmds(t, model, c)
			}
		}
		return model
	}
	updated, _ := model.Update(msg)
	return updated.(Model)
}

func TestSystemsOverlayProbesSystemsOnOpen(t *testing.T) {
	model := testModel()
	model.width, model.height = 120, 40
	model.systems = []config.System{
		{ID: "local", Name: "local", Kind: "local"},
		{ID: "jarvis", Name: "Jarvis", Kind: "ssh", SSHHost: "jarvis", SSHUser: "allie", RemoteSocket: "/var/run/docker.sock", LocalSocket: "/tmp/jarvis.sock"},
		{ID: "cent", Name: "Cent", Kind: "ssh", SSHHost: "cent", SSHAuth: "password", RemoteSocket: "/var/run/docker.sock", LocalSocket: "/tmp/cent.sock"},
	}
	model.activeSystem = "local"
	var requested []string
	model.providerFor = func(_ context.Context, system config.System) (app.Provider, error) {
		requested = append(requested, system.ID)
		provider := newFakeProvider()
		provider.snapshot = domain.BuildSnapshot(domain.Host{ID: "jarvis"}, []domain.Container{
			probeTestContainer("web", "shop", domain.StateRunning, domain.HealthNone),
			probeTestContainer("old", "", domain.StateExited, domain.HealthNone),
		}, time.Now())
		return provider, nil
	}

	updated, cmd := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'S'}})
	model = updated.(Model)
	if cmd == nil {
		t.Fatal("opening Systems returned no probe command")
	}
	if model.systemProbes["local"].state != systemProbeChecking ||
		model.systemProbes["jarvis"].state != systemProbeChecking ||
		model.systemProbes["cent"].state != systemProbeSkipped {
		t.Fatalf("probe states = %+v, want checking/checking/skipped", model.systemProbes)
	}

	model = drainCmds(t, model, cmd)
	if len(requested) != 1 || requested[0] != "jarvis" {
		t.Fatalf("factory called for %v, want only jarvis (active reuses its provider, password ssh skipped)", requested)
	}
	view := ansi.Strip(model.View())
	for _, want := range []string{"● up", "2 containers", "● 1 running", "○ 1 stopped", "password login", "r refresh"} {
		if !strings.Contains(view, want) {
			t.Fatalf("systems overlay missing %q:\n%s", want, view)
		}
	}
}

func TestSystemsOverlayShowsDownSystem(t *testing.T) {
	model := testModel()
	model.width, model.height = 120, 40
	model.systems = []config.System{
		{ID: "local", Name: "local", Kind: "local"},
		{ID: "vger", Name: "vger", Kind: "ssh", SSHHost: "vger", RemoteSocket: "/var/run/docker.sock", LocalSocket: "/tmp/vger.sock"},
	}
	model.activeSystem = "local"
	model.providerFor = func(context.Context, config.System) (app.Provider, error) {
		return nil, errors.New("ssh: connect to host vger port 22: No route to host")
	}

	updated, cmd := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'S'}})
	model = drainCmds(t, updated.(Model), cmd)
	view := ansi.Strip(model.View())
	for _, want := range []string{"● down", "No route to host", "1 down"} {
		if !strings.Contains(view, want) {
			t.Fatalf("systems overlay missing %q:\n%s", want, view)
		}
	}
}

func TestSystemsOverlayRefreshKeyReprobes(t *testing.T) {
	model := testModel()
	model.systems = []config.System{{ID: "local", Name: "local", Kind: "local"}}
	model.activeSystem = "local"
	model.openSystemsOverlay()
	model.systemProbes = map[string]systemProbe{"local": {state: systemProbeUp}}

	updated, cmd := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	model = updated.(Model)
	if cmd == nil || model.systemProbes["local"].state != systemProbeChecking {
		t.Fatalf("cmd=%v state=%v, want a probe command and checking state", cmd != nil, model.systemProbes["local"].state)
	}
}

func TestRenderProbeGroupsDropsWhatDoesNotFit(t *testing.T) {
	probe := systemProbe{
		state: systemProbeUp, latency: 3 * time.Millisecond, countsKnown: true,
		counts: containerCounts{total: 14, running: 12, stopped: 2, stacks: 3},
		engine: domain.EngineInfo{Images: 23, CPUs: 8, MemTotal: 32 << 30},
	}
	wide := ansi.Strip(renderProbeGroups(systemProbeGroups(probe), "", "", 4, 200))
	for _, want := range []string{"● up 3ms", "14 containers", "● 12 running", "○ 2 stopped", "3 stacks", "23 images", "8 cpu · 32.0 GiB"} {
		if !strings.Contains(wide, want) {
			t.Fatalf("wide line %q missing %q", wide, want)
		}
	}
	narrow := ansi.Strip(renderProbeGroups(systemProbeGroups(probe), "", "", 4, 40))
	if !strings.Contains(narrow, "● up 3ms") || strings.Contains(narrow, "cpu") || len([]rune(narrow)) > 40 {
		t.Fatalf("narrow line %q: want status kept, trailing groups dropped, ≤40 cells", narrow)
	}
}

func TestRenderProbeGroupsTruncatesLongDownReason(t *testing.T) {
	probe := systemProbe{state: systemProbeDown, note: strings.Repeat("very long ssh failure ", 10)}
	line := ansi.Strip(renderProbeGroups(systemProbeGroups(probe), "", "", 4, 60))
	if !strings.Contains(line, "● down") || !strings.HasSuffix(line, "…") || len([]rune(line)) > 60 {
		t.Fatalf("line %q: want down + reason truncated with … within 60 cells", line)
	}
}

func probeTestContainer(id, project string, state domain.ContainerState, health domain.HealthState) domain.Container {
	return domain.Container{
		ID:      domain.ResourceID{Host: "h", ID: id},
		Name:    "/" + id,
		State:   state,
		Health:  health,
		Compose: domain.ComposeRef{Project: project, Service: id},
	}
}

func TestCountContainersClassifiesStates(t *testing.T) {
	snapshot := domain.BuildSnapshot(domain.Host{ID: "h"}, []domain.Container{
		probeTestContainer("web", "shop", domain.StateRunning, domain.HealthHealthy),
		probeTestContainer("db", "", domain.StateRunning, domain.HealthUnhealthy),
		probeTestContainer("old", "", domain.StateExited, domain.HealthNone),
		probeTestContainer("frozen", "", domain.StatePaused, domain.HealthNone),
		probeTestContainer("loop", "", domain.StateRestarting, domain.HealthNone),
	}, time.Now())

	got := countContainers(snapshot)
	want := containerCounts{total: 5, running: 3, stopped: 1, paused: 1, unhealthy: 1, stacks: 1}
	if got != want {
		t.Fatalf("countContainers = %+v, want %+v", got, want)
	}
}

func TestProbeProviderReportsDownWithReason(t *testing.T) {
	provider := newFakeProvider()
	provider.pingErr = errors.New("no route to host")

	probe := probeProvider(context.Background(), provider)
	if probe.state != systemProbeDown || !strings.Contains(probe.note, "no route to host") {
		t.Fatalf("probe = %+v, want down with ping error", probe)
	}
}

type engineInfoFakeProvider struct {
	*fakeProvider
	info domain.EngineInfo
}

func (p engineInfoFakeProvider) EngineInfo(context.Context) (domain.EngineInfo, error) {
	return p.info, nil
}

func TestProbeProviderCollectsCountsAndEngineInfo(t *testing.T) {
	inner := newFakeProvider()
	inner.snapshot = domain.BuildSnapshot(domain.Host{ID: "h"}, []domain.Container{
		probeTestContainer("web", "shop", domain.StateRunning, domain.HealthNone),
		probeTestContainer("old", "", domain.StateExited, domain.HealthNone),
	}, time.Now())
	info := domain.EngineInfo{Version: "28.5.2", Images: 9, CPUs: 4, MemTotal: 8 << 30}

	probe := probeProvider(context.Background(), engineInfoFakeProvider{fakeProvider: inner, info: info})
	if probe.state != systemProbeUp || !probe.countsKnown {
		t.Fatalf("probe = %+v, want up with counts", probe)
	}
	if probe.counts.total != 2 || probe.counts.running != 1 || probe.counts.stopped != 1 || probe.counts.stacks != 1 {
		t.Fatalf("counts = %+v, want 2 total / 1 running / 1 stopped / 1 stack", probe.counts)
	}
	if probe.engine != info {
		t.Fatalf("engine = %+v, want %+v", probe.engine, info)
	}
}

func TestSystemStripeSurfaceAlternatesPerSystem(t *testing.T) {
	surface := lipgloss.Color("#1e2228")
	if got := systemStripeSurface(surface, 0); got != surface {
		t.Fatalf("system 0 surface = %q, want panel surface %q", got, surface)
	}
	if got := systemStripeSurface(surface, 2); got != surface {
		t.Fatalf("system 2 surface = %q, want panel surface %q", got, surface)
	}
	alt := systemStripeSurface(surface, 1)
	if alt == surface || alt != altRowBackground(surface) {
		t.Fatalf("system 1 surface = %q, want the inspector-style stripe %q", alt, altRowBackground(surface))
	}
	if got := systemStripeSurface(surface, 3); got != alt {
		t.Fatalf("system 3 surface = %q, want stripe %q", got, alt)
	}
}

func TestRenderProbeGroupsPadsToFullWidth(t *testing.T) {
	// The stripe must span the whole row, not stop where the text ends.
	line := renderProbeGroups(systemProbeGroups(systemProbe{state: systemProbeChecking}), "", "", 4, 50)
	if got := lipgloss.Width(line); got != 50 {
		t.Fatalf("line width = %d, want 50 (padded with the stripe background)", got)
	}
}
