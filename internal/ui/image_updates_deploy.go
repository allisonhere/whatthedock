package ui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/allisonhere/tideui"
	"github.com/allisonhere/whatthedock/internal/actions"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	"github.com/allisonhere/whatthedock/internal/registry"
	tea "github.com/charmbracelet/bubbletea"
)

type imageDeploymentViewState struct {
	preparing, running, critical, summary, continueOnError bool
	progress                                               chan imageupdates.Progress
	pullProgressText                                       string
	phase                                                  imageupdates.Phase
	phaseName                                              string
	completed                                              map[imageupdates.Phase]bool
	plans                                                  []imageupdates.Plan
	outcomes                                               []imageupdates.Record
	rollback                                               *imageupdates.Record
	cancel                                                 context.CancelFunc
	scroll                                                 int
}

type imagePlansMsg struct {
	epoch, generation uint64
	plans             []imageupdates.Plan
}

type imageDeploymentMsg struct {
	epoch    uint64
	outcomes []imageupdates.Record
}

type imageUpdateHistoryMsg struct {
	epoch   uint64
	records []imageupdates.Record
	err     error
}

func (m Model) imageSystemKey() string {
	system := m.activeSystemConfig()
	endpoint := system.DockerHost
	if live, ok := m.provider.(interface{ DockerEndpoint() string }); ok && system.Kind != "ssh" {
		endpoint = live.DockerEndpoint()
	}
	data := strings.Join([]string{system.Kind, string(m.provider.Host().ID), endpoint, system.SSHHost, system.SSHUser, system.SSHPort, system.RemoteSocket}, "\x00")
	return fmt.Sprintf("%s/%x", m.provider.Host().ID, sha256.Sum256([]byte(data)))
}

func (m Model) deploymentBackend() (imageDeploymentBackend, bool) {
	backend, ok := m.provider.(imageupdates.Backend)
	return imageDeploymentBackend{Backend: backend, provider: m.provider, system: m.activeSystemConfig()}, ok
}

func (m Model) imageUpdateStore() imageupdates.Store {
	if m.imageUpdates.demoStore != nil {
		return *m.imageUpdates.demoStore
	}
	if m.settingsPath == "" {
		return imageupdates.Store{}
	}
	return imageupdates.Store{Directory: filepath.Join(filepath.Dir(m.settingsPath), "image-update-history")}
}

func (m Model) loadImageHistory() tea.Cmd {
	store, epoch, key := m.imageUpdateStore(), m.systemEpoch, m.imageSystemKey()
	backend, ok := m.deploymentBackend()
	return func() tea.Msg {
		records, err := store.History()
		var public []imageupdates.Record
		for _, record := range records {
			if record.Plan.System == key && ok && len(record.Plan.Members) > 0 && record.Retained != "" && record.Result != imageupdates.Pending && (record.Restored || time.Now().After(record.RetainedUntil)) {
				if unlock, lockErr := store.Lock(record.Plan.Daemon); lockErr == nil {
					latest, loadErr := store.Load(record.ID)
					if loadErr == nil && latest.Retained == record.Retained && latest.Restored == record.Restored {
						ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
						daemon, identityErr := backend.UpdateSystemIdentity(ctx)
						if identityErr == nil && daemon == record.Plan.Daemon {
							if backend.EnsureImage(ctx, record.Retained, record.Plan.Members[0].Image) == nil && backend.ReleaseImage(ctx, record.Retained) == nil {
								record.Retained = ""
							}
							record.Plan.Data = nil
							_ = store.Save(record)
						}
						cancel()
					}
					unlock()
				}
			}
			record.Plan.Data = nil
			public = append(public, record)
		}
		return imageUpdateHistoryMsg{epoch, public, err}
	}
}

func (m Model) imageDeploymentActive() bool {
	d := m.imageUpdates.deployment
	return d.preparing || d.running || d.summary || len(d.plans) > 0 || d.rollback != nil
}

