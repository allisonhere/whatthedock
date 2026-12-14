package config

import (
	"sort"
	"strings"
)

// SecuritySettings configure vulnerability scanning (Settings > Security).
type SecuritySettings struct {
	// Scanner is "trivy" (the default, used when installed) or "off".
	Scanner string `json:"scanner,omitempty"`
	// AutoScan is "off" (default) or "new images": scan every image on the
	// connected system that has no report yet, one at a time, in the
	// background.
	AutoScan string `json:"autoScan,omitempty"`
	// HideUnfixed leaves findings with no fixed version out of the counts
	// and the list.
	HideUnfixed bool `json:"hideUnfixed,omitempty"`
	// Ignored is a space-separated list of vulnerability IDs
	// (CVE-2026-1234, GHSA-…) left out of counts and alerts.
	Ignored string `json:"ignored,omitempty"`
	// Alert is the severity `whatthedock watch` notifies about when a
	// running image gains a finding: "off" (default), "critical" or "high".
	Alert string `json:"alert,omitempty"`
	// HoldCriticalUpdates makes `whatthedock watch` scan each automatic
	// update's exact candidate first and hold it, leaving the running
	// workload alone, when it introduces a critical finding or can't be
	// scanned. Off by default.
	HoldCriticalUpdates bool `json:"holdCriticalUpdates,omitempty"`
}

// ScannerOff reports whether scanning is switched off.
func (s SecuritySettings) ScannerOff() bool { return s.Scanner == "off" }

// AutoScanNew reports whether new images are scanned automatically.
func (s SecuritySettings) AutoScanNew() bool { return s.AutoScan == "new images" }

// IgnoredIDs is Ignored as a list.
func (s SecuritySettings) IgnoredIDs() []string { return strings.Fields(s.Ignored) }

// IgnoredSet is Ignored as a lookup.
func (s SecuritySettings) IgnoredSet() map[string]bool {
	ids := s.IgnoredIDs()
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out
}

// ToggleIgnored adds id to the ignore list, or removes it if present, and
// reports whether it's now ignored.
func (s *SecuritySettings) ToggleIgnored(id string) bool {
	id = strings.TrimSpace(id)
	ids := s.IgnoredIDs()
	for i, existing := range ids {
		if existing == id {
			s.Ignored = strings.Join(append(ids[:i:i], ids[i+1:]...), " ")
			return false
		}
	}
	if id == "" || strings.ContainsAny(id, " \t\n") {
		return false
	}
	ids = append(ids, id)
	sort.Strings(ids)
	s.Ignored = strings.Join(ids, " ")
	return true
}
