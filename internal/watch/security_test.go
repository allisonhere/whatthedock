package watch

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/vulnscan"
)

func (f *fakeProvider) Images(context.Context) ([]domain.Image, error) { return nil, nil }

type fakeScanner struct {
	findings map[string][]vulnscan.Finding // by image ID
	scans    int
}

func (s *fakeScanner) Info(context.Context) (vulnscan.Info, error) {
	return vulnscan.Info{Version: "1", DBUpdated: time.Now().Add(-time.Hour)}, nil
}

func (s *fakeScanner) Scan(_ context.Context, t vulnscan.Target, _ func(vulnscan.Progress)) (vulnscan.Report, error) {
	s.scans++
	return vulnscan.Report{ImageID: t.ImageID, Image: t.Image, ScannedAt: time.Now(), DBUpdated: time.Now().Add(-time.Hour), Findings: s.findings[t.ImageID]}, nil
}

func TestSecurityRoundAlertsNewFindingsOnce(t *testing.T) {
	web := domain.Container{ID: domain.ResourceID{Host: "local", ID: "w"}, Name: "web", Image: "nginx:1", ImageID: "sha256:aa", State: domain.StateRunning}
	web2 := web
	web2.ID.ID, web2.Name = "w2", "web2"
	off := domain.Container{ID: domain.ResourceID{Host: "local", ID: "o"}, Name: "old", Image: "old:1", ImageID: "sha256:bb", State: domain.StateExited}
	provider := &fakeProvider{containers: []domain.Container{web, web2, off}}
	var settings config.Settings
	settings.Security.Alert = "critical"
	settings.Security.Ignored = "CVE-IGNORED"
	out := &sink{}
	w := testWatcher(t, settings, out)
	scanner := &fakeScanner{findings: map[string][]vulnscan.Finding{
		"sha256:aa": {
			{ID: "CVE-1", Severity: vulnscan.SeverityCritical, Package: "openssl", Fixed: "2"},
			{ID: "CVE-2", Severity: vulnscan.SeverityHigh, Package: "zlib"},
			{ID: "CVE-IGNORED", Severity: vulnscan.SeverityCritical, Package: "curl"},
		},
		"sha256:bb": {{ID: "CVE-9", Severity: vulnscan.SeverityCritical, Package: "x"}},
	}}
	w.deps.Scanner = func() (vulnscan.Scanner, error) { return scanner, nil }
	w.deps.VulnCache = vulnscan.NewCache("")

	w.scanRunning(context.Background(), provider)
	got := out.kinds()["security"]
	if len(got) != 1 || !strings.Contains(got[0].Title, "1 new critical vulnerability on local") {
		t.Fatalf("alerts %+v", got)
	}
	if body := got[0].Body; !strings.Contains(body, "nginx:1 (web, web2): CVE-1") || strings.Contains(body, "CVE-2") || strings.Contains(body, "CVE-IGNORED") || strings.Contains(body, "CVE-9") {
		t.Fatalf("body %q", body)
	}
	if scanner.scans != 1 {
		t.Fatalf("scans %d, want one per running image", scanner.scans)
	}

	// Same findings again: cached report, no new alert.
	w.scanRunning(context.Background(), provider)
	if n := len(out.kinds()["security"]); n != 1 || scanner.scans != 1 {
		t.Fatalf("repeat round: %d alerts, %d scans", n, scanner.scans)
	}

	// A new critical finding after a rescan is announced on its own.
	scanner.findings["sha256:aa"] = append(scanner.findings["sha256:aa"], vulnscan.Finding{ID: "CVE-3", Severity: vulnscan.SeverityCritical, Package: "glibc"})
	w.deps.VulnCache = vulnscan.NewCache("")
	w.scanRunning(context.Background(), provider)
	got = out.kinds()["security"]
	if len(got) != 2 || !strings.Contains(got[1].Body, "CVE-3") || strings.Contains(got[1].Body, "CVE-1") {
		t.Fatalf("second alert %+v", got)
	}
}

func TestSecurityRoundOffOrNoScanner(t *testing.T) {
	provider := &fakeProvider{containers: []domain.Container{{ID: domain.ResourceID{ID: "w"}, ImageID: "sha256:aa", State: domain.StateRunning}}}
	out := &sink{}
	w := testWatcher(t, config.Settings{}, out)
	called := false
	w.deps.Scanner = func() (vulnscan.Scanner, error) { called = true; return nil, errors.New("no") }
	w.scanRunning(context.Background(), provider)
	if called {
		t.Fatal("scanned with alerts off")
	}
	var settings config.Settings
	settings.Security.Alert = "high"
	logs := 0
	w = testWatcher(t, settings, out)
	w.deps.Log = func(string, ...any) { logs++ }
	w.deps.Scanner = func() (vulnscan.Scanner, error) { return nil, vulnscan.ErrNoScanner }
	w.scanRunning(context.Background(), provider)
	w.scanRunning(context.Background(), provider)
	if logs != 1 || len(out.kinds()["security"]) != 0 {
		t.Fatalf("logs %d alerts %v", logs, out.kinds())
	}
}

func TestNewFindingsForgetsResolvedIDs(t *testing.T) {
	s, _ := loadState("")
	if got := s.newFindings("k", []string{"B", "A", "A"}); strings.Join(got, ",") != "A,B" {
		t.Fatalf("%v", got)
	}
	if got := s.newFindings("k", []string{"A"}); len(got) != 0 {
		t.Fatalf("%v", got)
	}
	if got := s.newFindings("k", []string{"A", "B"}); strings.Join(got, ",") != "B" {
		t.Fatalf("returning ID not announced: %v", got)
	}
	s.newFindings("k", nil)
	if _, ok := s.Findings["k"]; ok {
		t.Fatal("empty set kept")
	}
}
