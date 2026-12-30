package ui

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/vulnscan"
)

// switchHost delivers a completed switch to another system.
func switchHost(t *testing.T, m Model) Model {
	t.Helper()
	next, _ := m.Update(systemSwitchMsg{system: config.System{ID: "b", Name: "host-b", Kind: "local"}, provider: newFakeProvider()})
	return next.(Model)
}

func TestHostPowerPasswordPromptIsDroppedAfterSwitchingHosts(t *testing.T) {
	fake := withFakeHostPowerRun(t)
	fake.wantErr = errors.New("sudo: a password is required")
	m := testModel()
	m.connectedSystem = config.System{ID: "a", Name: "host-a", Kind: "local"}
	m.activeSystem = "a"
	_, cmd := m.startHostPower(hostPowerShutdown)
	m = switchHost(t, m)
	next, _ := m.Update(runCmd(t, cmd))
	m = next.(Model)
	if m.overlay == overlayHostPowerPassword {
		t.Fatal("password prompt for host-a opened while host-b is active")
	}
	if !m.statusErr || !strings.Contains(m.status, "not finished") {
		t.Fatalf("status = %q, want the unfinished shutdown reported", m.status)
	}
}

func TestHostPowerRetryUsesTheConfirmedSystem(t *testing.T) {
	var got config.System
	previous := hostPowerRun
	t.Cleanup(func() { hostPowerRun = previous })
	hostPowerRun = func(_ context.Context, system config.System, _ hostPowerKind, _ string) error {
		got = system
		return nil
	}
	m := testModel()
	next, _ := m.Update(hostPowerNeedsPasswordMsg{system: config.System{ID: "confirmed"}, err: errors.New("sudo")})
	m = next.(Model)
	runCmd(t, m.retryHostPowerWithPasswordCmd(hostPowerReboot, "pw"))
	if got.ID != "confirmed" {
		t.Fatalf("retry ran on %q, want the confirmed system", got.ID)
	}
}

func TestLateResultsFromThePreviousHostAreDropped(t *testing.T) {
	m := testModel()
	next, volumes := m.openVolumeCuration()
	m = next.(Model)
	_, images := m.openImageCuration()
	_, networks := m.openNetworkCuration()
	results := []tea.Msg{runCmd(t, volumes), runCmd(t, images), runCmd(t, networks),
		pastePlanMsg{epoch: m.systemEpoch}, volumeRemoveDoneMsg{epoch: m.systemEpoch, removed: []string{"data"}}}

	m = switchHost(t, m)
	next, _ = m.openVolumeCuration()
	m = next.(Model)
	m.volumeItems = []domain.Volume{{Name: "data"}}
	for _, msg := range results {
		next, _ = m.Update(msg)
		m = next.(Model)
	}
	if !m.volumeLoading || len(m.volumeItems) != 1 {
		t.Fatal("the previous host's volume results were applied to the new host")
	}
	if m.imageItems != nil || m.networkItems != nil {
		t.Fatal("the previous host's images or networks were applied to the new host")
	}
	if m.pastePlan != nil || m.overlay == overlayPaste {
		t.Fatal("a paste plan checked against the previous host was opened")
	}
}

func TestSwitchingHostsClearsResourceLists(t *testing.T) {
	m := testModel()
	m.volumeItems = []domain.Volume{{Name: "a"}}
	m = switchHost(t, m)
	if m.volumeItems != nil {
		t.Fatal("the previous host's volumes stayed listed, and selectable, after the switch")
	}
}

// moveSelectionAway is what a refresh does when the selected container goes
// away while a dialog is open: the cursor lands on another row.
func moveSelectionAway(t *testing.T, m *Model) {
	t.Helper()
	for i, row := range m.rows {
		if row.container != nil && row.container.ID != m.selectedID {
			m.cursor = i
			m.clearSelectedContainer()
			return
		}
	}
	t.Fatal("no second container row")
}

func TestDialogsActOnTheContainerTheyWereOpenedFor(t *testing.T) {
	m := testModelWithSelectedContainer()
	want := m.selectedID
	limit, _ := m.openResourceLimit("cpu")
	policy, _ := m.openRestartPolicy()
	replicate := m
	replicate.openReplicate()
	for name, opened := range map[string]Model{"limit": limit.(Model), "policy": policy.(Model), "replicate": replicate} {
		moveSelectionAway(t, &opened)
		if opened.selectedContainer().ID == want {
			t.Fatal("selection did not move")
		}
		if opened.actionTarget == nil || opened.actionTarget.ID != want {
			t.Fatalf("%s: target = %+v, want %v", name, opened.actionTarget, want)
		}
	}
	m = policy.(Model)
	provider := m.provider.(*fakeProvider)
	provider.containers = map[string]domain.Container{want.ID: {ID: want}}
	moveSelectionAway(t, &m)
	m.restartPolicyCursor = restartPolicyIndex("always")
	_, cmd := m.applyRestartPolicy()
	runCmd(t, cmd)
	if got := provider.containers[want.ID].RestartPolicy; got != "always" {
		t.Fatalf("policy of the original container = %q, want always", got)
	}
}

