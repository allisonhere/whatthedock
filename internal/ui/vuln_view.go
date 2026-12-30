package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/allisonhere/tideui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/vulnscan"
)

type vulnMode int

const (
	vulnModeImages vulnMode = iota
	vulnModeFindings
)

// vulnFilters are the severity views Tab cycles through.
var vulnFilters = []struct {
	label string
	min   vulnscan.Severity
}{
	{"all", vulnscan.SeverityUnknown},
	{"critical", vulnscan.SeverityCritical},
	{"high+", vulnscan.SeverityHigh},
	{"medium+", vulnscan.SeverityMedium},
}

type vulnPanel struct {
	mode     vulnMode
	fromList bool // findings were opened from the image list; Esc goes back

	imageID, image string

	listCursor int
	cursor     int
	filter     int
	fixable    bool
	showHidden bool
	search     bool
	query      string
	detail     bool
	scroll     int
}

// openVulnsForSelected opens the findings for the selected container's
// image, scanning it first when there's no current report.
func (m Model) openVulnsForSelected() (tea.Model, tea.Cmd) {
	ctr := m.selectedContainer()
	if ctr == nil {
		return m.openVulnsOverview()
	}
	m.ensureVulnScanner()
	m.vulns.panel = vulnPanel{mode: vulnModeFindings, imageID: ctr.ImageID, image: ctr.Image, filter: m.vulns.panel.filter, fixable: m.vulns.panel.fixable}
	m.overlay = overlayVulns
	cmds := []tea.Cmd{m.vulnInfoOnce()}
	if !m.settings.Security.ScannerOff() {
		if r, ok := m.vulnReport(ctr.ImageID); !ok || m.vulnStale(r) {
			if _, failed := m.vulns.failed[ctr.ImageID]; !failed {
				cmds = append(cmds, m.scanContainersCmd([]domain.Container{*ctr}, true, false))
			}
		}
	}
	return m, tea.Batch(cmds...)
}

// openVulnsOverview opens the list of every image on the system.
func (m Model) openVulnsOverview() (tea.Model, tea.Cmd) {
	m.ensureVulnScanner()
	m.vulns.panel = vulnPanel{mode: vulnModeImages, filter: m.vulns.panel.filter, fixable: m.vulns.panel.fixable}
	m.overlay = overlayVulns
	return m, m.vulnInfoOnce()
}

func (m Model) vulnInfoOnce() tea.Cmd {
	if m.vulns.info.Version != "" {
		return nil
	}
	return m.vulnInfoCmd()
}

// scanAllImagesCmd queues every image on the system.
func (m *Model) scanAllImagesCmd() tea.Cmd {
	if m.settings.Security.ScannerOff() {
		m.status, m.statusErr = "security: scanning is off (Settings → Security)", true
		return nil
	}
	return m.scanContainersCmd(m.snapshotContainers(), false, false)
}

// vulnFindings is the findings list after the panel's filters.
func (m Model) vulnFindings(r vulnscan.Report) []vulnscan.Finding {
	p := m.vulns.panel
	list := r.Findings
	if !p.showHidden {
		list = m.vulnVisible(list)
	}
	minSev := vulnFilters[clamp(p.filter, 0, len(vulnFilters)-1)].min
	query := strings.ToLower(strings.TrimSpace(p.query))
	out := make([]vulnscan.Finding, 0, len(list))
	for _, f := range list {
		if f.Severity < minSev || p.fixable && !f.Fixable() {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(f.ID+" "+f.Package+" "+f.Title+" "+f.Target), query) {
			continue
		}
		out = append(out, f)
	}
	return out
}

func (m Model) vulnListBudget() int { return max(1, m.softOverlayBodyBudget()-6) }

