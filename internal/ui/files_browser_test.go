package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/files"
)

// filesFakeProvider gives the fake provider a container filesystem.
type filesFakeProvider struct {
	*fakeProvider
	fs *files.MemFS
}

func (p *filesFakeProvider) OpenContainerFS(domain.Container) files.FS { return p.fs }

// filesModel opens the browser on radarr with a temp directory as this
// machine and a seeded MemFS as the container.
func filesModel(t *testing.T) (Model, string, *files.MemFS) {
	t.Helper()
	home := t.TempDir()
	previous := newLocalFS
	newLocalFS = func() files.FS { return files.NewLocalFS(home) }
	t.Cleanup(func() { newLocalFS = previous })

	mem := files.NewMemFS("radarr-1", "/config")
	mem.Put("/config/config.xml", []byte("<Config/>"))
	mem.Put("/config/logs/radarr.txt", []byte("started"))
	mem.Put("/config/.env", []byte("TZ=UTC"))
	mem.MkdirAll("/data")

	model, _ := treeModel(t)
	model.provider = &filesFakeProvider{fakeProvider: model.provider.(*fakeProvider), fs: mem}
	model = cursorOn(t, model, onContainer("1"))
	model, cmd := press(t, model, runes("F"))
	if model.overlay != overlayFiles {
		t.Fatalf("overlay = %v, want the file browser", model.overlay)
	}
	model = drainAll(t, model, cmd)
	return model, home, mem
}

// drainAll runs cmd and every command its messages produce, until there
// are none left.
func drainAll(t *testing.T, model Model, cmd tea.Cmd) Model {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for steps := 0; len(queue) > 0; steps++ {
		if steps > 200 {
			t.Fatal("commands never settled")
		}
		next := queue[0]
		queue = queue[1:]
		if next == nil {
			continue
		}
		msg := next()
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		updated, more := model.Update(msg)
		model = updated.(Model)
		queue = append(queue, more)
	}
	return model
}

func filesKey(t *testing.T, model Model, key tea.KeyMsg) Model {
	t.Helper()
	model, cmd := press(t, model, key)
	return drainAll(t, model, cmd)
}

func filesCursorTo(t *testing.T, model Model, pane int, name string) Model {
	t.Helper()
	model.filesUI.active = pane
	for i, entry := range model.filesUI.visible(pane) {
		if entry.Name == name {
			model.filesUI.panes[pane].cursor = i
			return model
		}
	}
	t.Fatalf("pane %d has no %q: %+v", pane, name, model.filesUI.visible(pane))
	return model
}

