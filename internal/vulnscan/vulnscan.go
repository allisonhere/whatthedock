// Package vulnscan finds known vulnerabilities in container images by
// running a scanner the user has installed (Trivy) and reading its JSON.
//
// WhatTheDock doesn't bundle a scanner or a vulnerability database: Trivy is
// maintained by people whose job that is, keeps its own database, and scans
// entirely on this machine. This package turns its output into a Report,
// caches reports by image ID, and knows how to reach an image on each kind
// of system (the local daemon, or a registry by digest).
package vulnscan

import (
	"sort"
	"strings"
	"time"
)

// Severity orders findings. Unknown sorts below Low.
type Severity int

const (
	SeverityUnknown Severity = iota
	SeverityLow
	SeverityMedium
	SeverityHigh
	SeverityCritical
)

// ParseSeverity reads a scanner's severity word; anything unrecognised is
// Unknown.
func ParseSeverity(s string) Severity {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "CRITICAL":
		return SeverityCritical
	case "HIGH":
		return SeverityHigh
	case "MEDIUM":
		return SeverityMedium
	case "LOW", "NEGLIGIBLE":
		return SeverityLow
	}
	return SeverityUnknown
}

func (s Severity) String() string {
	switch s {
	case SeverityCritical:
		return "critical"
	case SeverityHigh:
		return "high"
	case SeverityMedium:
		return "medium"
	case SeverityLow:
		return "low"
	}
	return "unknown"
}

// Finding is one vulnerability in one package.
type Finding struct {
	ID        string // CVE-2026-1234, GHSA-…
	Severity  Severity
	Package   string
	Installed string
	Fixed     string // empty when no fixed version exists
	// Status is the scanner's fix status: "fixed", "affected",
	// "fix_deferred", "will_not_fix", …
	Status string
	Title  string
	// Description is the advisory text, possibly long.
	Description string
	URL         string
	// Target is where the package was found: the OS, or a lockfile path
	// such as "app/package-lock.json".
	Target string
	// Kind is the package type: "debian", "alpine", "npm", "gomod", …
	Kind string
}

// Fixable reports whether a fixed version exists.
func (f Finding) Fixable() bool { return f.Fixed != "" }

// Key identifies a finding for ignoring and comparing: the same CVE in the
// same package.
func (f Finding) Key() string { return f.ID + "|" + f.Package }

// Report is one image's scan.
type Report struct {
	// ImageID is the content-addressed image ID (sha256:…), the cache key.
	ImageID string
	// Image is the name the user knows it by (nginx:alpine).
	Image string
	// OS is "alpine 3.24.4", "debian 13.2", or empty for an image without a
	// package database (busybox, scratch, distroless static).
	OS        string
	Scanner   string    // "trivy 0.77.0"
	DBUpdated time.Time // the vulnerability database this was scanned with
	ScannedAt time.Time
	// Source is how the image was reached: "daemon" or "registry".
	Source   string
	Findings []Finding
}

// Counts is a report's findings by severity.
type Counts struct {
	Critical, High, Medium, Low, Unknown int
	Fixable                              int
}

// Total is every finding.
func (c Counts) Total() int { return c.Critical + c.High + c.Medium + c.Low + c.Unknown }

// Worst is the highest severity present, and false when there are none.
func (c Counts) Worst() (Severity, bool) {
	switch {
	case c.Critical > 0:
		return SeverityCritical, true
	case c.High > 0:
		return SeverityHigh, true
	case c.Medium > 0:
		return SeverityMedium, true
	case c.Low > 0:
		return SeverityLow, true
	case c.Unknown > 0:
		return SeverityUnknown, true
	}
	return SeverityUnknown, false
}

// CountFindings tallies findings, leaving out any whose key is ignored.
func CountFindings(findings []Finding, ignored map[string]bool) Counts {
	var c Counts
	for _, f := range findings {
		if ignored[f.Key()] || ignored[f.ID] {
			continue
		}
		switch f.Severity {
		case SeverityCritical:
			c.Critical++
		case SeverityHigh:
			c.High++
		case SeverityMedium:
			c.Medium++
		case SeverityLow:
			c.Low++
		default:
			c.Unknown++
		}
		if f.Fixable() {
			c.Fixable++
		}
	}
	return c
}