func (m *Model) prepareImagePlans(ids map[domain.ResourceID]bool) tea.Cmd {
	backend, ok := m.deploymentBackend()
	if !ok {
		m.status, m.statusErr = "image deployment is unavailable on this system", true
		return nil
	}
	if m.imageUpdates.cancel != nil || m.imageDeploymentActive() {
		return nil
	}
	key := m.imageSystemKey()
	var plans []imageupdates.Plan
	services := map[string]bool{}
	for _, ctr := range m.snapshotContainers() {
		check := m.imageUpdateResult(ctr)
		if !ids[ctr.ID] || !check.Eligible() {
			continue
		}
		plan := imageupdates.Plan{System: key, SystemName: m.provider.Host().Name, Name: ctr.DisplayName(), Project: ctr.Compose.Project, Service: ctr.Compose.Service, Check: check,
			Members: []imageupdates.Member{{ID: ctr.ID}}}
		if plan.Project != "" {
			service := plan.Project + "/" + plan.Service
			if services[service] {
				continue
			}
			services[service] = true
		}
		plans = append(plans, plan)
	}
	if len(plans) == 0 {
		m.status, m.statusErr = "select an available image update first", true
		return nil
	}
	sort.SliceStable(plans, func(i, j int) bool { return plans[i].Name < plans[j].Name })
	m.imageUpdates.generation++
	epoch, generation := m.systemEpoch, m.imageUpdates.generation
	ctx, cancel := context.WithCancel(context.Background())
	m.imageUpdates.deployment = imageDeploymentViewState{preparing: true, cancel: cancel}
	return func() tea.Msg {
		defer cancel()
		request, stop := context.WithTimeout(ctx, 10*time.Second)
		daemon, daemonErr := backend.UpdateSystemIdentity(request)
		stop()
		for i, plan := range plans {
			if daemonErr != nil || daemon == "" {
				plans[i].Block = "Docker daemon identity could not be verified"
				continue
			}
			plan.Daemon = daemon
			if ctx.Err() != nil {
				break
			}
			request, stop := context.WithTimeout(ctx, 30*time.Second)
			prepared, err := backend.PrepareUpdate(request, plan)
			stop()
			if err != nil {
				prepared = plan
				prepared.Block = "workload configuration could not be captured"
			} else if prepared.Block == "" {
				before, e1 := registry.ParseReference(prepared.OriginalReference)
				if len(prepared.Members) == 0 || prepared.Members[0].Image != plan.Check.RunningID || e1 != nil || before != plan.Check.Reference {
					prepared.Block = "running image changed; check again"
				}
			}
			plans[i] = prepared
		}
		return imagePlansMsg{epoch, generation, plans}
	}
}

func (m Model) imageUpdateCommand(id actions.ID) (tea.Model, tea.Cmd) {
	tab := 0
	if id == actions.ImageUpdateHistory {
		tab = 4
	}
	if id == actions.CheckSelectedImage || id == actions.CheckSystemImages {
		tab = 1
	}
	if id == actions.RollbackImageUpdate {
		tab = 4
	}
	m.overlay = overlayImageUpdates
	m.imageUpdates.tab, m.imageUpdates.cursor, m.imageUpdates.detail, m.imageUpdates.search = tab, 0, false, false
	m.imageUpdates.filter = ""
	if m.imageUpdates.chosen == nil {
		m.imageUpdates.chosen = map[domain.ResourceID]bool{}
	}
	ctr := m.selectedContainer()
	switch id {
	case actions.CheckSelectedImage:
		if ctr != nil {
			cmd := m.checkImageUpdates([]domain.Container{*ctr}, true)
			return m, cmd
		}
	case actions.CheckSystemImages:
		cmd := m.checkImageUpdates(m.snapshotContainers(), true)
		return m, cmd
	case actions.UpdateSelectedImage, actions.UpdateStackImages, actions.UpdateChosenImages:
		ids := m.imageUpdates.chosen
		switch id {
		case actions.UpdateSelectedImage:
			ids = map[domain.ResourceID]bool{}
			if ctr != nil {
				ids[ctr.ID] = true
			}
		case actions.UpdateStackImages:
			ids = map[domain.ResourceID]bool{}
			if row := m.currentRow(); row != nil && row.project != "" {
				for _, item := range m.snapshotContainers() {
					if item.Compose.Project == row.project {
						ids[item.ID] = true
					}
				}
			}
		}
		cmd := m.prepareImagePlans(ids)
		return m, cmd
	case actions.RollbackImageUpdate, actions.ImageUpdateHistory:
		if id == actions.RollbackImageUpdate && ctr != nil {
			m.imageUpdates.filter = ctr.DisplayName()
		}
		return m, m.loadImageHistory()
	}
	return m.openImageUpdates(tab)
}

