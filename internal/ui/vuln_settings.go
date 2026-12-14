package ui

import "github.com/allisonhere/whatthedock/internal/config"

const holdCriticalLabel = "Hold auto-updates that introduce critical vulnerabilities"

func securitySettingsRows(s config.SecuritySettings) []settingsRow {
	scanner := "trivy"
	if s.ScannerOff() {
		scanner = "off"
	}
	auto := "off"
	if s.AutoScanNew() {
		auto = "new images"
	}
	unfixed := "show"
	if s.HideUnfixed {
		unfixed = "hide"
	}
	return []settingsRow{
		{label: "Security", kind: settingsRowSection},
		{label: "Vulnerability scanner", value: scanner},
		{label: "Scan automatically", value: auto},
		{label: "Unfixed findings", value: unfixed},
		{label: "Security alerts", value: emptyAs(s.Alert, "off")},
		{label: holdCriticalLabel, value: onOff(s.HoldCriticalUpdates)},
		{label: "Ignored vulnerabilities", value: emptyAs(short(s.Ignored, 30), "(none)"), kind: settingsRowText},
	}
}

func cycleSecuritySetting(s *config.SecuritySettings, label string, direction int) {
	switch label {
	case "Vulnerability scanner":
		if s.ScannerOff() {
			s.Scanner = ""
		} else {
			s.Scanner = "off"
		}
	case "Scan automatically":
		if s.AutoScanNew() {
			s.AutoScan = ""
		} else {
			s.AutoScan = "new images"
		}
	case "Unfixed findings":
		s.HideUnfixed = !s.HideUnfixed
	case holdCriticalLabel:
		s.HoldCriticalUpdates = !s.HoldCriticalUpdates
	case "Security alerts":
		levels := []string{"", "critical", "high"}
		current := 0
		for i, l := range levels {
			if l == s.Alert {
				current = i
			}
		}
		s.Alert = levels[modIndex(current+direction, len(levels))]
	}
}

func securitySettingHint(label string) (string, bool) {
	switch label {
	case "Vulnerability scanner":
		return "scan images for known vulnerabilities with Trivy, if installed (V on a container)", true
	case "Scan automatically":
		return "scan each image on the connected system that has no report yet, one at a time in the background", true
	case "Unfixed findings":
		return "hide findings that have no fixed version yet, from counts and lists", true
	case "Security alerts":
		return "`whatthedock watch` rescans running images daily and notifies about new findings at this severity or above", true
	case holdCriticalLabel:
		return holdCriticalLabel + ": `whatthedock watch` scans each automatic update's exact digest first and doesn't deploy one that adds a critical finding or can't be scanned", true
	case "Ignored vulnerabilities":
		return "space-separated IDs such as CVE-2026-1234; press i on a finding in the Vulnerabilities panel to add or remove one", true
	}
	return "", false
}
