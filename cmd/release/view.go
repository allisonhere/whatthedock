package main

import (
	"fmt"
	"strings"

	"github.com/allisonhere/tideui"
)

var renderer = tideui.NewRenderer(tideui.CatppuccinMocha, tideui.StyleOptions{Density: tideui.Compact, PaneCorners: tideui.RoundCorners})

func (m model) View() string {
	if m.quitting {
		return ""
	}
	width := 70
	if m.width > 0 {
		width = min(78, max(50, m.width-8))
	}
	var body string
	switch m.screen {
	case screenVersion:
		body = m.versionView(width)
	case screenCommit:
		body = m.commitView(width)
	case screenConfirm:
		body = m.confirmView(width)
	case screenRunning, screenDone:
		body = m.runningView(width)
	}
	panel := renderer.RenderSoftPanel(tideui.SoftPanel{Prefix: "whatthedock", Title: "release", Content: body, Width: width})
	return panel + "\n"
}

func (m model) versionView(width int) string {
	meta := renderer.Styles.DetailMeta
	lines := []string{
		meta.Render("branch   " + m.branch),
		meta.Render("latest   " + orDash(m.latestTag)),
	}
	if m.diffStat != "" {
		lines = append(lines, meta.Render("since    "+m.diffStat))
	}
	if m.dirty {
		lines = append(lines, renderer.Styles.StatusError.Render(" working tree has uncommitted changes "))
	}
	if m.dryRun {
		lines = append(lines, renderer.Styles.StatusNotice.Render(" dry run — no tag, push, or release will actually happen "))
	}

	if len(m.commits) > 0 {
		header := "Commits since " + m.latestTag + ":"
		if m.latestTag == "" {
			header = "Recent commits:"
		}
		lines = append(lines, "", meta.Render(header))
		for _, c := range m.commits {
			lines = append(lines, "  "+commitLine(c, width-6))
		}
	} else {
		lines = append(lines, "", meta.Render("No commits since "+m.latestTag+" — nothing new to release."))
	}

	lines = append(lines, "", "Version to release:", renderer.Styles.InputFocused.Width(max(20, width-12)).Render(m.versionInput+"█"))
	if m.versionErr != "" {
		lines = append(lines, renderer.Styles.StatusError.Render(" "+m.versionErr+" "))
	}
	hints := []tideui.SoftHint{{Key: "enter", Label: "continue"}}
	if m.dirty {
		hints = append(hints, tideui.SoftHint{Key: "c", Label: "commit changes"})
	}
	hints = append(hints, tideui.SoftHint{Key: "esc", Label: "quit"})
	lines = append(lines, "", renderer.RenderSoftHints(width-4, hints...))
	return renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
}

// commitView is screenCommit's body: the same "show real content, not a
// bare prompt" convention versionView/confirmView already use — the
// git-status file list is what makes committing from inside the tool
// transparent instead of a leap of faith.
func (m model) commitView(width int) string {
	meta := renderer.Styles.DetailMeta
	var lines []string
	if len(m.commitStatus) > 0 {
		lines = append(lines, meta.Render("Changes to commit:"))
		for _, s := range m.commitStatus {
			lines = append(lines, "  "+meta.Render(s))
		}
	} else {
		lines = append(lines, meta.Render("(nothing found — press esc)"))
	}
	if m.commitErr != nil {
		lines = append(lines, "", renderer.Styles.StatusError.Render(" "+m.commitErr.Error()+" "))
	}
	lines = append(lines, "", "Commit message:", renderer.Styles.InputFocused.Width(max(20, width-12)).Render(m.commitMessage+"█"))
	lines = append(lines, "", renderer.RenderSoftHints(width-4,
		tideui.SoftHint{Key: "enter", Label: "commit"},
		tideui.SoftHint{Key: "esc", Label: "back"},
	))
	return renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
}

func (m model) confirmView(width int) string {
	meta := renderer.Styles.DetailMeta
	lines := []string{meta.Render("This will:")}
	for _, s := range m.steps {
		lines = append(lines, "  "+s.label)
	}
	if m.dirty {
		lines = append(lines, "", renderer.Styles.StatusError.Render(" working tree has uncommitted changes — the tag will still point at HEAD "))
	}
	lines = append(lines, "", renderer.RenderSoftHints(width-4,
		tideui.SoftHint{Key: "y/enter", Label: "go"},
		tideui.SoftHint{Key: "n/esc", Label: "back"},
	))
	return renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
}

func (m model) runningView(width int) string {
	var lines []string
	for i, s := range m.steps {
		lines = append(lines, stepLine(s, i == m.current && m.screen == screenRunning && !s.done))
	}
	lines = append(lines, "")
	budget := 12
	logLines := m.log
	if len(logLines) > budget {
		logLines = logLines[len(logLines)-budget:]
	}
	for _, l := range logLines {
		lines = append(lines, renderer.Styles.DetailMeta.Render(l))
	}
	if m.screen == screenDone {
		lines = append(lines, "")
		if m.failed {
			lines = append(lines, renderer.Styles.StatusError.Render(" release failed — see log above "))
		} else {
			lines = append(lines, renderer.Styles.StatusSuccess.Render(" release complete "))
		}
		hints := []tideui.SoftHint{}
		if m.canPublish() {
			for _, t := range publishTargets {
				label := "publish " + t.label
				if status := m.published[t.target]; status != "" {
					label += " (" + status + ")"
				}
				hints = append(hints, tideui.SoftHint{Key: t.key, Label: label})
			}
		}
		hints = append(hints, tideui.SoftHint{Key: "q/enter", Label: "quit"})
		lines = append(lines, "", renderer.RenderSoftHints(width-4, hints...))
	}
	return renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
}

func stepLine(s stepStatus, active bool) string {
	glyph := "○"
	style := renderer.Styles.DetailMeta
	switch {
	case s.err != nil:
		glyph = "✗"
		style = renderer.Styles.StatusError
	case s.done:
		glyph = "✓"
		style = renderer.Styles.StatusSuccess
	case active:
		glyph = "●"
	}
	return style.Render(fmt.Sprintf(" %s %s", glyph, s.label))
}

func orDash(s string) string {
	if s == "" {
		return "(none yet)"
	}
	return s
}

// commitLine renders one "<sha> <subject>" log line with the sha in the
// theme's accent color and the subject in muted text, truncating the
// subject (not the sha) if the line is too wide for the panel.
func commitLine(line string, width int) string {
	sha, subject, ok := strings.Cut(line, " ")
	if !ok {
		return renderer.Styles.DetailMeta.Render(shortenText(line, width))
	}
	shaWidth := len(sha) + 1
	subject = shortenText(subject, max(1, width-shaWidth))
	return renderer.Styles.Badge.Render(sha) + " " + renderer.Styles.DetailMeta.Render(subject)
}

func shortenText(s string, width int) string {
	if width <= 0 || len(s) <= width {
		return s
	}
	if width <= 1 {
		return s[:width]
	}
	return s[:width-1] + "…"
}