// Tree rows come from Docker's list call, without limits or the retry cap.
func TestRestartAndLimitDialogsUseInspectedValues(t *testing.T) {
	m := testModelWithSelectedContainer()
	inspected := *m.selected
	inspected.MemoryBytes, inspected.NanoCPUs = 512<<20, 2e9
	inspected.RestartPolicy, inspected.RestartMaxRetries = "on-failure", 3
	m.selected = &inspected

	next, _ := m.openResourceLimit("memory")
	if got := next.(Model).resourceLimitDraft; got != "536870912" {
		t.Fatalf("memory draft = %q, want the inspected limit", got)
	}
	next, _ = m.openRestartPolicy()
	_, cmd := next.(Model).applyRestartPolicy()
	runCmd(t, cmd)
	if got := m.provider.(*fakeProvider).restartRetries; len(got) != 1 || got[0] != 3 {
		t.Fatalf("retries = %v, want the existing cap of 3", got)
	}
}

func TestRestartingStatsRetiresTheEarlierLoop(t *testing.T) {
	m := testModelInStatsMode()
	old := statsTickMsg{generation: m.statsGeneration, id: m.selectedID}
	m.startStatsCmd(m.selectedID)
	m.statsLoading = false
	if _, cmd := m.Update(old); cmd != nil {
		t.Fatal("a tick from the earlier stats loop fetched again")
	}
	if _, cmd := m.Update(statsTickMsg{generation: m.statsGeneration, id: m.selectedID}); cmd == nil {
		t.Fatal("the current stats loop stopped")
	}
}

func TestReopeningDashboardRetiresTheEarlierLoop(t *testing.T) {
	m := testModel()
	next, _ := m.openDashboardOverlay()
	m = next.(Model)
	old := dashboardTickMsg{generation: m.dashboardGeneration}
	next, _ = m.openDashboardOverlay()
	if _, cmd := next.(Model).Update(old); cmd != nil {
		t.Fatal("a tick from the earlier dashboard visit refreshed again")
	}
}

func TestFinishedLogStreamDeliversEveryLine(t *testing.T) {
	want := strings.Repeat("line\n", 200)
	for range 20 {
		m := testModelWithSelectedContainer()
		ctx, cancel := context.WithCancel(context.Background())
		lines := make(chan string, 256)
		// The whole tail reaches end of stream before the view starts reading.
		readLogLines(io.NopCloser(strings.NewReader(want)), lines, ctx.Done())
		next, _ := m.Update(logsStartedMsg{id: m.selectedID, lines: lines, cancel: cancel, done: ctx.Done()})
		got := 0
		for range next.(Model).logChan {
			got++
		}
		if got != 200 {
			t.Fatalf("delivered %d of 200 lines", got)
		}
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("the finished stream's context was not released")
		}
	}
}

func TestInspectorShowsLabelsWithoutControlCodes(t *testing.T) {
	m := testModelWithSelectedContainer()
	m.selected.Labels = map[string]string{"evil": "\x1b]52;c;aGk=\x07\x1b[2Jx"}
	for _, row := range m.inspectorRows() {
		if strings.ContainsAny(row.display, "\x1b\x07") {
			t.Fatalf("%s shows raw control codes: %q", row.label, row.display)
		}
	}
}

func TestVulnImageKeysUseTheFilteredList(t *testing.T) {
	m := testModel()
	rows := []vulnImageRow{
		{imageID: "low", scanned: true, counts: vulnscan.Counts{Low: 1}},
		{imageID: "unscanned"},
		{imageID: "critical", scanned: true, counts: vulnscan.Counts{Critical: 1}},
	}
	m.vulns.panel.filter = 1 // critical
	if got := m.filteredVulnImageRows(rows); len(got) != 1 || got[0].imageID != "critical" {
		t.Fatalf("filtered = %+v, want only the critical image", got)
	}
	m.vulns.panel.filter = 0
	if got := m.filteredVulnImageRows(rows); len(got) != 3 {
		t.Fatalf("unfiltered = %d rows, want 3", len(got))
	}
}
