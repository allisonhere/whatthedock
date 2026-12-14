package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/allisonhere/tideui"

	"github.com/allisonhere/whatthedock/internal/actions"
	"github.com/allisonhere/whatthedock/internal/domain"
)

// The fake snapshot holds one stack, media, with radarr (running) and
// jellyfin (stopped).

func treeModel(t *testing.T) (Model, *fakeProvider) {
	t.Helper()
	model := testModel()
	provider := model.provider.(*fakeProvider)
	model.width, model.height = 120, 30
	model.focus = paneTree
	model.rows = model.buildRows()
	return model, provider
}

func cursorOn(t *testing.T, model Model, match func(treeRow) bool) Model {
	t.Helper()
	for i, row := range model.rows {
		if match(row) {
			model.cursor = i
			return model
		}
	}
	t.Fatalf("no tree row matches; rows = %+v", model.rows)
	return model
}

func onStack(project string) func(treeRow) bool {
	return func(r treeRow) bool { return r.kind == rowProject && r.project == project }
}

func onContainer(id string) func(treeRow) bool {
	return func(r treeRow) bool { return r.container != nil && r.container.ID.ID == id }
}

func press(t *testing.T, model Model, key tea.KeyMsg) (Model, tea.Cmd) {
	t.Helper()
	updated, cmd := model.Update(key)
	return updated.(Model), cmd
}

func runes(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

func finish(t *testing.T, model Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		t.Fatal("cmd = nil, want an action command")
	}
	updated, _ := model.Update(runCmd(t, cmd))
	return updated.(Model)
}

func TestStackRowStartStopStopsTheRunningServices(t *testing.T) {
	model, provider := treeModel(t)
	model = cursorOn(t, model, onStack("media"))

	model, cmd := press(t, model, runes("s"))
	model = finish(t, model, cmd)
	if provider.stops != 1 || provider.starts != 0 {
		t.Fatalf("stops/starts = %d/%d, want 1/0 (only radarr is running)", provider.stops, provider.starts)
	}
	if model.statusErr || model.status != "stop media complete" {
		t.Fatalf("status = %q (err %v), want \"stop media complete\"", model.status, model.statusErr)
	}
}

func TestStackRowStartsEveryServiceWhenNoneRun(t *testing.T) {
	model, provider := treeModel(t)
	for _, p := range model.snapshot.Projects {
		for si := range p.Services {
			for ci := range p.Services[si].Containers {
				p.Services[si].Containers[ci].State = domain.StateStopped
			}
		}
	}
	model = cursorOn(t, model, onStack("media"))
	model, cmd := press(t, model, runes("s"))
	model = finish(t, model, cmd)
	if provider.starts != 2 || provider.stops != 0 {
		t.Fatalf("starts/stops = %d/%d, want 2/0", provider.starts, provider.stops)
	}
	if model.status != "start media complete" {
		t.Fatalf("status = %q, want \"start media complete\"", model.status)
	}
}

