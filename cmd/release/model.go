package main

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type screen int

const (
	screenVersion screen = iota
	screenCommit
	screenConfirm
	screenRunning
	screenDone
)

// stepStatus is one release step's current state, shown as a checklist row
// in screenRunning/screenDone.
type stepStatus struct {
	label  string
	done   bool
	err    error
	output string
}

type model struct {
	width, height int

	screen screen

	// repo state gathered at startup, shown on screenVersion.
	branch    string
	dirty     bool
	latestTag string
	commits   []string // commits since latestTag (or recent HEAD commits if no tag yet)
	diffStat  string

	versionInput string
	versionErr   string
	dryRun       bool

	// screenCommit state — see handleKey's screenVersion "c" case and
	// steps.go's gitStatusShort/commitAll.
	commitMessage string
	commitStatus  []string
	commitErr     error

	steps   []stepStatus
	current int
	log     []string
	events  chan stepEvent
	failed  bool

	// published records each package channel's outcome after a release
	// ("published" or "failed: ..."), keyed by publish.sh target.
	published map[string]string

	quitting bool
}

// stepEvent is sent from the goroutine running release steps (started by
// runReleaseCmd) to the UI, one per step transition. Draining a channel on
// a tick, rather than one message per event via tea.Cmd chaining, matches
// the pattern WhatTheDock's own log/progress streaming already uses.
type stepEvent struct {
	index    int
	label    string
	starting bool
	output   string
	err      error
	done     bool // all steps finished (index/label/etc. are zero)
}

type tickMsg time.Time

func tick() tea.Cmd {
	return tea.Tick(80*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func initialModel(branch string, dirty bool, latestTag, suggestedVersion string, commits []string, diffStat string, dryRun bool) model {
	return model{
		screen:       screenVersion,
		branch:       branch,
		dirty:        dirty,
		latestTag:    latestTag,
		commits:      commits,
		diffStat:     diffStat,
		versionInput: suggestedVersion,
		dryRun:       dryRun,
	}
}

func (m model) Init() tea.Cmd {
	return nil
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)

	case publishDoneMsg:
		return m.applyPublish(msg), nil

	case tickMsg:
		if m.events == nil {
			return m, nil
		}
		m.drainEvents()
		if m.screen == screenRunning {
			return m, tick()
		}
		return m, nil
	}
	return m, nil
}

func (m *model) drainEvents() {
	for {
		select {
		case ev, ok := <-m.events:
			if !ok {
				m.events = nil
				return
			}
			m.applyEvent(ev)
		default:
			return
		}
	}
}

func (m *model) applyEvent(ev stepEvent) {
	if ev.done {
		m.screen = screenDone
		return
	}
	if ev.starting {
		m.current = ev.index
		m.log = append(m.log, "→ "+ev.label)
		return
	}
	m.steps[ev.index].done = true
	m.steps[ev.index].err = ev.err
	m.steps[ev.index].output = ev.output
	if ev.err != nil {
		m.failed = true
		m.log = append(m.log, "✗ "+ev.label+": "+ev.err.Error())
	} else {
		m.log = append(m.log, "✓ "+ev.label)
	}
	if ev.output != "" {
		m.log = append(m.log, indentLines(ev.output)...)
	}
}

func (m model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch m.screen {
	case screenVersion:
		switch msg.String() {
		case "ctrl+c", "esc":
			m.quitting = true
			return m, tea.Quit
		case "enter":
			if m.versionInput == "" {
				return m, nil
			}
			// Catch a tag collision here — before Build and Sign run for
			// nothing — rather than only discovering it at the Tag step.
			// The version field only supports backspace-from-end/append-
			// at-end editing with no real cursor, so overshooting past the
			// intended edit and landing on an already-released version
			// (e.g. "v0.1.24" backspaced down to "v0.1.4") is an easy
			// mistake to make without noticing.
			if tagExists(m.versionInput) {
				m.versionErr = "tag " + m.versionInput + " already exists — pick a version that hasn't been released"
				return m, nil
			}
			// Catch a signing-key/verifier mismatch here too: a build+sign
			// that produces a release the installed app refuses to install
			// is just as wasted as one that collides on a tag.
			if err := signingKeyPreflightErr(); err != nil {
				m.versionErr = err.Error()
				return m, nil
			}
			m.versionErr = ""
			m.steps = releasePlanSteps(m.versionInput)
			m.screen = screenConfirm
			return m, nil
		case "backspace":
			if len(m.versionInput) > 0 {
				m.versionInput = m.versionInput[:len(m.versionInput)-1]
			}
			m.versionErr = ""
			return m, nil
		case "c":
			// Only a dedicated command when there's something to commit —
			// version strings never legitimately contain "c" past the
			// leading "v" anyway, but falling through to plain typed
			// input when not dirty keeps that possible if it ever did.
			if m.dirty {
				m.commitMessage = ""
				m.commitErr = nil
				m.commitStatus = gitStatusShort()
				m.screen = screenCommit
				return m, nil
			}
			if len(msg.Runes) > 0 {
				m.versionInput += string(msg.Runes)
				m.versionErr = ""
			}
			return m, nil
		default:
			if len(msg.Runes) > 0 {
				m.versionInput += string(msg.Runes)
				m.versionErr = ""
			}
			return m, nil
		}

	case screenCommit:
		switch msg.String() {
		case "ctrl+c":
			m.quitting = true
			return m, tea.Quit
		case "esc":
			m.commitMessage = ""
			m.commitErr = nil
			m.screen = screenVersion
			return m, nil
		case "enter":
			if m.commitMessage == "" {
				return m, nil
			}
			if err := commitAll(m.commitMessage); err != nil {
				m.commitErr = err
				return m, nil
			}
			m.dirty = false
			m.commitMessage = ""
			m.commitStatus = nil
			m.commitErr = nil
			m.screen = screenVersion
			return m, nil
		case "backspace":
			if len(m.commitMessage) > 0 {
				m.commitMessage = m.commitMessage[:len(m.commitMessage)-1]
			}
			return m, nil
		default:
			if len(msg.Runes) > 0 {
				m.commitMessage += string(msg.Runes)
			}
			return m, nil
		}

	case screenConfirm:
		switch msg.String() {
		case "y", "enter":
			m.events = make(chan stepEvent, 32)
			m.screen = screenRunning
			return m, tea.Batch(runReleaseCmd(m.versionInput, m.dryRun, m.events), tick())
		case "n", "esc", "ctrl+c":
			m.screen = screenVersion
			return m, nil
		}
		return m, nil

	case screenRunning:
		if msg.String() == "ctrl+c" {
			m.quitting = true
			return m, tea.Quit
		}
		return m, nil

	case screenDone:
		switch msg.String() {
		case "q", "esc", "enter", "ctrl+c":
			m.quitting = true
			return m, tea.Quit
		}
		if m.canPublish() {
			for _, t := range publishTargets {
				if msg.String() == t.key {
					return m, m.startPublish(t.target)
				}
			}
		}
		return m, nil
	}
	return m, nil
}

func indentLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == '\n' {
			if i > start {
				out = append(out, "    "+s[start:i])
			}
			start = i + 1
		}
	}
	return out
}