func typeText(t *testing.T, model Model, text string) Model {
	t.Helper()
	for _, r := range text {
		model, _ = press(t, model, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	return model
}

func names(entries []files.Entry) string {
	var out []string
	for _, e := range entries {
		out = append(out, e.Name)
	}
	return strings.Join(out, " ")
}

func TestFilesBrowserOpensOnBothSides(t *testing.T) {
	model, _, _ := filesModel(t)
	right := model.filesUI.panes[filesRight]
	if right.dir != "/config" || model.filesUI.active != filesRight {
		t.Fatalf("right pane dir = %q, active = %d", right.dir, model.filesUI.active)
	}
	// Folders first, then files; hidden files are hidden.
	if got := names(model.filesUI.visible(filesRight)); got != ".. logs config.xml" {
		t.Fatalf("right pane = %q", got)
	}
	model = filesKey(t, model, runes("."))
	if got := names(model.filesUI.visible(filesRight)); got != ".. logs .env config.xml" {
		t.Fatalf("with hidden files = %q", got)
	}
	view := ansi.Strip(model.View())
	for _, want := range []string{"this machine:", "radarr-1: /config", "config.xml", "logs/"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q:\n%s", want, view)
		}
	}
}

func TestFilesBrowserIgnoresASupersededListing(t *testing.T) {
	model, _, _ := filesModel(t)
	model.filesUI.active = filesRight
	first := model.filesNavigate("/config/logs", "")
	second := model.filesNavigate("/data", "")
	// The newer navigation answers first...
	updated, _ := model.Update(second())
	model = updated.(Model)
	// ...and the older, slower one must not take the pane back.
	updated, _ = model.Update(first())
	model = updated.(Model)
	if dir := model.filesUI.panes[filesRight].dir; dir != "/data" {
		t.Fatalf("dir = %q after a superseded listing, want /data", dir)
	}
}

func TestFilesBrowserIgnoresASupersededPreview(t *testing.T) {
	model, _, _ := filesModel(t)
	model.filesUI.active = filesRight
	xml, env := files.Entry{Name: "config.xml"}, files.Entry{Name: ".env"}
	first := model.filesPreviewCmd(filesRight, xml)
	second := model.filesPreviewCmd(filesRight, env)
	// The file asked for last answers first...
	updated, _ := model.Update(second())
	model = updated.(Model)
	// ...and the earlier, slower one must not replace it.
	updated, _ = model.Update(first())
	model = updated.(Model)
	if model.filesUI.preview == nil || model.filesUI.preview.title != ".env" {
		t.Fatalf("preview = %+v after a superseded answer, want .env", model.filesUI.preview)
	}
}

func TestFilesBrowserNavigatesInAndOut(t *testing.T) {
	model, _, _ := filesModel(t)
	model = filesCursorTo(t, model, filesRight, "logs")
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	if dir := model.filesUI.panes[filesRight].dir; dir != "/config/logs" {
		t.Fatalf("dir = %q, want /config/logs", dir)
	}
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyBackspace})
	entry, _ := model.filesUI.cursorEntry(filesRight)
	if model.filesUI.panes[filesRight].dir != "/config" || entry.Name != "logs" {
		t.Fatalf("after going up dir = %q cursor on %q, want /config and logs", model.filesUI.panes[filesRight].dir, entry.Name)
	}
}

