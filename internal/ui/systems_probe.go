package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/allisonhere/tideui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/domain"
)

// systemProbeTimeout bounds one system's probe end to end, SSH tunnel setup
// included (ssh's own ConnectTimeout is 10s; see systems.sshCommandArgs).
const systemProbeTimeout = 15 * time.Second

type systemProbeState int

const (
	systemProbeUnknown systemProbeState = iota
	systemProbeChecking
	systemProbeUp
	systemProbeDown
	systemProbeSkipped
)

// systemProbe is what the Systems overlay knows about one system's daemon:
// reachability, round trip, and Portainer-style container/stack/image
// counts. Counts come from the same Snapshot the main list uses; engine
// version and host size from the optional engineInfoProvider.
type systemProbe struct {
	state       systemProbeState
	note        string // down: friendly error; skipped: why it wasn't probed
	latency     time.Duration
	countsKnown bool
	counts      containerCounts
	engine      domain.EngineInfo
}

type containerCounts struct {
	total, running, stopped, paused, unhealthy, stacks int
}

// engineInfoProvider is implemented by *docker.LocalProvider. It's optional
// so demo and test providers don't have to fake daemon details.
type engineInfoProvider interface {
	EngineInfo(context.Context) (domain.EngineInfo, error)
}

type systemProbeMsg struct {
	systemID string
	gen      uint64
	probe    systemProbe
}

func countContainers(snapshot domain.Snapshot) containerCounts {
	counts := containerCounts{stacks: len(snapshot.Projects)}
	for _, ctr := range flattenSnapshot(snapshot) {
		counts.total++
		switch {
		case ctr.State == domain.StatePaused:
			counts.paused++
		case ctr.IsRunning():
			counts.running++
		default:
			counts.stopped++
		}
		if ctr.Health == domain.HealthUnhealthy {
			counts.unhealthy++
		}
	}
	return counts
}

// probeProvider pings, then gathers counts and engine details. Only the
// ping decides up/down; a failed Snapshot or EngineInfo just shows less.
func probeProvider(ctx context.Context, system config.System, provider app.Provider) systemProbe {
	start := time.Now()
	if err := provider.Ping(ctx); err != nil {
		return systemProbe{state: systemProbeDown, note: friendlyDockerError(explainRefusedTunnel(ctx, system, err))}
	}
	probe := systemProbe{state: systemProbeUp, latency: time.Since(start)}
	if snapshot, err := provider.Snapshot(ctx); err == nil {
		probe.counts, probe.countsKnown = countContainers(snapshot), true
	}
	if info, ok := provider.(engineInfoProvider); ok {
		if engine, err := info.EngineInfo(ctx); err == nil {
			probe.engine = engine
		}
	}
	return probe
}

// activeProbeCmd probes the already-connected provider. It must not Close
// it: the main view is still using it.
func activeProbeCmd(system config.System, provider app.Provider, gen uint64) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), systemProbeTimeout)
		defer cancel()
		return systemProbeMsg{systemID: system.ID, gen: gen, probe: probeProvider(ctx, system, provider)}
	}
}

// factoryProbeCmd builds a throwaway provider, the same path the "t" test
// uses, so an SSH system gets (and reuses) its normal tunnel.
func factoryProbeCmd(system config.System, factory providerFactory, gen uint64) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), systemProbeTimeout)
		defer cancel()
		provider, err := factory(ctx, system)
		if err == nil && provider == nil {
			err = errors.New("system provider is unavailable")
		}
		if err != nil {
			return systemProbeMsg{systemID: system.ID, gen: gen, probe: systemProbe{state: systemProbeDown, note: friendlyDockerError(err)}}
		}
		defer provider.Close()
		return systemProbeMsg{systemID: system.ID, gen: gen, probe: probeProvider(ctx, system, provider)}
	}
}

