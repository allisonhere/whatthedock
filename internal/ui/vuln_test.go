package ui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/allisonhere/tideui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	oci "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/allisonhere/whatthedock/internal/actions"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/demo"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/vulnscan"
)

// stubScanner records what it was asked to scan and answers from a table.
type stubScanner struct {
	mu      sync.Mutex
	targets []vulnscan.Target
	reports map[string]vulnscan.Report // by ImageID
	errs    map[string]error           // by Ref
}

func (s *stubScanner) Info(context.Context) (vulnscan.Info, error) {
	return vulnscan.Info{Version: "1.0"}, nil
}

func (s *stubScanner) Scan(_ context.Context, t vulnscan.Target, _ func(vulnscan.Progress)) (vulnscan.Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.targets = append(s.targets, t)
	if err := s.errs[t.Ref]; err != nil {
		return vulnscan.Report{}, err
	}
	r := s.reports[t.ImageID]
	r.ImageID, r.ScannedAt = t.ImageID, time.Now()
	return r, nil
}

func sampleFindings() []vulnscan.Finding {
	f := []vulnscan.Finding{
		{ID: "CVE-2026-1", Severity: vulnscan.SeverityCritical, Package: "openssl", Installed: "3.0", Fixed: "3.1", Title: "bad"},
		{ID: "CVE-2026-2", Severity: vulnscan.SeverityHigh, Package: "zlib", Installed: "1.2", Title: "worse"},
		{ID: "CVE-2026-3", Severity: vulnscan.SeverityLow, Package: "curl", Installed: "8", Fixed: "9"},
	}
	vulnscan.SortFindings(f)
	return f
}

func vulnTestModel(t *testing.T, scanner vulnscan.Scanner) Model {
	t.Helper()
	model := testModelWithSelectedContainer()
	model.width, model.height = 140, 40
	model.vulns.scanner, model.vulns.resolved = scanner, true
	model.vulns.cache = vulnscan.NewCache("")
	return model
}

func pressVuln(t *testing.T, model Model, key string) (Model, tea.Cmd) {
	t.Helper()
	return pressImageUpdateKey(t, model, key)
}

func TestVulnScanFromVOpensPanelAndCachesReport(t *testing.T) {
	scanner := &stubScanner{reports: map[string]vulnscan.Report{"sha256:abc123": {OS: "alpine 3.24", Findings: sampleFindings()}}}
	model := vulnTestModel(t, scanner)
	model, cmd := pressVuln(t, model, "V")
	if model.overlay != overlayVulns || model.vulns.panel.mode != vulnModeFindings {
		t.Fatalf("overlay %v mode %v", model.overlay, model.vulns.panel.mode)
	}
	model = drainAll(t, model, cmd)
	if len(scanner.targets) != 1 || scanner.targets[0].Source != vulnscan.SourceDaemon || scanner.targets[0].Ref != "sha256:abc123" {
		t.Fatalf("targets %+v", scanner.targets)
	}
	if _, ok := model.vulnReport("sha256:abc123"); !ok {
		t.Fatal("report not cached")
	}
	view := ansi.Strip(model.View())
	for _, want := range []string{"Vulnerabilities", "1 critical", "1 high", "CVE-2026-1", "openssl", "3.0 → 3.1", "no fix", "2 fixable"} {
		if !strings.Contains(view, want) {
			t.Fatalf("panel missing %q:\n%s", want, view)
		}
	}
	// A second V doesn't rescan a current report.
	model, _ = pressVuln(t, model, "esc")
	model, cmd = pressVuln(t, model, "V")
	model = drainAll(t, model, cmd)
	if len(scanner.targets) != 1 {
		t.Fatalf("rescanned a cached report: %d scans", len(scanner.targets))
	}
	// Inspector and tree show it.
	model, _ = pressVuln(t, model, "esc")
	view = ansi.Strip(model.View())
	if !strings.Contains(view, "Vulnerabilities") || !strings.Contains(view, "1 critical · 1 high · 1 low") {
		t.Fatalf("inspector row missing:\n%s", view)
	}
	if !strings.Contains(view, "▲") {
		t.Fatalf("tree mark missing:\n%s", view)
	}
}

