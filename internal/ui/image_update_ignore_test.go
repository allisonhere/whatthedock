package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/actions"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
)

func availableResult(id domain.ResourceID) imageupdates.Result {
	return imageupdates.Result{Container: id, State: imageupdates.Available, OriginalReference: "radarr:latest"}
}

func TestToggleContainerImageIgnoreHidesAndRestoresIndicator(t *testing.T) {
	m := testModelWithSelectedContainer()
	selected := *m.selectedContainer()
	m.imageUpdates.results = map[domain.ResourceID]imageupdates.Result{selected.ID: availableResult(selected.ID)}
	m.imageUpdates.chosen = map[domain.ResourceID]bool{selected.ID: true}

	m.toggleContainerImageIgnore(selected)

	key := imageupdates.ContainerPolicyKey(selected)
	if !strings.Contains(" "+m.settings.ImageUpdates.IgnoredContainers+" ", " "+key+" ") {
		t.Fatalf("IgnoredContainers = %q, want it to contain %q", m.settings.ImageUpdates.IgnoredContainers, key)
	}
	if got := m.imageUpdateResult(selected); got.State != imageupdates.Ignored || got.Eligible() {
		t.Fatalf("result after ignore = %+v, want Ignored and not eligible", got)
	}
	if m.imageUpdates.chosen[selected.ID] {
		t.Fatal("ignored container is still selected for deployment")
	}
	if glyph, _ := imageUpdateGlyph(m.imageUpdateResult(selected).State); glyph == "↑" {
		t.Fatal("ignored container still shows the update arrow")
	}

	cmd := m.toggleContainerImageIgnore(selected)
	if strings.Contains(m.settings.ImageUpdates.IgnoredContainers, key) {
		t.Fatalf("IgnoredContainers = %q after unignore, want %q removed", m.settings.ImageUpdates.IgnoredContainers, key)
	}
	_ = cmd // nil here: the fake provider can't run registry checks
	if got := m.imageUpdateResult(selected); got.State == imageupdates.Ignored {
		t.Fatalf("result after unignore = %+v, want the stale Ignored state cleared", got)
	}
}

func TestToggleContainerImageIgnoreCoversComposeReplicas(t *testing.T) {
	m := testModelWithSelectedContainer()
	selected := *m.selectedContainer()
	if selected.Compose.Project == "" {
		t.Skip("fixture container is not Compose-managed")
	}
	replica := selected
	replica.ID.ID, replica.Name, replica.Compose.ContainerNumber = "1b", selected.Name+"-replica", "2"
	others := []domain.Container{selected, replica}

	keys := containerIgnoreKeys(selected, others)
	if len(keys) != 2 {
		t.Fatalf("keys = %v, want both replicas", keys)
	}
}

func TestImageUpdatesShiftIIgnoresContainer(t *testing.T) {
	m := testModelWithSelectedContainer()
	selected := *m.selectedContainer()
	m.imageUpdates.results = map[domain.ResourceID]imageupdates.Result{selected.ID: availableResult(selected.ID)}
	m.overlay = overlayImageUpdates
	next, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("I")})
	got := next.(Model)
	if !strings.Contains(got.settings.ImageUpdates.IgnoredContainers, imageupdates.ContainerPolicyKey(selected)) {
		t.Fatalf("I did not ignore the highlighted container: %q", got.settings.ImageUpdates.IgnoredContainers)
	}

	main := testModelWithSelectedContainer()
	next, _ = main.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("I")})
	if !strings.Contains(next.(Model).settings.ImageUpdates.IgnoredContainers, imageupdates.ContainerPolicyKey(selected)) {
		t.Fatal("main-view I did not ignore the selected container")
	}
}

func TestPaletteIgnoreContainerUpdatesCommand(t *testing.T) {
	m := testModelWithSelectedContainer()
	selected := *m.selectedContainer()
	found := false
	for _, item := range actions.Catalog(&selected) {
		if item.ID == actions.IgnoreContainerUpdates {
			found = item.Enabled
		}
	}
	if !found {
		t.Fatal("palette lacks an enabled per-container ignore command")
	}
	next, _ := m.executeCommand(actions.IgnoreContainerUpdates)
	if !strings.Contains(next.(Model).settings.ImageUpdates.IgnoredContainers, imageupdates.ContainerPolicyKey(selected)) {
		t.Fatal("palette command did not ignore the selected container")
	}
}