func (m Model) handleVulnsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := &m.vulns.panel
	key := msg.String()
	if p.search {
		switch key {
		case "esc", "enter":
			p.search = false
		case "backspace":
			p.query = dropLastRune(p.query)
		case "ctrl+u":
			p.query = ""
		default:
			p.query += string(msg.Runes)
		}
		p.cursor = 0
		return m, nil
	}
	if p.mode == vulnModeImages {
		return m.handleVulnImagesKey(msg)
	}
	report, _ := m.vulnReport(p.imageID)
	findings := m.vulnFindings(report)
	current := func() (vulnscan.Finding, bool) {
		if len(findings) == 0 {
			return vulnscan.Finding{}, false
		}
		return findings[clamp(p.cursor, 0, len(findings)-1)], true
	}
	if p.detail {
		switch key {
		case "esc", "q", "enter":
			p.detail = false
		case "down", "j":
			p.scroll++
		case "up", "k":
			p.scroll = max(0, p.scroll-1)
		case "o", "c", "i":
			// Same as in the list, below.
		default:
			return m, nil
		}
		if key == "esc" || key == "q" || key == "enter" {
			return m, nil
		}
	}
	switch key {
	case "esc", "q":
		if p.query != "" && key == "esc" {
			p.query = ""
			return m, nil
		}
		if p.fromList {
			p.mode, p.fromList = vulnModeImages, false
			return m, nil
		}
		m.overlay = overlayNone
	case "up", "k":
		p.cursor--
	case "down", "j":
		p.cursor++
	case "pgdown":
		p.cursor += m.vulnListBudget()
	case "pgup":
		p.cursor -= m.vulnListBudget()
	case "home":
		p.cursor = 0
	case "end":
		p.cursor = len(findings) - 1
	case "tab":
		p.filter, p.cursor = modIndex(p.filter+1, len(vulnFilters)), 0
	case "shift+tab":
		p.filter, p.cursor = modIndex(p.filter-1, len(vulnFilters)), 0
	case "f":
		p.fixable, p.cursor = !p.fixable, 0
	case "h":
		p.showHidden, p.cursor = !p.showHidden, 0
	case "/":
		p.search = true
	case "enter":
		p.detail, p.scroll = len(findings) > 0, 0
	case "c":
		if f, ok := current(); ok {
			return m, copyTextCmd(f.ID)
		}
	case "o":
		if f, ok := current(); ok && strings.HasPrefix(f.URL, "https://") {
			return m, openTargetCmd("advisory", f.URL)
		}
	case "i":
		if f, ok := current(); ok {
			ignored := m.settings.Security.ToggleIgnored(f.ID)
			m.settingsDraft.Security.Ignored = m.settings.Security.Ignored
			m.saveSettings()
			if ignored {
				m.status, m.statusErr = "security: ignoring "+f.ID+" (h shows ignored)", false
			} else {
				m.status, m.statusErr = "security: no longer ignoring "+f.ID, false
			}
		}
	case "r":
		if ctr := m.vulnContainerFor(p.imageID); ctr != nil {
			delete(m.vulns.failed, p.imageID)
			return m, m.scanContainersCmd([]domain.Container{*ctr}, true, false)
		}
	case "x":
		m.cancelVulnScans()
	}
	p.cursor = clamp(p.cursor, 0, max(0, len(findings)-1))
	return m, nil
}

func (m Model) handleVulnImagesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := &m.vulns.panel
	rows := m.filteredVulnImageRows(m.vulnImageRows())
	switch msg.String() {
	case "esc", "q":
		m.overlay = overlayNone
	case "up", "k":
		p.listCursor--
	case "down", "j":
		p.listCursor++
	case "home":
		p.listCursor = 0
	case "end":
		p.listCursor = len(rows) - 1
	case "pgdown":
		p.listCursor += m.vulnListBudget()
	case "pgup":
		p.listCursor -= m.vulnListBudget()
	case "enter":
		if len(rows) > 0 {
			row := rows[clamp(p.listCursor, 0, len(rows)-1)]
			p.mode, p.fromList = vulnModeFindings, true
			p.imageID, p.image, p.cursor, p.query, p.detail = row.imageID, row.image, 0, "", false
			if !row.scanned && !m.settings.Security.ScannerOff() {
				if _, failed := m.vulns.failed[row.imageID]; !failed {
					return m, m.scanContainersCmd(row.containers[:1], true, false)
				}
			}
		}
	case "r":
		if len(rows) > 0 {
			row := rows[clamp(p.listCursor, 0, len(rows)-1)]
			delete(m.vulns.failed, row.imageID)
			return m, m.scanContainersCmd(row.containers[:1], true, false)
		}
	case "a":
		return m, m.scanAllImagesCmd()
	case "x":
		m.cancelVulnScans()
	case "tab":
		p.filter = modIndex(p.filter+1, len(vulnFilters))
	}
	p.listCursor = clamp(p.listCursor, 0, max(0, len(rows)-1))
	return m, nil
}