func TestVulnPanelFiltersIgnoreAndDetail(t *testing.T) {
	model := vulnTestModel(t, &stubScanner{})
	model.vulns.cache.Put(vulnscan.Report{ImageID: "sha256:abc123", Image: "radarr", Findings: sampleFindings()})
	model, _ = pressVuln(t, model, "V")
	if got := len(model.vulnFindings(model.mustReport(t))); got != 3 {
		t.Fatalf("findings %d", got)
	}
	model, _ = pressVuln(t, model, "tab") // critical only
	if got := len(model.vulnFindings(model.mustReport(t))); got != 1 {
		t.Fatalf("critical filter %d", got)
	}
	model, _ = pressVuln(t, model, "tab") // high+
	model, _ = pressVuln(t, model, "f")   // fixable only
	if got := model.vulnFindings(model.mustReport(t)); len(got) != 1 || got[0].ID != "CVE-2026-1" {
		t.Fatalf("high+ fixable %+v", got)
	}
	model, _ = pressVuln(t, model, "f")
	model, _ = pressVuln(t, model, "tab")
	model, _ = pressVuln(t, model, "tab") // back to all
	// Ignore the first (critical) finding.
	model, _ = pressVuln(t, model, "i")
	if !model.settings.Security.IgnoredSet()["CVE-2026-1"] {
		t.Fatalf("not ignored: %q", model.settings.Security.Ignored)
	}
	if c := model.vulnCounts(model.mustReport(t)); c.Critical != 0 || c.Total() != 2 {
		t.Fatalf("counts after ignore %+v", c)
	}
	if !strings.Contains(ansi.Strip(model.View()), "1 hidden") {
		t.Fatal("hidden count missing")
	}
	model, _ = pressVuln(t, model, "h")
	if got := len(model.vulnFindings(model.mustReport(t))); got != 3 {
		t.Fatalf("show hidden %d", got)
	}
	model, _ = pressVuln(t, model, "i") // un-ignore
	if model.settings.Security.Ignored != "" {
		t.Fatalf("still ignored %q", model.settings.Security.Ignored)
	}
	// Search.
	model, _ = pressVuln(t, model, "/")
	for _, r := range "zlib" {
		model, _ = pressVuln(t, model, string(r))
	}
	model, _ = pressVuln(t, model, "enter")
	if got := model.vulnFindings(model.mustReport(t)); len(got) != 1 || got[0].Package != "zlib" {
		t.Fatalf("search %+v", got)
	}
	model, _ = pressVuln(t, model, "enter")
	view := ansi.Strip(model.View())
	if !model.vulns.panel.detail || !strings.Contains(view, "no fixed version") || !strings.Contains(view, "Found in") {
		t.Fatalf("detail view:\n%s", view)
	}
	model, _ = pressVuln(t, model, "esc")
	model, _ = pressVuln(t, model, "esc") // clears the search
	model, _ = pressVuln(t, model, "esc")
	if model.overlay != overlayNone {
		t.Fatalf("overlay %v", model.overlay)
	}
}

func (m Model) mustReport(t *testing.T) vulnscan.Report {
	t.Helper()
	r, ok := m.vulnReport(m.vulns.panel.imageID)
	if !ok {
		t.Fatal("no report")
	}
	return r
}

func TestVulnMissingScannerShowsInstallHelp(t *testing.T) {
	model := testModelWithSelectedContainer()
	model.width, model.height = 120, 40
	model.vulns.resolved, model.vulns.missing = true, true
	model.vulns.cache = vulnscan.NewCache("")
	model, cmd := pressVuln(t, model, "V")
	if cmd != nil {
		model = drainAll(t, model, cmd)
	}
	view := ansi.Strip(model.View())
	if !strings.Contains(view, "Trivy isn't installed") || !strings.Contains(view, "trivy.dev") {
		t.Fatalf("install help missing:\n%s", view)
	}
}

