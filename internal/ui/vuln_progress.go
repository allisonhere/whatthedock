package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/allisonhere/tideui"
	"github.com/charmbracelet/lipgloss"

	"github.com/allisonhere/whatthedock/internal/vulnscan"
)

// The scan progress view: what the running scan is doing, as a list of
// steps with the current one spinning, a real bar for the database download
// (trivy reports its bytes) and a moving bar for steps that report nothing.

// vulnDBSize is the rough size of Trivy's vulnerability database, shown
// before its download has reported a total.
const vulnDBSize = "about 150 MB"

type vulnStep struct {
	stage vulnscan.Stage
	label string
}

// vulnSteps are the steps of the running scan. The database step is shown
// when a download is happening or has happened in this scan, or when none
// is on disk yet (so the first scan says what it's about to do).
func (m Model) vulnSteps(p vulnscan.Progress) []vulnStep {
	steps := []vulnStep{{vulnscan.StagePreparing, "Start the scanner"}}
	if p.Downloaded || p.Stage == vulnscan.StageDatabase || !m.vulns.info.HasDB() && p.Stage == vulnscan.StagePreparing {
		label := "Download " + emptyAs(p.Label, "the vulnerability database")
		steps = append(steps, vulnStep{vulnscan.StageDatabase, label})
	}
	layers := "Read the image's layers"
	if p.Source == vulnscan.SourceRegistry {
		layers = "Download and read the image's layers from the registry"
	}
	detect := "Check its packages for known vulnerabilities"
	if p.Packages > 0 {
		detect = fmt.Sprintf("Check %d %s packages", p.Packages, emptyAs(firstWord(p.OS), "OS"))
		if p.LangFiles > 0 {
			detect += fmt.Sprintf(" and %s", countLabel(p.LangFiles, "language file"))
		}
		detect += " for known vulnerabilities"
	}
	return append(steps, vulnStep{vulnscan.StageLayers, layers}, vulnStep{vulnscan.StageDetecting, detect})
}

func firstWord(s string) string {
	if i := strings.IndexByte(s, ' '); i >= 0 {
		return s[:i]
	}
	return s
}

// vulnElapsed is "0:12".
func vulnElapsed(start time.Time) string {
	if start.IsZero() {
		return ""
	}
	d := time.Since(start).Round(time.Second)
	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}

// vulnSourceLine says where the image is read from.
func (m Model) vulnSourceLine(p vulnscan.Progress) string {
	switch p.Source {
	case vulnscan.SourceRegistry:
		return "from the registry: " + short(p.Ref, 72)
	case vulnscan.SourceDaemon:
		if m.connectedSystem.Kind == "ssh" {
			return "through the SSH tunnel from " + emptyAs(m.connectedSystem.Name, "the remote host")
		}
		return "from " + engineName(m) + " on this machine"
	}
	return ""
}

func engineName(m Model) string {
	if strings.Contains(strings.ToLower(m.provider.Host().Name+" "+m.connectedSystem.DockerHost), "podman") {
		return "Podman"
	}
	return "Docker"
}

// vulnDownloadText is "33.2 of 148.1 MB · 22%".
func vulnDownloadText(p vulnscan.Progress) string {
	f, ok := p.Fraction()
	if !ok {
		return "starting… (" + vulnDBSize + ")"
	}
	mb := func(n int64) string { return fmt.Sprintf("%.1f", float64(n)/(1<<20)) }
	if vulnUnpacking(p) {
		return mb(p.Total) + " MB downloaded · unpacking…"
	}
	return fmt.Sprintf("%s of %s MB · %d%%", mb(p.Done), mb(p.Total), int(f*100))
}

// vulnUnpacking reports a finished download that trivy is still unpacking
// (a few silent seconds before it moves on).
func vulnUnpacking(p vulnscan.Progress) bool {
	return p.Stage == vulnscan.StageDatabase && p.Total > 0 && p.Done >= p.Total
}

// vulnIndeterminateBar is a block sliding back and forth along a track, for
// steps that report no progress of their own.
func vulnIndeterminateBar(renderer tideui.Renderer, frame, width int) string {
	width = max(4, width)
	block := min(8, max(2, width/6))
	span := width - block
	pos := frame % (2 * span)
	if pos > span {
		pos = 2*span - pos
	}
	bg, ok := renderer.Styles.DetailMeta.GetBackground().(lipgloss.Color)
	if !ok {
		bg = renderer.Styles.Theme.Bg
	}
	track := lipgloss.NewStyle().Background(bg).Foreground(renderer.Styles.Theme.Dimmed)
	fill := lipgloss.NewStyle().Background(bg).Foreground(renderer.Styles.Theme.BorderFocus)
	return track.Render(strings.Repeat("░", pos)) + fill.Render(strings.Repeat("█", block)) + track.Render(strings.Repeat("░", width-pos-block))
}

// vulnStageBar is the bar for the current stage: the download's real
// fraction, or the moving bar.
func (m Model) vulnStageBar(renderer tideui.Renderer, p vulnscan.Progress, width int) string {
	if f, ok := p.Fraction(); ok && !vulnUnpacking(p) {
		return updateProgressBar(renderer, int(f*100), width)
	}
	return vulnIndeterminateBar(renderer, m.statusPulseFrame, width)
}