// startSystemProbes marks every system checking (or skipped) and returns
// one concurrent probe per checkable system.
func (m *Model) startSystemProbes() tea.Cmd {
	systems := config.NormalizeSystems(config.Settings{ActiveSystem: m.activeSystem, Systems: m.systems}).Systems
	probes := make(map[string]systemProbe, len(systems))
	demo := m.activeSystemConfig().Kind == "demo"
	m.systemProbeGen++
	gen := m.systemProbeGen
	var cmds []tea.Cmd
	for _, system := range systems {
		switch {
		case system.ID == m.activeSystem && m.provider != nil:
			probes[system.ID] = systemProbe{state: systemProbeChecking}
			cmds = append(cmds, activeProbeCmd(system, m.provider, gen))
		case demo || m.providerFor == nil:
			probes[system.ID] = systemProbe{state: systemProbeSkipped, note: "not checked"}
		case system.Kind == "ssh" && system.SSHAuth == "password":
			probes[system.ID] = systemProbe{state: systemProbeSkipped, note: "password login · press t to test"}
		case validateSystem(system) != nil:
			probes[system.ID] = systemProbe{state: systemProbeSkipped, note: "incomplete · press e to edit"}
		default:
			probes[system.ID] = systemProbe{state: systemProbeChecking}
			cmds = append(cmds, factoryProbeCmd(system, m.providerFor, gen))
		}
	}
	m.systemProbes = probes
	return tea.Batch(cmds...)
}

// softSurface mirrors tideui's unexported modalSurface: the background soft
// panels paint. systemsOverlay pins Theme.Overlay to it (as the About
// overlay does) so the coloured probe spans, which carry their own
// background, always match the panel. Coloured text can't go inside a
// SoftRow: its reset would wipe the row background.
func softSurface(t tideui.Theme) lipgloss.Color {
	if t.Overlay != "" {
		return t.Overlay
	}
	if isDark(t.Bg) {
		return adjustLightness(t.Bg, 0.06)
	}
	return adjustLightness(t.Bg, -0.06)
}

type probeSpan struct {
	text  string
	color lipgloss.Color // "" = the panel's normal text colour
	bold  bool
}

// probeGroup is one unit of a stats line. Groups are ordered by
// importance; renderProbeGroups drops whole groups from the right when the
// line is too narrow, except a truncate group (single span), which is
// shortened with "…" instead.
type probeGroup struct {
	spans    []probeSpan
	truncate bool
}

func systemProbeGroups(p systemProbe) []probeGroup {
	pal := activePalette
	one := func(text string, color lipgloss.Color, bold bool) probeGroup {
		return probeGroup{spans: []probeSpan{{text: text, color: color, bold: bold}}}
	}
	switch p.state {
	case systemProbeChecking:
		return []probeGroup{one("◌ checking…", pal.Warn, false)}
	case systemProbeDown:
		reason := one(p.note, pal.Muted, false)
		reason.truncate = true
		return []probeGroup{one("● down", pal.Bad, true), reason}
	case systemProbeSkipped:
		return []probeGroup{one("○ "+p.note, pal.Muted, false)}
	case systemProbeUp:
	default:
		return []probeGroup{one("○ not checked · press r", pal.Muted, false)}
	}

	status := probeGroup{spans: []probeSpan{{text: "● up", color: pal.OK, bold: true}}}
	if p.latency > 0 {
		status.spans = append(status.spans, probeSpan{text: " " + formatProbeLatency(p.latency), color: pal.Muted})
	}
	groups := []probeGroup{status}
	if p.countsKnown {
		c := p.counts
		ctrs := probeGroup{spans: []probeSpan{
			{text: countLabel(c.total, "container")},
			{text: fmt.Sprintf("  ● %d running", c.running), color: pal.OK},
			{text: fmt.Sprintf("  ○ %d stopped", c.stopped), color: pal.Muted},
		}}
		if c.paused > 0 {
			ctrs.spans = append(ctrs.spans, probeSpan{text: fmt.Sprintf("  ‖ %d paused", c.paused), color: pal.Warn})
		}
		if c.unhealthy > 0 {
			ctrs.spans = append(ctrs.spans, probeSpan{text: fmt.Sprintf("  ! %d unhealthy", c.unhealthy), color: pal.Bad, bold: true})
		}
		groups = append(groups, ctrs)
		if c.stacks > 0 {
			groups = append(groups, one(countLabel(c.stacks, "stack"), "", false))
		}
	}
	if p.engine.Images > 0 {
		groups = append(groups, one(countLabel(p.engine.Images, "image"), "", false))
	}
	if p.engine.CPUs > 0 && p.engine.MemTotal > 0 {
		groups = append(groups, one(fmt.Sprintf("%d cpu · %s", p.engine.CPUs, formatBytes(uint64(p.engine.MemTotal))), pal.Muted, false))
	}
	return groups
}

