package ui

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"strconv"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	"github.com/allisonhere/whatthedock/internal/systems"
	"github.com/allisonhere/whatthedock/internal/vulnscan"
)

// Vulnerability scanning: V on a container scans its image with Trivy (when
// installed) and lists what it finds. Reports are cached by image ID, so
// containers sharing an image are scanned once, and a report stays good
// until Trivy's database moves on. Scans run one at a time from a queue.

// vulnScanTimeout bounds one scan, including a first database download.
const vulnScanTimeout = 15 * time.Minute

// vulnScannerProvider is implemented by the demo provider, which scans
// with canned reports instead of running Trivy.
type vulnScannerProvider interface {
	VulnScanner() vulnscan.Scanner
}

type vulnJob struct {
	key     string // image ID: the cache key
	seq     uint64 // identifies this queued run, so stale results are ignored
	label   string // what the user knows the image as
	targets []vulnscan.Target
}

// vulnProgress is shared with the running scan, which updates it from its
// own goroutine; the status pulse redraws it.
type vulnProgress struct {
	state   atomic.Value // vulnscan.Progress
	started time.Time
}

func (p *vulnProgress) set(s vulnscan.Progress) { p.state.Store(s) }

func (p *vulnProgress) get() vulnscan.Progress {
	if p == nil {
		return vulnscan.Progress{}
	}
	s, _ := p.state.Load().(vulnscan.Progress)
	return s
}

type vulnState struct {
	scanner  vulnscan.Scanner
	resolved bool
	missing  bool // no scanner installed
	info     vulnscan.Info
	cache    *vulnscan.Cache

	queue    []vulnJob
	running  *vulnJob
	cancel   context.CancelFunc
	runSeq   uint64
	progress *vulnProgress
	// batch counts the jobs of the current run for "3/12" progress.
	batchDone, batchTotal int
	// failed holds this session's scan errors by image ID, so automatic
	// scanning doesn't retry a broken image on every refresh.
	failed map[string]string

	panel vulnPanel
}

type vulnInfoMsg struct {
	info vulnscan.Info
	err  error
}

type vulnDoneMsg struct {
	key    string
	seq    uint64
	report vulnscan.Report
	err    error
}

// ensureVulnScanner finds the scanner once per session. It's cheap (a PATH
// lookup); the version and database state come later from vulnInfoCmd.
func (m *Model) ensureVulnScanner() {
	if m.vulns.cache == nil {
		m.vulns.cache = vulnscan.NewCache(m.vulnCacheDir())
	}
	if m.vulns.failed == nil {
		m.vulns.failed = map[string]string{}
	}
	if m.vulns.resolved {
		return
	}
	m.vulns.resolved = true
	if p, ok := m.provider.(vulnScannerProvider); ok {
		m.vulns.scanner = p.VulnScanner()
		return
	}
	if m.vulns.scanner != nil {
		return
	}
	trivy, err := vulnscan.FindTrivy()
	if err != nil {
		m.vulns.missing = true
		return
	}
	m.vulns.scanner = trivy
}

// vulnCacheDir keeps reports in the user cache directory for the real
// settings file, beside a custom settings file otherwise (so tests and
// alternate profiles stay separate), and in memory for demo and tests
// without a settings file.
func (m Model) vulnCacheDir() string {
	if _, demo := m.provider.(vulnScannerProvider); demo {
		return ""
	}
	return VulnCacheDir(m.settingsPath)
}

// VulnCacheDir is where reports are kept for a settings file; `whatthedock
// watch` shares it with the TUI.
func VulnCacheDir(settingsPath string) string {
	if settingsPath == "" {
		return ""
	}
	if def, err := config.SettingsPath(); err == nil && def == settingsPath {
		return vulnscan.DefaultCacheDir()
	}
	return filepath.Join(filepath.Dir(settingsPath), "vulnscan")
}

func (m Model) vulnInfoCmd() tea.Cmd {
	scanner := m.vulns.scanner
	if scanner == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		info, err := scanner.Info(ctx)
		return vulnInfoMsg{info: info, err: err}
	}
}

// vulnReport returns the cached report for an image ID.
func (m Model) vulnReport(imageID string) (vulnscan.Report, bool) {
	if imageID == "" || m.vulns.cache == nil {
		return vulnscan.Report{}, false
	}
	return m.vulns.cache.Get(imageID)
}

