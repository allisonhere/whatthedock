package ui

import (
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/files"
)

// handleFilesKey routes a key in the file browser. Modal states (a prompt,
// confirm, conflict question, preview or help) take keys first.
func (m Model) handleFilesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		m.closeFilesBrowser()
		m.cleanup()
		return m, tea.Quit
	}
	s := &m.filesUI
	switch {
	case s.prompt.kind != filesPromptNone:
		return m.handleFilesPromptKey(msg)
	case s.help:
		s.help = false
		return m, nil
	case s.retry != nil:
		retry := s.retry
		switch key {
		case "y", "enter":
			s.retry = nil
			m.status, m.statusErr = retry.label+" as root…", false
			if retry.op != nil {
				return m.filesRunOpFrom(retry.op, retry.from)
			}
			return m, retry.simple
		case "n", "esc", "q":
			s.retry = nil
		}
		return m, nil
	case s.edit != nil:
		edit := s.edit
		switch key {
		case "y", "enter":
			s.edit = nil
			m.status, m.statusErr = "saving "+edit.fs.Base(edit.path)+"…", false
			return m, m.filesWritePendingCmd(edit)
		case "n", "esc", "q":
			s.edit = nil
			_ = os.Remove(edit.temp)
			m.status, m.statusErr = "edit discarded: "+edit.fs.Base(edit.path)+" changed in the container", false
		}
		return m, nil
	case s.deleting != nil:
		items := s.deleting
		switch key {
		case "y", "enter":
			s.deleting = nil
			m.status, m.statusErr = "deleting "+filesItemsLabel(items)+"…", false
			return m, m.filesDeleteCmd(s.active, items)
		case "n", "esc", "q":
			s.deleting = nil
		}
		return m, nil
	case s.conflict != nil:
		switch key {
		case "o":
			return m.filesResolve(filesReplace, false)
		case "O":
			return m.filesResolve(filesReplace, true)
		case "s":
			return m.filesResolve(filesSkip, false)
		case "S":
			return m.filesResolve(filesSkip, true)
		case "k":
			return m.filesResolve(filesKeepBoth, false)
		case "K":
			return m.filesResolve(filesKeepBoth, true)
		case "esc", "q":
			s.conflict = nil
			m.status, m.statusErr = "cancelled", false
		}
		return m, nil
	case s.preview != nil:
		return m.handleFilesPreviewKey(key)
	case s.busy:
		if key == "esc" || key == "x" {
			if s.cancel != nil {
				s.cancel()
			}
			m.status, m.statusErr = "cancelling…", false
		}
		return m, nil
	}

	pane := &s.panes[s.active]
	switch key {
	case "q":
		m.closeFilesBrowser()
	case "esc":
		switch {
		case pane.filter != "":
			pane.filter = ""
			m.filesSetCursorTo(s.active, "")
		case len(pane.selected) > 0:
			pane.selected = nil
		default:
			m.closeFilesBrowser()
		}
	case "tab", "shift+tab", "left", "right":
		s.active = 1 - s.active
	case "up", "k":
		m.filesMoveCursor(-1)
	case "down", "j":
		m.filesMoveCursor(1)
	case "pgup", "ctrl+u":
		m.filesMoveCursor(-m.filesPageRows())
	case "pgdown", "ctrl+d":
		m.filesMoveCursor(m.filesPageRows())
	case "home", "g":
		pane.cursor = 0
	case "end", "G":
		m.filesMoveCursor(1 << 30)
	case "enter", "l":
		entry, ok := s.cursorEntry(s.active)
		if !ok {
			return m, nil
		}
		if entry.Name == ".." {
			return m, m.filesNavigate(pane.fs.Parent(pane.dir), pane.fs.Base(pane.dir))
		}
		if entry.Openable() {
			return m, m.filesNavigate(pane.fs.Join(pane.dir, entry.Name), "")
		}
		if key == "enter" {
			cmd := m.filesPreviewCmd(s.active, entry)
			return m, cmd
		}
	case "backspace", "h":
		if parent := pane.fs.Parent(pane.dir); parent != pane.dir {
			return m, m.filesNavigate(parent, pane.fs.Base(pane.dir))
		}
	case " ":
		if entry, ok := s.cursorEntry(s.active); ok && entry.Name != ".." {
			if pane.selected == nil {
				pane.selected = map[string]bool{}
			}
			if pane.selected[entry.Name] {
				delete(pane.selected, entry.Name)
			} else {
				pane.selected[entry.Name] = true
			}
		}
		m.filesMoveCursor(1)
	case "a":
		rows := s.visible(s.active)
		all := len(rows) > 0
		for _, entry := range rows {
			if entry.Name != ".." && !pane.selected[entry.Name] {
				all = false
			}
		}
		pane.selected = nil
		if !all {
			pane.selected = map[string]bool{}
			for _, entry := range rows {
				if entry.Name != ".." {
					pane.selected[entry.Name] = true
				}
			}
		}
	case "c":
		return m.filesCopyToOther(filesOpCopy)
	case "m":
		return m.filesCopyToOther(filesOpMove)
	case "y":
		m.filesYank(false)
	case "x":
		if !pane.fs.Caps().Modify {
			m.status, m.statusErr = "cut: "+emptyAs(pane.fs.Caps().Reason, "this side can't delete files"), true
			return m, nil
		}
		m.filesYank(true)
	case "p":
		return m.filesPaste()
	case "f2":
		entry, ok := s.cursorEntry(s.active)
		if !ok || entry.Name == ".." {
			return m, nil
		}
		if !pane.fs.Caps().Modify {
			m.status, m.statusErr = "rename: "+emptyAs(pane.fs.Caps().Reason, "not supported here"), true
			return m, nil
		}
		s.prompt = filesPrompt{kind: filesPromptRename, text: entry.Name, old: entry.Name, fs: pane.fs, dir: pane.dir, pane: s.active, title: "rename " + entry.Name}
	case "n":
		s.prompt = filesPrompt{kind: filesPromptMkdir, fs: pane.fs, dir: pane.dir, pane: s.active, title: "new folder in " + pane.dir}
	case "N":
		s.prompt = filesPrompt{kind: filesPromptNewFile, fs: pane.fs, dir: pane.dir, pane: s.active, title: "new file in " + pane.dir}
	case "delete":
		items := s.targets(s.active)
		if len(items) == 0 {
			return m, nil
		}
		if !pane.fs.Caps().Modify {
			m.status, m.statusErr = "delete: "+emptyAs(pane.fs.Caps().Reason, "not supported here"), true
			return m, nil
		}
		s.deleting = items
	case "v":
		if entry, ok := s.cursorEntry(s.active); ok && entry.Kind == files.KindFile {
			cmd := m.filesPreviewCmd(s.active, entry)
			return m, cmd
		}
	case "e":
		if entry, ok := s.cursorEntry(s.active); ok && entry.Kind == files.KindFile {
			m.status, m.statusErr = "opening "+entry.Name+"…", false
			return m, m.filesEditCmd(s.active, entry)
		}
	case "P":
		return m.filesOpenAttrPrompt(filesPromptChmod)
	case "O":
		return m.filesOpenAttrPrompt(filesPromptChown)
	case "/":
		s.prompt = filesPrompt{kind: filesPromptFilter, text: pane.filter, pane: s.active, title: "filter"}
	case ":":
		s.prompt = filesPrompt{kind: filesPromptPath, text: pane.dir, pane: s.active, title: "go to path"}
	case "~":
		return m, m.filesNavigate(pane.fs.Home(), "")
	case "s":
		s.sort = (s.sort + 1) % 3
		m.status, m.statusErr = "sort by "+s.sort.String(), false
	case "S":
		s.reverse = !s.reverse
	case ".":
		s.showHidden = !s.showHidden
		m.filesSetCursorTo(s.active, "")
	case "r":
		return m, tea.Batch(m.filesReload(filesLeft), m.filesReload(filesRight))
	case "?":
		s.help = true
	}
	return m, nil
}

