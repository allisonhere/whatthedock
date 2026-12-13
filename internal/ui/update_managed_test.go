package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestPackagedBuildSkipsTheInAppUpdater(t *testing.T) {
	old := managedUpdateCommand
	managedUpdateCommand = func() string { return "yay -Syu whatthedock-bin (or your package manager)" }
	t.Cleanup(func() { managedUpdateCommand = old })

	m := testModel()
	if cmd := m.autoCheckForUpdateCmd(); cmd != nil {
		t.Fatal("packaged builds must not auto-check GitHub releases")
	}
	if got := m.updateCheckRowValue(); got != "managed by your package manager" {
		t.Fatalf("row value = %q", got)
	}
	m.overlay = overlaySettings
	m.settingsDraft = m.settings
	m.settingsPaneFocus = true
	for i, row := range m.settingsRows() {
		if row.action == settingsActionCheckUpdate {
			m.settingsCursor = i
		}
	}
	next, cmd := m.handleSettingsKey(tea.KeyMsg{Type: tea.KeyEnter})
	got := next.(Model)
	if cmd != nil || got.updateChecking || !strings.Contains(got.status, "yay -Syu whatthedock-bin") {
		t.Fatalf("manual check: cmd=%v checking=%v status=%q", cmd != nil, got.updateChecking, got.status)
	}
}
