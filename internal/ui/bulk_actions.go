package ui

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/actions"
	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/domain"
)

// Group actions: start/stop, restart, pause and kill on more than one
// container at once. The targets are, in order of precedence:
//
//   - every marked container (Space on a container row marks it), or
//   - every container of the stack under the cursor, or
//   - the single container under the cursor (the existing actionCmd path).
//
// Each container is acted on through the provider API, one after another,
// so it works the same over SSH and on Podman. Compose dependency order is
// not applied; containers go in the stack's own service order.

// actionTargets returns the containers a container action applies to and a
// short name for them ("media", "3 containers"). group is false when the
// action should take the single-container path.
func (m Model) actionTargets() (targets []domain.Container, name string, group bool) {
	if len(m.marked) > 0 {
		targets = m.markedContainers()
		if len(targets) > 0 {
			return targets, countLabel(len(targets), "container"), true
		}
	}
	if row := m.currentRow(); row != nil && row.kind == rowProject {
		targets = m.projectContainers(row.project)
		return targets, row.project, true
	}
	return nil, "", false
}

// markedContainers returns the marked containers that still exist, in tree
// order (stacks first, then standalone), with their current state.
func (m Model) markedContainers() []domain.Container {
	var out []domain.Container
	for _, ctr := range m.allContainers() {
		if m.marked[ctr.ID] {
			out = append(out, ctr)
		}
	}
	return out
}

// projectContainers returns every container of a Compose project, ignoring
// the tree filter: an action on a stack acts on the whole stack.
func (m Model) projectContainers(project string) []domain.Container {
	var out []domain.Container
	for _, p := range m.snapshot.Projects {
		if p.Name != project {
			continue
		}
		for _, service := range p.Services {
			out = append(out, service.Containers...)
		}
	}
	return out
}

func (m Model) allContainers() []domain.Container {
	var out []domain.Container
	for _, p := range m.snapshot.Projects {
		for _, service := range p.Services {
			out = append(out, service.Containers...)
		}
	}
	return append(out, m.snapshot.Standalone...)
}

// toggleMark marks or unmarks the container under the cursor.
func (m *Model) toggleMark() {
	row := m.currentRow()
	if row == nil || row.container == nil {
		return
	}
	if m.marked == nil {
		m.marked = map[domain.ResourceID]bool{}
	}
	id := row.container.ID
	if m.marked[id] {
		delete(m.marked, id)
	} else {
		m.marked[id] = true
	}
	m.status, m.statusErr = m.markStatus(), false
}

func (m Model) markStatus() string {
	if len(m.marked) == 0 {
		return "no containers marked"
	}
	return countLabel(len(m.marked), "container") + " marked · s / alt+r / alt+p act on all · esc clears"
}

func (m *Model) clearMarks() {
	m.marked = nil
}

// pruneMarks drops marks for containers that no longer exist, so a removed
// container can't stay marked invisibly and inflate the count.
func (m *Model) pruneMarks() {
	if len(m.marked) == 0 {
		return
	}
	present := map[domain.ResourceID]bool{}
	for _, ctr := range m.allContainers() {
		present[ctr.ID] = true
	}
	for id := range m.marked {
		if !present[id] {
			delete(m.marked, id)
		}
	}
	if len(m.marked) == 0 {
		m.marked = nil
	}
}

// containerActionCmd runs a container action on the current targets: a
// group when there are marks or the cursor is on a stack, otherwise the
// single selected container through actionCmd.
func (m Model) containerActionCmd(id actions.ID) tea.Cmd {
	targets, name, group := m.actionTargets()
	if !group {
		switch id {
		case actions.StartStop:
			return m.actionCmd(id, m.startStopLabel())
		case actions.Pause:
			return m.actionCmd(id, m.pauseLabel())
		case actions.Kill:
			return m.actionCmd(id, "kill")
		default:
			return m.actionCmd(id, "restart")
		}
	}
	plan, verb := planGroupAction(id, targets)
	label := verb + " " + name
	if len(plan) == 0 {
		return func() tea.Msg {
			return actionDoneMsg{label: label, err: errors.New("nothing to " + verb), skipRefresh: true}
		}
	}
	return groupActionCmd(m.provider, label, plan)
}

type groupStep struct {
	container domain.Container
	run       func(context.Context, app.Provider, domain.ResourceID) error
}