func TestFilesBrowserDownloadsAndUploads(t *testing.T) {
	model, home, mem := filesModel(t)
	// Container → this machine.
	model = filesCursorTo(t, model, filesRight, "logs")
	model = filesKey(t, model, runes("c"))
	if data, err := os.ReadFile(filepath.Join(home, "logs", "radarr.txt")); err != nil || string(data) != "started" {
		t.Fatalf("downloaded file = %q, %v", data, err)
	}
	if !strings.Contains(model.status, "copy logs done") {
		t.Fatalf("status = %q", model.status)
	}
	// This machine → container, into /data.
	if err := os.WriteFile(filepath.Join(home, "notes.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	model = filesKey(t, model, runes("r"))
	model.filesUI.active = filesRight
	model = filesKey(t, model, runes(":"))
	model.filesUI.prompt.text = ""
	model = typeText(t, model, "/data")
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	model = filesCursorTo(t, model, filesLeft, "notes.txt")
	model = filesKey(t, model, runes("c"))
	if data, err := mem.ReadFile(context.Background(), "/data/notes.txt", 100); err != nil || string(data) != "hi" {
		t.Fatalf("uploaded file = %q, %v", data, err)
	}
	if got := names(model.filesUI.visible(filesRight)); !strings.Contains(got, "notes.txt") {
		t.Fatalf("right pane wasn't reloaded after the upload: %q", got)
	}
}

func TestFilesBrowserAsksOnConflictAndKeepsBoth(t *testing.T) {
	model, home, mem := filesModel(t)
	if err := os.WriteFile(filepath.Join(home, "config.xml"), []byte("<New/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	model = filesKey(t, model, runes("r"))
	model = filesCursorTo(t, model, filesLeft, "config.xml")
	model = filesKey(t, model, runes("c"))
	if model.filesUI.conflict == nil {
		t.Fatal("no conflict prompt for an existing config.xml")
	}
	if view := ansi.Strip(model.View()); !strings.Contains(view, "already exists") {
		t.Fatalf("conflict prompt not shown:\n%s", view)
	}
	model = filesKey(t, model, runes("k"))
	c := context.Background()
	if data, _ := mem.ReadFile(c, "/config/config copy.xml", 100); string(data) != "<New/>" {
		t.Fatalf("kept copy = %q", data)
	}
	if data, _ := mem.ReadFile(c, "/config/config.xml", 100); string(data) != "<Config/>" {
		t.Fatalf("original changed to %q", data)
	}

	// Replace overwrites.
	model = filesCursorTo(t, model, filesLeft, "config.xml")
	model = filesKey(t, model, runes("c"))
	model = filesKey(t, model, runes("o"))
	if data, _ := mem.ReadFile(c, "/config/config.xml", 100); string(data) != "<New/>" {
		t.Fatalf("replaced file = %q", data)
	}
}

func TestFilesBrowserCopyOntoItselfOffersKeepBothOnly(t *testing.T) {
	model, _, mem := filesModel(t)
	model = filesCursorTo(t, model, filesRight, "config.xml")
	model = filesKey(t, model, runes("y"))
	model = filesKey(t, model, runes("p"))
	if model.filesUI.conflict == nil || !model.filesUI.conflict.samePath[0] {
		t.Fatal("pasting a file into its own folder didn't ask")
	}
	model = filesKey(t, model, runes("o")) // replace isn't possible: keeps both
	if !files.Exists(context.Background(), mem, "/config/config copy.xml") || !files.Exists(context.Background(), mem, "/config/config.xml") {
		t.Fatal("copy onto itself didn't keep both")
	}
}

func TestFilesBrowserRenameCreateAndDelete(t *testing.T) {
	model, _, mem := filesModel(t)
	c := context.Background()
	model = filesCursorTo(t, model, filesRight, "config.xml")
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyF2})
	if model.filesUI.prompt.text != "config.xml" {
		t.Fatalf("rename prompt text = %q, want the current name", model.filesUI.prompt.text)
	}
	model.filesUI.prompt.text = ""
	model = typeText(t, model, "settings.xml")
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	if !files.Exists(c, mem, "/config/settings.xml") || files.Exists(c, mem, "/config/config.xml") {
		t.Fatal("rename didn't happen")
	}
	if entry, _ := model.filesUI.cursorEntry(filesRight); entry.Name != "settings.xml" {
		t.Fatalf("cursor on %q after rename, want settings.xml", entry.Name)
	}

	model = filesKey(t, model, runes("n"))
	model = typeText(t, model, "backups")
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	model = filesKey(t, model, runes("N"))
	model = typeText(t, model, "TODO")
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	if entry, err := mem.Stat(c, "/config/backups"); err != nil || !entry.IsDir() {
		t.Fatalf("new folder = %+v, %v", entry, err)
	}
	if !files.Exists(c, mem, "/config/TODO") {
		t.Fatal("new file wasn't created")
	}

	// Names with slashes are refused.
	model = filesKey(t, model, runes("n"))
	model = typeText(t, model, "a/b")
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	if !model.statusErr || files.Exists(c, mem, "/config/a") {
		t.Fatalf("slash in a name was accepted (status %q)", model.status)
	}

	// Select two, delete, confirm.
	model = filesCursorTo(t, model, filesRight, "TODO")
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeySpace})
	model = filesCursorTo(t, model, filesRight, "backups")
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeySpace})
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyDelete})
	if len(model.filesUI.deleting) != 2 {
		t.Fatalf("delete confirm lists %d items, want 2", len(model.filesUI.deleting))
	}
	if view := ansi.Strip(model.View()); !strings.Contains(view, "Delete 2 items?") {
		t.Fatalf("delete confirm not shown:\n%s", view)
	}
	model = filesKey(t, model, runes("y"))
	if files.Exists(c, mem, "/config/TODO") || files.Exists(c, mem, "/config/backups") {
		t.Fatal("selected items weren't deleted")
	}
	if len(model.filesUI.panes[filesRight].selected) != 0 {
		t.Fatal("selection survived the delete")
	}
}

