package ui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/allisonhere/tideui"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type imageUpdateView struct {
	notes                     map[string]imageUpdateNotes
	notesLoading              string
	deployment                imageDeploymentViewState
	history                   []imageupdates.Record
	historyError              bool
	allHistory                bool
	demoStore                 *imageupdates.Store
	checker                   *imageupdates.Checker
	results                   map[domain.ResourceID]imageupdates.Result
	pending                   map[domain.ResourceID]bool
	chosen                    map[domain.ResourceID]bool
	cancel                    context.CancelFunc
	generation                uint64
	lastCheck                 time.Time
	cursor, tab, sort, scroll int
	filter                    string
	search, grouped, detail   bool
}

type imageUpdateNotes struct {
	notes   imageupdates.ReleaseNotes
	checked time.Time
}
type imageNotesMsg struct {
	epoch uint64
	key   string
	value imageUpdateNotes
}

type imageCheckMsg struct {
	epoch, generation uint64
	results           map[domain.ResourceID]imageupdates.Result
}

type imageUpdateEntry struct {
	container domain.Container
	result    imageupdates.Result
}

var imageUpdateTabs = []string{"Available", "All Images", "Ignored", "Errors", "History"}
var imageUpdateSorts = []string{"name", "stack", "status", "last check"}

func (m *Model) checkImageUpdates(containers []domain.Container, fresh bool) tea.Cmd {
	source, supported := m.provider.(imageupdates.Source)
	if !supported || len(containers) == 0 {
		return nil
	}
	if m.imageUpdates.cancel != nil {
		m.imageUpdates.cancel()
	}
	if m.imageUpdates.checker == nil {
		m.imageUpdates.checker = imageupdates.NewChecker(source)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.imageUpdates.cancel = cancel
	m.imageUpdates.generation++
	m.imageUpdates.lastCheck = time.Now()
	m.imageUpdates.pending = make(map[domain.ResourceID]bool, len(containers))
	for _, ctr := range containers {
		m.imageUpdates.pending[ctr.ID] = true
	}
	epoch, generation := m.systemEpoch, m.imageUpdates.generation
	checker := m.imageUpdates.checker
	settings := m.settings.ImageUpdates
	options := settings.Options()
	if fresh {
		options.Force = true
	}
	return func() tea.Msg {
		defer cancel()
		return imageCheckMsg{epoch, generation, checker.Check(ctx, containers, options)}
	}
}

func (m *Model) cancelImageChecks() {
	if m.imageUpdates.cancel != nil {
		m.imageUpdates.cancel()
		m.imageUpdates.cancel = nil
		m.imageUpdates.pending = nil
		m.imageUpdates.generation++
	}
}

func (m *Model) acceptImageChecks(msg imageCheckMsg) {
	if msg.epoch != m.systemEpoch || msg.generation != m.imageUpdates.generation {
		return
	}
	m.imageUpdates.pending, m.imageUpdates.cancel = nil, nil
	if m.imageUpdates.results == nil {
		m.imageUpdates.results = make(map[domain.ResourceID]imageupdates.Result)
	}
	live := make(map[domain.ResourceID]bool)
	for _, container := range m.snapshotContainers() {
		live[container.ID] = true
	}
	for id := range m.imageUpdates.results {
		if !live[id] {
			delete(m.imageUpdates.results, id)
		}
	}
	for id := range m.imageUpdates.chosen {
		if !live[id] {
			delete(m.imageUpdates.chosen, id)
		}
	}
	for id, result := range msg.results {
		if live[id] {
			if result.Checked.IsZero() {
				result.Checked = m.imageUpdates.results[id].Checked
			}
			m.imageUpdates.results[id] = result
		}
	}
}

func (m Model) imageUpdateResult(ctr domain.Container) imageupdates.Result {
	result, ok := m.imageUpdates.results[ctr.ID]
	if !ok {
		result = imageupdates.Result{Container: ctr.ID, OriginalReference: ctr.Image, State: imageupdates.Unchecked}
	}
	if m.imageUpdates.pending[ctr.ID] {
		result.State = imageupdates.Checking
	}
	return result
}

func imageUpdateGlyph(state imageupdates.State) (string, lipgloss.Color) {
	switch state {
	case imageupdates.Available:
		return "↑", activePalette.Warn
	case imageupdates.Downloaded:
		return "↓", activePalette.Info
	case imageupdates.Current:
		return "✓", activePalette.OK
	case imageupdates.Pinned:
		return "◇", activePalette.Info
	case imageupdates.Ignored, imageupdates.Local:
		return "–", activePalette.Muted
	case imageupdates.Authentication, imageupdates.RateLimited, imageupdates.Unavailable:
		return "!", activePalette.Bad
	case imageupdates.Checking:
		return "…", activePalette.Muted
	default:
		return "?", activePalette.Muted
	}
}

func (m Model) updateCount(project string) int {
	var count int
	services := map[string]bool{}
	for _, container := range m.snapshotContainers() {
		if (project == "" || container.Compose.Project == project) && m.imageUpdateResult(container).Eligible() {
			if container.Compose.Project != "" {
				key := container.Compose.Project + "/" + container.Compose.Service
				if services[key] {
					continue
				}
				services[key] = true
			}
			count++
		}
	}
	return count
}

func (m Model) imageUpdateEntries() []imageUpdateEntry {
	query := strings.ToLower(strings.TrimSpace(m.imageUpdates.filter))
	var entries []imageUpdateEntry
	for _, ctr := range m.snapshotContainers() {
		result := m.imageUpdateResult(ctr)
		switch m.imageUpdates.tab {
		case 0:
			if !result.Eligible() && !(m.imageUpdates.pending[ctr.ID] && m.imageUpdates.results[ctr.ID].Eligible()) {
				continue
			}
		case 2:
			if result.State != imageupdates.Ignored {
				continue
			}
		case 3:
			if result.Failure == "" || result.State == imageupdates.Local {
				continue
			}
		case 4:
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(ctr.DisplayName()+" "+ctr.Compose.Project+" "+result.OriginalReference+" "+string(result.State)), query) {
			continue
		}
		entries = append(entries, imageUpdateEntry{ctr, result})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if (m.imageUpdates.grouped || m.imageUpdates.sort == 1) && a.container.Compose.Project != b.container.Compose.Project {
			return a.container.Compose.Project < b.container.Compose.Project
		}
		if m.imageUpdates.sort == 2 && a.result.State != b.result.State {
			return a.result.State < b.result.State
		}
		if m.imageUpdates.sort == 3 && !a.result.Checked.Equal(b.result.Checked) {
			return a.result.Checked.After(b.result.Checked)
		}
		return a.container.DisplayName() < b.container.DisplayName()
	})
	return entries
}