// Counts is CountFindings with nothing ignored.
func (r Report) Counts() Counts { return CountFindings(r.Findings, nil) }

// Summary is "2 critical · 9 high · 31 medium", leaving out zeroes, or
// "no known vulnerabilities".
func (c Counts) Summary() string {
	var parts []string
	add := func(n int, word string) {
		if n > 0 {
			parts = append(parts, itoa(n)+" "+word)
		}
	}
	add(c.Critical, "critical")
	add(c.High, "high")
	add(c.Medium, "medium")
	add(c.Low, "low")
	add(c.Unknown, "unknown")
	if len(parts) == 0 {
		return "no known vulnerabilities"
	}
	return strings.Join(parts, " · ")
}

// SortFindings orders findings most severe first, then fixable before not,
// then by ID and package, so the list reads top-down by urgency.
func SortFindings(findings []Finding) {
	sort.SliceStable(findings, func(i, j int) bool {
		a, b := findings[i], findings[j]
		if a.Severity != b.Severity {
			return a.Severity > b.Severity
		}
		if a.Fixable() != b.Fixable() {
			return a.Fixable()
		}
		if a.ID != b.ID {
			return idNewer(a.ID, b.ID)
		}
		return a.Package < b.Package
	})
}

// idNewer orders vulnerability IDs newest first: CVE-2026-58016 before
// CVE-2026-8376, by year and then number, not as text.
func idNewer(a, b string) bool {
	ay, an, aok := idNumbers(a)
	by, bn, bok := idNumbers(b)
	if aok && bok {
		if ay != by {
			return ay > by
		}
		if an != bn {
			return an > bn
		}
	}
	if aok != bok {
		return aok // dated IDs first, then GHSA-… and the like
	}
	return a > b
}

// idNumbers reads the year and sequence of a "PREFIX-YYYY-NNNN" ID.
func idNumbers(id string) (year, seq int, ok bool) {
	parts := strings.Split(id, "-")
	if len(parts) != 3 {
		return 0, 0, false
	}
	y, okY := atoi(parts[1])
	n, okN := atoi(parts[2])
	return y, n, okY && okN
}

func atoi(s string) (int, bool) {
	if s == "" || len(s) > 9 {
		return 0, false
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	return n, true
}

// FixedFor is the fixed version that applies to the installed one. Language
// advisories often list a fix per release line ("2.0.0, 3.0.0, 3.26.0");
// the one on the installed major version is what matters. The full list is
// returned when none matches.
func (f Finding) FixedFor() string {
	if !strings.Contains(f.Fixed, ",") {
		return f.Fixed
	}
	major := func(v string) string {
		v = strings.TrimPrefix(strings.TrimSpace(v), "v")
		if i := strings.IndexAny(v, ".-+~:"); i >= 0 {
			v = v[:i]
		}
		return v
	}
	want := major(f.Installed)
	var best string
	for _, candidate := range strings.Split(f.Fixed, ",") {
		candidate = strings.TrimSpace(candidate)
		if want != "" && major(candidate) == want {
			best = candidate // later entries are later fixes on that line
		}
	}
	if best == "" {
		return f.Fixed
	}
	return best
}

// Diff compares an image's report with a candidate's (an available update):
// what the update fixes and what it introduces, by finding key.
type Diff struct {
	Fixed, Added Counts
}

// Compare returns what changes going from current to next.
func Compare(current, next []Finding, ignored map[string]bool) Diff {
	in := func(list []Finding) map[string]Finding {
		out := map[string]Finding{}
		for _, f := range list {
			out[f.Key()] = f
		}
		return out
	}
	now, then := in(current), in(next)
	var fixed, added []Finding
	for key, f := range now {
		if _, still := then[key]; !still {
			fixed = append(fixed, f)
		}
	}
	for key, f := range then {
		if _, before := now[key]; !before {
			added = append(added, f)
		}
	}
	return Diff{Fixed: CountFindings(fixed, ignored), Added: CountFindings(added, ignored)}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
