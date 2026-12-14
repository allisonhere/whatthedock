package ui

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/allisonhere/tideui"
	"github.com/allisonhere/whatthedock/internal/actions"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/demo"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func demoImageUpdateModel(t *testing.T) Model {
	t.Helper()
	model := NewModel(demo.NewProvider())
	snapshot, err := model.provider.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	model.snapshot = snapshot
	model.rows = model.buildRows()
	model.width, model.height = 100, 30
	next, cmd := model.imageUpdateCommand(actions.OpenImageUpdates)
	model = next.(Model)
	if cmd == nil {
		t.Fatal("opening updates did not check inventory")
	}
	// Opening also loads the update history; run both.
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			if c != nil {
				next, _ = next.(Model).Update(c())
			}
		}
		return next.(Model)
	}
	next, _ = model.Update(msg)
	return next.(Model)
}

func pressImageUpdateKey(t *testing.T, model Model, key string) (Model, tea.Cmd) {
	t.Helper()
	var msg tea.KeyMsg
	switch key {
	case "esc":
		msg.Type = tea.KeyEsc
	case "up":
		msg.Type = tea.KeyUp
	case "down":
		msg.Type = tea.KeyDown
	case "enter":
		msg.Type = tea.KeyEnter
	case "tab":
		msg.Type = tea.KeyTab
	case "space":
		msg.Type = tea.KeySpace
	default:
		msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
	}
	next, cmd := model.Update(msg)
	return next.(Model), cmd
}

func TestImageUpdatesDemoSearchSelectionRefreshAndHostGeneration(t *testing.T) {
	model := demoImageUpdateModel(t)
	rows := model.imageUpdateEntries()
	if len(rows) != 4 {
		t.Fatalf("demo available rows %d, want 4", len(rows))
	}
	model, _ = pressImageUpdateKey(t, model, "space")
	first := rows[0].container.ID
	if !model.imageUpdates.chosen[first] {
		t.Fatal("space did not select")
	}
	model, _ = pressImageUpdateKey(t, model, "down")
	model, _ = pressImageUpdateKey(t, model, "space")
	second := rows[1].container.ID
	if !model.imageUpdates.chosen[second] {
		t.Fatal("second row toggled incorrectly")
	}
	model, cmd := pressImageUpdateKey(t, model, "r")
	if cmd == nil || model.imageUpdates.cancel == nil {
		t.Fatal("check did not start")
	}
	next, _ := model.Update(cmd())
	model = next.(Model)
	if !model.imageUpdates.chosen[first] || !model.imageUpdates.chosen[second] {
		t.Fatal("refresh lost selection")
	}
	model, _ = pressImageUpdateKey(t, model, "/")
	model, _ = pressImageUpdateKey(t, model, "sonarr")
	model, _ = pressImageUpdateKey(t, model, "enter")
	if filtered := model.imageUpdateEntries(); len(filtered) != 1 || filtered[0].result.State != imageupdates.Downloaded {
		t.Fatalf("search result: %+v", filtered)
	}
	model, _ = pressImageUpdateKey(t, model, "s")
	if model.imageUpdates.sort != 1 {
		t.Fatal("sort mode did not advance")
	}
	before := model.imageUpdates.results[first]
	for _, id := range []struct{ epoch, generation uint64 }{{model.systemEpoch + 1, model.imageUpdates.generation}, {model.systemEpoch, model.imageUpdates.generation - 1}} {
		next, _ = model.Update(imageCheckMsg{epoch: id.epoch, generation: id.generation, results: map[domain.ResourceID]imageupdates.Result{first: {State: imageupdates.Unavailable}}})
		model = next.(Model)
		if model.imageUpdates.results[first].State != before.State {
			t.Fatal("stale check changed current system")
		}
	}
	model, _ = pressImageUpdateKey(t, model, "r")
	model, _ = pressImageUpdateKey(t, model, "esc")
	if model.imageUpdates.cancel != nil || model.overlay != overlayImageUpdates {
		t.Fatal("escape did not cancel the check in place")
	}
}

