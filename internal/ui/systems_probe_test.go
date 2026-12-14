package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/allisonhere/whatthedock/internal/domain"
)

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
