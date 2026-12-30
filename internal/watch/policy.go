package watch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	"github.com/allisonhere/whatthedock/internal/notify"
	"github.com/allisonhere/whatthedock/internal/systems"
	"github.com/allisonhere/whatthedock/internal/vulnscan"
)

// The automatic-update vulnerability policy (Settings > Security > Hold
// auto-updates that introduce critical vulnerabilities). With it on, every
// plan an automatic update would deploy is checked first: the running image
// and the exact candidate digest are scanned (or taken from the shared
// report cache while Trivy's database hasn't changed), and compared finding
// by finding. A plan that introduces a critical finding, or that can't be
// fully scanned, is held: it never reaches the deployment engine, so the
// running workload is untouched, and a Held record goes into the update
// history for Image Updates to show. Held plans are judged again on the next
// check, so a temporary scan failure recovers on its own.

// policyScanTimeout bounds one scan during the policy check.
const policyScanTimeout = 15 * time.Minute

// verdict is the policy's decision for one plan.
type verdict struct {
	hold   bool
	reason string
	detail imageupdates.HoldDetail
}

func unavailable(reason string) verdict {
	return verdict{hold: true, reason: "Scan unavailable: " + reason, detail: imageupdates.HoldDetail{Unavailable: true}}
}

// planLabel is how a plan is named in alerts and hold keys: stack/service
// for Compose, the container name otherwise.
func planLabel(plan imageupdates.Plan) string {
	if plan.Project != "" {
		return plan.Project + "/" + plan.Service
	}
	return plan.Name
}

// applyUpdatePolicy returns the plans allowed to deploy and records the
// held ones. With the policy off it returns plans unchanged, scanning
// nothing.
func (w *systemWatcher) applyUpdatePolicy(ctx context.Context, provider app.Provider, settings config.Settings, plans []imageupdates.Plan) []imageupdates.Plan {
	if !settings.Security.HoldCriticalUpdates || len(plans) == 0 {
		return plans
	}
	var scanner vulnscan.Scanner
	var scanErr error
	if settings.Security.ScannerOff() {
		scanErr = errors.New("vulnerability scanning is off (Settings → Security)")
	} else {
		scanner, scanErr = w.deps.Scanner()
	}
	var info vulnscan.Info
	digests := map[string][]string{}
	if scanErr == nil {
		if i, err := scanner.Info(ctx); err == nil {
			info = i
		}
		if images, err := provider.Images(ctx); err == nil {
			for _, img := range images {
				digests[img.ID.ID] = img.RepoDigests
			}
		}
	}
	where := vulnscan.Where{DockerHost: systems.DockerHostFor(w.system), Remote: w.system.Kind == "ssh", Login: w.deps.RegistryLogin}
	ignored := settings.Security.IgnoredSet()

	var pass []imageupdates.Plan
	for _, plan := range plans {
		var v verdict
		if scanErr != nil {
			v = unavailable(scanErr.Error())
		} else {
			v = w.judge(ctx, plan, scanner, info, where, digests[plan.Check.RunningID.String()], ignored)
		}
		if ctx.Err() != nil {
			// The scans were interrupted; that isn't a reason to hold.
			return nil
		}
		key := "hold/" + w.system.ID + "/" + planLabel(plan)
		if !v.hold {
			w.state.forget(key)
			pass = append(pass, plan)
			continue
		}
		w.deps.Log("watch %s: holding the update of %s: %s", w.system.Name, planLabel(plan), v.reason)
		// Record and announce each distinct hold once; an unchanged hold
		// is re-checked every cycle without filling the history.
		if w.state.markNotified(key, plan.Check.Remote.Configuration.String()+"|"+v.reason) {
			record := imageupdates.NewHeldRecord(plan, v.reason, v.detail, w.deps.Now())
			if err := w.deps.History.Save(record); err != nil {
				w.deps.Log("watch %s: saving the hold of %s: %v", w.system.Name, planLabel(plan), err)
			}
			w.notify(ctx, "autoupdate", notify.Message{
				Title:    "Auto-update held: " + planLabel(plan) + " on " + w.system.Name,
				Body:     v.reason + "\nThe running container was left alone. Review it in Image Updates (U).",
				Priority: notify.High, Tags: []string{"warning"},
			})
		}
	}
	w.saveState()
	return pass
}