// vulnIgnored is the ignore list, plus every unfixed finding when those are
// hidden.
func (m Model) vulnVisible(findings []vulnscan.Finding) []vulnscan.Finding {
	ignored := m.settings.Security.IgnoredSet()
	out := make([]vulnscan.Finding, 0, len(findings))
	for _, f := range findings {
		if ignored[f.ID] || ignored[f.Key()] || m.settings.Security.HideUnfixed && !f.Fixable() {
			continue
		}
		out = append(out, f)
	}
	return out
}

func (m Model) vulnCounts(r vulnscan.Report) vulnscan.Counts {
	return vulnscan.CountFindings(m.vulnVisible(r.Findings), nil)
}

// vulnStale reports whether r predates the scanner's current database.
func (m Model) vulnStale(r vulnscan.Report) bool { return r.Stale(m.vulns.info.DBUpdated) }

// vulnScanning reports whether key is running or queued.
func (m Model) vulnScanning(key string) (running, queued bool) {
	if m.vulns.running != nil && m.vulns.running.key == key {
		return true, false
	}
	for _, j := range m.vulns.queue {
		if j.key == key {
			return false, true
		}
	}
	return false, false
}

// ScanPlatform asks the daemon which platform a container's image is for, as
// the scanner takes it; "" when it can't tell, which keeps the scan on the
// daemon's own copy.
func ScanPlatform(ctx context.Context, provider app.Provider, id domain.ResourceID) string {
	source, ok := provider.(imageupdates.Source)
	if !ok {
		return ""
	}
	inventory, err := source.UpdateInventory(ctx, id)
	if err != nil {
		return ""
	}
	return vulnscan.PlatformName(inventory.Platform)
}

// vulnImageFor builds the scan request for a container's image. RepoDigests
// come from the image list and platforms (by image ID) from the daemon (a
// container summary doesn't carry them); they matter only on SSH systems,
// where the registry copy is scanned first.
func (m Model) vulnImageFor(ctr domain.Container, images []domain.Image, platforms map[string]string) vulnscan.Image {
	img := vulnscan.Image{ID: ctr.ImageID, Name: ctr.Image, Platform: platforms[ctr.ImageID]}
	for _, i := range images {
		if i.ID.ID == ctr.ImageID {
			img.RepoDigests = i.RepoDigests
			break
		}
	}
	if len(img.RepoDigests) == 0 && ctr.ImageDigest != "" {
		img.RepoDigests = []string{ctr.ImageDigest}
	}
	return img
}

func (m Model) vulnWhere() vulnscan.Where {
	return vulnscan.Where{
		DockerHost: systems.DockerHostFor(m.connectedSystem),
		Remote:     m.connectedSystem.Kind == "ssh",
		Login:      m.registryLogin,
	}
}

// vulnJobs groups containers by image, skipping any without an image ID.
func (m Model) vulnJobs(containers []domain.Container, images []domain.Image, platforms map[string]string) []vulnJob {
	where := m.vulnWhere()
	seen := map[string]bool{}
	var jobs []vulnJob
	for _, ctr := range containers {
		if ctr.ImageID == "" || seen[ctr.ImageID] {
			continue
		}
		seen[ctr.ImageID] = true
		img := m.vulnImageFor(ctr, images, platforms)
		jobs = append(jobs, vulnJob{key: img.ID, label: emptyAs(img.Name, short(img.ID, 19)), targets: vulnscan.Targets(img, where)})
	}
	return jobs
}

// vulnImagesMsg carries the image list fetched for a batch of scans.
type vulnImagesMsg struct {
	epoch      uint64
	containers []domain.Container
	images     []domain.Image
	platforms  map[string]string // by image ID
	front      bool
	auto       bool
}

// scanContainersCmd fetches the image list (for repository digests) and the
// images' platforms, and then queues the containers' images. front puts them
// ahead of the queue, for the one the user is looking at.
func (m *Model) scanContainersCmd(containers []domain.Container, front, auto bool) tea.Cmd {
	m.ensureVulnScanner()
	if m.vulns.scanner == nil {
		if !auto {
			m.status, m.statusErr = "security: install Trivy to scan images (see the Vulnerabilities panel)", true
		}
		return nil
	}
	provider, epoch := m.provider, m.systemEpoch
	remote := m.connectedSystem.Kind == "ssh"
	return func() tea.Msg {
		var images []domain.Image
		platforms := map[string]string{}
		if remote && provider != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			images, _ = provider.Images(ctx)
			for _, ctr := range containers {
				if _, known := platforms[ctr.ImageID]; !known && ctr.ImageID != "" {
					platforms[ctr.ImageID] = ScanPlatform(ctx, provider, ctr.ID)
				}
			}
			cancel()
		}
		return vulnImagesMsg{epoch: epoch, containers: containers, images: images, platforms: platforms, front: front, auto: auto}
	}
}

