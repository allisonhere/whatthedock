package ui

import (
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/allisonhere/tideui"
	"github.com/charmbracelet/x/ansi"

	"github.com/allisonhere/whatthedock/internal/files"
)

// filesPageRows is how many entries a pane shows: the screen minus the
// top bar, status bar, pane borders, pane header and the pane footer.
func (m Model) filesPageRows() int { return max(1, m.height-1-5) }

// filesPreviewRows is how many lines the preview modal shows.
func (m Model) filesPreviewRows() int { return max(3, m.height-12) }

// renderFilesScreen draws the browser in place of the main view: two
// panes, this machine and the container, over a status bar.
func (m Model) renderFilesScreen(renderer tideui.Renderer, width, height int) string {
	s := m.filesUI
	leftWidth := width / 2
	panes := [3]tideui.Pane{
		m.renderFilesPane(renderer, filesLeft, max(1, leftWidth-2)),
		m.renderFilesPane(renderer, filesRight, max(1, width-leftWidth-2)),
	}
	hints := "c copy  m move  y/x/p clip  F2 rename  n dir  N file  del  P perms  O owner  v view  e edit  ? keys  q close"
	if s.busy {
		hints = "esc cancel"
	}
	return renderer.Render(tideui.Layout{
		Width:        width,
		Height:       height,
		Mode:         tideui.SidebarOnly,
		SidebarRatio: 0.5,
		Panes:        panes,
		Status:       &tideui.StatusBar{Left: m.filesStatusLeft(), Right: hints},
		Modal:        m.renderFilesModal(renderer),
	})
}

func (m Model) filesStatusLeft() string {
	s := m.filesUI
	if !s.busy || s.progress == nil {
		return m.status
	}
	label, _ := s.progress.label.Load().(string)
	done, total := s.progress.done.Load(), s.progress.total.Load()
	if total <= 0 {
		if done < 0 {
			done = 0
		}
		return fmt.Sprintf("%s  %s", label, formatBytes(uint64(done)))
	}
	fraction := float64(done) / float64(total)
	return fmt.Sprintf("%s  %s  %s / %s", label, textBar(fraction, 16), formatBytes(uint64(done)), formatBytes(uint64(total)))
}

func textBar(fraction float64, width int) string {
	if fraction < 0 {
		fraction = 0
	} else if fraction > 1 {
		fraction = 1
	}
	filled := int(fraction * float64(width))
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled) + fmt.Sprintf(" %3.0f%%", fraction*100)
}

func (m Model) renderFilesPane(renderer tideui.Renderer, pane, width int) tideui.Pane {
	s := m.filesUI
	p := s.panes[pane]
	label := "this machine"
	if p.fs != nil {
		label = p.fs.Label()
	}
	title := label + ": " + p.dir
	hint := ""
	if n := len(p.selected); n > 0 {
		hint = fmt.Sprintf("%d selected", n)
	}
	rows := m.filesPageRows()
	var lines []string
	switch {
	case p.err != "" && len(p.all) == 0:
		lines = append(lines, renderer.Styles.DetailMeta.Render(ansi.Truncate(p.err, width, "…")))
	case p.loading && len(p.all) == 0:
		lines = append(lines, renderer.Styles.DetailMeta.Render("loading…"))
	default:
		entries := s.visible(pane)
		start, end := visibleRange(len(entries), p.cursor, rows)
		for i := start; i < end; i++ {
			lines = append(lines, m.renderFilesRow(renderer, pane, entries[i], i == p.cursor, width))
		}
		if len(entries) == 0 {
			lines = append(lines, renderer.Styles.DetailMeta.Render("empty"))
		}
	}
	for len(lines) < rows {
		lines = append(lines, "")
	}
	lines = append(lines, renderer.Styles.DetailMeta.Render(ansi.Truncate(m.filesPaneFooter(pane), width, "…")))
	return tideui.Pane{Title: title, Hint: hint, Content: strings.Join(lines, "\n"), Focused: pane == s.active}
}

