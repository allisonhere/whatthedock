package ui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	"github.com/allisonhere/whatthedock/internal/registry"
	"github.com/allisonhere/whatthedock/internal/vulnscan"
)

// Image Updates and scanning: V on an available update scans the exact
// digest the update would deploy, straight from the registry, and compares
// it with the running image: "fixes 2 critical · 5 high". The candidate's
// report is cached under its configuration digest, which is the image ID it
// will have once pulled, so after deploying the new container's report is
// already there.

// updateCandidateJob is the scan of an update's target image.
func (m Model) updateCandidateJob(result imageupdates.Result) (vulnJob, bool) {
	if !result.Eligible() || result.Remote.Configuration == "" {
		return vulnJob{}, false
	}
	key := result.Remote.Configuration.String()
	label := result.OriginalReference + " (update)"
	if result.State == imageupdates.Downloaded && result.LocalID == result.Remote.Configuration {
		where := m.vulnWhere()
		return vulnJob{key: key, label: label, targets: []vulnscan.Target{{Ref: key, Source: vulnscan.SourceDaemon, DockerHost: where.DockerHost, Image: label, ImageID: key}}}, true
	}
	manifest := result.Remote.PlatformManifest
	if manifest == "" {
		manifest = result.Remote.Root
	}
	if manifest == "" || result.Reference.Repository == "" {
		return vulnJob{}, false
	}
	target := vulnscan.Target{Ref: result.Reference.RepositoryName() + "@" + manifest.String(), Source: vulnscan.SourceRegistry, Image: label, ImageID: key}
	if m.registryLogin != nil {
		if user, pass, ok := m.registryLogin(registry.LoginHost(result.Reference.Host)); ok {
			target.Username, target.Password = user, pass
		}
	}
	return vulnJob{key: key, label: label, targets: []vulnscan.Target{target}}, true
}

// scanUpdateCmd scans a container's running image and its update.
func (m *Model) scanUpdateCmd(ctr domain.Container, result imageupdates.Result) tea.Cmd {
	if m.settings.Security.ScannerOff() {
		m.status, m.statusErr = "security: scanning is off (Settings → Security)", true
		return nil
	}
	m.ensureVulnScanner()
	if m.vulns.scanner == nil {
		m.status, m.statusErr = "security: install Trivy to scan images (V shows how)", true
		return nil
	}
	var cmds []tea.Cmd
	if job, ok := m.updateCandidateJob(result); ok {
		if _, cached := m.vulnReport(job.key); !cached {
			if running, queued := m.vulnScanning(job.key); !running && !queued {
				delete(m.vulns.failed, job.key)
				cmds = append(cmds, m.enqueueVulnJobs([]vulnJob{job}, true))
			}
		}
	} else {
		m.status, m.statusErr = "security: only an available update can be scanned", true
	}
	if r, ok := m.vulnReport(ctr.ImageID); !ok || m.vulnStale(r) {
		cmds = append(cmds, m.scanContainersCmd([]domain.Container{ctr}, true, false))
	}
	return tea.Batch(cmds...)
}

// vulnUpdateSummary compares a running image with its update, by ID.
// ok is false until both have been scanned.
func (m Model) vulnUpdateSummary(currentID, candidateID string) (string, bool) {
	current, ok1 := m.vulnReport(currentID)
	next, ok2 := m.vulnReport(candidateID)
	if !ok1 || !ok2 {
		return "", false
	}
	d := vulnscan.Compare(m.vulnVisible(current.Findings), m.vulnVisible(next.Findings), nil)
	var parts []string
	if d.Fixed.Total() > 0 {
		parts = append(parts, "fixes "+d.Fixed.Summary())
	}
	if d.Added.Total() > 0 {
		parts = append(parts, "adds "+d.Added.Summary())
	}
	if len(parts) == 0 {
		return "no change in known vulnerabilities (" + m.vulnCounts(next).Summary() + ")", true
	}
	return strings.Join(parts, "; "), true
}

// vulnUpdateDetail is the Security line in an update's details.
func (m Model) vulnUpdateDetail(entry imageUpdateEntry) string {
	const label = "Security      "
	if m.settings.Security.ScannerOff() || !entry.result.Eligible() || entry.result.Remote.Configuration == "" {
		return ""
	}
	key := entry.result.Remote.Configuration.String()
	if summary, ok := m.vulnUpdateSummary(entry.container.ImageID, key); ok {
		return label + summary
	}
	if running, queued := m.vulnScanning(key); running || queued {
		return label + "scanning the update…"
	}
	if running, queued := m.vulnScanning(entry.container.ImageID); running || queued {
		return label + "scanning the running image…"
	}
	if msg := m.vulns.failed[key]; msg != "" {
		return label + "scan failed: " + msg
	}
	return label + "V scans the update for vulnerabilities"
}

// vulnPlanDetail is the Security line in the deploy review.
func (m Model) vulnPlanDetail(plan imageupdates.Plan) string {
	if plan.Check.Remote.Configuration == "" || plan.Check.RunningID == "" {
		return ""
	}
	if summary, ok := m.vulnUpdateSummary(plan.Check.RunningID.String(), plan.Check.Remote.Configuration.String()); ok {
		return "  Security  " + summary
	}
	return ""
}