func (m *Model) acceptVulnImages(msg vulnImagesMsg) tea.Cmd {
	if msg.epoch != m.systemEpoch {
		return nil
	}
	jobs := m.vulnJobs(msg.containers, msg.images, msg.platforms)
	var add []vulnJob
	for _, j := range jobs {
		if msg.auto {
			if _, failed := m.vulns.failed[j.key]; failed {
				continue
			}
			if r, ok := m.vulnReport(j.key); ok && !m.vulnStale(r) {
				continue
			}
		}
		running, queued := m.vulnScanning(j.key)
		if running {
			continue
		}
		if queued {
			if !msg.front {
				continue
			}
			m.vulnDequeue(j.key)
		}
		delete(m.vulns.failed, j.key)
		add = append(add, j)
	}
	return m.enqueueVulnJobs(add, msg.front)
}

// enqueueVulnJobs adds jobs to the queue (front for the one the user is
// waiting on) and starts the next scan if none is running.
func (m *Model) enqueueVulnJobs(add []vulnJob, front bool) tea.Cmd {
	if len(add) == 0 {
		return nil
	}
	if front {
		m.vulns.queue = append(add, m.vulns.queue...)
	} else {
		m.vulns.queue = append(m.vulns.queue, add...)
	}
	m.vulns.batchTotal += len(add)
	return m.startNextVulnScan()
}

func (m *Model) vulnDequeue(key string) {
	out := m.vulns.queue[:0]
	for _, j := range m.vulns.queue {
		if j.key != key {
			out = append(out, j)
		}
	}
	m.vulns.queue = out
}

func (m *Model) startNextVulnScan() tea.Cmd {
	if m.vulns.running != nil || len(m.vulns.queue) == 0 || m.vulns.scanner == nil {
		if m.vulns.running == nil && len(m.vulns.queue) == 0 {
			m.vulns.batchDone, m.vulns.batchTotal = 0, 0
		}
		return nil
	}
	job := m.vulns.queue[0]
	m.vulns.queue = m.vulns.queue[1:]
	m.vulns.runSeq++
	job.seq = m.vulns.runSeq
	m.vulns.running = &job
	ctx, cancel := context.WithTimeout(context.Background(), vulnScanTimeout)
	m.vulns.cancel = cancel
	progress := &vulnProgress{started: time.Now()}
	progress.set(vulnscan.Progress{Stage: vulnscan.StagePreparing})
	m.vulns.progress = progress
	m.status, m.statusErr = "security: scanning "+job.label+m.vulnBatchLabel(), false
	scanner, cache := m.vulns.scanner, m.vulns.cache
	return func() tea.Msg {
		defer cancel()
		report, err := vulnscan.ScanImage(ctx, scanner, job.targets, progress.set)
		if err == nil {
			if report.ImageID == "" {
				report.ImageID = job.key
			}
			if report.Image == "" {
				report.Image = job.label
			}
			_ = cache.Put(report)
		}
		return vulnDoneMsg{key: job.key, seq: job.seq, report: report, err: err}
	}
}

func (m Model) vulnBatchLabel() string {
	if m.vulns.batchTotal <= 1 {
		return ""
	}
	return " (" + itoa(m.vulns.batchDone+1) + "/" + itoa(m.vulns.batchTotal) + ")"
}

func (m *Model) acceptVulnDone(msg vulnDoneMsg) tea.Cmd {
	if m.vulns.running == nil || m.vulns.running.key != msg.key || m.vulns.running.seq != msg.seq {
		return nil
	}
	label := m.vulns.running.label
	m.vulns.running, m.vulns.cancel, m.vulns.progress = nil, nil, nil
	m.vulns.batchDone++
	var cmds []tea.Cmd
	switch {
	case errors.Is(msg.err, context.Canceled):
		m.status, m.statusErr = "security: scan cancelled", false
	case msg.err != nil:
		m.vulns.failed[msg.key] = msg.err.Error()
		m.status, m.statusErr = "security: "+label+": "+msg.err.Error(), true
	default:
		delete(m.vulns.failed, msg.key)
		if msg.report.DBUpdated.After(m.vulns.info.DBUpdated) {
			m.vulns.info.DBUpdated = msg.report.DBUpdated
		}
		m.status, m.statusErr = "security: "+label+": "+m.vulnCounts(msg.report).Summary(), false
		// The first scan downloads the database; refresh what we know.
		if m.vulns.info.Version == "" || !m.vulns.info.HasDB() {
			cmds = append(cmds, m.vulnInfoCmd())
		}
	}
	cmds = append(cmds, m.startNextVulnScan())
	return tea.Batch(cmds...)
}

