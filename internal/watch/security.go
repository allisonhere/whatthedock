package watch

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/notify"
	"github.com/allisonhere/whatthedock/internal/systems"
	"github.com/allisonhere/whatthedock/internal/ui"
	"github.com/allisonhere/whatthedock/internal/vulnscan"
)

// Security alerts: with Settings > Security > Security alerts on, the
// watcher scans each running image once a day (reusing a report while
// Trivy's database hasn't changed) and sends one notification per round for
// findings at the chosen severity that it hasn't announced before.

// securityScanEvery is how often running images are rescanned.
const securityScanEvery = 24 * time.Hour

// alertThreshold is the lowest severity alerted on; ok is false when
// alerts are off.
func alertThreshold(s config.SecuritySettings) (vulnscan.Severity, bool) {
	if s.ScannerOff() {
		return 0, false
	}
	switch s.Alert {
	case "critical":
		return vulnscan.SeverityCritical, true
	case "high":
		return vulnscan.SeverityHigh, true
	}
	return 0, false
}

// defaultScanner finds Trivy when the watcher starts a round.
func defaultScanner() (vulnscan.Scanner, error) {
	t, err := vulnscan.FindTrivy()
	if err != nil {
		return nil, err
	}
	return t, nil
}

// scanRunning scans the running containers' images, one per image ID.
func (w *systemWatcher) scanRunning(ctx context.Context, provider app.Provider) {
	settings := w.settings()
	threshold, on := alertThreshold(settings.Security)
	if !on {
		return
	}
	scanner, err := w.deps.Scanner()
	if err != nil {
		if !w.scannerMissingLogged {
			w.scannerMissingLogged = true
			w.deps.Log("watch %s: security alerts are on, but %v", w.system.Name, err)
		}
		return
	}
	snapshot, err := provider.Snapshot(ctx)
	if err != nil {
		w.deps.Log("watch %s: snapshot: %v", w.system.Name, err)
		return
	}
	images, _ := provider.Images(ctx)
	digests := map[string][]string{}
	for _, img := range images {
		digests[img.ID.ID] = img.RepoDigests
	}
	byImage := map[string][]domain.Container{}
	var order []string
	for _, ctr := range Containers(snapshot) {
		if ctr.ImageID == "" || ctr.State != domain.StateRunning {
			continue
		}
		if _, seen := byImage[ctr.ImageID]; !seen {
			order = append(order, ctr.ImageID)
		}
		byImage[ctr.ImageID] = append(byImage[ctr.ImageID], ctr)
	}
	var info vulnscan.Info
	if i, err := scanner.Info(ctx); err == nil {
		info = i
	}
	where := vulnscan.Where{DockerHost: systems.DockerHostFor(w.system), Remote: w.system.Kind == "ssh", Login: w.deps.RegistryLogin}
	cache := w.deps.VulnCache
	ignored := settings.Security.IgnoredSet()

	var lines []string
	newTotal := 0
	for _, id := range order {
		ctrs := byImage[id]
		report, ok := cache.Get(id)
		if !ok || report.Stale(info.DBUpdated) || w.deps.Now().Sub(report.ScannedAt) > securityScanEvery {
			img := vulnscan.Image{ID: id, Name: ctrs[0].Image, RepoDigests: digests[id]}
			scanCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
			if where.Remote {
				img.Platform = ui.ScanPlatform(scanCtx, provider, ctrs[0].ID)
			}
			fresh, err := vulnscan.ScanImage(scanCtx, scanner, vulnscan.Targets(img, where), nil)
			cancel()
			if err != nil {
				w.deps.Log("watch %s: scanning %s: %v", w.system.Name, img.Name, err)
				continue
			}
			if fresh.ImageID == "" {
				fresh.ImageID = id
			}
			if fresh.Image == "" {
				fresh.Image = img.Name
			}
			_ = cache.Put(fresh)
			report = fresh
		}
		var ids []string
		fixable := 0
		for _, f := range report.Findings {
			if f.Severity < threshold || ignored[f.ID] || ignored[f.Key()] || settings.Security.HideUnfixed && !f.Fixable() {
				continue
			}
			ids = append(ids, f.ID)
			if f.Fixable() {
				fixable++
			}
		}
		fresh := w.state.newFindings(w.system.ID+"/vuln/"+id, ids)
		if len(fresh) == 0 {
			continue
		}
		newTotal += len(fresh)
		names := make([]string, 0, len(ctrs))
		for _, c := range ctrs {
			names = append(names, c.DisplayName())
		}
		shown := fresh
		if len(shown) > 5 {
			shown = append(append([]string(nil), shown[:5]...), fmt.Sprintf("+%d more", len(fresh)-5))
		}
		lines = append(lines, fmt.Sprintf("%s (%s): %s", report.Image, strings.Join(names, ", "), strings.Join(shown, ", ")))
	}
	w.saveState()
	if len(lines) == 0 {
		return
	}
	word := "critical"
	if threshold == vulnscan.SeverityHigh {
		word = "high or critical"
	}
	title := fmt.Sprintf("%d new %s vulnerabilit%s on %s", newTotal, word, map[bool]string{true: "y", false: "ies"}[newTotal == 1], w.system.Name)
	w.notify(ctx, "security", notify.Message{Title: title, Body: strings.Join(lines, "\n"), Priority: notify.High, Tags: []string{"warning"}})
}

// newFindings records ids for key and returns the ones not recorded before.
// IDs that went away are forgotten, so one that comes back is announced.
func (s *state) newFindings(key string, ids []string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Findings == nil {
		s.Findings = map[string][]string{}
	}
	before := map[string]bool{}
	for _, id := range s.Findings[key] {
		before[id] = true
	}
	uniq := map[string]bool{}
	var fresh, all []string
	for _, id := range ids {
		if uniq[id] {
			continue
		}
		uniq[id] = true
		all = append(all, id)
		if !before[id] {
			fresh = append(fresh, id)
		}
	}
	sort.Strings(all)
	sort.Strings(fresh)
	if len(all) == 0 {
		delete(s.Findings, key)
	} else {
		s.Findings[key] = all
	}
	return fresh
}

func defaultVulnCache(settingsPath string) *vulnscan.Cache {
	return vulnscan.NewCache(ui.VulnCacheDir(settingsPath))
}
