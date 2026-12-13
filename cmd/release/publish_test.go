package main

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func doneModel(dryRun, failed bool) model {
	m := initialModel("main", false, "v0.1.40", "v0.2.0", nil, "", dryRun)
	m.versionInput = "v0.2.0"
	m.screen = screenDone
	m.failed = failed
	return m
}

func TestPublishCommandRunsTheRootScript(t *testing.T) {
	cmd := publishCommand("homebrew", "v0.2.0")
	if got := strings.Join(cmd.Args, " "); got != "./publish.sh homebrew v0.2.0" {
		t.Fatalf("args = %q", got)
	}
}

func TestDoneScreenOffersPackagePublishing(t *testing.T) {
	m := doneModel(false, false)
	if !m.canPublish() {
		t.Fatal("a successful real release should offer publishing")
	}
	for _, key := range []string{"a", "h"} {
		next, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
		if cmd == nil {
			t.Fatalf("%s did not start a publish", key)
		}
		if next.(model).quitting {
			t.Fatalf("%s quit instead of publishing", key)
		}
	}
	if doneModel(true, false).canPublish() || doneModel(false, true).canPublish() {
		t.Fatal("dry runs and failed releases have nothing to publish")
	}
	if _, cmd := doneModel(true, false).handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("h")}); cmd != nil {
		t.Fatal("dry run must not publish")
	}
}

func TestPublishResultIsRecorded(t *testing.T) {
	m := doneModel(false, false)
	next, _ := m.Update(publishDoneMsg{target: "aur"})
	got := next.(model)
	if got.published["aur"] != "published" || !strings.Contains(strings.Join(got.log, "\n"), "AUR") {
		t.Fatalf("published=%v log=%v", got.published, got.log)
	}
	next, _ = got.Update(publishDoneMsg{target: "homebrew", err: errors.New("exit status 1")})
	got = next.(model)
	if !strings.HasPrefix(got.published["homebrew"], "failed") {
		t.Fatalf("published=%v", got.published)
	}
}
