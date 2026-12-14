package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/files"
)

// editorCommand is the user's editor: $VISUAL, then $EDITOR, then vi. A
// value with arguments ("code -w") is split on spaces. Tests replace it.
var editorCommand = func(path string) *exec.Cmd {
	editor := strings.TrimSpace(os.Getenv("VISUAL"))
	if editor == "" {
		editor = strings.TrimSpace(os.Getenv("EDITOR"))
	}
	if editor == "" {
		editor = "vi"
	}
	fields := strings.Fields(editor)
	return exec.Command(fields[0], append(fields[1:], path)...)
}

// buildPreview turns file contents into display lines. Binary files get a
// one-line note instead. Control characters are replaced so a file can't
// send escape sequences to the terminal.
func buildPreview(title string, data []byte) *filesPreview {
	preview := &filesPreview{title: title}
	if looksBinary(data) {
		preview.note = fmt.Sprintf("binary file · %s · not shown", formatBytes(uint64(len(data))))
		return preview
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	for _, line := range strings.Split(text, "\n") {
		preview.lines = append(preview.lines, sanitizeLine(line))
	}
	if len(preview.lines) > 0 && preview.lines[len(preview.lines)-1] == "" {
		preview.lines = preview.lines[:len(preview.lines)-1]
	}
	if len(preview.lines) == 0 {
		preview.note = "empty file"
	}
	return preview
}

func looksBinary(data []byte) bool {
	sample := data
	if len(sample) > 8000 {
		sample = sample[:8000]
	}
	return bytes.IndexByte(sample, 0) >= 0 || !utf8.Valid(sample)
}

func sanitizeLine(line string) string {
	var b strings.Builder
	for _, r := range line {
		switch {
		case r == '\t':
			b.WriteString("    ")
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			b.WriteRune('·')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// filesEditCmd starts editing the entry under the cursor. A file on this
// machine opens in place; a container file is copied to a temp file first
// and written back afterwards.
func (m Model) filesEditCmd(pane int, entry files.Entry) tea.Cmd {
	p := m.filesUI.panes[pane]
	f, path, epoch := p.fs, p.fs.Join(p.dir, entry.Name), m.filesUI.epoch
	if _, local := f.(*files.LocalFS); local {
		edit := &filesEdit{fs: f, path: path}
		return tea.ExecProcess(editorCommand(path), func(err error) tea.Msg {
			return filesEditedMsg{epoch: epoch, edit: edit, err: err}
		})
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), filesListTimeout)
		defer cancel()
		data, err := f.ReadFile(ctx, path, filesEditMax)
		if err != nil {
			return filesEditReadyMsg{epoch: epoch, err: err}
		}
		temp, err := os.CreateTemp("", "whatthedock-*-"+filepath.Base(path))
		if err != nil {
			return filesEditReadyMsg{epoch: epoch, err: err}
		}
		_, writeErr := temp.Write(data)
		closeErr := temp.Close()
		if err := errors.Join(writeErr, closeErr); err != nil {
			_ = os.Remove(temp.Name())
			return filesEditReadyMsg{epoch: epoch, err: err}
		}
		return filesEditReadyMsg{epoch: epoch, edit: &filesEdit{fs: f, path: path, temp: temp.Name(), original: data}}
	}
}

// filesOpenEditor hands the terminal to the editor on the temp copy.
func (m Model) filesOpenEditor(edit *filesEdit) tea.Cmd {
	epoch := m.filesUI.epoch
	return tea.ExecProcess(editorCommand(edit.temp), func(err error) tea.Msg {
		return filesEditedMsg{epoch: epoch, edit: edit, err: err}
	})
}

// filesEditedCmd writes the edited temp copy back, unless nothing changed
// or the file changed in the container meanwhile (then it asks first, via
// a filesEditReadyMsg carrying the pending contents).
func (m Model) filesEditedCmd(edit *filesEdit) tea.Cmd {
	epoch := m.filesUI.epoch
	reload := m.filesUI.panesShowing(edit.fs)
	name := edit.fs.Base(edit.path)
	return func() tea.Msg {
		edited, err := os.ReadFile(edit.temp)
		if err != nil {
			_ = os.Remove(edit.temp)
			return filesOpDoneMsg{epoch: epoch, label: "edit " + name, err: err}
		}
		if bytes.Equal(edited, edit.original) {
			_ = os.Remove(edit.temp)
			return filesOpDoneMsg{epoch: epoch, label: "edit " + name + ": no changes"}
		}
		ctx, cancel := context.WithTimeout(context.Background(), filesListTimeout)
		defer cancel()
		// Ask before overwriting whenever the file can't be confirmed
		// unchanged: a failed read (too large, permission, dropped
		// connection) must not be treated as "no change".
		current, err := edit.fs.ReadFile(ctx, edit.path, filesEditMax)
		if err != nil || !bytes.Equal(current, edit.original) {
			edit.pending = edited
			return filesEditReadyMsg{epoch: epoch, edit: edit}
		}
		err = edit.fs.WriteFile(ctx, edit.path, edited)
		_ = os.Remove(edit.temp)
		return filesOpDoneMsg{epoch: epoch, label: "save " + name, err: err, reload: reload, focus: name}
	}
}

// filesWritePendingCmd writes edited contents after the user confirmed
// overwriting a file that changed in the container.
func (m Model) filesWritePendingCmd(edit *filesEdit) tea.Cmd {
	epoch := m.filesUI.epoch
	reload := m.filesUI.panesShowing(edit.fs)
	name := edit.fs.Base(edit.path)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), filesListTimeout)
		defer cancel()
		err := edit.fs.WriteFile(ctx, edit.path, edit.pending)
		_ = os.Remove(edit.temp)
		return filesOpDoneMsg{epoch: epoch, label: "save " + name, err: err, reload: reload, focus: name}
	}
}

func (m Model) applyFilesEditReady(msg filesEditReadyMsg) (Model, tea.Cmd) {
	if msg.err != nil {
		m.status, m.statusErr = "edit: "+filesReadError(msg.err), true
		return m, nil
	}
	if msg.edit.pending != nil {
		// Changed in the container while being edited: ask.
		m.filesUI.edit = msg.edit
		return m, nil
	}
	return m, m.filesOpenEditor(msg.edit)
}

func (m Model) applyFilesEdited(msg filesEditedMsg) (Model, tea.Cmd) {
	name := msg.edit.fs.Base(msg.edit.path)
	if msg.err != nil {
		if msg.edit.temp != "" {
			_ = os.Remove(msg.edit.temp)
		}
		m.status, m.statusErr = "edit "+name+": "+msg.err.Error(), true
		return m, nil
	}
	if msg.edit.temp == "" {
		// Edited in place on this machine.
		m.status, m.statusErr = "edited "+name, false
		var cmds []tea.Cmd
		for pane, show := range m.filesUI.panesShowing(msg.edit.fs) {
			if show {
				cmds = append(cmds, m.filesReload(pane))
			}
		}
		return m, tea.Batch(cmds...)
	}
	m.status, m.statusErr = "saving "+name+"…", false
	return m, m.filesEditedCmd(msg.edit)
}

func filesReadError(err error) string {
	switch {
	case errors.Is(err, files.ErrTooLarge):
		return "file is too large to open here"
	case errors.Is(err, files.ErrNotRegular):
		return "not a regular file"
	}
	return friendlyFilesError(err)
}