// cancelVulnScans stops the running scan and empties the queue.
func (m *Model) cancelVulnScans() {
	m.vulns.queue = nil
	if m.vulns.cancel != nil {
		m.vulns.cancel()
	}
}

// resetVulnsForSystem drops per-system work on a system switch; cached
// reports stay, since an image ID means the same image everywhere.
func (m *Model) resetVulnsForSystem() {
	m.cancelVulnScans()
	m.vulns.running, m.vulns.cancel, m.vulns.progress = nil, nil, nil
	m.vulns.batchDone, m.vulns.batchTotal = 0, 0
	m.vulns.failed = map[string]string{}
	m.vulns.panel = vulnPanel{}
}

// autoScanCmd queues unscanned images after a refresh when Settings >
// Security > Scan automatically is on.
func (m *Model) autoScanCmd() tea.Cmd {
	if !m.settings.Security.AutoScanNew() || m.settings.Security.ScannerOff() || m.vulns.running != nil || len(m.vulns.queue) > 0 {
		return nil
	}
	m.ensureVulnScanner()
	if m.vulns.scanner == nil {
		return nil
	}
	var todo []domain.Container
	seen := map[string]bool{}
	for _, ctr := range m.snapshotContainers() {
		if ctr.ImageID == "" || seen[ctr.ImageID] {
			continue
		}
		seen[ctr.ImageID] = true
		if _, failed := m.vulns.failed[ctr.ImageID]; failed {
			continue
		}
		if r, ok := m.vulnReport(ctr.ImageID); ok && !m.vulnStale(r) {
			continue
		}
		todo = append(todo, ctr)
	}
	if len(todo) == 0 {
		return nil
	}
	return m.scanContainersCmd(todo, false, true)
}

// vulnImageRow is one image in the overview list.
type vulnImageRow struct {
	imageID    string
	image      string
	containers []domain.Container
	report     vulnscan.Report
	scanned    bool
	counts     vulnscan.Counts
}

// vulnImageRows groups the system's containers by image, worst first.
func (m Model) vulnImageRows() []vulnImageRow {
	byID := map[string]*vulnImageRow{}
	var order []string
	for _, ctr := range m.snapshotContainers() {
		if ctr.ImageID == "" {
			continue
		}
		row := byID[ctr.ImageID]
		if row == nil {
			row = &vulnImageRow{imageID: ctr.ImageID, image: emptyAs(ctr.Image, short(ctr.ImageID, 19))}
			byID[ctr.ImageID] = row
			order = append(order, ctr.ImageID)
		}
		row.containers = append(row.containers, ctr)
	}
	rows := make([]vulnImageRow, 0, len(order))
	for _, id := range order {
		row := *byID[id]
		if r, ok := m.vulnReport(id); ok {
			row.report, row.scanned, row.counts = r, true, m.vulnCounts(r)
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.scanned != b.scanned {
			return a.scanned
		}
		for _, pair := range [][2]int{{a.counts.Critical, b.counts.Critical}, {a.counts.High, b.counts.High}, {a.counts.Medium, b.counts.Medium}, {a.counts.Total(), b.counts.Total()}} {
			if pair[0] != pair[1] {
				return pair[0] > pair[1]
			}
		}
		return a.image < b.image
	})
	return rows
}

// vulnSystemCounts tallies scanned images with critical or high findings,
// for the Dashboard.
func (m Model) vulnSystemCounts() (critical, high, scanned, total int) {
	for _, row := range m.vulnImageRows() {
		total++
		if !row.scanned {
			continue
		}
		scanned++
		switch {
		case row.counts.Critical > 0:
			critical++
		case row.counts.High > 0:
			high++
		}
	}
	return
}

func itoa(n int) string { return strconv.Itoa(n) }
