package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/opencontainers/go-digest"

	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
)

// recordHold saves a Held record the way `whatthedock watch` does, for the
// plan BuildImagePlans makes for ctr, and reloads the history.
func recordHold(t *testing.T, model Model, ctr domain.Container, reason string, detail imageupdates.HoldDetail) Model {
	t.Helper()
	plans := BuildImagePlans(model.imageSystemKey(), model.provider.Host().Name, model.snapshotContainers(), model.imageUpdateResult,
		func(c domain.Container) bool { return c.ID == ctr.ID })
	if len(plans) != 1 {
		t.Fatalf("plans for %s: %d", ctr.DisplayName(), len(plans))
	}
	if err := model.imageUpdateStore().Save(imageupdates.NewHeldRecord(plans[0], reason, detail, time.Now())); err != nil {
		t.Fatal(err)
	}
	next, _ := model.Update(model.loadImageHistory()())
	return next.(Model)
}

func eligibleEntry(t *testing.T, model Model, compose bool) (int, imageUpdateEntry) {
	t.Helper()
	for i, e := range model.imageUpdateEntries() {
		if e.result.Eligible() && (e.container.Compose.Project != "") == compose {
			return i, e
		}
	}
	t.Fatalf("no eligible entry (compose=%v)", compose)
	return 0, imageUpdateEntry{}
}

func TestImageUpdatesShowAComposeHoldAndDeployAnywayStillWorks(t *testing.T) {
	model := demoImageUpdateModel(t)
	model.width, model.height = 150, 60
	index, entry := eligibleEntry(t, model, true)
	model.imageUpdates.cursor = index
	model = recordHold(t, model, entry.container, "introduces 1 critical vulnerability: CVE-2026-9001 (openssl)", imageupdates.HoldDetail{
		Findings: []imageupdates.HoldFinding{{ID: "CVE-2026-9001", Package: "openssl", Installed: "3.0", Fixed: "3.1"}, {ID: "CVE-2026-7000", Package: "libpq", From: "high"}},
	})

	view := ansi.Strip(model.View())
	if !strings.Contains(view, "Held · new critical") {
		t.Fatalf("list missing the hold:\n%s", view)
	}
	model, _ = pressImageUpdateKey(t, model, "enter")
	view = ansi.Strip(model.View())
	for _, want := range []string{
		"Held by whatthedock watch", "Host          " + model.provider.Host().Name,
		entry.container.Compose.Project + "/" + entry.container.Compose.Service + " (Compose service)",
		"Candidate     " + entry.result.Remote.PlatformManifest.String()[:30],
		"Reason        introduces 1 critical vulnerability",
		"CVE-2026-9001  openssl  3.0 → 3.1  (new)", "CVE-2026-7000  libpq", "(was high)",
		"u review and deploy anyway",
	} {
		if !strings.Contains(squash(view), squash(want)) {
			t.Fatalf("details missing %q:\n%s", want, view)
		}
	}

	// u opens the normal review for this entry, with the hold shown.
	model, cmd := pressImageUpdateKey(t, model, "u")
	next, _ := model.Update(cmd())
	model = next.(Model)
	view = ansi.Strip(model.View())
	if len(model.imageUpdates.deployment.plans) != 1 || !strings.Contains(squash(view), "Held by watch introduces 1 critical") || !strings.Contains(squash(view), "CVE-2026-9001 openssl") || !strings.Contains(view, "y deploy reviewed digests") {
		t.Fatalf("review:\n%s", view)
	}
	// Deploying anyway is the unchanged manual path.
	model, cmd = pressImageUpdateKey(t, model, "y")
	result := cmd().(imageDeploymentMsg)
	if result.outcomes[0].Result != imageupdates.Succeeded {
		t.Fatalf("manual deploy: %+v", result.outcomes)
	}
	next, _ = model.Update(result)
	model = next.(Model)
	// The successful deployment of that candidate supersedes the hold.
	next, _ = model.Update(model.loadImageHistory()())
	model = next.(Model)
	if _, held := model.imageHoldRecord(entry.container.DisplayName(), entry.container.Compose.Project, entry.container.Compose.Service, entry.result.Remote.Configuration); held {
		t.Fatal("hold still shown after deploying that candidate")
	}
}

func TestImageUpdatesShowAStandaloneScanUnavailableHold(t *testing.T) {
	model := demoImageUpdateModel(t)
	model.width, model.height = 150, 60
	index, entry := eligibleEntry(t, model, false)
	model.imageUpdates.cursor = index
	model = recordHold(t, model, entry.container, "Scan unavailable: trivy is not installed", imageupdates.HoldDetail{Unavailable: true})
	if view := ansi.Strip(model.View()); !strings.Contains(view, "Held · scan unavailable") {
		t.Fatalf("list:\n%s", view)
	}
	model, _ = pressImageUpdateKey(t, model, "enter")
	view := ansi.Strip(model.View())
	for _, want := range []string{"Workload      " + entry.container.DisplayName(), "Reason        Scan unavailable: trivy is not installed", "tries again on its next check"} {
		if !strings.Contains(squash(view), squash(want)) {
			t.Fatalf("details missing %q:\n%s", want, view)
		}
	}
	// A hold for an older candidate doesn't mark a newer one.
	if _, held := model.imageHoldRecord(entry.container.DisplayName(), "", "", digest.Digest("sha256:"+strings.Repeat("f", 64))); held {
		t.Fatal("hold matched another candidate")
	}
	// History lists it as Held with its reason.
	model, _ = pressImageUpdateKey(t, model, "esc")
	model.imageUpdates.tab, model.imageUpdates.cursor = 4, 0
	if view := ansi.Strip(model.View()); !strings.Contains(view, "Held") || !strings.Contains(view, "Scan unavailable: trivy is not installed") {
		t.Fatalf("history:\n%s", view)
	}
}

func TestHoldCriticalSettingDefaultsOffAndToggles(t *testing.T) {
	model := testModel()
	if model.settings.Security.HoldCriticalUpdates {
		t.Fatal("policy on by default")
	}
	found := false
	for _, row := range model.settingsRows() {
		if row.label == "Hold auto-updates that introduce critical vulnerabilities" {
			found = row.value == "off"
		}
	}
	if !found {
		t.Fatal("setting row missing or not off")
	}
	s := model.settings.Security
	cycleSecuritySetting(&s, holdCriticalLabel, 1)
	if !s.HoldCriticalUpdates {
		t.Fatal("toggle")
	}
	var app appSettings
	app.Security = s
	if !app.persisted().Security.HoldCriticalUpdates {
		t.Fatal("not persisted")
	}
}

// squash collapses whitespace runs; detail lines are word-wrapped, which
// does the same to their column padding.
func squash(s string) string { return strings.Join(strings.Fields(s), " ") }