func TestVulnScanAllQueuesEachImageOnceAndRemembersFailures(t *testing.T) {
	scanner := &stubScanner{
		reports: map[string]vulnscan.Report{"sha256:abc123": {Findings: sampleFindings()}},
		errs:    map[string]error{"sha256:def": &vulnscan.ScanError{Message: "image not found", NotFound: true}},
	}
	model := vulnTestModel(t, scanner)
	// A third container on the first image, and one on a second image.
	ctrs := model.snapshotContainers()
	extra := ctrs[0]
	extra.ID.ID, extra.Name = "3", "radarr-2"
	other := ctrs[0]
	other.ID.ID, other.Name, other.ImageID, other.Image = "4", "broken", "sha256:def", "broken:1"
	model.snapshot.Standalone = append(model.snapshot.Standalone, extra, other)
	next, cmd := model.executeCommand(actions.ScanAllImages)
	model = drainAll(t, next.(Model), cmd)
	refs := map[string]int{}
	for _, tgt := range scanner.targets {
		refs[tgt.Ref]++
	}
	if refs["sha256:abc123"] != 1 || refs["sha256:def"] != 1 {
		t.Fatalf("scans %v", refs)
	}
	if model.vulns.failed["sha256:def"] == "" || !model.statusErr && !strings.Contains(model.status, "security") {
		t.Fatalf("failure not recorded: %v %q", model.vulns.failed, model.status)
	}
	if model.vulns.running != nil || len(model.vulns.queue) != 0 {
		t.Fatal("queue not empty")
	}
	view := ansi.Strip(model.View())
	if !strings.Contains(view, "failed") || !strings.Contains(view, "with critical") {
		t.Fatalf("overview:\n%s", view)
	}
	// Automatic scanning skips the failed image and the scanned one.
	model.settings.Security.AutoScan = "new images"
	if cmd := model.autoScanCmd(); cmd != nil {
		t.Fatal("auto scan re-queued known images")
	}
}

func TestVulnSSHScansRegistryCopyFirst(t *testing.T) {
	scanner := &stubScanner{}
	model := vulnTestModel(t, scanner)
	model.connectedSystem = config.System{ID: "far", Kind: "ssh", LocalSocket: "/tmp/far.sock"}
	fp := model.provider.(*fakeProvider)
	fp.images = []domain.Image{{ID: domain.ResourceID{ID: "sha256:abc123"}, RepoTags: []string{"radarr:latest"}, RepoDigests: []string{"radarr@sha256:feed"}}}
	model.provider = platformProvider{fakeProvider: fp, platform: oci.Platform{OS: "linux", Architecture: "arm64"}}
	model.registryLogin = func(host string) (string, string, bool) { return "me", "secret", host == "docker.io" }
	model, cmd := pressVuln(t, model, "V")
	model = drainAll(t, model, cmd)
	if len(scanner.targets) != 1 {
		t.Fatalf("targets %+v", scanner.targets)
	}
	first := scanner.targets[0]
	if first.Source != vulnscan.SourceRegistry || first.Ref != "radarr@sha256:feed" || first.Username != "me" {
		t.Fatalf("first target %+v", first)
	}
}

func TestVulnSystemSwitchCancelsQueueButKeepsReports(t *testing.T) {
	model := vulnTestModel(t, &stubScanner{})
	model.vulns.cache.Put(vulnscan.Report{ImageID: "sha256:abc123"})
	cancelled := false
	model.vulns.running = &vulnJob{key: "x"}
	model.vulns.cancel = func() { cancelled = true }
	model.vulns.queue = []vulnJob{{key: "y"}}
	model.resetVulnsForSystem()
	if !cancelled || model.vulns.running != nil || len(model.vulns.queue) != 0 {
		t.Fatal("queue survived the switch")
	}
	if _, ok := model.vulnReport("sha256:abc123"); !ok {
		t.Fatal("cached report dropped")
	}
	// A late result from the old system is ignored.
	model.acceptVulnDone(vulnDoneMsg{key: "x", err: errors.New("late")})
	if model.vulns.failed["x"] != "" {
		t.Fatal("late result recorded")
	}
}

func TestVulnSettingsRowsCycleAndPersist(t *testing.T) {
	var s config.SecuritySettings
	for _, label := range []string{"Vulnerability scanner", "Scan automatically", "Unfixed findings", "Security alerts"} {
		cycleSecuritySetting(&s, label, 1)
	}
	if !s.ScannerOff() || !s.AutoScanNew() || !s.HideUnfixed || s.Alert != "critical" {
		t.Fatalf("%+v", s)
	}
	var app appSettings
	app.Security = s
	if got := app.persisted().Security; got != s {
		t.Fatalf("persisted %+v", got)
	}
	var back appSettings
	back.applyPersisted(config.Settings{Security: s})
	if back.Security != s {
		t.Fatalf("loaded %+v", back.Security)
	}
	if hint, ok := securitySettingHint("Scan automatically"); !ok || hint == "" {
		t.Fatal("hint")
	}
	if s.ToggleIgnored("has space") || s.Ignored != "" {
		t.Fatalf("bad id accepted: %q", s.Ignored)
	}
	s.ToggleIgnored("CVE-2")
	s.ToggleIgnored("CVE-1")
	if s.Ignored != "CVE-1 CVE-2" {
		t.Fatalf("ignored %q", s.Ignored)
	}
}