// planGroupAction decides what each target gets and names the action by
// what it will actually do. Start/stop and pause follow the group: if any
// target is running, start/stop stops the running ones (otherwise it starts
// them all); if every pausable target is paused, pause unpauses them
// (otherwise it pauses the running ones).
func planGroupAction(id actions.ID, targets []domain.Container) ([]groupStep, string) {
	var plan []groupStep
	add := func(ctr domain.Container, run func(context.Context, app.Provider, domain.ResourceID) error) {
		plan = append(plan, groupStep{container: ctr, run: run})
	}
	switch id {
	case actions.StartStop:
		anyRunning := false
		for _, ctr := range targets {
			if ctr.IsRunning() {
				anyRunning = true
				break
			}
		}
		for _, ctr := range targets {
			switch {
			case anyRunning && ctr.IsRunning():
				add(ctr, func(ctx context.Context, p app.Provider, id domain.ResourceID) error { return p.StopContainer(ctx, id) })
			case !anyRunning:
				add(ctr, func(ctx context.Context, p app.Provider, id domain.ResourceID) error {
					return p.StartContainer(ctx, id)
				})
			}
		}
		if anyRunning {
			return plan, "stop"
		}
		return plan, "start"
	case actions.Pause:
		pausable, paused := 0, 0
		for _, ctr := range targets {
			switch ctr.State {
			case domain.StatePaused:
				pausable++
				paused++
			case domain.StateRunning:
				pausable++
			}
		}
		unpause := pausable > 0 && paused == pausable
		for _, ctr := range targets {
			switch {
			case unpause && ctr.State == domain.StatePaused:
				add(ctr, func(ctx context.Context, p app.Provider, id domain.ResourceID) error {
					return p.SetContainerPaused(ctx, id, false)
				})
			case !unpause && ctr.State == domain.StateRunning:
				add(ctr, func(ctx context.Context, p app.Provider, id domain.ResourceID) error {
					return p.SetContainerPaused(ctx, id, true)
				})
			}
		}
		if unpause {
			return plan, "unpause"
		}
		return plan, "pause"
	case actions.Kill:
		for _, ctr := range targets {
			if ctr.IsRunning() || ctr.State == domain.StatePaused {
				add(ctr, func(ctx context.Context, p app.Provider, id domain.ResourceID) error { return p.KillContainer(ctx, id) })
			}
		}
		return plan, "kill"
	default:
		for _, ctr := range targets {
			add(ctr, func(ctx context.Context, p app.Provider, id domain.ResourceID) error {
				return p.RestartContainer(ctx, id)
			})
		}
		return plan, "restart"
	}
}

// groupActionCmd runs every step and reports one result. A failure on one
// container doesn't stop the rest; the error names each container that
// failed.
func groupActionCmd(provider app.Provider, label string, plan []groupStep) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(30*len(plan))*time.Second)
		defer cancel()
		var failed []string
		for _, step := range plan {
			if err := step.run(ctx, provider, step.container.ID); err != nil {
				failed = append(failed, step.container.DisplayName()+": "+friendlyDockerError(err))
			}
		}
		if len(failed) == 0 {
			return actionDoneMsg{label: label}
		}
		sort.Strings(failed)
		return actionDoneMsg{label: label, err: fmt.Errorf("%d of %d failed: %s", len(failed), len(plan), strings.Join(failed, "; "))}
	}
}

// --- Stack pull & recreate -------------------------------------------------

var applyComposeStackReplicate = defaultApplyComposeStackReplicate

// defaultApplyComposeStackReplicate pulls every service's image and
// recreates whatever changed: docker compose pull, then up -d, for the whole
// project.
func defaultApplyComposeStackReplicate(ctx context.Context, spec composeCreateSpec) error {
	spec, err := withExistingOverrideOnly(ctx, spec)
	if err != nil {
		return err
	}
	composeProgress(spec, "pulling "+spec.Project+"…")
	if err := composeCommand(ctx, spec, "pull"); err != nil {
		return err
	}
	composeProgress(spec, "starting "+spec.Project+"…")
	return composeCommand(ctx, spec, "up", "-d")
}

// startStackReplicate pulls and recreates the whole stack project. It uses
// the Compose files recorded on the stack's containers.
func (m Model) startStackReplicate(project string) (tea.Model, tea.Cmd) {
	containers := m.projectContainers(project)
	if len(containers) == 0 {
		m.status, m.statusErr = "replicate "+project+": no containers in this stack", true
		return m, nil
	}
	system := m.activeSystemConfig()
	if system.Kind == "demo" {
		m.status, m.statusErr = "Compose actions are unavailable in demo mode", true
		return m, nil
	}
	// Any container of the project carries the same Compose file labels;
	// prefer one that has them recorded.
	source := containers[0]
	for _, ctr := range containers {
		if ctr.Compose.ConfigFiles != "" {
			source = ctr
			break
		}
	}
	spec, err := composeSpecForSelected(&source, system)
	if err != nil {
		m.status, m.statusErr = "replicate "+project+": "+err.Error(), true
		return m, nil
	}
	spec.Service = ""
	m.busy = true
	m.status, m.statusErr = "replicating "+project+"…", false
	apply := applyComposeStackReplicate
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute) // several images
		defer cancel()
		return actionDoneMsg{label: "replicate " + project, err: apply(ctx, spec)}
	}
}
