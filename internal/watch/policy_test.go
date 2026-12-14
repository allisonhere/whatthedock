package watch

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opencontainers/go-digest"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	"github.com/allisonhere/whatthedock/internal/registry"
	"github.com/allisonhere/whatthedock/internal/vulnscan"
)

// The policy is exercised through checkImages, the entry point the watch
// loop uses, with a stand-in Deploy: whatever reaches Deploy is what would
// be pulled and recreated.

func hexDigest(c byte) digest.Digest { return digest.Digest("sha256:" + strings.Repeat(string(c), 64)) }

type policyImage struct {
	running, candidate, manifest digest.Digest
}

var (
	webImage = policyImage{running: hexDigest('1'), candidate: hexDigest('2'), manifest: hexDigest('3')}
	dbImage  = policyImage{running: hexDigest('4'), candidate: hexDigest('5'), manifest: hexDigest('6')}
)

func policyContainers() (web, db domain.Container) {
	web = domain.Container{ID: domain.ResourceID{Host: "local", ID: "w"}, Name: "web", Image: "nginx:1", ImageID: webImage.running.String(), State: domain.StateRunning}
	db = domain.Container{ID: domain.ResourceID{Host: "local", ID: "d"}, Name: "app-db-1", Image: "postgres:16", ImageID: dbImage.running.String(), State: domain.StateRunning,
		Compose: domain.ComposeRef{Project: "app", Service: "db", ContainerNumber: "1"}}
	return
}

func availableUpdate(ctr domain.Container, img policyImage, repo string) imageupdates.Result {
	return imageupdates.Result{
		Container: ctr.ID, State: imageupdates.Available, OriginalReference: ctr.Image,
		Reference: registry.Reference{Host: "docker.io", Repository: repo, Tag: "latest"},
		RunningID: img.running,
		Remote:    registry.Manifest{PlatformManifest: img.manifest, Configuration: img.candidate},
	}
}

// policyScanner answers scans by image ID; errs fail a scan by its Ref.
type policyScanner struct {
	mu       sync.Mutex
	findings map[string][]vulnscan.Finding
	errs     map[string]error
	refs     []string
}

func (s *policyScanner) Info(context.Context) (vulnscan.Info, error) {
	return vulnscan.Info{Version: "1", DBUpdated: time.Now().Add(-time.Hour)}, nil
}

func (s *policyScanner) Scan(_ context.Context, t vulnscan.Target, _ func(string)) (vulnscan.Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refs = append(s.refs, t.Ref)
	if err := s.errs[t.Ref]; err != nil {
		return vulnscan.Report{}, err
	}
	return vulnscan.Report{ImageID: t.ImageID, ScannedAt: time.Now(), DBUpdated: time.Now().Add(-time.Hour), Findings: s.findings[t.ImageID]}, nil
}

type policyRig struct {
	w        *systemWatcher
	provider *fakeProvider
	scanner  *policyScanner
	out      *sink
	deployed [][]string // plan labels per Deploy call
	check    func(context.Context, app.Provider, []domain.Container, imageupdates.Options) map[domain.ResourceID]imageupdates.Result
}

func newPolicyRig(t *testing.T, hold bool) *policyRig {
	t.Helper()
	web, db := policyContainers()
	var settings config.Settings
	settings.ImageUpdates.AutoUpdateContainers = "local/web local/app-db-1"
	settings.Security.HoldCriticalUpdates = hold
	rig := &policyRig{provider: &fakeProvider{containers: []domain.Container{web, db}}, scanner: &policyScanner{findings: map[string][]vulnscan.Finding{}, errs: map[string]error{}}, out: &sink{}}
	rig.w = testWatcher(t, settings, rig.out)
	rig.w.deps.Scanner = func() (vulnscan.Scanner, error) { return rig.scanner, nil }
	rig.w.deps.VulnCache = vulnscan.NewCache("")
	rig.w.deps.RegistryLogin = func(string) (string, string, bool) { return "", "", false }
	rig.w.deps.Deploy = func(_ context.Context, _ app.Provider, _ config.System, _ config.Settings, plans []imageupdates.Plan) []imageupdates.Record {
		var labels []string
		var records []imageupdates.Record
		for _, p := range plans {
			labels = append(labels, planLabel(p))
			records = append(records, imageupdates.Record{Plan: p, Result: imageupdates.Succeeded})
		}
		rig.deployed = append(rig.deployed, labels)
		return records
	}
	rig.check = func(context.Context, app.Provider, []domain.Container, imageupdates.Options) map[domain.ResourceID]imageupdates.Result {
		return map[domain.ResourceID]imageupdates.Result{
			web.ID: availableUpdate(web, webImage, "library/nginx"),
			db.ID:  availableUpdate(db, dbImage, "library/postgres"),
		}
	}
	return rig
}