func TestVulnDemoProviderScansWithoutTrivy(t *testing.T) {
	model := NewModel(demo.NewProvider())
	snapshot, err := model.provider.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	model.snapshot = snapshot
	model.rows = model.buildRows()
	model.width, model.height = 140, 40
	for i, row := range model.rows {
		if row.container != nil && strings.Contains(row.container.Image, "jellyfin") {
			model.cursor, model.selectedID, model.selected = i, row.container.ID, row.container
		}
	}
	model, cmd := pressVuln(t, model, "V")
	model = drainAll(t, model, cmd)
	r, ok := model.vulnReport(model.selected.ImageID)
	if !ok || len(r.Findings) == 0 || !strings.HasPrefix(r.Findings[0].ID, "DEMO-") {
		t.Fatalf("demo report %+v %v", r, ok)
	}
	if model.vulns.cache.Dir != "" {
		t.Fatalf("demo wrote to disk: %q", model.vulns.cache.Dir)
	}
}

func TestVulnImageUpdateShowsWhatTheUpdateFixes(t *testing.T) {
	model := demoImageUpdateModel(t)
	model.width, model.height = 140, 40
	entries := model.imageUpdateEntries()
	index := -1
	for i, e := range entries {
		if e.result.Eligible() && e.result.Remote.Configuration != "" {
			index = i
			break
		}
	}
	if index < 0 {
		t.Fatal("demo has no available update")
	}
	model.imageUpdates.cursor = index
	entry := entries[index]
	job, ok := model.updateCandidateJob(entry.result)
	if !ok || job.key != entry.result.Remote.Configuration.String() || job.targets[0].Source != vulnscan.SourceRegistry || !strings.Contains(job.targets[0].Ref, "@sha256:") {
		t.Fatalf("candidate job %+v %v", job, ok)
	}
	if line := model.vulnUpdateDetail(entry); !strings.Contains(line, "V scans the update") {
		t.Fatalf("before scan %q", line)
	}
	// Seed the two reports directly so the comparison is exact.
	model.ensureVulnScanner()
	model.vulns.cache.Put(vulnscan.Report{ImageID: entry.container.ImageID, Findings: sampleFindings()})
	model.vulns.cache.Put(vulnscan.Report{ImageID: job.key, Findings: []vulnscan.Finding{
		{ID: "CVE-2026-3", Package: "curl", Severity: vulnscan.SeverityLow, Fixed: "9"},
		{ID: "CVE-2026-9", Package: "glibc", Severity: vulnscan.SeverityMedium},
	}})
	line := model.vulnUpdateDetail(entry)
	if line != "Security      fixes 1 critical · 1 high; adds 1 medium" {
		t.Fatalf("summary %q", line)
	}
	model, _ = pressImageUpdateKey(t, model, "enter")
	if !strings.Contains(ansi.Strip(model.View()), "fixes 1 critical") {
		t.Fatalf("details missing the security line:\n%s", ansi.Strip(model.View()))
	}
}

func TestVulnImageUpdateVScansBothImages(t *testing.T) {
	model := demoImageUpdateModel(t)
	entries := model.imageUpdateEntries()
	for i, e := range entries {
		if e.result.Eligible() && e.result.Remote.Configuration != "" {
			model.imageUpdates.cursor = i
			break
		}
	}
	entry := entries[model.imageUpdates.cursor]
	model, cmd := pressImageUpdateKey(t, model, "V")
	model = drainAll(t, model, cmd)
	if _, ok := model.vulnReport(entry.result.Remote.Configuration.String()); !ok {
		t.Fatal("update not scanned")
	}
	if _, ok := model.vulnReport(entry.container.ImageID); !ok {
		t.Fatal("running image not scanned")
	}
	if line := model.vulnUpdateDetail(entry); !strings.HasPrefix(line, "Security      ") || strings.Contains(line, "V scans") {
		t.Fatalf("after scan %q", line)
	}
}