// vulnContainerFor finds a container running imageID (to rescan it).
func (m Model) vulnContainerFor(imageID string) *domain.Container {
	for _, ctr := range m.snapshotContainers() {
		if ctr.ImageID == imageID {
			c := ctr
			return &c
		}
	}
	return nil
}

// --- Rendering -------------------------------------------------------------

func vulnSeverityColor(s vulnscan.Severity) lipgloss.Color {
	switch s {
	case vulnscan.SeverityCritical:
		return activePalette.Bad
	case vulnscan.SeverityHigh:
		return activePalette.Warn
	case vulnscan.SeverityMedium:
		return activePalette.Info
	}
	return activePalette.Muted
}

func severityShort(s vulnscan.Severity) string {
	switch s {
	case vulnscan.SeverityCritical:
		return "CRIT"
	case vulnscan.SeverityHigh:
		return "HIGH"
	case vulnscan.SeverityMedium:
		return "MED"
	case vulnscan.SeverityLow:
		return "LOW"
	}
	return "UNK"
}

// vulnCountsLine colours "2 critical · 9 high · …" by severity.
func vulnCountsLine(c vulnscan.Counts, restore lipgloss.Color) string {
	if c.Total() == 0 {
		return healthSpan("no known vulnerabilities", activePalette.OK, restore)
	}
	var parts []string
	for _, item := range []struct {
		n   int
		sev vulnscan.Severity
	}{{c.Critical, vulnscan.SeverityCritical}, {c.High, vulnscan.SeverityHigh}, {c.Medium, vulnscan.SeverityMedium}, {c.Low, vulnscan.SeverityLow}, {c.Unknown, vulnscan.SeverityUnknown}} {
		if item.n > 0 {
			parts = append(parts, healthSpan(fmt.Sprintf("%d %s", item.n, item.sev), vulnSeverityColor(item.sev), restore))
		}
	}
	return strings.Join(parts, " · ")
}

// vulnMark is the tree's mark for a container's image: a red or amber
// triangle for critical or high findings, nothing otherwise, so the tree
// only draws attention where it's due.
func (m Model) vulnMark(ctr domain.Container) (string, lipgloss.Color, bool) {
	r, ok := m.vulnReport(ctr.ImageID)
	if !ok {
		return "", "", false
	}
	c := m.vulnCounts(r)
	switch {
	case c.Critical > 0:
		return "▲", activePalette.Bad, true
	case c.High > 0:
		return "▲", activePalette.Warn, true
	}
	return "", "", false
}

// vulnStatusLine is the scanner state shown under the panel's title.
func (m Model) vulnStatusLine(renderer tideui.Renderer, width int) string {
	v := m.vulns
	switch {
	case m.settings.Security.ScannerOff():
		return "Scanning is off (Settings → Security → Vulnerability scanner)."
	case v.missing:
		return "Trivy isn't installed."
	case v.running != nil:
		return m.vulnProgressLine(renderer, width)
	}
	info := v.info
	if info.Version == "" {
		return "Scanner: checking…"
	}
	line := "Scanner: " + info.Name()
	if info.HasDB() {
		line += "  ·  database " + info.DBUpdated.Local().Format("2006-01-02 15:04")
	} else {
		line += "  ·  the first scan downloads its database (" + vulnDBSize + ")"
	}
	return line
}