func (r *policyRig) run() { r.w.checkImages(context.Background(), r.provider, r.check) }

// lastDeployed is the plans the latest cycle sent to Deploy.
func (r *policyRig) lastDeployed() string {
	if len(r.deployed) == 0 {
		return "(not called)"
	}
	return strings.Join(r.deployed[len(r.deployed)-1], ",")
}

func (r *policyRig) held(t *testing.T) []imageupdates.Record {
	t.Helper()
	records, err := r.w.deps.History.History()
	if err != nil {
		t.Fatal(err)
	}
	var out []imageupdates.Record
	for _, rec := range records {
		if rec.Result == imageupdates.Held {
			out = append(out, rec)
		}
	}
	return out
}

func lows(n int) []vulnscan.Finding {
	var out []vulnscan.Finding
	for i := 0; i < n; i++ {
		out = append(out, vulnscan.Finding{ID: "CVE-2026-10" + string(rune('0'+i)), Package: "pkg" + string(rune('a'+i)), Severity: vulnscan.SeverityLow, Fixed: "2"})
	}
	return out
}

func TestPolicyHoldsStandaloneUpdateThatAddsACritical(t *testing.T) {
	rig := newPolicyRig(t, true)
	// The update fixes five lows but adds one critical: still held.
	rig.scanner.findings[webImage.running.String()] = lows(5)
	rig.scanner.findings[webImage.candidate.String()] = []vulnscan.Finding{{ID: "CVE-2026-9001", Package: "openssl", Installed: "3.0", Fixed: "3.1", Severity: vulnscan.SeverityCritical}}
	rig.run()

	if got := rig.lastDeployed(); got != "app/db" {
		t.Fatalf("deployed %q, want only the clean Compose service", got)
	}
	held := rig.held(t)
	if len(held) != 1 {
		t.Fatalf("held records %+v", held)
	}
	rec := held[0]
	if rec.Plan.Name != "web" || rec.Target != webImage.candidate || rec.Hold == nil || rec.Hold.Unavailable {
		t.Fatalf("record %+v hold %+v", rec, rec.Hold)
	}
	if len(rec.Hold.Findings) != 1 || rec.Hold.Findings[0].ID != "CVE-2026-9001" || rec.Hold.Findings[0].Package != "openssl" || rec.Hold.Findings[0].From != "" {
		t.Fatalf("findings %+v", rec.Hold.Findings)
	}
	if !strings.Contains(rec.Failure, "introduces 1 critical vulnerability: CVE-2026-9001 (openssl)") {
		t.Fatalf("reason %q", rec.Failure)
	}
	// The exact candidate digest was scanned from the registry.
	want := "docker.io/library/nginx@" + webImage.manifest.String()
	found := false
	for _, ref := range rig.scanner.refs {
		found = found || ref == want
	}
	if !found {
		t.Fatalf("candidate %s not scanned: %v", want, rig.scanner.refs)
	}
	alerts := rig.out.kinds()["autoupdate"]
	if len(alerts) == 0 || !strings.Contains(alerts[0].Title, "Auto-update held: web on local") {
		t.Fatalf("alerts %+v", alerts)
	}
}

func TestPolicyHoldsComposeServiceWhenAFindingBecomesCritical(t *testing.T) {
	rig := newPolicyRig(t, true)
	rig.scanner.findings[dbImage.running.String()] = []vulnscan.Finding{{ID: "CVE-2026-7000", Package: "libpq", Installed: "16.1", Severity: vulnscan.SeverityHigh}}
	rig.scanner.findings[dbImage.candidate.String()] = []vulnscan.Finding{{ID: "CVE-2026-7000", Package: "libpq", Installed: "16.2", Severity: vulnscan.SeverityCritical}}
	rig.run()
	if got := rig.lastDeployed(); got != "web" {
		t.Fatalf("deployed %q, want only web", got)
	}
	held := rig.held(t)
	if len(held) != 1 || held[0].Plan.Project != "app" || held[0].Plan.Service != "db" {
		t.Fatalf("held %+v", held)
	}
	if f := held[0].Hold.Findings; len(f) != 1 || f[0].ID != "CVE-2026-7000" || f[0].From != "high" {
		t.Fatalf("findings %+v", f)
	}
}

func TestPolicyLetsUnchangedCriticalFindingsThrough(t *testing.T) {
	rig := newPolicyRig(t, true)
	crit := []vulnscan.Finding{{ID: "CVE-2026-5000", Package: "glibc", Severity: vulnscan.SeverityCritical}}
	rig.scanner.findings[webImage.running.String()] = crit
	rig.scanner.findings[webImage.candidate.String()] = append(append([]vulnscan.Finding(nil), crit...), vulnscan.Finding{ID: "CVE-2026-5001", Package: "zlib", Severity: vulnscan.SeverityHigh})
	rig.run()
	if got := rig.lastDeployed(); got != "app/db,web" {
		t.Fatalf("deployed %q", got)
	}
	if held := rig.held(t); len(held) != 0 {
		t.Fatalf("held %+v", held)
	}
}