func TestStackRowRestartRestartsEveryService(t *testing.T) {
	model, provider := treeModel(t)
	model = cursorOn(t, model, onStack("media"))
	model, cmd := press(t, model, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r"), Alt: true})
	model = finish(t, model, cmd)
	if provider.restarts != 2 {
		t.Fatalf("restarts = %d, want 2", provider.restarts)
	}
	if model.status != "restart media complete" {
		t.Fatalf("status = %q", model.status)
	}
}

func TestStackRowNoLongerActsOnThePreviouslySelectedContainer(t *testing.T) {
	// Before group actions, s on a stack row fell back to whichever
	// container had been selected earlier.
	model, provider := treeModel(t)
	model = cursorOn(t, model, onContainer("1"))
	model.selectedID, model.selected = model.rows[model.cursor].container.ID, model.rows[model.cursor].container
	model = cursorOn(t, model, onStack("media"))
	model, cmd := press(t, model, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r"), Alt: true})
	finish(t, model, cmd)
	if provider.restarts != 2 {
		t.Fatalf("restarts = %d, want the whole stack (2), not the remembered container", provider.restarts)
	}
}

func TestSpaceMarksContainersAndActionsUseTheMarks(t *testing.T) {
	model, provider := treeModel(t)
	model = cursorOn(t, model, onContainer("2")) // jellyfin, stopped
	model, _ = press(t, model, tea.KeyMsg{Type: tea.KeySpace})
	if !model.marked[domain.ResourceID{Host: "local", ID: "2"}] || len(model.marked) != 1 {
		t.Fatalf("marked = %v, want jellyfin only", model.marked)
	}
	if !strings.Contains(model.status, "1 container marked") {
		t.Fatalf("status = %q, want the mark count", model.status)
	}

	// The cursor moves away; the action follows the marks, not the cursor.
	model = cursorOn(t, model, onContainer("1"))
	model, cmd := press(t, model, runes("s"))
	model = finish(t, model, cmd)
	if provider.starts != 1 || provider.stops != 0 {
		t.Fatalf("starts/stops = %d/%d, want 1/0 (jellyfin started, radarr untouched)", provider.starts, provider.stops)
	}
	if model.status != "start 1 container complete" {
		t.Fatalf("status = %q", model.status)
	}

	// Space again unmarks.
	model = cursorOn(t, model, onContainer("2"))
	model, _ = press(t, model, tea.KeyMsg{Type: tea.KeySpace})
	if len(model.marked) != 0 {
		t.Fatalf("marked = %v, want empty after unmarking", model.marked)
	}
}

func TestEscClearsMarksBeforeAnythingElse(t *testing.T) {
	model, _ := treeModel(t)
	model = cursorOn(t, model, onContainer("1"))
	model, _ = press(t, model, tea.KeyMsg{Type: tea.KeySpace})
	model, _ = press(t, model, tea.KeyMsg{Type: tea.KeyEsc})
	if len(model.marked) != 0 || model.status != "marks cleared" {
		t.Fatalf("marked=%v status=%q, want cleared", model.marked, model.status)
	}
}

func TestSpaceOnStackRowStillCollapses(t *testing.T) {
	model, _ := treeModel(t)
	model = cursorOn(t, model, onStack("media"))
	model, _ = press(t, model, tea.KeyMsg{Type: tea.KeySpace})
	if !model.collapsed["media"] || len(model.marked) != 0 {
		t.Fatalf("collapsed=%v marked=%v, want collapsed and nothing marked", model.collapsed["media"], model.marked)
	}
}

func TestMarksArePrunedWhenContainersDisappear(t *testing.T) {
	model, _ := treeModel(t)
	model.marked = map[domain.ResourceID]bool{{Host: "local", ID: "1"}: true, {Host: "local", ID: "gone"}: true}
	model.pruneMarks()
	if len(model.marked) != 1 || !model.marked[domain.ResourceID{Host: "local", ID: "1"}] {
		t.Fatalf("marked = %v, want only the container that still exists", model.marked)
	}
}

func TestMarkedRowsShowAMark(t *testing.T) {
	model, _ := treeModel(t)
	model = cursorOn(t, model, onContainer("2"))
	model, _ = press(t, model, tea.KeyMsg{Type: tea.KeySpace})
	tree := ansi.Strip(model.renderTree(tideui.NewRenderer(model.theme, tideui.StyleOptions{})))
	var marked, unmarked string
	for _, line := range strings.Split(tree, "\n") {
		switch {
		case strings.Contains(line, "jellyfin"):
			marked = line
		case strings.Contains(line, "radarr"):
			unmarked = line
		}
	}
	if !strings.Contains(marked, "✓") || strings.Contains(unmarked, "✓") {
		t.Fatalf("marked line %q / unmarked line %q, want the mark only on jellyfin", marked, unmarked)
	}
}

func TestPlanGroupActionPauseAndKill(t *testing.T) {
	running := domain.Container{ID: domain.ResourceID{ID: "a"}, State: domain.StateRunning}
	paused := domain.Container{ID: domain.ResourceID{ID: "b"}, State: domain.StatePaused}
	stopped := domain.Container{ID: domain.ResourceID{ID: "c"}, State: domain.StateStopped}

	plan, verb := planGroupAction(actions.Pause, []domain.Container{running, paused, stopped})
	if verb != "pause" || len(plan) != 1 || plan[0].container.ID.ID != "a" {
		t.Fatalf("mixed pause: verb=%q plan=%d, want pause of the running one", verb, len(plan))
	}
	plan, verb = planGroupAction(actions.Pause, []domain.Container{paused, stopped})
	if verb != "unpause" || len(plan) != 1 || plan[0].container.ID.ID != "b" {
		t.Fatalf("all paused: verb=%q plan=%d, want unpause", verb, len(plan))
	}
	plan, verb = planGroupAction(actions.Kill, []domain.Container{running, paused, stopped})
	if verb != "kill" || len(plan) != 2 {
		t.Fatalf("kill: verb=%q plan=%d, want the running and paused ones", verb, len(plan))
	}
}

func TestGroupActionReportsEachFailure(t *testing.T) {
	_, provider := treeModel(t)
	provider.startErr = errors.New("port is already allocated")
	stoppedA := domain.Container{ID: domain.ResourceID{ID: "created-a"}, Name: "web", State: domain.StateStopped}
	stoppedB := domain.Container{ID: domain.ResourceID{ID: "created-b"}, Name: "db", State: domain.StateStopped}
	plan, verb := planGroupAction(actions.StartStop, []domain.Container{stoppedA, stoppedB})
	msg := runCmd(t, groupActionCmd(provider, verb+" 2 containers", plan)).(actionDoneMsg)
	if msg.err == nil || !strings.Contains(msg.err.Error(), "2 of 2 failed") ||
		!strings.Contains(msg.err.Error(), "web") || !strings.Contains(msg.err.Error(), "db") {
		t.Fatalf("err = %v, want both failures named", msg.err)
	}
}

func TestStackRowReplicatePullsAndRecreatesTheProject(t *testing.T) {
	model, _ := treeModel(t)
	model.systems = nil
	var got composeCreateSpec
	previous := applyComposeStackReplicate
	applyComposeStackReplicate = func(_ context.Context, spec composeCreateSpec) error {
		got = spec
		return nil
	}
	defer func() { applyComposeStackReplicate = previous }()

	model = cursorOn(t, model, onStack("media"))
	model, _ = press(t, model, runes("u"))
	if model.overlay != overlayReplicate || model.replicateProject != "media" {
		t.Fatalf("overlay=%v project=%q, want the stack replicate confirm", model.overlay, model.replicateProject)
	}
	if view := ansi.Strip(model.View()); !strings.Contains(view, "stack media") {
		t.Fatalf("confirm doesn't name the stack:\n%s", view)
	}
	model, cmd := press(t, model, runes("y"))
	model = finish(t, model, cmd)
	if got.Project != "media" || got.Service != "" {
		t.Fatalf("spec project/service = %q/%q, want media and no single service", got.Project, got.Service)
	}
	if model.statusErr || model.status != "replicate media complete" {
		t.Fatalf("status = %q (err %v)", model.status, model.statusErr)
	}
}

func TestDefaultStackReplicateRunsPullThenUpForTheProject(t *testing.T) {
	var calls [][]string
	previous := composeCommand
	composeCommand = func(_ context.Context, _ composeCreateSpec, args ...string) error {
		calls = append(calls, args)
		return nil
	}
	defer func() { composeCommand = previous }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := defaultApplyComposeStackReplicate(ctx, composeCreateSpec{Project: "media"}); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || strings.Join(calls[0], " ") != "pull" || strings.Join(calls[1], " ") != "up -d" {
		t.Fatalf("compose calls = %v, want [pull] then [up -d] with no service", calls)
	}
}