func TestFilesBrowserDeleteCancelKeepsFiles(t *testing.T) {
	model, _, mem := filesModel(t)
	model = filesCursorTo(t, model, filesRight, "config.xml")
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyDelete})
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEsc})
	if model.filesUI.deleting != nil || !files.Exists(context.Background(), mem, "/config/config.xml") {
		t.Fatal("cancelled delete removed the file")
	}
	if model.overlay != overlayFiles {
		t.Fatal("esc on the confirm closed the whole browser")
	}
}

func TestFilesBrowserReadOnlyContainerExplainsWhy(t *testing.T) {
	model, _, mem := filesModel(t)
	mem.SetCaps(files.Caps{Reason: "this container has no rm/mv: browse and copy only"})
	model = filesCursorTo(t, model, filesRight, "config.xml")
	for _, key := range []tea.KeyMsg{runes("m"), runes("x"), {Type: tea.KeyDelete}, {Type: tea.KeyF2}} {
		model = filesKey(t, model, key)
		if !model.statusErr || !strings.Contains(model.status, "no rm/mv") {
			t.Fatalf("%v: status = %q, want the reason", key, model.status)
		}
		if model.filesUI.deleting != nil || model.filesUI.prompt.kind != filesPromptNone {
			t.Fatalf("%v opened a prompt on a read-only side", key)
		}
	}
	// Copying out still works.
	model = filesKey(t, model, runes("c"))
	if model.statusErr {
		t.Fatalf("copy from a read-only container failed: %q", model.status)
	}
}

func TestFilesBrowserMoveAcrossRemovesTheSource(t *testing.T) {
	model, home, mem := filesModel(t)
	model = filesCursorTo(t, model, filesRight, "config.xml")
	model = filesKey(t, model, runes("m"))
	if _, err := os.Stat(filepath.Join(home, "config.xml")); err != nil {
		t.Fatalf("moved file not on this machine: %v", err)
	}
	if files.Exists(context.Background(), mem, "/config/config.xml") {
		t.Fatal("move left the source behind")
	}
}

func TestFilesBrowserClipboardPastesWithinTheContainer(t *testing.T) {
	model, _, mem := filesModel(t)
	model = filesCursorTo(t, model, filesRight, "logs")
	model = filesKey(t, model, runes("x"))
	model = filesCursorTo(t, model, filesRight, "..")
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter}) // up to /
	model = filesCursorTo(t, model, filesRight, "data")
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	model = filesKey(t, model, runes("p"))
	c := context.Background()
	if !files.Exists(c, mem, "/data/logs/radarr.txt") || files.Exists(c, mem, "/config/logs") {
		t.Fatal("cut and paste didn't move logs into /data")
	}
	if model.filesUI.clip != nil {
		t.Fatal("a cut can be pasted only once")
	}
}

func TestFilesBrowserPreviewSanitizesAndDetectsBinary(t *testing.T) {
	model, _, mem := filesModel(t)
	mem.Put("/config/colors.txt", []byte("plain\n\x1b[31mred\x1b[0m\n"))
	mem.Put("/config/blob.bin", []byte{0, 1, 2, 3})
	model = filesKey(t, model, runes("r"))
	model = filesCursorTo(t, model, filesRight, "colors.txt")
	model = filesKey(t, model, runes("v"))
	if model.filesUI.preview == nil || len(model.filesUI.preview.lines) != 2 || model.filesUI.preview.lines[1] != "·[31mred·[0m" {
		t.Fatalf("preview = %+v, want escape characters neutralised", model.filesUI.preview)
	}
	if strings.Contains(model.View(), "\x1b[31mred") {
		t.Fatal("raw escape sequence from the file reached the screen")
	}
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEsc})
	if model.filesUI.preview != nil || model.overlay != overlayFiles {
		t.Fatal("esc should close only the preview")
	}
	model = filesCursorTo(t, model, filesRight, "blob.bin")
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	if model.filesUI.preview == nil || !strings.Contains(model.filesUI.preview.note, "binary") {
		t.Fatalf("binary preview = %+v", model.filesUI.preview)
	}
}