// filesOpenAttrPrompt opens the change-permissions or change-owner prompt
// for the active pane's targets, prefilled from the entry under the cursor.
func (m Model) filesOpenAttrPrompt(kind filesPromptKind) (tea.Model, tea.Cmd) {
	s := &m.filesUI
	pane := s.panes[s.active]
	caps := pane.fs.Caps()
	if kind == filesPromptChmod && !caps.Chmod {
		m.status, m.statusErr = "permissions: "+emptyAs(caps.Reason, "this side has no chmod"), true
		return m, nil
	}
	if kind == filesPromptChown && !caps.Chown {
		reason := "this side has no chown"
		if _, local := pane.fs.(*files.LocalFS); local {
			reason = "changing owners on this machine needs root; use chown in a terminal"
		} else if caps.Reason != "" {
			reason = caps.Reason
		}
		m.status, m.statusErr = "owner: "+reason, true
		return m, nil
	}
	items := s.targets(s.active)
	if len(items) == 0 {
		return m, nil
	}
	canRecurse := false
	for _, item := range items {
		if item.isDir {
			canRecurse = true
		}
	}
	entry, _ := s.cursorEntry(s.active)
	prompt := filesPrompt{kind: kind, pane: s.active, items: items, canRecurse: canRecurse}
	if kind == filesPromptChmod {
		prompt.title = "permissions for " + filesItemsLabel(items)
		prompt.text = strings.TrimPrefix(files.OctalMode(entry.Mode), "0")
	} else {
		prompt.title = "owner for " + filesItemsLabel(items)
		prompt.text = entry.OwnerLabel()
	}
	s.prompt = prompt
	return m, nil
}

