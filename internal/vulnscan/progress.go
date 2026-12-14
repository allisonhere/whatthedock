package vulnscan

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// Stage is where a scan is.
type Stage int

const (
	// StagePreparing is before the scanner has reported anything.
	StagePreparing Stage = iota
	// StageDatabase is a vulnerability database download (the first scan,
	// or a scheduled refresh). Done/Total count its bytes.
	StageDatabase
	// StageLayers is reading the image's layers for installed packages.
	// The scanner reports no progress for this.
	StageLayers
	// StageDetecting is matching the packages against the database.
	StageDetecting
)

// Progress is a scan's state, reported as it changes.
type Progress struct {
	Stage Stage
	// Label names a download ("the vulnerability database", "the Java
	// vulnerability database") in StageDatabase.
	Label string
	// Done and Total are bytes downloaded; Total is 0 when unknown.
	Done, Total int64
	// Downloaded is set once any database download has started in this
	// scan, so a finished download can still be shown as a step.
	Downloaded bool
	// OS is the image's OS once detected ("alpine 3.24.4"); Packages its
	// package count; LangFiles the language lockfiles/binaries found.
	OS        string
	Packages  int
	LangFiles int
	// Source is how the image is read: SourceDaemon or SourceRegistry, and
	// Ref what was asked for.
	Source Source
	Ref    string
	// Note is a passing remark, e.g. that a registry copy wasn't
	// available and the next way is being tried.
	Note string
}

// Fraction is the download's completed share, and false when unknown.
func (p Progress) Fraction() (float64, bool) {
	if p.Stage != StageDatabase || p.Total <= 0 {
		return 0, false
	}
	f := float64(p.Done) / float64(p.Total)
	if f > 1 {
		f = 1
	}
	return f, true
}

// trivyProgress reads trivy's stderr as it's written and reports Progress.
// Trivy's log lines name each stage; its download bar isn't line-based when
// stderr isn't a terminal (updates are written back to back with no \r or
// \n between them), so bar updates are picked out of the stream directly.
type trivyProgress struct {
	mu    sync.Mutex
	state Progress
	buf   []byte
	emit  func(Progress)
	last  Progress
}

func newTrivyProgress(target Target, emit func(Progress)) *trivyProgress {
	p := &trivyProgress{state: Progress{Stage: StagePreparing, Source: target.Source, Ref: target.Ref}, emit: emit}
	p.send(true)
	return p
}

// barPattern matches one update of trivy's download bar:
// "33.19 MiB / 148.14 MiB [-------->____] 22.41% ? p/s ?".
var barPattern = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?) (B|KiB|MiB|GiB) / ([0-9]+(?:\.[0-9]+)?) (B|KiB|MiB|GiB) \[`)

func (p *trivyProgress) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.buf = append(p.buf, data...)
	// Complete lines: log lines move the stage; a line can also end a run
	// of bar updates (the final 100% one).
	for {
		i := strings.IndexByte(string(p.buf), '\n')
		if i < 0 {
			break
		}
		line := string(p.buf[:i])
		p.buf = p.buf[i+1:]
		p.bar(line)
		p.logLine(line)
	}
	// The unfinished tail: the newest bar update so far.
	if len(p.buf) > 0 {
		p.bar(string(p.buf))
		// Keep enough for an update split across writes.
		if len(p.buf) > 256 {
			p.buf = append([]byte(nil), p.buf[len(p.buf)-256:]...)
		}
	}
	p.send(false)
	return len(data), nil
}

// bar applies the last download-bar update in s.
func (p *trivyProgress) bar(s string) {
	matches := barPattern.FindAllStringSubmatch(s, -1)
	if len(matches) == 0 {
		return
	}
	m := matches[len(matches)-1]
	done, total := size(m[1], m[2]), size(m[3], m[4])
	if total <= 0 {
		return
	}
	if p.state.Stage != StageDatabase {
		p.state.Stage = StageDatabase
		p.state.Downloaded = true
		if p.state.Label == "" {
			p.state.Label = "the vulnerability database"
		}
	}
	p.state.Done, p.state.Total = done, total
}

func size(num, unit string) int64 {
	f, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return 0
	}
	switch unit {
	case "KiB":
		f *= 1 << 10
	case "MiB":
		f *= 1 << 20
	case "GiB":
		f *= 1 << 30
	}
	return int64(f)
}

// logLine reads one "<time>\tLEVEL\tmessage\tkey=value…" line.
func (p *trivyProgress) logLine(line string) {
	fields := strings.Split(line, "\t")
	if len(fields) < 3 {
		return
	}
	level, msg := fields[1], fields[2]
	kv := ""
	if len(fields) > 3 {
		kv = strings.Join(fields[3:], " ")
	}
	if level != "INFO" {
		return
	}
	switch {
	case strings.Contains(msg, "Downloading vulnerability DB") || strings.Contains(msg, "Need to update DB"):
		p.startDownload("the vulnerability database")
	case strings.Contains(msg, "Downloading Java DB") || strings.Contains(msg, "[javadb]") && strings.Contains(msg, "Downloading"):
		p.startDownload("the Java vulnerability database")
	case strings.Contains(msg, "Vulnerability scanning is enabled"):
		p.state.Stage = StageLayers
	case strings.HasPrefix(msg, "Detected OS"):
		p.state.Stage = StageDetecting
		p.state.OS = strings.TrimSpace(value(kv, "family") + " " + value(kv, "version"))
	case strings.Contains(msg, "Detecting vulnerabilities"):
		p.state.Stage = StageDetecting
		if n, err := strconv.Atoi(value(kv, "pkg_num")); err == nil && n > p.state.Packages {
			p.state.Packages = n
		}
	case strings.HasPrefix(msg, "Number of language-specific files"):
		p.state.Stage = StageDetecting
		if n, err := strconv.Atoi(value(kv, "num")); err == nil {
			p.state.LangFiles = n
		}
	}
}

func (p *trivyProgress) startDownload(label string) {
	if p.state.Stage != StageDatabase || p.state.Label != label {
		p.state.Done, p.state.Total = 0, 0
	}
	p.state.Stage, p.state.Label, p.state.Downloaded = StageDatabase, label, true
}

// value reads key="value" or key=value from trivy's log fields.
func value(kv, key string) string {
	i := strings.Index(kv, key+"=")
	if i < 0 {
		return ""
	}
	rest := kv[i+len(key)+1:]
	if strings.HasPrefix(rest, `"`) {
		if j := strings.IndexByte(rest[1:], '"'); j >= 0 {
			return rest[1 : j+1]
		}
		return strings.Trim(rest, `"`)
	}
	if j := strings.IndexByte(rest, ' '); j >= 0 {
		return rest[:j]
	}
	return rest
}

// send reports the state when it changed enough to redraw: a new stage or
// details, or a download that moved by at least half a percent.
func (p *trivyProgress) send(force bool) {
	if p.emit == nil {
		return
	}
	s := p.state
	changed := force || s.Stage != p.last.Stage || s.Label != p.last.Label || s.OS != p.last.OS ||
		s.Packages != p.last.Packages || s.LangFiles != p.last.LangFiles || s.Total != p.last.Total
	if !changed && s.Total > 0 {
		changed = (s.Done-p.last.Done)*200 >= s.Total || s.Done == s.Total && p.last.Done != s.Total
	}
	if !changed {
		return
	}
	p.last = s
	p.emit(s)
}