func (m Model) renderFilesRow(renderer tideui.Renderer, pane int, entry files.Entry, atCursor bool, width int) string {
	s := m.filesUI
	p := s.panes[pane]
	active := pane == s.active
	mark := "  "
	switch {
	case p.selected[entry.Name]:
		mark = markGlyph(renderer) + " "
	case atCursor && !active:
		mark = "› "
	}
	name := entry.Name
	switch {
	case entry.Name == "..":
	case entry.Kind == files.KindDir:
		name += "/"
	case entry.Kind == files.KindSymlink:
		if entry.LinksToDir {
			name += "/"
		}
		if entry.LinkTarget != "" {
			name += " → " + entry.LinkTarget
		}
	}
	suffix := ""
	if entry.Name != ".." && width >= 70 {
		// Permissions and owner, like ls -l, when the pane has room.
		perms := strings.TrimPrefix(entry.Mode.Perm().String(), "-")
		if entry.Mode&fs.ModeSetuid != 0 || entry.Mode&fs.ModeSetgid != 0 || entry.Mode&fs.ModeSticky != 0 {
			perms = files.OctalMode(entry.Mode)
		}
		suffix = fmt.Sprintf("%-9s %-13s  ", perms, ansi.Truncate(entry.OwnerLabel(), 13, "…"))
	}
	if entry.Name != ".." {
		bytes := entry.Size
		if bytes < 0 {
			bytes = 0
		}
		size := formatBytes(uint64(bytes))
		if entry.Openable() {
			size = "dir"
		}
		suffix += fmt.Sprintf("%6s", size)
		if width >= 40 && !entry.Modified.IsZero() {
			suffix += "  " + filesTime(entry.Modified)
		}
	}
	return renderer.RenderRow(tideui.Row{
		Prefix: mark, Text: name, Suffix: suffix,
		Selected: atCursor && active, Muted: entry.Hidden() && entry.Name != "..",
	}, width)
}

func filesTime(t time.Time) string {
	if time.Since(t) > 180*24*time.Hour || t.After(time.Now().Add(24*time.Hour)) {
		return t.Format("Jan _2  2006")
	}
	return t.Format("Jan _2 15:04")
}

func (m Model) filesPaneFooter(pane int) string {
	s := m.filesUI
	p := s.panes[pane]
	count := len(s.visible(pane))
	if count > 0 && s.visible(pane)[0].Name == ".." {
		count--
	}
	parts := []string{countLabel(count, "item")}
	if n := len(p.selected); n > 0 {
		var size int64
		for _, entry := range p.all {
			if p.selected[entry.Name] && !entry.Openable() {
				size += entry.Size
			}
		}
		parts = append(parts, fmt.Sprintf("%d selected · %s", n, formatBytes(uint64(size))))
	}
	if p.filter != "" {
		parts = append(parts, "filter: "+p.filter)
	}
	if s.sort != filesSortName || s.reverse {
		order := "sorted by " + s.sort.String()
		if s.reverse {
			order += " ↓"
		}
		parts = append(parts, order)
	}
	if p.partial {
		parts = append(parts, "partial listing")
	}
	if p.fs != nil {
		if caps := p.fs.Caps(); !caps.Modify && caps.Reason != "" {
			parts = append(parts, caps.Reason)
		}
	}
	return strings.Join(parts, " · ")
}