func (m *Model) runImageDeployment() tea.Cmd {
	backend, ok := m.deploymentBackend()
	if !ok {
		return nil
	}
	d := &m.imageUpdates.deployment
	plans, rollback := d.plans, d.rollback
	ctx, cancel := context.WithCancel(context.Background())
	progress := make(chan imageupdates.Progress, 64)
	d.cancel, d.progress, d.running = cancel, progress, true
	m.busy = true
	settings := m.settings.ImageUpdates
	engine := imageupdates.Engine{
		Backend: backend, Store: m.imageUpdateStore(),
		Options: imageupdates.DeploymentOptions{RegistryTimeout: settings.Options().Timeout, HealthTimeout: settings.VerificationTimeout(),
			Retention: settings.RetentionPeriod(), AutoRollback: !settings.DisableAutoRollback, ContinueOnError: d.continueOnError},
		Progress: func(p imageupdates.Progress) {
			select {
			case progress <- p:
			default:
				select {
				case <-progress:
				default:
				}
				select {
				case progress <- p:
				default:
				}
			}
		},
	}
	epoch, system := m.systemEpoch, m.imageSystemKey()
	return func() tea.Msg {
		defer cancel()
		defer close(progress)
		if rollback != nil {
			record, err := engine.Store.Load(rollback.ID)
			if err != nil || record.Plan.System != system {
				return imageDeploymentMsg{epoch, []imageupdates.Record{{Plan: rollback.Plan, Result: imageupdates.Failed, Failure: "rollback record could not be read"}}}
			}
			return imageDeploymentMsg{epoch, []imageupdates.Record{engine.Rollback(ctx, record)}}
		}
		return imageDeploymentMsg{epoch, engine.Batch(ctx, plans)}
	}
}

func (m *Model) drainImageDeployment() {
	d := &m.imageUpdates.deployment
	for d.progress != nil {
		select {
		case progress, open := <-d.progress:
			if !open {
				d.progress = nil
				return
			}
			if d.phaseName != progress.Name {
				d.phaseName = progress.Name
				d.phase = ""
				d.critical = false
				d.completed = make(map[imageupdates.Phase]bool)
			}
			if progress.Phase != d.phase {
				if d.phase != "" {
					d.completed[d.phase] = true
				}
				d.phase = progress.Phase
			}
			if progress.Phase == imageupdates.PreviousPreserved || progress.Phase == imageupdates.Replacing || progress.Phase == imageupdates.Recovering {
				d.critical = true
			}
			if progress.Phase == imageupdates.Downloading && progress.Pull.LayersObserved > 0 {
				pull := progress.Pull
				d.pullProgressText = fmt.Sprintf("%d/%d observed layers complete", pull.LayersCompleted, pull.LayersObserved)
				if pull.DownloadedBytes > 0 {
					d.pullProgressText += "   " + formatBytes(uint64(pull.DownloadedBytes)) + " downloaded"
				}
				if pull.BytesPerSecond > 0 {
					d.pullProgressText += "   " + formatBytes(uint64(pull.BytesPerSecond)) + "/s"
				}
			} else if progress.Phase != imageupdates.Downloading {
				d.pullProgressText = ""
			}
		default:
			return
		}
	}
}