func (m Model) openImageUpdates(tab int) (Model, tea.Cmd) {
	m.overlay = overlayImageUpdates
	m.imageUpdates.tab, m.imageUpdates.cursor, m.imageUpdates.scroll = tab, 0, 0
	m.imageUpdates.detail, m.imageUpdates.search = false, false
	m.imageUpdates.filter = ""
	if m.imageUpdates.chosen == nil {
		m.imageUpdates.chosen = make(map[domain.ResourceID]bool)
	}
	// The history carries holds recorded by `whatthedock watch`.
	history := m.loadImageHistory()
	if len(m.imageUpdates.results) == 0 && m.imageUpdates.cancel == nil {
		cmd := m.checkImageUpdates(m.snapshotContainers(), false)
		return m, tea.Batch(cmd, history)
	}
	return m, history
}

// imageEntryStatus is an entry's Status column: its check state, or the
// hold `whatthedock watch` recorded for its candidate.
func (m Model) imageEntryStatus(entry imageUpdateEntry) string {
	if record, held := m.imageHoldFor(entry.container, entry.result); held {
		return imageHoldStatus(record)
	}
	return string(entry.result.State)
}

func (m Model) handleImageUpdatesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := &m.imageUpdates
	if command, handled := m.handleImageDeploymentKey(msg); handled {
		return m, command
	}
	entries := m.imageUpdateEntries()
	if state.search {
		switch msg.String() {
		case "esc", "enter":
			state.search = false
		case "backspace":
			if state.filter != "" {
				state.filter = dropLastRune(state.filter)
			}
		case "ctrl+u":
			state.filter = ""
		default:
			state.filter += string(msg.Runes)
		}
		state.cursor = 0
		return m, nil
	}
	if state.detail {
		switch msg.String() {
		case "esc", "q", "enter":
			state.detail = false
		case "down", "j":
			state.scroll++
		case "up", "k":
			state.scroll = max(0, state.scroll-1)
		case "c":
			if len(entries) > 0 {
				return m, copyTextCmd(strings.Join(m.imageNotesDetails(entries[clamp(state.cursor, 0, len(entries)-1)]), "\n"))
			}
		case "n":
			if len(entries) > 0 {
				cmd := m.loadImageReleaseNotes(entries[clamp(state.cursor, 0, len(entries)-1)])
				return m, cmd
			}
		case "V":
			if len(entries) > 0 {
				entry := entries[clamp(state.cursor, 0, len(entries)-1)]
				cmd := m.scanUpdateCmd(entry.container, entry.result)
				return m, cmd
			}
		case "u":
			// Review the update being viewed, as u does in the list.
			if len(entries) > 0 {
				entry := entries[clamp(state.cursor, 0, len(entries)-1)]
				if entry.result.Eligible() {
					state.detail = false
					cmd := m.prepareImagePlans(map[domain.ResourceID]bool{entry.container.ID: true})
					return m, cmd
				}
			}
		}
		return m, nil
	}
	switch msg.String() {
	case "esc", "q":
		if state.cancel != nil {
			m.cancelImageChecks()
		} else {
			m.overlay = overlayNone
		}
	case "r":
		cmd := m.checkImageUpdates(m.snapshotContainers(), true)
		return m, cmd
	case "tab", "right":
		state.tab, state.cursor = modIndex(state.tab+1, len(imageUpdateTabs)), 0
		if state.tab == 4 {
			return m, m.loadImageHistory()
		}
	case "shift+tab", "left":
		state.tab, state.cursor = modIndex(state.tab-1, len(imageUpdateTabs)), 0
		if state.tab == 4 {
			return m, m.loadImageHistory()
		}
	case "up", "k":
		state.cursor--
	case "down", "j":
		state.cursor++
	case "home":
		state.cursor = 0
	case "end":
		state.cursor = len(entries) - 1
	case "pgdown":
		state.cursor += m.imageUpdateListBudget()
	case "pgup":
		state.cursor -= m.imageUpdateListBudget()
	case "/":
		state.search = true
	case "s":
		state.sort = modIndex(state.sort+1, len(imageUpdateSorts))
		state.cursor = 0
	case "g":
		state.grouped = !state.grouped
		state.cursor = 0
	case "x":
		clear(state.chosen)
	case "A":
		for _, ctr := range m.snapshotContainers() {
			if m.imageUpdateResult(ctr).Eligible() {
				state.chosen[ctr.ID] = true
			}
		}
	case "a":
		for _, entry := range entries {
			if entry.result.Eligible() {
				state.chosen[entry.container.ID] = true
			}
		}
	case " ":
		if len(entries) > 0 {
			entry := entries[clamp(state.cursor, 0, len(entries)-1)]
			if entry.result.Eligible() {
				id := entry.container.ID
				state.chosen[id] = !state.chosen[id]
			}
		}
	case "enter":
		state.detail, state.scroll = len(entries) > 0, 0
	case "i":
		if len(entries) > 0 {
			cmd := m.toggleImageDigestIgnore(entries[clamp(state.cursor, 0, len(entries)-1)])
			return m, cmd
		}
	case "I":
		if len(entries) > 0 {
			cmd := m.toggleContainerImageIgnore(entries[clamp(state.cursor, 0, len(entries)-1)].container)
			return m, cmd
		}
	case "O":
		if len(entries) > 0 {
			m.toggleContainerAutoUpdate(entries[clamp(state.cursor, 0, len(entries)-1)].container)
		}
	case "V":
		if len(entries) > 0 {
			entry := entries[clamp(state.cursor, 0, len(entries)-1)]
			cmd := m.scanUpdateCmd(entry.container, entry.result)
			return m, cmd
		}
	}
	state.cursor = clamp(state.cursor, 0, max(0, len(entries)-1))
	return m, nil
}

