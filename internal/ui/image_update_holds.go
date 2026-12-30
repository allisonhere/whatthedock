package ui

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	"github.com/opencontainers/go-digest"
)

// Updates held by `whatthedock watch`'s vulnerability policy (Settings >
// Security). watch writes a Held record to the update history; Image Updates
// shows it on the matching entry, in its details, and in the deploy review,
// where deploying anyway works exactly as before.

// loadImageHolds reads the update history for the holds it carries. It's
// read-only: retained-image cleanup stays with the History view
// (loadImageHistory).
func (m Model) loadImageHolds() tea.Cmd {
	store, epoch := m.imageUpdateStore(), m.systemEpoch
	return func() tea.Msg {
		records, err := store.History()
		for i := range records {
			records[i].Plan.Data = nil
		}
		return imageUpdateHistoryMsg{epoch, records, err}
	}
}

// imageHoldRecord returns the Held record for a workload's candidate, if
// the latest history record for that workload and candidate is a hold. A
// later successful (or failed) deployment of the same candidate supersedes
// it.
func (m Model) imageHoldRecord(name, project, service string, target digest.Digest) (imageupdates.Record, bool) {
	if target == "" {
		return imageupdates.Record{}, false
	}
	key := m.imageSystemKey()
	for _, record := range m.imageUpdates.history { // newest first
		p := record.Plan
		if p.System != key || !record.ForCandidate(target) {
			continue
		}
		if project != "" {
			if p.Project != project || p.Service != service {
				continue
			}
		} else if p.Project != "" || p.Name != name {
			continue
		}
		return record, record.Result == imageupdates.Held
	}
	return imageupdates.Record{}, false
}

func (m Model) imageHoldFor(ctr domain.Container, result imageupdates.Result) (imageupdates.Record, bool) {
	if !result.Eligible() {
		return imageupdates.Record{}, false
	}
	return m.imageHoldRecord(ctr.DisplayName(), ctr.Compose.Project, ctr.Compose.Service, result.Remote.Configuration)
}

func (m Model) imageHoldForPlan(plan imageupdates.Plan) (imageupdates.Record, bool) {
	return m.imageHoldRecord(plan.Name, plan.Project, plan.Service, plan.Check.Remote.Configuration)
}

// imageHoldStatus is the Status column for a held entry.
func imageHoldStatus(record imageupdates.Record) string {
	if record.Hold != nil && record.Hold.Unavailable {
		return "Held · scan unavailable"
	}
	return "Held · new critical"
}

// imageHoldWorkload is "stack/service" or the container name.
func imageHoldWorkload(plan imageupdates.Plan) string {
	if plan.Project != "" {
		return plan.Project + "/" + plan.Service + " (Compose service)"
	}
	return plan.Name
}

// imageHoldFindingLines lists the critical findings behind a hold.
func imageHoldFindingLines(record imageupdates.Record, indent string) []string {
	if record.Hold == nil {
		return nil
	}
	var rows []string
	for _, f := range record.Hold.Findings {
		line := indent + f.ID + "  " + f.Package
		if f.Installed != "" || f.Fixed != "" {
			line += "  " + emptyAs(f.Installed, "?") + " → " + emptyAs(f.Fixed, "no fix")
		}
		if f.From != "" {
			line += "  (was " + f.From + ")"
		} else {
			line += "  (new)"
		}
		rows = append(rows, line)
	}
	return rows
}

// imageHoldDetails is the hold section of an entry's details.
func imageHoldDetails(record imageupdates.Record) []string {
	plan := record.Plan
	rows := []string{"",
		"Held by whatthedock watch · " + record.Time.Local().Format(time.DateTime),
		"Host          " + emptyAs(plan.SystemName, plan.System),
		"Workload      " + imageHoldWorkload(plan),
		"Candidate     " + plan.Check.Remote.PlatformManifest.String(),
		"Candidate ID  " + record.Target.String(),
		"Reason        " + record.Failure,
	}
	if findings := imageHoldFindingLines(record, "  "); len(findings) > 0 {
		rows = append(rows, "New critical findings in the candidate:")
		rows = append(rows, findings...)
	}
	if record.Hold != nil && record.Hold.Unavailable {
		rows = append(rows, "watch tries again on its next check and deploys once the scan passes.")
	} else {
		rows = append(rows, "watch keeps holding this candidate. A newer image is checked again.")
	}
	return append(rows, "The running container was left alone. Press u to review the update and deploy it anyway.")
}

// imageHoldReviewLines is the hold note in the deploy review for a plan.
func (m Model) imageHoldReviewLines(plan imageupdates.Plan) []string {
	record, ok := m.imageHoldForPlan(plan)
	if !ok {
		return nil
	}
	rows := []string{"  Held by watch   " + record.Failure}
	rows = append(rows, imageHoldFindingLines(record, "    ")...)
	return append(rows, "  Deploying now overrides the hold for this run only.")
}