func (m *Model) handleImageDeploymentKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	d := &m.imageUpdates.deployment
	if !m.imageDeploymentActive() && (m.imageUpdates.search || m.imageUpdates.detail) {
		return nil, false
	}
	key := msg.String()
	switch {
	case d.running:
		if (key == "esc" || key == "ctrl+c") && d.cancel != nil {
			d.cancel()
			d.cancel = nil
			m.status, m.statusErr = "image update cancellation requested", false
		}
		return nil, true
	case d.preparing:
		if key == "esc" {
			d.cancel()
			m.imageUpdates.generation++
			*d = imageDeploymentViewState{}
		}
		return nil, true
	case d.summary || len(d.plans) > 0 || d.rollback != nil:
		switch key {
		case "esc", "q", "n":
			*d = imageDeploymentViewState{}
		case "up", "k":
			d.scroll = max(0, d.scroll-1)
		case "down", "j":
			d.scroll++
		case "pgup":
			d.scroll = max(0, d.scroll-m.imageUpdateListBudget())
		case "pgdown":
			d.scroll += m.imageUpdateListBudget()
		case "e":
			if !d.summary && d.rollback == nil {
				d.continueOnError = !d.continueOnError
			}
		case "y":
			if !d.summary {
				return m.runImageDeployment(), true
			}
		}
		return nil, true
	case m.imageUpdates.tab == 4:
		history := m.filteredImageHistory()
		if len(history) == 0 && key != "r" && key != "F" {
			return nil, false
		}
		switch key {
		case "up", "k":
			m.imageUpdates.cursor--
		case "down", "j":
			m.imageUpdates.cursor++
		case "home":
			m.imageUpdates.cursor = 0
		case "end":
			m.imageUpdates.cursor = len(history) - 1
		case "pgup":
			m.imageUpdates.cursor -= m.imageUpdateListBudget()
		case "pgdown":
			m.imageUpdates.cursor += m.imageUpdateListBudget()
		case "r":
			return m.loadImageHistory(), true
		case "F":
			m.imageUpdates.allHistory = !m.imageUpdates.allHistory
			m.imageUpdates.cursor = 0
			return nil, true
		case "enter", "b":
			row := history[clamp(m.imageUpdates.cursor, 0, len(history)-1)]
			if row.Plan.System == m.imageSystemKey() && row.CanRollback(time.Now()) {
				d.rollback = &row
			}
			return nil, true
		default:
			return nil, false
		}
		m.imageUpdates.cursor = clamp(m.imageUpdates.cursor, 0, max(0, len(history)-1))
		return nil, true
	case key == "u":
		ids := m.imageUpdates.chosen
		selected := false
		for _, v := range ids {
			selected = selected || v
		}
		if !selected {
			entries := m.imageUpdateEntries()
			if len(entries) == 0 {
				return nil, true
			}
			ids = map[domain.ResourceID]bool{entries[clamp(m.imageUpdates.cursor, 0, len(entries)-1)].container.ID: true}
		}
		return m.prepareImagePlans(ids), true
	}
	return nil, false
}

func (m Model) imageDeploymentView() ([]string, string, bool) {
	d := m.imageUpdates.deployment
	var rows []string
	hint := ""
	switch {
	case d.preparing:
		return []string{spinnerGlyph(m.statusPulseFrame) + " Inspecting workload configuration and persistent storage…"}, "Esc cancel review", true
	case d.running:
		hint := "Esc cancel before replacement"
		if d.critical {
			hint = "Esc cancel remaining items"
		}
		rows := []string{"Applying reviewed image updates", "", d.phaseName}
		for _, phase := range []imageupdates.Phase{imageupdates.ManifestVerified, imageupdates.Downloading, imageupdates.TargetVerified, imageupdates.PreviousPreserved, imageupdates.Replacing, imageupdates.Verifying, imageupdates.Recovering, imageupdates.Finalizing} {
			if phase == imageupdates.Recovering && phase != d.phase && !d.completed[phase] {
				continue
			}
			marker := "○"
			if d.completed[phase] {
				marker = "✓"
			}
			if phase == d.phase {
				marker = spinnerGlyph(m.statusPulseFrame)
			}
			rows = append(rows, marker+" "+string(phase))
		}
		if d.pullProgressText != "" {
			rows = append(rows, d.pullProgressText)
		}
		rows = append(rows, "", "An active replacement finishes its verification or recovery.")
		return rows, hint, true
	case d.rollback != nil:
		record := d.rollback
		rows = []string{"Review image rollback", "System   " + m.provider.Host().Name, "Workload " + record.Plan.Name,
			"Current  " + record.Target.String(), "Restore  " + record.Plan.Members[0].Image.String(), "",
			"The service may be interrupted.",
			"Rollback restores the image and recorded configuration.",
			"Database migrations, volumes, and application data are unaffected."}
		hint = "y restore previous image   Esc cancel"
	case d.summary:
		rows = []string{"Batch results · " + m.provider.Host().Name, ""}
		for _, record := range d.outcomes {
			rows = append(rows, fmt.Sprintf("%s   %s", record.Result, record.Plan.Name))
			if record.Verification != "" {
				rows = append(rows, "  "+record.Verification)
			}
			if record.Failure != "" {
				rows = append(rows, "  "+record.Failure)
			}
		}
		hint = "↑↓ scroll   Esc back"
	case len(d.plans) > 0:
		policy := "stop after an unrecovered failure"
		if d.continueOnError {
			policy = "continue after a failure"
		}
		rows = []string{"Review image updates · " + m.provider.Host().Name, fmt.Sprintf("%d workload(s) · %s", len(d.plans), policy),
			"Running workloads will be interrupted. Writable-layer changes can be lost.",
			"Rollback preserves the old image and configuration. Volume data is unaffected.", ""}
		for _, plan := range d.plans {
			rows = append(rows, plan.Name)
			if plan.Block != "" {
				rows = append(rows, "  Blocked · "+plan.Block, "")
				continue
			}
			rows = append(rows, "  Current   "+plan.Members[0].Image.String(), "  Target    "+plan.Check.Remote.Configuration.String(),
				"  Manifest  "+plan.Check.Remote.PlatformManifest.String(),
				fmt.Sprintf("  %d container(s) · %s · previous image retained", len(plan.Members), map[bool]string{true: "running", false: "stopped"}[plan.Members[0].Running]))
			for _, member := range plan.Members {
				if member.HealthCheck {
					rows = append(rows, "  Health check   "+member.Name)
				}
				for _, mount := range member.Mounts {
					rows = append(rows, fmt.Sprintf("  %s   %s → %s", mount.Type, emptyAs(mount.Name, mount.Source), mount.Destination))
				}
			}
			rows = append(rows, "")
		}
		hint = "y deploy reviewed digests   e change failure policy   Esc cancel"
	default:
		return nil, "", false
	}
	width := min(112, max(12, m.width-6)) - 4
	var wrapped []string
	for _, row := range rows {
		wrapped = append(wrapped, wrapHelpText(row, width)...)
	}
	budget := m.softOverlayBodyBudget()
	start := clamp(d.scroll, 0, max(0, len(wrapped)-budget))
	return wrapped[start:min(start+budget, len(wrapped))], hint, true
}