func TestVulnDashboardFleetCardCountsImages(t *testing.T) {
	model := vulnTestModel(t, &stubScanner{})
	model.vulns.cache.Put(vulnscan.Report{ImageID: "sha256:abc123", Findings: sampleFindings()})
	next, _ := model.openDashboardOverlay()
	model = next.(Model)
	if view := ansi.Strip(model.View()); !strings.Contains(view, "▲ 1 crit") {
		t.Fatalf("dashboard missing security count:\n%s", view)
	}
}

func TestStaleVulnDoneDoesNotClearTheCurrentScan(t *testing.T) {
	model := testModel()
	key := "sha256:" + strings.Repeat("a", 64)
	model.vulns.running = &vulnJob{key: key, seq: 2}
	if cmd := model.acceptVulnDone(vulnDoneMsg{key: key, seq: 1, err: context.Canceled}); cmd != nil {
		t.Fatal("stale done message returned a command")
	}
	if model.vulns.running == nil || model.vulns.running.seq != 2 {
		t.Fatalf("a stale done message cleared the running scan: %+v", model.vulns.running)
	}
}

func TestVulnProgressViewKeepsItsHeightAndShowsEachStage(t *testing.T) {
	model := vulnTestModel(t, &stubScanner{})
	model.vulns.running = &vulnJob{key: "sha256:abc123", label: "radarr:latest"}
	model.vulns.progress = &vulnProgress{started: time.Now().Add(-75 * time.Second)}
	renderer := tideui.NewRenderer(model.theme, tideui.StyleOptions{})
	stages := []struct {
		p    vulnscan.Progress
		want []string
	}{
		{vulnscan.Progress{Stage: vulnscan.StagePreparing, Source: vulnscan.SourceDaemon}, []string{"Start the scanner", "Download the vulnerability database", "1:15", "downloaded once"}},
		{vulnscan.Progress{Stage: vulnscan.StageDatabase, Label: "the vulnerability database", Downloaded: true, Done: 37 << 20, Total: 148 << 20}, []string{"✓ Start the scanner", "37.0 of 148.0 MB · 25%", "█", "○ Read the image's layers"}},
		{vulnscan.Progress{Stage: vulnscan.StageLayers, Downloaded: true, Source: vulnscan.SourceRegistry, Ref: "ghcr.io/a/b@sha256:1"}, []string{"✓ Download the vulnerability database", "from the registry: ghcr.io/a/b@sha256:1", "layers from the registry", "░"}},
		{vulnscan.Progress{Stage: vulnscan.StageDetecting, OS: "alpine 3.24.4", Packages: 72}, []string{"Check 72 alpine packages for known vulnerabilities", "Found alpine 3.24.4."}},
	}
	height := -1
	for _, s := range stages {
		model.vulns.progress.set(s.p)
		rows := model.vulnProgressBlock(renderer, 100)
		if height >= 0 && len(rows) != height {
			t.Fatalf("stage %v: %d rows, earlier %d", s.p.Stage, len(rows), height)
		}
		height = len(rows)
		text := ansi.Strip(strings.Join(rows, "\n"))
		for _, want := range s.want {
			if !strings.Contains(text, want) {
				t.Fatalf("stage %v missing %q:\n%s", s.p.Stage, want, text)
			}
		}
	}
	// The one-line form fits and keeps the percentage.
	model.vulns.progress.set(stages[1].p)
	line := ansi.Strip(model.vulnProgressLine(renderer, 100))
	if !strings.Contains(line, "downloading the database") || !strings.Contains(line, "25%") || ansi.StringWidth(line) > 100 {
		t.Fatalf("line %q (%d wide)", line, ansi.StringWidth(line))
	}
	if got := model.vulnInspectorProgress(); got != "scanning · database 25%" {
		t.Fatalf("inspector %q", got)
	}
	// A finished download trivy is still unpacking isn't shown as stuck at 100%.
	model.vulns.progress.set(vulnscan.Progress{Stage: vulnscan.StageDatabase, Label: "the vulnerability database", Downloaded: true, Done: 148 << 20, Total: 148 << 20})
	text := ansi.Strip(strings.Join(model.vulnProgressBlock(renderer, 100), "\n"))
	if !strings.Contains(text, "148.0 MB downloaded · unpacking") || strings.Contains(text, "100%") {
		t.Fatalf("unpacking:\n%s", text)
	}
	if line := ansi.Strip(model.vulnProgressLine(renderer, 100)); !strings.Contains(line, "unpacking the database") || strings.Contains(line, "100%") {
		t.Fatalf("unpacking line %q", line)
	}
}