func (m *Model) toggleImageDigestIgnore(entry imageUpdateEntry) tea.Cmd {
	result := entry.result
	if result.Remote.PlatformManifest == "" {
		return nil
	}
	key := result.Reference.RepositoryName() + "@" + result.Remote.PlatformManifest.String()
	policy := &m.settings.ImageUpdates
	keys := strings.Fields(policy.IgnoredDigests)
	for index, existing := range keys {
		if existing == key {
			policy.IgnoredDigests = strings.Join(append(keys[:index:index], keys[index+1:]...), " ")
			m.saveSettings()
			return m.checkImageUpdates(m.snapshotContainers(), false)
		}
	}
	policy.IgnoredDigests = strings.Join(append(keys, key), " ")
	m.saveSettings()
	return m.checkImageUpdates(m.snapshotContainers(), false)
}

func (m Model) imageUpdateListBudget() int { return max(1, m.softOverlayBodyBudget()-5) }

func imageUpdateDetails(entry imageUpdateEntry) []string {
	r := entry.result
	rows := []string{entry.container.DisplayName(), "Image         " + r.OriginalReference, "Status        " + string(r.State)}
	if !r.Checked.IsZero() {
		rows = append(rows, "Last check    "+r.Checked.Local().Format(time.DateTime))
	}
	if !r.Attempted.IsZero() {
		rows = append(rows, "Last attempt  "+r.Attempted.Local().Format(time.DateTime))
	}
	if r.Platform.OS != "" {
		platform := r.Platform.OS + "/" + r.Platform.Architecture
		if r.Platform.Variant != "" {
			platform += "/" + r.Platform.Variant
		}
		rows = append(rows, "Platform      "+platform)
	}
	if entry.container.Compose.Project != "" {
		rows = append(rows, "Stack         "+entry.container.Compose.Project+"/"+entry.container.Compose.Service)
	}
	for _, field := range []struct{ label, value string }{
		{"Running ID", r.RunningID.String()}, {"Running digest", r.RunningDigest.String()},
		{"Local tag ID", r.LocalID.String()}, {"Target ID", r.Remote.Configuration.String()},
		{"Registry root", r.Remote.Root.String()}, {"Manifest", r.Remote.PlatformManifest.String()},
	} {
		if field.value != "" {
			rows = append(rows, fmt.Sprintf("%-15s%s", field.label, field.value))
		}
	}
	for _, key := range []string{"version", "source", "revision", "created", "vendor", "description", "documentation", "licenses"} {
		if value := r.Remote.Metadata[key]; value != "" {
			rows = append(rows, fmt.Sprintf("%-15s%s", key, value))
		}
	}
	if r.Eligible() {
		version := r.Remote.Metadata["version"]
		switch {
		case r.RunningVersion != "" && r.RunningVersion == version:
			rows = append(rows, "Image rebuilt · OCI version "+version+" is unchanged")
		case r.RunningVersion != "" && version != "":
			rows = append(rows, "OCI version   "+r.RunningVersion+" → "+version)
		default:
			rows = append(rows, "Image digest changed · version upgrade unconfirmed")
		}
	}
	return rows
}