// systemsProbeHeaderGroups is the fleet line above the list.
func systemsProbeHeaderGroups(systems []config.System, probes map[string]systemProbe) []probeGroup {
	pal := activePalette
	var up, down, checking, total, running int
	for _, system := range systems {
		probe := probes[system.ID]
		switch probe.state {
		case systemProbeUp:
			up++
			total += probe.counts.total
			running += probe.counts.running
		case systemProbeDown:
			down++
		case systemProbeChecking:
			checking++
		}
	}
	groups := []probeGroup{{spans: []probeSpan{{text: countLabel(len(systems), "system")}}}}
	add := func(n int, text string, color lipgloss.Color) {
		if n > 0 {
			groups = append(groups, probeGroup{spans: []probeSpan{{text: text, color: color, bold: true}}})
		}
	}
	add(up, fmt.Sprintf("● %d up", up), pal.OK)
	add(down, fmt.Sprintf("● %d down", down), pal.Bad)
	add(checking, fmt.Sprintf("◌ %d checking", checking), pal.Warn)
	if up > 0 {
		groups = append(groups, probeGroup{spans: []probeSpan{{text: fmt.Sprintf("%s · %d running", countLabel(total, "container"), running), color: pal.Muted}}})
	}
	return groups
}

// renderProbeGroups lays groups out on one line of exactly-styled spans
// (every span, gap and the indent carry the surface background). The first
// group always renders; later ones stop at the first that doesn't fit.
func renderProbeGroups(groups []probeGroup, surface, fg lipgloss.Color, indent, width int) string {
	return renderProbeLine(groups, surface, fg, "", indent, width)
}

// renderSelectedProbeGroups is renderProbeGroups for the selected system's
// stats line: it sits on the selection fill with the rail in its first
// cells, so the selection marks the whole system rather than just the name
// row. Every span takes text, the name row's selected text colour, so the
// whole highlighted block reads in one colour (white on dark themes) instead
// of the status greens and reds, which are unreadable on the fill.
func renderSelectedProbeGroups(groups []probeGroup, selected, text lipgloss.Color, rail string, indent, width int) string {
	return renderProbeLine(selectedProbeGroups(groups, text), selected, text, rail, indent, width)
}

// selectedProbeGroups returns a copy of groups with every span in text. Bold
// and the glyphs stay, so state still reads at a glance.
func selectedProbeGroups(groups []probeGroup, text lipgloss.Color) []probeGroup {
	out := make([]probeGroup, len(groups))
	for i, group := range groups {
		spans := make([]probeSpan, len(group.spans))
		for j, span := range group.spans {
			span.color = text
			spans[j] = span
		}
		out[i] = probeGroup{spans: spans, truncate: group.truncate}
	}
	return out
}

// systemSelectedText is the text colour of the selected system, on both of
// its rows and in every theme. It is fixed rather than chosen against the
// fill, so the highlight always reads the same.
const systemSelectedText = lipgloss.Color("#ffffff")

// renderSelectedSystemRow draws the selected system's name row: the same
// layout as tideui's RenderSoftRow (rail, text, right-aligned suffix) on the
// selection fill, but in systemSelectedText. RenderSoftRow picks its own
// selected text colour against the fill, which turns black on mid-tone
// themes.
func renderSelectedSystemRow(renderer tideui.Renderer, text, suffix string, fill lipgloss.Color, width int) string {
	width = max(1, width)
	rail := renderer.SoftRail(true, fill)
	contentW := max(1, width-lipgloss.Width(rail))
	content := lipgloss.NewStyle().Background(fill).Foreground(systemSelectedText).Bold(true).
		Render(alignSystemRow(text, suffix, contentW))
	return rail + content
}