func (m Model) vulnMissingRows() []string {
	rows := []string{
		"Trivy isn't installed.",
		"",
		"WhatTheDock uses Trivy, a free open-source scanner, to find known",
		"vulnerabilities in images. It runs on this machine; image contents",
		"aren't uploaded anywhere. Install it, then press V again:",
		"",
	}
	for _, hint := range vulnscan.InstallHint() {
		rows = append(rows, "  "+hint)
	}
	return append(rows, "", "More: https://trivy.dev/latest/getting-started/installation/")
}

func (m Model) vulnsOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(118, max(40, m.width-6))
	bodyWidth := width - 4
	p := m.vulns.panel
	title := "Vulnerabilities"
	if m.vulns.missing && !m.settings.Security.ScannerOff() {
		return vulnPanelOverlay(renderer, title, width, m.vulnMissingRows(), "Esc close")
	}
	if p.mode == vulnModeImages {
		return m.vulnImagesOverlay(renderer, width, bodyWidth)
	}
	restore := rowForeground(renderer, false, false)
	report, ok := m.vulnReport(p.imageID)
	header := p.image + "  " + muted(short(p.imageID, 19), restore)
	running, queued := m.vulnScanning(p.imageID)
	if !ok && running {
		// Nothing to show yet but the scan itself: give it the panel.
		rows := append([]string{header, ""}, m.vulnProgressBlock(renderer, bodyWidth)...)
		return vulnPanelOverlay(renderer, title, width, rows, "x cancel  Esc close (the scan keeps going)")
	}
	rows := []string{header, m.vulnStatusLine(renderer, bodyWidth)}
	if !ok {
		switch {
		case queued:
			rows = append(rows, "", fmt.Sprintf("Waiting: %s ahead of this one.", countLabel(m.vulnQueuePosition(p.imageID), "scan")))
		case m.vulns.failed[p.imageID] != "":
			rows = append(rows, "", healthSpan("Scan failed: "+m.vulns.failed[p.imageID], activePalette.Bad, restore), "", "Press r to try again.")
		default:
			rows = append(rows, "", "Not scanned yet. Press r to scan.")
		}
		return vulnPanelOverlay(renderer, title, width, rows, "r scan  Esc close")
	}
	counts := m.vulnCounts(report)
	hidden := len(report.Findings) - counts.Total()
	summary := vulnCountsLine(counts, restore)
	if counts.Fixable > 0 {
		summary += "   ·   " + fmt.Sprintf("%d fixable", counts.Fixable)
	}
	if hidden > 0 {
		summary += "   ·   " + fmt.Sprintf("%d hidden", hidden)
	}
	meta := []string{}
	if report.OS != "" {
		meta = append(meta, report.OS)
	}
	meta = append(meta, "scanned "+emptyAs(imageCheckAge(report.ScannedAt), "now")+" ago")
	if report.Source == string(vulnscan.SourceRegistry) {
		meta = append(meta, "from the registry")
	}
	if m.vulnStale(report) {
		meta = append(meta, healthSpan("newer database available, r rescans", activePalette.Warn, restore))
	}
	rows = append(rows, summary+"   ·   "+strings.Join(meta, "  ·  "))
	findings := m.vulnFindings(report)

	if p.detail && len(findings) > 0 {
		f := findings[clamp(p.cursor, 0, len(findings)-1)]
		var detail []string
		for _, line := range vulnFindingDetail(f, m.settings.Security.IgnoredSet()) {
			detail = append(detail, wrapHelpText(line, bodyWidth)...)
		}
		budget := m.vulnListBudget() + 1
		start := clamp(p.scroll, 0, max(0, len(detail)-budget))
		rows = append(rows, "")
		rows = append(rows, detail[start:min(start+budget, len(detail))]...)
		return vulnPanelOverlay(renderer, title, width, rows, "↑↓ scroll  o open advisory  c copy ID  i ignore  Esc back")
	}

	filterBar := make([]string, len(vulnFilters))
	for i, f := range vulnFilters {
		filterBar[i] = f.label
		if i == p.filter {
			filterBar[i] = "[" + f.label + "]"
		}
	}
	search := p.query
	if p.search {
		search += "▏"
	}
	bar := strings.Join(filterBar, " ") + "   f fixable " + onOff(p.fixable) + "   h hidden " + onOff(p.showHidden) + "   / " + emptyAs(search, "search")
	rows = append(rows, bar)
	if len(findings) == 0 {
		msg := "Nothing matches these filters."
		if len(report.Findings) == 0 {
			msg = "No known vulnerabilities in this image."
			if report.OS == "" {
				msg += " (No OS package database was found; only language packages were checked.)"
			}
		}
		rows = append(rows, "", msg)
		return vulnPanelOverlay(renderer, title, width, rows, m.vulnFindingsHints())
	}
	sevW, idW, verW := 4, min(20, max(14, bodyWidth/6)), min(34, max(16, bodyWidth/4))
	pkgW := min(22, max(10, bodyWidth/6))
	titleW := max(1, bodyWidth-2-sevW-idW-pkgW-verW-8)
	cell := func(sev, id, pkg, ver, text string) string {
		return imageTableCell(sev, sevW) + "  " + imageTableCell(id, idW) + "  " + imageTableCell(pkg, pkgW) + "  " + imageTableCell(ver, verW) + "  " + imageTableCell(text, titleW)
	}
	rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{Prefix: "  ", Text: cell("SEV", "ID", "PACKAGE", "INSTALLED → FIXED", "TITLE"), Muted: true}, bodyWidth))
	cursor := clamp(p.cursor, 0, len(findings)-1)
	start, end := visibleRange(len(findings), cursor, m.vulnListBudget())
	ignored := m.settings.Security.IgnoredSet()
	for i := start; i < end; i++ {
		f := findings[i]
		ver := f.Installed + " → " + emptyAs(f.FixedFor(), "no fix")
		selected := i == cursor
		fg := rowForeground(renderer, selected, false)
		sev := healthSpan(imageTableCell(severityShort(f.Severity), sevW), vulnSeverityColor(f.Severity), fg)
		text := sev + "  " + strings.TrimPrefix(cell("", f.ID, f.Package, ver, emptyAs(f.Title, f.Description)), imageTableCell("", sevW)+"  ")
		prefix := "  "
		if ignored[f.ID] || ignored[f.Key()] {
			prefix = "– "
		}
		rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{Prefix: prefix, Text: text, Selected: selected}, bodyWidth))
	}
	rows = append(rows, fmt.Sprintf("%d–%d / %d", start+1, end, len(findings)))
	return vulnPanelOverlay(renderer, title, width, rows, m.vulnFindingsHints())
}