func TestPolicyHoldsWhenTheCandidateScanFailsAndRetriesNextCycle(t *testing.T) {
	rig := newPolicyRig(t, true)
	candidate := "docker.io/library/nginx@" + webImage.manifest.String()
	rig.scanner.errs[candidate] = &vulnscan.ScanError{Message: "the registry needs a login for this image", Auth: true}
	rig.run()
	if got := rig.lastDeployed(); got != "app/db" {
		t.Fatalf("first cycle deployed %q", got)
	}
	held := rig.held(t)
	if len(held) != 1 || !held[0].Hold.Unavailable || !strings.HasPrefix(held[0].Failure, "Scan unavailable: ") || !strings.Contains(held[0].Failure, "needs a login") {
		t.Fatalf("held %+v", held)
	}
	// Still failing: re-checked, but not recorded or announced again.
	rig.run()
	if len(rig.held(t)) != 1 || len(rig.out.kinds()["autoupdate"]) != 3 { // hold + two db deploys
		t.Fatalf("repeat hold recorded again: %d records, %d alerts", len(rig.held(t)), len(rig.out.kinds()["autoupdate"]))
	}
	// The registry recovers: the next cycle deploys.
	delete(rig.scanner.errs, candidate)
	rig.run()
	if got := rig.lastDeployed(); got != "app/db,web" {
		t.Fatalf("after recovery deployed %q", got)
	}
}

func TestPolicyHoldsEverythingWhenTrivyIsMissing(t *testing.T) {
	rig := newPolicyRig(t, true)
	rig.w.deps.Scanner = func() (vulnscan.Scanner, error) { return nil, vulnscan.ErrNoScanner }
	rig.run()
	if len(rig.deployed) != 0 {
		t.Fatalf("deployed %v", rig.deployed)
	}
	held := rig.held(t)
	if len(held) != 2 {
		t.Fatalf("held %d", len(held))
	}
	for _, rec := range held {
		if rec.Failure != "Scan unavailable: trivy is not installed" || !rec.Hold.Unavailable {
			t.Fatalf("record %q %+v", rec.Failure, rec.Hold)
		}
	}
}

func TestPolicyHoldsWhenTheExactCandidateIsUnknown(t *testing.T) {
	rig := newPolicyRig(t, true)
	web, db := policyContainers()
	rig.check = func(context.Context, app.Provider, []domain.Container, imageupdates.Options) map[domain.ResourceID]imageupdates.Result {
		r := availableUpdate(web, webImage, "library/nginx")
		r.Remote.PlatformManifest = ""
		return map[domain.ResourceID]imageupdates.Result{web.ID: r, db.ID: availableUpdate(db, dbImage, "library/postgres")}
	}
	rig.run()
	if got := rig.lastDeployed(); got != "app/db" {
		t.Fatalf("deployed %q", got)
	}
	if held := rig.held(t); len(held) != 1 || !strings.Contains(held[0].Failure, "exact candidate digest is unknown") {
		t.Fatalf("held %+v", held)
	}
}

func TestPolicyOffDeploysWithoutScanning(t *testing.T) {
	rig := newPolicyRig(t, false)
	asked := false
	rig.w.deps.Scanner = func() (vulnscan.Scanner, error) { asked = true; return nil, errors.New("unused") }
	rig.scanner.findings[webImage.candidate.String()] = []vulnscan.Finding{{ID: "CVE-1", Package: "x", Severity: vulnscan.SeverityCritical}}
	rig.run()
	if asked || len(rig.scanner.refs) != 0 {
		t.Fatal("scanned with the policy off")
	}
	if got := rig.lastDeployed(); got != "app/db,web" {
		t.Fatalf("deployed %q", got)
	}
	if held := rig.held(t); len(held) != 0 {
		t.Fatalf("held %+v", held)
	}
}

func TestPolicyIgnoredIDsDontHold(t *testing.T) {
	rig := newPolicyRig(t, true)
	settings, _ := rig.w.deps.LoadSettings("")
	settings.Security.Ignored = "CVE-2026-9001"
	rig.w.deps.LoadSettings = func(string) (config.Settings, error) { return settings, nil }
	rig.scanner.findings[webImage.candidate.String()] = []vulnscan.Finding{{ID: "CVE-2026-9001", Package: "openssl", Severity: vulnscan.SeverityCritical}}
	rig.run()
	if got := rig.lastDeployed(); got != "app/db,web" {
		t.Fatalf("deployed %q", got)
	}
}