func TestImageUpdatesDemoReviewApplyAndRollback(t *testing.T) {
	model := demoImageUpdateModel(t)
	for _, entry := range model.imageUpdateEntries() {
		if entry.container.ID.ID == "demo-jellyfin" {
			model.imageUpdates.chosen[entry.container.ID] = true
		}
	}
	model, cmd := pressImageUpdateKey(t, model, "u")
	if cmd == nil || !model.imageUpdates.deployment.preparing {
		t.Fatal("review did not prepare")
	}
	next, _ := model.Update(cmd())
	model = next.(Model)
	plans := model.imageUpdates.deployment.plans
	if len(plans) != 1 || plans[0].Block != "" {
		t.Fatalf("review: %+v", plans)
	}
	plan := plans[0]
	existing, _ := model.provider.Container(t.Context(), plan.Members[0].ID)
	model, _ = pressImageUpdateKey(t, model, "esc")
	still, _ := model.provider.Container(t.Context(), existing.ID)
	if existing.ImageID != still.ImageID {
		t.Fatal("review cancellation mutated demo")
	}
	model, cmd = pressImageUpdateKey(t, model, "u")
	next, _ = model.Update(cmd())
	model = next.(Model)
	model, cmd = pressImageUpdateKey(t, model, "y")
	if cmd == nil || !model.imageUpdates.deployment.running {
		t.Fatal("approval did not start")
	}
	result := cmd().(imageDeploymentMsg)
	if result.outcomes[0].Result != imageupdates.Succeeded {
		t.Fatalf("demo update: %+v", result.outcomes)
	}
	next, _ = model.Update(result)
	model = next.(Model)
	model, _ = pressImageUpdateKey(t, model, "esc")
	model.imageUpdates.tab = 4
	next, _ = model.Update(model.loadImageHistory()())
	model = next.(Model)
	model, _ = pressImageUpdateKey(t, model, "b")
	if model.imageUpdates.deployment.rollback == nil {
		t.Fatal("history did not open rollback review")
	}
	_, cmd = pressImageUpdateKey(t, model, "y")
	if cmd == nil {
		t.Fatal("confirmed rollback did not start")
	}
	rollback := cmd().(imageDeploymentMsg).outcomes[0]
	if rollback.Result != imageupdates.Succeeded {
		t.Fatalf("demo rollback: %+v", rollback)
	}
}

func TestImageUpdatesLayoutsAndExistingKey(t *testing.T) {
	model := demoImageUpdateModel(t)
	for _, size := range [][2]int{{80, 24}, {100, 30}, {120, 36}, {160, 48}, {200, 60}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			model.width, model.height = size[0], size[1]
			for _, tab := range []int{0, 1, 2, 3, 4} {
				model.imageUpdates.tab, model.imageUpdates.cursor = tab, 0
				view := ansi.Strip(model.View())
				if !strings.Contains(view, "Image Updates") || !strings.Contains(view, "demo homelab") {
					t.Fatalf("overlay not legible at %v on tab %d", size, tab)
				}
				lines := strings.Split(view, "\n")
				if len(lines) > size[1] {
					t.Fatalf("got %d rows for %v", len(lines), size)
				}
				for _, line := range lines {
					if ansi.StringWidth(line) > size[0] {
						t.Fatalf("line overflow at %v: %q", size, line)
					}
				}
			}
		})
	}
	legacy := testModelWithSelectedContainer()
	next, _ := legacy.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("u")})
	if next.(Model).overlay != overlayReplicate {
		t.Fatal("main u no longer opens Replicate")
	}
	next, _ = legacy.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("U")})
	if next.(Model).overlay != overlayImageUpdates {
		t.Fatal("main U does not open Image Updates")
	}
	dashboard := testModelWithSelectedContainer()
	dashboard.overlay = overlayDashboard
	next, _ = dashboard.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("U")})
	if next.(Model).overlay != overlayImageUpdates {
		t.Fatal("Dashboard U does not open Image Updates")
	}
	for _, item := range actions.Catalog(nil) {
		if item.ID == actions.OpenImageUpdates && item.Shortcut != "U" {
			t.Fatalf("palette shortcut for image updates = %q, want U", item.Shortcut)
		}
	}
	legacy.commandFilter = "open docker image updates"
	if commands := legacy.filteredCommands(); len(commands) != 1 || commands[0].ID != actions.OpenImageUpdates {
		t.Fatalf("palette did not find the update center: %+v", commands)
	}
}