func (m Model) vulnFindingsHints() string {
	back := "Esc close"
	if m.vulns.panel.fromList {
		back = "Esc back"
	}
	return "Tab severity  f fixable  / search  Enter details  o advisory  c copy  i ignore  r rescan  " + back
}

func vulnFindingDetail(f vulnscan.Finding, ignored map[string]bool) []string {
	rows := []string{f.ID + "  ·  " + strings.ToUpper(f.Severity.String())}
	if f.Title != "" {
		rows = append(rows, f.Title)
	}
	rows = append(rows, "", fmt.Sprintf("%-12s%s", "Package", f.Package), fmt.Sprintf("%-12s%s", "Installed", f.Installed))
	if f.Fixed != "" {
		fixed := f.FixedFor()
		if fixed != f.Fixed {
			fixed += " (fixes on other release lines: " + f.Fixed + ")"
		}
		rows = append(rows, fmt.Sprintf("%-12s%s", "Fixed in", fixed))
	} else {
		rows = append(rows, fmt.Sprintf("%-12s%s", "Fixed in", "no fixed version ("+strings.ReplaceAll(emptyAs(f.Status, "affected"), "_", " ")+")"))
	}
	where := f.Target
	if where == "os" {
		where = "OS packages"
	}
	rows = append(rows, fmt.Sprintf("%-12s%s (%s)", "Found in", where, f.Kind))
	if f.URL != "" {
		rows = append(rows, fmt.Sprintf("%-12s%s", "Advisory", f.URL))
	}
	if ignored[f.ID] || ignored[f.Key()] {
		rows = append(rows, fmt.Sprintf("%-12s%s", "Ignored", "yes (i to stop ignoring)"))
	}
	if f.Description != "" {
		rows = append(rows, "", f.Description)
	}
	if f.Fixed != "" {
		rows = append(rows, "", "To fix: update the image to one built with "+f.Package+" "+f.FixedFor()+" or later. Image Updates (U) shows whether a newer image fixes it.")
	}
	return rows
}