func (m Model) handleFilesPromptKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	prompt := &m.filesUI.prompt
	if msg.Type == tea.KeyTab && prompt.canRecurse {
		prompt.recursive = !prompt.recursive
		return m, nil
	}
	switch msg.Type {
	case tea.KeyEsc:
		m.filesUI.prompt = filesPrompt{}
		return m, nil
	case tea.KeyEnter:
		return m.filesSubmitPrompt()
	case tea.KeyBackspace:
		if r := []rune(prompt.text); len(r) > 0 {
			prompt.text = string(r[:len(r)-1])
		}
	case tea.KeyCtrlU:
		prompt.text = ""
	case tea.KeyRunes, tea.KeySpace:
		if !msg.Alt {
			prompt.text += string(msg.Runes)
		}
	}
	if prompt.kind == filesPromptFilter {
		// The filter applies as you type.
		m.filesUI.panes[prompt.pane].filter = prompt.text
		m.filesSetCursorTo(prompt.pane, "")
	}
	return m, nil
}

func (m Model) handleFilesPreviewKey(key string) (tea.Model, tea.Cmd) {
	preview := m.filesUI.preview
	rows := m.filesPreviewRows()
	limit := max(0, len(preview.lines)-rows)
	switch key {
	case "esc", "q", "v", "enter":
		m.filesUI.preview = nil
	case "down", "j":
		preview.scroll = min(limit, preview.scroll+1)
	case "up", "k":
		preview.scroll = max(0, preview.scroll-1)
	case "pgdown", "ctrl+d", " ":
		preview.scroll = min(limit, preview.scroll+rows)
	case "pgup", "ctrl+u":
		preview.scroll = max(0, preview.scroll-rows)
	case "home", "g":
		preview.scroll = 0
	case "end", "G":
		preview.scroll = limit
	}
	return m, nil
}

// applyFilesMsg handles the browser's background results. It reports
// whether msg was one of them.
func (m Model) applyFilesMsg(msg tea.Msg) (Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case filesListedMsg:
		if msg.epoch == m.filesUI.epoch {
			m = m.applyFilesListed(msg)
		}
		return m, nil, true
	case filesPlanMsg:
		if msg.epoch != m.filesUI.epoch {
			return m, nil, true
		}
		if msg.err != nil {
			m.status, m.statusErr = msg.err.Error(), true
			return m, nil, true
		}
		m, cmd := m.filesNextConflict(msg.op)
		return m, cmd, true
	case filesOpDoneMsg:
		if msg.epoch != m.filesUI.epoch {
			return m, nil, true
		}
		m, cmd := m.applyFilesOpDone(msg)
		return m, cmd, true
	case filesPreviewMsg:
		if msg.epoch != m.filesUI.epoch || msg.id != m.filesUI.previewID {
			return m, nil, true
		}
		if msg.err != nil {
			m.status, m.statusErr = "view "+msg.title+": "+filesReadError(msg.err), true
			return m, nil, true
		}
		m.filesUI.preview = buildPreview(msg.title, msg.data)
		return m, nil, true
	case filesEditReadyMsg:
		if msg.epoch != m.filesUI.epoch {
			if msg.edit != nil && msg.edit.temp != "" {
				_ = os.Remove(msg.edit.temp)
			}
			return m, nil, true
		}
		m, cmd := m.applyFilesEditReady(msg)
		return m, cmd, true
	case filesEditedMsg:
		if msg.epoch != m.filesUI.epoch {
			if msg.edit.temp != "" {
				_ = os.Remove(msg.edit.temp)
			}
			return m, nil, true
		}
		m, cmd := m.applyFilesEdited(msg)
		return m, cmd, true
	}
	return m, nil, false
}