// judge scans the running image and the exact candidate and compares them.
func (w *systemWatcher) judge(ctx context.Context, plan imageupdates.Plan, scanner vulnscan.Scanner, info vulnscan.Info, where vulnscan.Where, repoDigests []string, ignored map[string]bool) verdict {
	runningID := plan.Check.RunningID.String()
	if runningID == "" {
		return unavailable("the running image's ID is unknown")
	}
	candidateID := plan.Check.Remote.Configuration.String()
	candidate, ok := vulnscan.UpdateTarget(plan.Check.Reference.RepositoryName(), plan.Check.Remote.PlatformManifest.String(), candidateID, plan.Check.OriginalReference+" (update)", where.Login)
	if !ok || plan.Check.Reference.Repository == "" {
		return unavailable("the exact candidate digest is unknown, so it can't be scanned")
	}

	scanCurrent := func(ctx context.Context) (vulnscan.Report, error) {
		img := vulnscan.Image{ID: runningID, Name: plan.Check.OriginalReference, RepoDigests: repoDigests, Platform: vulnscan.PlatformName(plan.Check.Platform)}
		return vulnscan.ScanImage(ctx, scanner, vulnscan.Targets(img, where), nil)
	}
	// The candidate is scanned only as the exact digest that would be
	// deployed; there's no fallback to anything else.
	scanNext := func(ctx context.Context) (vulnscan.Report, error) { return scanner.Scan(ctx, candidate, nil) }
	currentFailed := func(err error) verdict { return unavailable("scanning the running image failed: " + err.Error()) }
	nextFailed := func(err error) verdict {
		return unavailable("scanning candidate " + shortDigest(plan.Check.Remote.PlatformManifest.String()) + " failed: " + err.Error())
	}

	current, err := w.report(ctx, info, runningID, false, scanCurrent)
	if err != nil {
		return currentFailed(err)
	}
	next, err := w.report(ctx, info, candidateID, false, scanNext)
	if err != nil {
		return nextFailed(err)
	}
	// Both sides must come from the same vulnerability database: a scan can
	// refresh Trivy's database, which would leave a cached report on the
	// other side comparing old data with new. Rescan the older side.
	if !current.DBUpdated.IsZero() && !next.DBUpdated.IsZero() && !current.DBUpdated.Equal(next.DBUpdated) {
		if current.DBUpdated.Before(next.DBUpdated) {
			current, err = w.report(ctx, info, runningID, true, scanCurrent)
			if err != nil {
				return currentFailed(err)
			}
		} else {
			next, err = w.report(ctx, info, candidateID, true, scanNext)
			if err != nil {
				return nextFailed(err)
			}
		}
		if !current.DBUpdated.Equal(next.DBUpdated) {
			return unavailable("the two scans used different vulnerability databases; trying again next check")
		}
	}

	introduced := vulnscan.CriticalIntroduced(current.Findings, next.Findings, ignored)
	if len(introduced) == 0 {
		return verdict{}
	}
	detail := imageupdates.HoldDetail{}
	var names []string
	for _, c := range introduced {
		f := imageupdates.HoldFinding{ID: c.ID, Package: c.Package, Installed: c.Installed, Fixed: c.FixedFor()}
		if c.Escalated {
			f.From = c.From.String()
		}
		detail.Findings = append(detail.Findings, f)
		names = append(names, c.ID+" ("+c.Package+")")
	}
	shown := names
	if len(shown) > 3 {
		shown = append(append([]string(nil), shown[:3]...), fmt.Sprintf("+%d more", len(names)-3))
	}
	word := "vulnerability"
	if len(introduced) > 1 {
		word = "vulnerabilities"
	}
	return verdict{hold: true, reason: fmt.Sprintf("introduces %d critical %s: %s", len(introduced), word, strings.Join(shown, ", ")), detail: detail}
}

// report returns a current cached report for imageID, or scans and caches
// one (always, with force). A report made with an older vulnerability
// database than info's is rescanned.
func (w *systemWatcher) report(ctx context.Context, info vulnscan.Info, imageID string, force bool, scan func(context.Context) (vulnscan.Report, error)) (vulnscan.Report, error) {
	if r, ok := w.deps.VulnCache.Get(imageID); ok && !force && !r.Stale(info.DBUpdated) {
		return r, nil
	}
	scanCtx, cancel := context.WithTimeout(ctx, policyScanTimeout)
	defer cancel()
	r, err := scan(scanCtx)
	if err != nil {
		return vulnscan.Report{}, err
	}
	r.ImageID = imageID
	_ = w.deps.VulnCache.Put(r)
	return r, nil
}

func shortDigest(d string) string {
	if len(d) > 19 {
		return d[:19] + "…"
	}
	return d
}