// filteredVulnImageRows applies the severity filter. Rendering and the key
// handler both use it, so the highlighted row is the one a key acts on.
func (m Model) filteredVulnImageRows(all []vulnImageRow) []vulnImageRow {
	filter := clamp(m.vulns.panel.filter, 0, len(vulnFilters)-1)
	if filter == 0 {
		return all
	}
	var list []vulnImageRow
	for _, row := range all {
		if !row.scanned {
			continue
		}
		if worst, any := row.counts.Worst(); any && worst >= vulnFilters[filter].min {
			list = append(list, row)
		}
	}
	return list
}

func (m Model) vulnImagesOverlay(renderer tideui.Renderer, width, bodyWidth int) *tideui.Overlay {
	p := m.vulns.panel
	all := m.vulnImageRows()
	critical, high, scanned, total := 0, 0, 0, len(all)
	for _, row := range all {
		if row.scanned {
			scanned++
			if row.counts.Critical > 0 {
				critical++
			} else if row.counts.High > 0 {
				high++
			}
		}
	}
	restore := rowForeground(renderer, false, false)
	first := fmt.Sprintf("%s   ·   %d images, %d scanned", m.provider.Host().Name, total, scanned)
	if critical > 0 {
		first += "   ·   " + healthSpan(fmt.Sprintf("%d with critical", critical), activePalette.Bad, restore)
	}
	if high > 0 {
		first += "   ·   " + healthSpan(fmt.Sprintf("%d with high", high), activePalette.Warn, restore)
	}
	rows := []string{first, m.vulnStatusLine(renderer, bodyWidth)}
	if total == 0 {
		rows = append(rows, "", "No containers on this system.")
		return vulnPanelOverlay(renderer, "Vulnerabilities", width, rows, "Esc close")
	}
	if p.filter > 0 {
		rows = append(rows, "Showing images with "+vulnFilters[p.filter].label+" findings (Tab changes)")
	} else {
		rows = append(rows, "")
	}
	list := m.filteredVulnImageRows(all)
	nameW := min(36, max(12, bodyWidth/4))
	// prefix 2, gaps 2+1+2, five count columns (28), age 9.
	ctrW := max(6, bodyWidth-2-nameW-5-28-9)
	cell := func(name, ctrs, crit, high, med, low, fix, age string) string {
		return imageTableCell(name, nameW) + "  " + imageTableCell(ctrs, ctrW) + " " + ansi.Truncate(fmt.Sprintf("%5s%5s%5s%5s%8s", crit, high, med, low, fix), 28, "") + "  " + imageTableCell(age, 9)
	}
	rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{Prefix: "  ", Text: cell("IMAGE", "CONTAINERS", "CRIT", "HIGH", "MED", "LOW", "FIXABLE", "SCANNED"), Muted: true}, bodyWidth))
	if len(list) == 0 {
		rows = append(rows, "", "No images match.")
		return vulnPanelOverlay(renderer, "Vulnerabilities", width, rows, "Tab filter  a scan all  Esc close")
	}
	cursor := clamp(p.listCursor, 0, len(list)-1)
	start, end := visibleRange(len(list), cursor, m.vulnListBudget())
	for i := start; i < end; i++ {
		row := list[i]
		names := make([]string, 0, len(row.containers))
		for _, c := range row.containers {
			names = append(names, c.DisplayName())
		}
		var text string
		running, queued := m.vulnScanning(row.imageID)
		switch {
		case running:
			text = cell(row.image, strings.Join(names, ", "), "", "", "", "", "", "scanning")
		case queued:
			text = cell(row.image, strings.Join(names, ", "), "", "", "", "", "", "queued")
		case m.vulns.failed[row.imageID] != "":
			text = cell(row.image, strings.Join(names, ", "), "", "", "", "", "", "failed")
		case !row.scanned:
			text = cell(row.image, strings.Join(names, ", "), "–", "–", "–", "–", "–", "never")
		default:
			c := row.counts
			age := imageCheckAge(row.report.ScannedAt)
			if m.vulnStale(row.report) {
				age += " (old)"
			}
			text = cell(row.image, strings.Join(names, ", "), itoa(c.Critical), itoa(c.High), itoa(c.Medium), itoa(c.Low), itoa(c.Fixable), age)
		}
		rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{Prefix: "  ", Text: text, Selected: i == cursor}, bodyWidth))
	}
	rows = append(rows, fmt.Sprintf("%d–%d / %d", start+1, end, len(list)))
	hints := "Enter findings  r scan  a scan all  Tab filter  Esc close"
	if m.vulns.running != nil {
		hints = "Enter findings  x cancel scans  Tab filter  Esc close (scans continue)"
	}
	return vulnPanelOverlay(renderer, "Vulnerabilities", width, rows, hints)
}