func (m Model) filteredImageHistory() []imageupdates.Record {
	query := strings.ToLower(strings.TrimSpace(m.imageUpdates.filter))
	var records []imageupdates.Record
	for _, record := range m.imageUpdates.history {
		if !m.imageUpdates.allHistory && record.Plan.System != m.imageSystemKey() {
			continue
		}
		if query == "" || strings.Contains(strings.ToLower(record.Plan.Name+" "+record.Plan.Project+" "+string(record.Result)+" "+record.Plan.SystemName+" "+record.Plan.System), query) {
			records = append(records, record)
		}
	}
	return records
}

func (m Model) imageHistoryPanel(renderer tideui.Renderer, width int, rows []string) *tideui.Overlay {
	history := m.filteredImageHistory()
	if len(history) == 0 {
		message := "No image updates match this view."
		if m.imageUpdates.historyError {
			message = "Image update history could not be read."
		}
		return imageUpdatePanel(renderer, width, append(rows, "", message), "Tab views   / filter   F system scope   r reload   Esc close")
	}
	rows = append(rows, "   TIME               WORKLOAD                      RESULT")
	start, end := visibleRange(len(history), clamp(m.imageUpdates.cursor, 0, len(history)-1), m.imageUpdateListBudget())
	for index := start; index < end; index++ {
		record := history[index]
		marker := " "
		if index == m.imageUpdates.cursor {
			marker = "▸"
		}
		action := ""
		if record.Plan.System == m.imageSystemKey() && record.CanRollback(time.Now()) {
			action = "   ↶"
		}
		name := record.Plan.Name
		if m.imageUpdates.allHistory {
			name = record.Plan.SystemName + "/" + name
		}
		rows = append(rows, fmt.Sprintf("%s  %s   %-26s   %s%s", marker, record.Time.Local().Format("Jan 02 15:04"), short(name, 26), record.Result, action))
	}
	record := history[clamp(m.imageUpdates.cursor, 0, len(history)-1)]
	rows = append(rows, fmt.Sprintf("%s → %s   %s   %s", short(record.Plan.Check.RunningID.String(), 20), short(record.Target.String(), 20), record.Duration.Round(time.Second), record.Failure))
	return imageUpdatePanel(renderer, width, rows, "Tab views   / filter   F system scope   b rollback   Esc close")
}