func TestFilesBrowserEditWritesBackAndAsksWhenChanged(t *testing.T) {
	model, _, mem := filesModel(t)
	c := context.Background()
	model = filesCursorTo(t, model, filesRight, "config.xml")

	// The editor step itself is a terminal handoff; drive the messages
	// around it directly.
	msg := runCmd(t, model.filesEditCmd(filesRight, files.Entry{Name: "config.xml", Kind: files.KindFile})).(filesEditReadyMsg)
	if msg.err != nil || msg.edit.temp == "" {
		t.Fatalf("edit ready = %+v", msg)
	}
	if err := os.WriteFile(msg.edit.temp, []byte("<Config edited/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	model = drainAll(t, model, func() tea.Msg { return filesEditedMsg{epoch: model.filesUI.epoch, edit: msg.edit} })
	if data, _ := mem.ReadFile(c, "/config/config.xml", 100); string(data) != "<Config edited/>" {
		t.Fatalf("saved contents = %q", data)
	}
	if _, err := os.Stat(msg.edit.temp); err == nil {
		t.Fatal("temp copy was left behind")
	}

	// Changed in the container meanwhile: ask, and n keeps the container's.
	msg = runCmd(t, model.filesEditCmd(filesRight, files.Entry{Name: "config.xml", Kind: files.KindFile})).(filesEditReadyMsg)
	mem.Put("/config/config.xml", []byte("<Config changed-by-app/>"))
	if err := os.WriteFile(msg.edit.temp, []byte("<Config mine/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	model = drainAll(t, model, func() tea.Msg { return filesEditedMsg{epoch: model.filesUI.epoch, edit: msg.edit} })
	if model.filesUI.edit == nil {
		t.Fatal("no overwrite question for a file changed in the container")
	}
	model = filesKey(t, model, runes("n"))
	if data, _ := mem.ReadFile(c, "/config/config.xml", 100); string(data) != "<Config changed-by-app/>" {
		t.Fatalf("declined overwrite still wrote: %q", data)
	}
}

func TestFilesBrowserEscClosesAndFilterWorks(t *testing.T) {
	model, _, _ := filesModel(t)
	model = filesKey(t, model, runes("/"))
	model = typeText(t, model, "conf")
	if got := names(model.filesUI.visible(filesRight)); got != ".. config.xml" {
		t.Fatalf("filtered = %q", got)
	}
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEsc}) // clears the filter
	if model.filesUI.panes[filesRight].filter != "" || model.overlay != overlayFiles {
		t.Fatal("first esc should clear the filter only")
	}
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEsc})
	if model.overlay != overlayNone {
		t.Fatal("esc with nothing to clear should close the browser")
	}
	// A late result from the closed browser is ignored.
	stale := filesListedMsg{epoch: model.filesUI.epoch - 1, pane: filesRight, dir: "/x"}
	updated, _ := model.Update(stale)
	if updated.(Model).filesUI.panes[filesRight].dir == "/x" {
		t.Fatal("a stale listing was applied after closing")
	}
}

func TestFilesBrowserRendersAtSmallSizes(t *testing.T) {
	model, _, _ := filesModel(t)
	for _, size := range [][2]int{{40, 10}, {60, 14}, {200, 50}} {
		model.width, model.height = size[0], size[1]
		lines := strings.Split(model.View(), "\n")
		if len(lines) != size[1] {
			t.Fatalf("%dx%d: %d lines", size[0], size[1], len(lines))
		}
		for _, line := range lines {
			if w := ansi.StringWidth(line); w > size[0] {
				t.Fatalf("%dx%d: line is %d wide", size[0], size[1], w)
			}
		}
	}
}

func TestFilesBrowserNeedsAContainerRow(t *testing.T) {
	model, _ := treeModel(t)
	model = cursorOn(t, model, onStack("media"))
	model, _ = press(t, model, runes("F"))
	if model.overlay == overlayFiles || !model.statusErr {
		t.Fatalf("F on a stack row opened the browser (status %q)", model.status)
	}
}