func muted(s string, restore lipgloss.Color) string {
	return healthSpan(s, activePalette.Muted, restore)
}

func vulnPanelOverlay(renderer tideui.Renderer, title string, width int, rows []string, hints string) *tideui.Overlay {
	for i, row := range rows {
		rows[i] = ansi.Truncate(row, width-4, "…")
	}
	body := strings.Join(rows, "\n") + "\n\n" + ansi.Truncate(hints, width-4, "…")
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: title, Content: renderer.RenderSoftBody(width, body), Width: width})
	return &overlay
}

// vulnInspectorValue is the Inspector's one-line summary for an image.
func (m Model) vulnInspectorValue(ctr domain.Container) (string, lipgloss.Color) {
	if m.settings.Security.ScannerOff() {
		return "scanning off", activePalette.Muted
	}
	running, queued := m.vulnScanning(ctr.ImageID)
	switch {
	case running:
		return m.vulnInspectorProgress(), activePalette.Info
	case queued:
		return "queued", activePalette.Muted
	}
	r, ok := m.vulnReport(ctr.ImageID)
	if !ok {
		if msg := m.vulns.failed[ctr.ImageID]; msg != "" {
			return "scan failed", activePalette.Bad
		}
		return "not scanned (V scans)", activePalette.Muted
	}
	c := m.vulnCounts(r)
	value := c.Summary()
	if c.Fixable > 0 {
		value += fmt.Sprintf(" (%d fixable)", c.Fixable)
	}
	color := activePalette.OK
	if worst, any := c.Worst(); any {
		color = vulnSeverityColor(worst)
	}
	return value, color
}

// vulnScannedAge is "3h ago" for the Inspector.
func vulnScannedAge(t time.Time) string {
	age := imageCheckAge(t)
	if age == "" {
		return ""
	}
	return age + " ago"
}

// vulnQueuePosition is how many scans run before key's: the running one
// and those queued ahead of it.
func (m Model) vulnQueuePosition(key string) int {
	n := 0
	if m.vulns.running != nil {
		n++
	}
	for _, j := range m.vulns.queue {
		if j.key == key {
			break
		}
		n++
	}
	return n
}