func (m Model) imageUpdateOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(112, max(12, m.width-6))
	bodyWidth := width - 4
	state := m.imageUpdates
	if rows, notes, handled := m.imageDeploymentView(); handled {
		return imageUpdatePanel(renderer, width, rows, notes)
	}
	entries := m.imageUpdateEntries()
	available := m.updateCount("")
	checked, current, unknown := 0, 0, 0
	for _, ctr := range m.snapshotContainers() {
		result := m.imageUpdateResult(ctr)
		if !result.Checked.IsZero() {
			checked++
		}
		switch result.State {
		case imageupdates.Current:
			current++
		case imageupdates.Unchecked, imageupdates.Unknown:
			unknown++
		}
	}
	first := fmt.Sprintf("%s   ·   %d checked   %d current   %d updates", m.provider.Host().Name, checked, current, available)
	if unknown > 0 {
		first += fmt.Sprintf("   %d unchecked", unknown)
	}
	if !state.lastCheck.IsZero() && state.cancel == nil {
		first += "   ·   checked " + imageCheckAge(state.lastCheck) + " ago"
	}
	if state.cancel != nil {
		first = fmt.Sprintf("%s   ·   Checking %d images…", m.provider.Host().Name, len(state.pending))
	}
	tabs := append([]string(nil), imageUpdateTabs...)
	tabs[state.tab] = "[" + tabs[state.tab] + "]"
	rows := []string{first, strings.Join(tabs, "   ")}
	search := state.filter
	if state.search {
		search += "▏"
	}
	rows = append(rows, fmt.Sprintf("/ %s   ·   sort %s", emptyAs(search, "Search containers or images"), imageUpdateSorts[state.sort]))
	hints := "Tab views  / search  s sort  g group  r check  Esc close"
	if state.cancel != nil {
		hints = "Esc cancel check  ·  Tab views"
	}
	if state.detail && len(entries) > 0 {
		detail := m.imageNotesDetails(entries[clamp(state.cursor, 0, len(entries)-1)])
		var wrapped []string
		for _, line := range detail {
			wrapped = append(wrapped, wrapHelpText(line, bodyWidth)...)
		}
		budget := m.imageUpdateListBudget() + 1
		start := clamp(state.scroll, 0, max(0, len(wrapped)-budget))
		rows = append(rows, wrapped[start:min(start+budget, len(wrapped))]...)
		hints := "↑↓ scroll  n release notes  V scan for vulnerabilities  c copy  Esc back"
		if _, held := m.imageHoldFor(entries[clamp(state.cursor, 0, len(entries)-1)].container, entries[clamp(state.cursor, 0, len(entries)-1)].result); held {
			hints = "↑↓ scroll  u review and deploy anyway  V scan  c copy  Esc back"
		}
		return imageUpdatePanel(renderer, width, rows, hints)
	}
	budget := m.imageUpdateListBudget()
	if state.tab == 4 {
		return m.imageHistoryPanel(renderer, width, rows)
	}
	if len(entries) == 0 {
		return imageUpdatePanel(renderer, width, append(rows, "", "No images in this view. Press r to check this system."), hints)
	}
	nameW, statusW := min(26, max(8, bodyWidth/3-2)), min(25, max(11, bodyWidth/3))
	ageWidth := 0
	if bodyWidth >= 86 {
		ageWidth = 8
	}
	imageW := max(1, bodyWidth-8-nameW-statusW-ageWidth)
	table := func(name, image, status, age string) string {
		ageCell := ""
		if ageWidth > 0 {
			ageCell = " " + imageTableCell(age, ageWidth)
		}
		return imageTableCell(name, nameW) + "  " + imageTableCell(image, imageW) + "  " + imageTableCell(status, statusW) + ageCell
	}
	rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{Prefix: "  ", Text: table("CONTAINER", "IMAGE", "STATUS", "AGE"), Muted: true}, bodyWidth))
	start, end := visibleRange(len(entries), clamp(state.cursor, 0, len(entries)-1), budget)
	for index := start; index < end; index++ {
		entry := entries[index]
		selected := index == clamp(state.cursor, 0, len(entries)-1)
		box := "  "
		if entry.result.Eligible() || state.pending[entry.container.ID] && state.results[entry.container.ID].Eligible() {
			box = "□ "
			if state.chosen[entry.container.ID] {
				box = "■ "
			}
		}
		name := entry.container.DisplayName()
		if state.grouped && entry.container.Compose.Project != "" {
			name = entry.container.Compose.Project + "/" + name
		}
		rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{
			Prefix: box, Text: table(name, entry.result.OriginalReference, m.imageEntryStatus(entry), imageCheckAge(entry.result.Attempted)),
			Selected: selected,
		}, bodyWidth))
	}
	rows = append(rows, fmt.Sprintf("%d–%d / %d   Space select   a all   x clear   i ignore   V scan   u review", start+1, end, len(entries)))
	return imageUpdatePanel(renderer, width, rows, hints)
}