// alignSystemRow is tideui's alignRow for plain text: text on the left, the
// suffix on the right after at least one space, truncating the suffix first
// and then the text, padded to exactly width cells.
func alignSystemRow(text, suffix string, width int) string {
	if width <= 0 {
		return ""
	}
	suffixBudget := width
	if suffix != "" {
		suffixBudget = max(0, width-1)
	}
	suffix = ansi.Truncate(suffix, suffixBudget, "")
	gap := 0
	if suffix != "" {
		gap = 1
	}
	textWidth := max(0, width-lipgloss.Width(suffix)-gap)
	text = ansi.Truncate(text, textWidth, "")
	line := text + strings.Repeat(" ", max(0, textWidth-lipgloss.Width(text)))
	if suffix != "" {
		line += " " + suffix
	}
	return line + strings.Repeat(" ", max(0, width-lipgloss.Width(line)))
}

// systemSelectedSurface is the fill tideui's RenderSoftRow gives a selected
// row drawn on stripe (selectionBgForRatio(surface, 3.0), mirrored by
// nudgeSurfaceForRatio). The selected system's stats line uses the same
// fill, so its two rows highlight as one block.
func systemSelectedSurface(stripe lipgloss.Color) lipgloss.Color {
	return nudgeSurfaceForRatio(stripe, 3.0)
}

// renderProbeLine lays out a stats line. prefix, when set, is drawn in the
// leading cells of the indent (the selection rail) and is already styled.
func renderProbeLine(groups []probeGroup, surface, fg lipgloss.Color, prefix string, indent, width int) string {
	pad := lipgloss.NewStyle().Background(surface)
	const gap = "   "
	var b strings.Builder
	prefixWidth := min(lipgloss.Width(prefix), indent)
	if prefixWidth > 0 {
		b.WriteString(ansi.Truncate(prefix, prefixWidth, ""))
	}
	b.WriteString(pad.Render(strings.Repeat(" ", indent-prefixWidth)))
	used := indent
	for i, group := range groups {
		sep := 0
		if i > 0 {
			sep = len(gap)
		}
		plain := ""
		for _, span := range group.spans {
			plain += span.text
		}
		need := sep + lipgloss.Width(plain)
		if i > 0 && used+need > width {
			room := width - used - sep
			if !group.truncate || room < 8 {
				break
			}
			group.spans = []probeSpan{{text: ansi.Truncate(plain, room, "…"), color: group.spans[0].color}}
			need = sep + lipgloss.Width(group.spans[0].text)
		}
		if i > 0 {
			b.WriteString(pad.Render(gap))
		}
		for _, span := range group.spans {
			color := span.color
			if color == "" {
				color = fg
			}
			b.WriteString(lipgloss.NewStyle().Background(surface).Foreground(color).Bold(span.bold).Render(span.text))
		}
		used += need
	}
	// Pad to the full width so a striped system's background spans the
	// whole row rather than stopping where the text ends.
	if used < width {
		b.WriteString(pad.Render(strings.Repeat(" ", width-used)))
	}
	return b.String()
}

// systemStripeSurface is system index's background in the Systems list:
// every other system gets the same subtle stripe the Inspector uses
// (altRowBackground), applied to both of its lines so a system reads as
// one block.
func systemStripeSurface(surface lipgloss.Color, index int) lipgloss.Color {
	if index%2 == 1 {
		return altRowBackground(surface)
	}
	return surface
}

// systemRowSuffix is the selectable row's plain-text suffix: where the
// system is, plus its engine once probed. Location first, so a narrow row
// truncates the engine, not the address.
func systemRowSuffix(system config.System, probe systemProbe) string {
	summary := systemSummary(system)
	if probe.state != systemProbeUp || probe.engine.Version == "" {
		return summary
	}
	engine := probe.engine.Version
	if !strings.HasPrefix(engine, "Podman ") {
		engine = "Docker " + engine
	}
	return summary + " · " + engine
}

func formatProbeLatency(d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return "<1ms"
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	default:
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
}

func countLabel(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