// renderFilesModal draws whichever prompt is open, or nothing.
func (m Model) renderFilesModal(renderer tideui.Renderer) *tideui.Overlay {
	s := m.filesUI
	width := min(72, max(40, m.width-8))
	content := width - 4
	panel := func(title string, lines ...string) *tideui.Overlay {
		body := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: title, Content: body, Width: width})
		return &overlay
	}
	meta := func(text string) string { return renderer.Styles.DetailMeta.Width(content).Render(text) }
	switch {
	case s.prompt.kind == filesPromptChmod || s.prompt.kind == filesPromptChown:
		input := renderer.Styles.InputFocused.Width(max(20, content-4)).Render(s.prompt.text + "▏")
		lines := []string{input}
		if s.prompt.kind == filesPromptChmod {
			preview := "octal, like 644 (rw-r--r--) or 755 (rwxr-xr-x)"
			if mode, ok := files.ParseOctalMode(s.prompt.text); ok {
				preview = strings.TrimPrefix(mode.Perm().String(), "-")
			}
			lines = append(lines, meta(preview))
		} else {
			lines = append(lines, meta("user, user:group or :group, by name or number"))
		}
		hints := []tideui.SoftHint{{Key: "enter", Label: "apply"}, {Key: "esc", Label: "cancel"}}
		if s.prompt.canRecurse {
			box := "[ ]"
			if s.prompt.recursive {
				box = "[x]"
			}
			lines = append(lines, "", meta(box+" also everything inside the folder"))
			hints = append(hints, tideui.SoftHint{Key: "tab", Label: "toggle"})
		}
		lines = append(lines, "", renderer.RenderSoftHints(content, hints...))
		return panel(s.prompt.title, lines...)
	case s.prompt.kind != filesPromptNone:
		input := renderer.Styles.InputFocused.Width(max(20, content-4)).Render(s.prompt.text + "▏")
		return panel(s.prompt.title, input, "", renderer.RenderSoftHints(content,
			tideui.SoftHint{Key: "enter", Label: "ok"}, tideui.SoftHint{Key: "esc", Label: "cancel"}))
	case s.retry != nil:
		return panel("permission denied",
			meta(s.retry.label+": "+s.retry.err), "",
			meta("The container's own user isn't allowed to do this."), meta("Run it again as root?"), "",
			renderer.RenderSoftHints(content,
				tideui.SoftHint{Key: "y", Label: "retry as root"}, tideui.SoftHint{Key: "n", Label: "leave it"}))
	case s.help:
		return panel("files keys", filesHelpLines(content)...)
	case s.edit != nil:
		return panel("file changed",
			meta(s.edit.fs.Base(s.edit.path)+" changed in the container while you were editing it. Overwrite it with your edit?"),
			"", renderer.RenderSoftHints(content,
				tideui.SoftHint{Key: "y", Label: "overwrite"}, tideui.SoftHint{Key: "n", Label: "discard my edit"}))
	case s.deleting != nil:
		lines := []string{meta("Delete " + filesItemsLabel(s.deleting) + "? Folders are deleted with everything in them. This can't be undone."), ""}
		for i, item := range s.deleting {
			if i == 8 {
				lines = append(lines, meta(fmt.Sprintf("  … and %d more", len(s.deleting)-8)))
				break
			}
			name := item.name
			if item.isDir {
				name += "/"
			}
			lines = append(lines, meta("  "+name))
		}
		lines = append(lines, "", renderer.RenderSoftHints(content,
			tideui.SoftHint{Key: "y", Label: "delete"}, tideui.SoftHint{Key: "n/esc", Label: "cancel"}))
		return panel("delete", lines...)
	case s.conflict != nil:
		op := s.conflict
		item := op.items[op.ask]
		question := item.name + " already exists in " + op.dstDir + "."
		replace := tideui.SoftHint{Key: "o", Label: "replace"}
		if op.samePath[op.ask] {
			question = "You are " + op.verb() + "ing " + item.name + " onto itself."
			replace = tideui.SoftHint{}
		}
		return panel(op.verb()+": name in use",
			meta(question), "",
			renderer.RenderSoftHints(content, replace,
				tideui.SoftHint{Key: "k", Label: "keep both"}, tideui.SoftHint{Key: "s", Label: "skip"}, tideui.SoftHint{Key: "esc", Label: "cancel"}),
			meta("Shift (O / K / S) applies the choice to every remaining conflict."))
	case s.preview != nil:
		return m.renderFilesPreview(renderer)
	}
	return nil
}

func (m Model) renderFilesPreview(renderer tideui.Renderer) *tideui.Overlay {
	preview := m.filesUI.preview
	width := max(40, m.width-6)
	content := width - 4
	var lines []string
	if preview.note != "" {
		lines = append(lines, renderer.Styles.DetailMeta.Render(preview.note))
	} else {
		rows := m.filesPreviewRows()
		end := min(len(preview.lines), preview.scroll+rows)
		for _, line := range preview.lines[preview.scroll:end] {
			lines = append(lines, ansi.Truncate(line, content, "…"))
		}
		for len(lines) < rows {
			lines = append(lines, "")
		}
		lines = append(lines, renderer.Styles.DetailMeta.Render(fmt.Sprintf("lines %d–%d of %d", min(preview.scroll+1, len(preview.lines)), end, len(preview.lines))))
	}
	lines = append(lines, "", renderer.RenderSoftHints(content,
		tideui.SoftHint{Key: "j/k", Label: "scroll"}, tideui.SoftHint{Key: "esc", Label: "close"}))
	body := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: preview.title, Content: body, Width: width})
	return &overlay
}

var filesHelpEntries = [][2]string{
	{"Tab / ← →", "switch panes"},
	{"Enter, l / Backspace, h", "open a folder (or view a file) / go up"},
	{"Space, a, Esc", "select, select all, clear"},
	{"c / m", "copy / move to the other pane"},
	{"y / x / p", "copy / cut, then paste into the current folder"},
	{"F2", "rename"},
	{"P / O", "change permissions / owner (Tab: folder contents too)"},
	{"n / N", "new folder / new file"},
	{"Delete", "delete (asks first)"},
	{"v / e", "view / edit in $EDITOR"},
	{"/ s S .", "filter, sort, reverse, hidden files"},
	{"~ / :", "home / go to a path"},
	{"r", "reload both panes"},
	{"q / Esc", "close"},
}

func filesHelpLines(width int) []string {
	var lines []string
	for _, entry := range filesHelpEntries {
		lines = append(lines, ansi.Truncate(fmt.Sprintf("%-24s %s", entry[0], entry[1]), width, "…"))
	}
	return append(lines, "", "press any key to close")
}