func imageUpdatePanel(renderer tideui.Renderer, width int, rows []string, hints string) *tideui.Overlay {
	for index, row := range rows {
		rows[index] = ansi.Truncate(row, width-4, "…")
	}
	body := strings.Join(rows, "\n") + "\n\n" + ansi.Truncate(hints, width-4, "…")
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "Image Updates", Content: renderer.RenderSoftBody(width, body), Width: width})
	return &overlay
}

func (m Model) handleImageUpdateMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		return m.handleImageUpdatesKey(tea.KeyMsg{Type: tea.KeyUp})
	case tea.MouseButtonWheelDown:
		return m.handleImageUpdatesKey(tea.KeyMsg{Type: tea.KeyDown})
	case tea.MouseButtonLeft:
		if m.imageUpdates.detail || m.imageUpdates.tab == 4 || m.imageDeploymentActive() {
			return m, nil
		}
		view := ansi.Strip(m.View())
		for y, line := range strings.Split(view, "\n") {
			if !strings.Contains(line, "CONTAINER") || !strings.Contains(line, "IMAGE") || !strings.Contains(line, "STATUS") {
				continue
			}
			entries := m.imageUpdateEntries()
			start, end := visibleRange(len(entries), clamp(m.imageUpdates.cursor, 0, max(0, len(entries)-1)), m.imageUpdateListBudget())
			offset := msg.Y - y - 1
			left := ansi.StringWidth(line[:strings.Index(line, "CONTAINER")]) - 4
			if offset >= 0 && offset < end-start && msg.X >= left && msg.X < left+min(112, m.width-6)-4 {
				m.imageUpdates.cursor = start + offset
				if msg.X <= left+3 {
					return m.handleImageUpdatesKey(tea.KeyMsg{Type: tea.KeySpace})
				}
			}
			break
		}
	}
	return m, nil
}

