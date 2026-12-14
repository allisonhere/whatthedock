package ui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/allisonhere/whatthedock/internal/files"
)

func TestFilesBrowserChangesPermissions(t *testing.T) {
	model, _, mem := filesModel(t)
	c := context.Background()
	model = filesCursorTo(t, model, filesRight, "config.xml")
	model = filesKey(t, model, runes("P"))
	if model.filesUI.prompt.kind != filesPromptChmod || model.filesUI.prompt.text != "644" {
		t.Fatalf("prompt = %+v, want chmod prefilled with 644", model.filesUI.prompt)
	}
	if model.filesUI.prompt.canRecurse {
		t.Fatal("a single file offered the folder-contents toggle")
	}
	model.filesUI.prompt.text = ""
	model = typeText(t, model, "600")
	if view := ansi.Strip(model.View()); !strings.Contains(view, "rw-------") {
		t.Fatalf("no rwx preview for 600:\n%s", view)
	}
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	if entry, _ := mem.Stat(c, "/config/config.xml"); entry.Mode.Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", entry.Mode)
	}

	// A folder, recursively.
	model = filesCursorTo(t, model, filesRight, "logs")
	model = filesKey(t, model, runes("P"))
	if !model.filesUI.prompt.canRecurse {
		t.Fatal("a folder didn't offer the contents toggle")
	}
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyTab})
	model.filesUI.prompt.text = "750"
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	if entry, _ := mem.Stat(c, "/config/logs/radarr.txt"); entry.Mode.Perm() != 0o750 {
		t.Fatalf("file inside = %v, want 0750 (recursive)", entry.Mode)
	}

	// Bad input is refused.
	model = filesCursorTo(t, model, filesRight, "config.xml")
	model = filesKey(t, model, runes("P"))
	model.filesUI.prompt.text = "999"
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	if !model.statusErr {
		t.Fatalf("999 was accepted (status %q)", model.status)
	}
}

func TestFilesBrowserChangesOwner(t *testing.T) {
	model, _, mem := filesModel(t)
	mem.AddUser(1000, "abc")
	model = filesCursorTo(t, model, filesRight, "config.xml")
	model = filesKey(t, model, runes("O"))
	if model.filesUI.prompt.kind != filesPromptChown || model.filesUI.prompt.text != "root:root" {
		t.Fatalf("prompt = %+v, want chown prefilled with root:root", model.filesUI.prompt)
	}
	model.filesUI.prompt.text = "abc:abc"
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	if entry, _ := mem.Stat(context.Background(), "/config/config.xml"); entry.OwnerLabel() != "abc:abc" {
		t.Fatalf("owner = %q, want abc:abc", entry.OwnerLabel())
	}
	// This machine can't change owners; it says why instead of prompting.
	model.filesUI.active = filesLeft
	model.filesUI.panes[filesLeft].cursor = 0
	model = filesKey(t, model, runes("O"))
	if model.filesUI.prompt.kind != filesPromptNone || !strings.Contains(model.status, "needs root") {
		t.Fatalf("local chown: prompt %v status %q", model.filesUI.prompt.kind, model.status)
	}
}

func TestFilesBrowserShowsPermissionsAndOwner(t *testing.T) {
	model, _, mem := filesModel(t)
	mem.AddUser(1000, "abc")
	mem.SetOwner("/config/config.xml", 1000, 1000)
	model = filesKey(t, model, runes("r"))
	model.width, model.height = 180, 20
	view := ansi.Strip(model.View())
	var line string
	for _, l := range strings.Split(view, "\n") {
		if strings.Contains(l, "config.xml") {
			line = l
		}
	}
	if !strings.Contains(line, "rw-r--r--") || !strings.Contains(line, "abc:abc") {
		t.Fatalf("config.xml row lacks permissions/owner: %q", line)
	}
	model.width = 90 // narrow panes drop the columns
	if strings.Contains(ansi.Strip(model.View()), "rw-r--r--") {
		t.Fatal("narrow panes still show the permissions column")
	}
}

func TestFilesBrowserOffersRetryAsRootOnPermissionDenied(t *testing.T) {
	model, _, mem := filesModel(t)
	c := context.Background()
	mem.SetRequireRoot(true)
	model = filesCursorTo(t, model, filesRight, "config.xml")
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyDelete})
	model = filesKey(t, model, runes("y"))
	if model.filesUI.retry == nil {
		t.Fatalf("no retry offer after permission denied (status %q)", model.status)
	}
	if view := ansi.Strip(model.View()); !strings.Contains(view, "Run it again as root?") {
		t.Fatalf("retry question not shown:\n%s", view)
	}
	// n leaves the file alone.
	model = filesKey(t, model, runes("n"))
	if model.filesUI.retry != nil || !files.Exists(c, mem, "/config/config.xml") {
		t.Fatal("declining the retry still deleted, or left the question open")
	}
	// y retries as root and succeeds.
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyDelete})
	model = filesKey(t, model, runes("y"))
	model = filesKey(t, model, runes("y"))
	if files.Exists(c, mem, "/config/config.xml") {
		t.Fatalf("retry as root didn't delete (status %q)", model.status)
	}
	if model.statusErr {
		t.Fatalf("status after retry = %q", model.status)
	}
}

func TestFilesBrowserRetryAsRootResumesAMove(t *testing.T) {
	model, _, mem := filesModel(t)
	c := context.Background()
	mem.SetRequireRoot(true)
	model = filesCursorTo(t, model, filesRight, "logs")
	model = filesKey(t, model, runes("x"))
	model = filesCursorTo(t, model, filesRight, "..")
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	model = filesCursorTo(t, model, filesRight, "data")
	model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	model = filesKey(t, model, runes("p"))
	retry := model.filesUI.retry
	if retry == nil || retry.op == nil {
		t.Fatalf("no resumable retry for the move (status %q)", model.status)
	}
	model = filesKey(t, model, runes("y"))
	if !files.Exists(c, mem, "/data/logs/radarr.txt") || files.Exists(c, mem, "/config/logs") {
		t.Fatalf("move as root didn't happen (status %q)", model.status)
	}
}

func TestUploadOwnerSettingCyclesAndPersists(t *testing.T) {
	settings := defaultSettings()
	if settings.UploadOwner != files.OwnerFolder {
		t.Fatalf("default upload owner = %v, want folder owner", settings.UploadOwner)
	}
	settings.UploadOwner = files.OwnerRoot
	persisted := settings.persisted()
	if persisted.UploadOwner != "root" {
		t.Fatalf("persisted = %q", persisted.UploadOwner)
	}
	var restored appSettings
	restored.applyPersisted(persisted)
	if restored.UploadOwner != files.OwnerRoot {
		t.Fatalf("restored = %v", restored.UploadOwner)
	}
	model := testModel()
	model.settingsDraft = defaultSettings()
	found := false
	for _, row := range model.settingsRows() {
		if row.label == "Upload owner" && row.value == "folder owner" {
			found = true
		}
	}
	if !found {
		t.Fatal("Settings has no Upload owner row")
	}
}
