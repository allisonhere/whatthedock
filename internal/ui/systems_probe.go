package ui

import (
	"context"
	"errors"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/domain"
)

// systemProbeTimeout bounds one system's probe end to end, SSH tunnel setup
// included (ssh's own ConnectTimeout is 10s; see systems.sshCommandArgs).
const systemProbeTimeout = 15 * time.Second

type systemProbeState int

const (
	systemProbeUnknown systemProbeState = iota
	systemProbeChecking
	systemProbeUp
	systemProbeDown
	systemProbeSkipped
)

// systemProbe is what the Systems overlay knows about one system's daemon:
// reachability, round trip, and Portainer-style container/stack/image
// counts. Counts come from the same Snapshot the main list uses; engine
// version and host size from the optional engineInfoProvider.
type systemProbe struct {
	state       systemProbeState
	note        string // down: friendly error; skipped: why it wasn't probed
	latency     time.Duration
	countsKnown bool
	counts      containerCounts
	engine      domain.EngineInfo
}

type containerCounts struct {
	total, running, stopped, paused, unhealthy, stacks int
}

// engineInfoProvider is implemented by *docker.LocalProvider. It's optional
// so demo and test providers don't have to fake daemon details.
type engineInfoProvider interface {
	EngineInfo(context.Context) (domain.EngineInfo, error)
}

type systemProbeMsg struct {
	systemID string
	probe    systemProbe
}

func countContainers(snapshot domain.Snapshot) containerCounts {
	counts := containerCounts{stacks: len(snapshot.Projects)}
	for _, ctr := range flattenSnapshot(snapshot) {
		counts.total++
		switch {
		case ctr.State == domain.StatePaused:
			counts.paused++
		case ctr.IsRunning():
			counts.running++
		default:
			counts.stopped++
		}
		if ctr.Health == domain.HealthUnhealthy {
			counts.unhealthy++
		}
	}
	return counts
}

// probeProvider pings, then gathers counts and engine details. Only the
// ping decides up/down; a failed Snapshot or EngineInfo just shows less.
func probeProvider(ctx context.Context, provider app.Provider) systemProbe {
	start := time.Now()
	if err := provider.Ping(ctx); err != nil {
		return systemProbe{state: systemProbeDown, note: friendlyDockerError(err)}
	}
	probe := systemProbe{state: systemProbeUp, latency: time.Since(start)}
	if snapshot, err := provider.Snapshot(ctx); err == nil {
		probe.counts, probe.countsKnown = countContainers(snapshot), true
	}
	if info, ok := provider.(engineInfoProvider); ok {
		if engine, err := info.EngineInfo(ctx); err == nil {
			probe.engine = engine
		}
	}
	return probe
}

// activeProbeCmd probes the already-connected provider. It must not Close
// it: the main view is still using it.
func activeProbeCmd(systemID string, provider app.Provider) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), systemProbeTimeout)
		defer cancel()
		return systemProbeMsg{systemID: systemID, probe: probeProvider(ctx, provider)}
	}
}

// factoryProbeCmd builds a throwaway provider, the same path the "t" test
// uses, so an SSH system gets (and reuses) its normal tunnel.
func factoryProbeCmd(system config.System, factory providerFactory) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), systemProbeTimeout)
		defer cancel()
		provider, err := factory(ctx, system)
		if err == nil && provider == nil {
			err = errors.New("system provider is unavailable")
		}
		if err != nil {
			return systemProbeMsg{systemID: system.ID, probe: systemProbe{state: systemProbeDown, note: friendlyDockerError(err)}}
		}
		defer provider.Close()
		return systemProbeMsg{systemID: system.ID, probe: probeProvider(ctx, provider)}
	}
}