func imageNotesKey(entry imageUpdateEntry) string {
	return entry.result.Reference.RepositoryName() + "@" + entry.result.Remote.PlatformManifest.String()
}

func (m *Model) loadImageReleaseNotes(entry imageUpdateEntry) tea.Cmd {
	key := imageNotesKey(entry)
	if m.imageUpdates.notesLoading != "" || entry.result.Remote.PlatformManifest == "" {
		return nil
	}
	if cached, ok := m.imageUpdates.notes[key]; ok && time.Since(cached.checked) < time.Hour {
		return nil
	}
	m.imageUpdates.notesLoading = key
	epoch := m.systemEpoch
	isDemo := m.provider.Host().ID == "demo"
	return func() tea.Msg {
		var notes imageupdates.ReleaseNotes
		if !isDemo {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			notes, _ = (imageupdates.GitHubReleases{}).Find(ctx, entry.result.Remote.Metadata)
		}
		return imageNotesMsg{epoch, key, imageUpdateNotes{notes: notes, checked: time.Now()}}
	}
}

func (m Model) imageNotesDetails(entry imageUpdateEntry) []string {
	rows := imageUpdateDetails(entry)
	if m.autoUpdateEnabled(entry.container) {
		rows = append(rows[:3:3], append([]string{"Auto-update   on (whatthedock watch)"}, rows[3:]...)...)
	}
	if line := m.vulnUpdateDetail(entry); line != "" {
		rows = append(rows, line)
	}
	if record, held := m.imageHoldFor(entry.container, entry.result); held {
		rows = append(rows, imageHoldDetails(record)...)
	}
	if entry.result.Remote.PlatformManifest == "" {
		return rows
	}
	key := imageNotesKey(entry)
	if m.imageUpdates.notesLoading == key {
		return append(rows, "", "Looking up release notes…")
	}
	if cached, ok := m.imageUpdates.notes[key]; ok && cached.notes.URL != "" {
		rows = append(rows, "", "Release notes · "+cached.notes.Title, cached.notes.URL)
		return append(rows, strings.Split(cached.notes.Body, "\n")...)
	}
	return append(rows, "", "Release notes unavailable")
}

func imageCheckAge(checked time.Time) string {
	if checked.IsZero() {
		return ""
	}
	age := time.Since(checked)
	switch {
	case age < time.Minute:
		return "<1m"
	case age < time.Hour:
		return fmt.Sprintf("%dm", int(age.Minutes()))
	case age < 24*time.Hour:
		return fmt.Sprintf("%dh", int(age.Hours()))
	default:
		return fmt.Sprintf("%dd", int(age.Hours()/24))
	}
}