// vulnProgressBlock is the full progress view, for a scan of an image
// that has no report to show yet.
func (m Model) vulnProgressBlock(renderer tideui.Renderer, width int) []string {
	v := m.vulns
	if v.running == nil {
		return nil
	}
	p := v.progress.get()
	restore := rowForeground(renderer, false, false)
	spin := healthSpan(spinnerGlyph(m.statusPulseFrame), activePalette.Info, restore)
	right := vulnElapsed(v.progress.startedAt())
	if v.batchTotal > 1 {
		right = fmt.Sprintf("image %d of %d · %s", v.batchDone+1, v.batchTotal, right)
	}
	title := spin + " Scanning " + v.running.label
	rows := []string{padBetween(title, muted(right, restore), width)}
	if src := m.vulnSourceLine(p); src != "" {
		rows = append(rows, "  "+muted(src, restore))
	}
	rows = append(rows, "")
	barWidth := max(10, min(48, width-12))
	for _, step := range m.vulnSteps(p) {
		switch {
		case step.stage < p.Stage:
			rows = append(rows, "  "+healthSpan("✓", activePalette.OK, restore)+" "+muted(step.label, restore))
		case step.stage == p.Stage:
			line := "  " + spin + " " + step.label
			if step.stage == vulnscan.StageDatabase {
				line += "   " + muted(vulnDownloadText(p), restore)
			}
			rows = append(rows, line)
			if step.stage == vulnscan.StageDatabase || step.stage == vulnscan.StageLayers {
				rows = append(rows, "    "+m.vulnStageBar(renderer, p, barWidth))
			}
		default:
			rows = append(rows, "  "+muted("○ "+step.label, restore))
		}
	}
	rows = append(rows, "")
	switch {
	case p.Note != "":
		rows = append(rows, healthSpan(p.Note, activePalette.Warn, restore))
	case p.Stage == vulnscan.StageDatabase || !v.info.HasDB() && p.Stage == vulnscan.StagePreparing:
		rows = append(rows, muted("The database ("+vulnDBSize+") is downloaded once, then kept up to date. Later scans take seconds.", restore))
	case p.Stage == vulnscan.StageLayers:
		rows = append(rows, muted("Large images take longer; nothing is uploaded anywhere.", restore))
	}
	if p.OS != "" {
		rows = append(rows, muted("Found "+p.OS+".", restore))
	}
	// A constant height, so the panel doesn't jump as steps come and go.
	for len(rows) < vulnProgressRows {
		rows = append(rows, "")
	}
	return rows
}

// vulnProgressRows is the progress view's height: title, source, gap,
// four steps and a bar, gap, and two lines of notes.
const vulnProgressRows = 12

// vulnProgressLine is the one-line progress for the panel's header, when a
// report is already on screen (a rescan) or in the image list.
func (m Model) vulnProgressLine(renderer tideui.Renderer, width int) string {
	v := m.vulns
	if v.running == nil {
		return ""
	}
	p := v.progress.get()
	restore := rowForeground(renderer, false, false)
	what := "starting"
	switch p.Stage {
	case vulnscan.StageDatabase:
		what = "downloading the database"
		if strings.Contains(p.Label, "Java") {
			what = "downloading the Java database"
		}
	case vulnscan.StageLayers:
		what = "reading layers"
	case vulnscan.StageDetecting:
		what = "checking packages"
	}
	line := healthSpan(spinnerGlyph(m.statusPulseFrame), activePalette.Info, restore) + " Scanning " + short(v.running.label, 40) + m.vulnBatchLabel() + " · " + what
	tail := "  " + muted(vulnElapsed(v.progress.startedAt()), restore)
	if f, ok := p.Fraction(); ok && !vulnUnpacking(p) {
		tail = fmt.Sprintf(" %3d%%", int(f*100)) + tail
	} else if vulnUnpacking(p) {
		what = "unpacking the database"
		line = healthSpan(spinnerGlyph(m.statusPulseFrame), activePalette.Info, restore) + " Scanning " + short(v.running.label, 40) + m.vulnBatchLabel() + " · " + what
	}
	barWidth := min(24, max(8, width-lipgloss.Width(line)-lipgloss.Width(tail)-2))
	return line + "  " + m.vulnStageBar(renderer, p, barWidth) + tail
}

// vulnInspectorProgress is the Inspector's short form: "scanning · 22%".
func (m Model) vulnInspectorProgress() string {
	p := m.vulns.progress.get()
	switch p.Stage {
	case vulnscan.StageDatabase:
		if vulnUnpacking(p) {
			return "scanning · unpacking database"
		}
		if f, ok := p.Fraction(); ok {
			return fmt.Sprintf("scanning · database %d%%", int(f*100))
		}
		return "scanning · downloading database"
	case vulnscan.StageLayers:
		return "scanning · reading layers"
	case vulnscan.StageDetecting:
		return "scanning · checking packages"
	}
	return "scanning…"
}

func (p *vulnProgress) startedAt() time.Time {
	if p == nil {
		return time.Time{}
	}
	return p.started
}

// padBetween puts right at the end of a width-wide line after left.
func padBetween(left, right string, width int) string {
	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 2 {
		return left + "  " + right
	}
	return left + strings.Repeat(" ", gap) + right
}