func TestImageComposeSSHFilesAndReplicaTargeting(t *testing.T) {
	t.Setenv("DOCKER_CONTEXT", "ignored")
	old := sshRun
	t.Cleanup(func() { sshRun = old })
	var call, input string
	sshRun = func(_ context.Context, system config.System, script, stdin string) ([]byte, error) {
		if system.ID != "remote" {
			t.Fatalf("wrong SSH target: %#v", system)
		}
		call, input = script, stdin
		return nil, nil
	}
	system := config.System{ID: "remote", Kind: "ssh", RemoteSocket: "/run/user/1000/docker.sock"}
	spec := composeUpdateConfig{Files: []string{"/srv/stack/base.yml", "/srv/stack/other.yml"}, EnvFiles: []string{"/srv/stack/prod.env"}, Directory: "/srv/stack"}
	plan := imageupdates.Plan{Project: "project", Service: "web", OriginalReference: "example.org/app:stable", Members: []imageupdates.Member{{}, {}}}
	if err := runImageComposeDeployment(t.Context(), system, plan, spec, "whatthedock/deployment-image:test", "test", false); err != nil {
		t.Fatal(err)
	}
	indices := []int{strings.Index(call, "'-f' '/srv/stack/base.yml'"), strings.Index(call, "'-f' '/srv/stack/other.yml'"), strings.Index(call, "'-f' '-'")}
	if indices[0] < 0 || indices[0] >= indices[1] || indices[1] >= indices[2] {
		t.Fatalf("Compose file order: %s", call)
	}
	for _, want := range []string{
		"'--host' 'unix:///run/user/1000/docker.sock'", "'--project-directory' '/srv/stack'", "'--env-file' '/srv/stack/prod.env'",
		"'-p' 'project'", "'--no-deps'", "'--remove-orphans=false'", "'--no-build'", "'--pull' 'never'", "'--scale' 'web=2'", "'--no-start' '--' 'web'",
	} {
		if !strings.Contains(call, want) {
			t.Fatalf("missing %q in %s", want, call)
		}
	}
	if !strings.Contains(input, "whatthedock/deployment-image:test") || !strings.Contains(input, "/srv/stack/base.yml,/srv/stack/other.yml") {
		t.Fatalf("invalid temporary override: %s", input)
	}
	if !reflect.DeepEqual(spec.Files, []string{"/srv/stack/base.yml", "/srv/stack/other.yml"}) {
		t.Fatal("source file list changed")
	}
}

func TestImageUpdatesKeepsLastGoodCheckTime(t *testing.T) {
	model := demoImageUpdateModel(t)
	ctr := model.imageUpdateEntries()[0].container
	checked := model.imageUpdateResult(ctr).Checked
	model.acceptImageChecks(imageCheckMsg{model.systemEpoch, model.imageUpdates.generation, map[domain.ResourceID]imageupdates.Result{
		ctr.ID: {State: imageupdates.Unavailable, Attempted: time.Now()},
	}})
	if result := model.imageUpdateResult(ctr); result.State != imageupdates.Unavailable || !result.Checked.Equal(checked) {
		t.Fatalf("lost check history: %+v", result)
	}
}

func TestImageUpdatesThemeAndMouseSelection(t *testing.T) {
	model := demoImageUpdateModel(t)
	dark := ansi.Strip(model.View())
	if !strings.Contains(dark, "▌ □ media-jellyfin-1") {
		t.Fatal("focused update row lacks its marker")
	}
	theme, ok := tideui.ThemeByName("catppuccin-latte")
	if !ok {
		t.Skip("light theme not bundled")
	}
	model.theme = theme
	frame := ansi.Strip(model.View())
	for y, line := range strings.Split(frame, "\n") {
		if at := strings.Index(line, "□ media-radarr-1"); at >= 0 {
			x := ansi.StringWidth(line[:at])
			next, _ := model.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
			model = next.(Model)
			id := domain.ResourceID{Host: "demo", ID: "demo-radarr"}
			if !model.imageUpdates.chosen[id] {
				t.Fatal("mouse checkbox did not select")
			}
			if model.imageUpdates.cursor != 1 || !strings.Contains(ansi.Strip(model.View()), "■ media-radarr-1") {
				t.Fatal("selection is not visible in light theme")
			}
			return
		}
	}
	t.Fatal("row not found")
}
