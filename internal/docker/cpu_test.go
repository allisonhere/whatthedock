package docker

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"

	"github.com/allisonhere/whatthedock/internal/domain"
)

func oneShotStats(total, system uint64) container.StatsResponse {
	return container.StatsResponse{CPUStats: container.CPUStats{
		CPUUsage:    container.CPUUsage{TotalUsage: total},
		SystemUsage: system,
		OnlineCPUs:  2,
	}}
}

// A one-shot response has no precpu_stats, so CPU% must come from the
// previous poll of the same container — not the container's lifetime usage
// divided by the host's uptime.
func TestPrimeCPUUsesPreviousPollAsBaseline(t *testing.T) {
	p := &LocalProvider{}
	start := time.Unix(1000, 0)

	first := oneShotStats(5_000, 100_000)
	p.primeCPU("c1", &first, start, false)
	if got := cpuPercent(first); got != 0 {
		t.Fatalf("first poll CPUPercent = %v, want 0 (no baseline yet, not a lifetime average)", got)
	}

	second := oneShotStats(5_300, 100_300)
	p.primeCPU("c1", &second, start.Add(2*time.Second), false)
	// cpuDelta 300 / systemDelta 300 * 2 cores * 100
	if got := cpuPercent(second); got != 200 {
		t.Fatalf("second poll CPUPercent = %v, want 200", got)
	}
}

// Pollers that hit the same container back to back must not replace the
// baseline with a near-zero-width window.
func TestPrimeCPUKeepsBaselineForRapidRepolls(t *testing.T) {
	p := &LocalProvider{}
	start := time.Unix(1000, 0)

	base := oneShotStats(1_000, 10_000)
	p.primeCPU("c1", &base, start, false)

	rapid := oneShotStats(1_010, 10_020)
	p.primeCPU("c1", &rapid, start.Add(10*time.Millisecond), false)

	later := oneShotStats(1_200, 10_400)
	p.primeCPU("c1", &later, start.Add(2*time.Second), false)
	// Baseline is still the first poll: 200/400*2*100.
	if got := cpuPercent(later); got != 100 {
		t.Fatalf("CPUPercent = %v, want 100 measured against the original baseline", got)
	}
}

func TestPrimeCPUPreservesDaemonSuppliedBaseline(t *testing.T) {
	p := &LocalProvider{}
	stats := oneShotStats(300, 1100)
	stats.PreCPUStats = container.CPUStats{CPUUsage: container.CPUUsage{TotalUsage: 100}, SystemUsage: 100}
	p.primeCPU("c1", &stats, time.Unix(1000, 0), false)
	if stats.PreCPUStats.CPUUsage.TotalUsage != 100 || stats.PreCPUStats.SystemUsage != 100 {
		t.Fatalf("PreCPUStats overwritten: %#v", stats.PreCPUStats)
	}
	if len(p.cpuPrev) != 0 {
		t.Fatalf("cpuPrev = %v, want untouched when the daemon supplied precpu_stats", p.cpuPrev)
	}
}

func TestPrimeCPUDropsStaleBaselines(t *testing.T) {
	p := &LocalProvider{}
	start := time.Unix(1000, 0)
	old := oneShotStats(1_000, 10_000)
	p.primeCPU("gone", &old, start, false)

	later := oneShotStats(2_000, 20_000)
	p.primeCPU("other", &later, start.Add(2*cpuSampleTTL), false)
	if _, ok := p.cpuPrev["gone"]; ok {
		t.Fatal("baseline for a container nobody polled within cpuSampleTTL was kept")
	}
}

// Podman before 6.2 reports only busy CPU time as system_cpu_usage on cgroup
// v2, so on an idle host a container using 1% of a core looked like 200% of
// two cores (issue #6). Docker's counter includes idle and is used as is.
func TestContainerStatsCPUPercentPerEngine(t *testing.T) {
	const second = 1_000_000_000
	for _, tc := range []struct {
		name, extra string
		system      [2]uint64
		want        float64
	}{
		{"podman busy-only counter", `,"cpu":0.5`, [2]uint64{50 * second, 50*second + 20_000_000}, 1},
		{"podman 6.2 counter", `,"cpu":0.5`, [2]uint64{50 * second, 54 * second}, 1},
		{"docker", ``, [2]uint64{50 * second, 54 * second}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			poll := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/_ping") {
					w.Header().Set("API-Version", "1.44")
					return
				}
				// 20ms of CPU over 2s on 2 cores.
				fmt.Fprintf(w, `{"read":"2026-12-18T09:00:%02dZ","cpu_stats":{"cpu_usage":{"total_usage":%d},"system_cpu_usage":%d,"online_cpus":2%s},"precpu_stats":{"cpu_usage":{"total_usage":0}}}`,
					poll*2, second+poll*20_000_000, tc.system[poll], tc.extra)
				poll++
			}))
			defer srv.Close()
			p, err := NewProvider("srv", "srv", "tcp://"+strings.TrimPrefix(srv.URL, "http://"))
			if err != nil {
				t.Fatal(err)
			}
			id := domain.ResourceID{Host: "srv", ID: "c1"}
			for i, want := range []float64{0, tc.want} {
				stats, err := p.ContainerStats(context.Background(), id)
				if err != nil {
					t.Fatal(err)
				}
				if math.Abs(stats.CPUPercent-want) > 0.001 {
					t.Fatalf("poll %d CPUPercent = %v, want %v", i+1, stats.CPUPercent, want)
				}
			}
		})
	}
}
