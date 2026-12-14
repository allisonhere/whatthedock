package demo

import (
	"context"
	"hash/fnv"
	"strings"
	"time"

	"github.com/allisonhere/whatthedock/internal/vulnscan"
)

// VulnScanner returns a scanner with made-up reports, so demo mode shows the
// Vulnerabilities panel without Trivy. IDs are DEMO-…, never real CVEs.
func (p *Provider) VulnScanner() vulnscan.Scanner { return demoScanner{} }

type demoScanner struct{}

var demoDB = time.Date(2026, 12, 14, 7, 10, 0, 0, time.UTC)

func (demoScanner) Info(context.Context) (vulnscan.Info, error) {
	return vulnscan.Info{Version: "demo", DBUpdated: demoDB}, nil
}

type demoPackage struct {
	name, installed, fixed, title string
	severity                      vulnscan.Severity
}

var demoPackages = []demoPackage{
	{"openssl", "3.3.1-r0", "3.3.2-r1", "Out-of-bounds read in certificate parsing", vulnscan.SeverityCritical},
	{"libexpat", "2.6.2-r0", "2.6.4-r0", "Integer overflow in XML parser", vulnscan.SeverityHigh},
	{"curl", "8.9.0-r0", "8.11.1-r0", "Credential leak on cross-origin redirect", vulnscan.SeverityHigh},
	{"zlib", "1.3.1-r0", "", "Heap overflow in inflate with crafted input", vulnscan.SeverityHigh},
	{"busybox", "1.36.1-r29", "1.36.1-r31", "Command injection in netstat output", vulnscan.SeverityMedium},
	{"libxml2", "2.12.6-r0", "2.12.9-r0", "Use after free in XPath evaluation", vulnscan.SeverityMedium},
	{"musl", "1.2.5-r0", "", "Buffer overread in iconv", vulnscan.SeverityMedium},
	{"ncurses", "6.4_p20240420-r0", "6.5_p20241006-r0", "Stack overflow in terminfo parsing", vulnscan.SeverityLow},
	{"sqlite", "3.45.3-r1", "", "Denial of service via deep recursion", vulnscan.SeverityLow},
	{"golang.org/x/net", "v0.23.0", "v0.33.0", "HTTP/2 header flood exhausts memory", vulnscan.SeverityHigh},
	{"github.com/golang-jwt/jwt/v4", "v4.5.0", "v4.5.2", "Excessive memory use parsing headers", vulnscan.SeverityMedium},
}

func (demoScanner) Scan(ctx context.Context, t vulnscan.Target, progress func(string)) (vulnscan.Report, error) {
	if progress != nil {
		progress("analyzing layers…")
	}
	select {
	case <-ctx.Done():
		return vulnscan.Report{}, ctx.Err()
	case <-time.After(700 * time.Millisecond):
	}
	h := fnv.New32a()
	h.Write([]byte(t.Image))
	seed := h.Sum32()
	os := "alpine 3.20.3"
	if strings.Contains(t.Image, "jellyfin") || strings.Contains(t.Image, "homeassistant") {
		os = "debian 12.8"
	}
	report := vulnscan.Report{ImageID: t.ImageID, Image: t.Image, OS: os, Scanner: "demo scanner", DBUpdated: demoDB, ScannedAt: time.Now().UTC(), Source: string(vulnscan.SourceDaemon)}
	// nginx:alpine is the clean one, to show the empty state.
	if strings.HasPrefix(t.Image, "nginx:") {
		return report, nil
	}
	for i, pkg := range demoPackages {
		if (seed>>uint(i%31))&1 == 0 && pkg.severity != vulnscan.SeverityCritical || pkg.severity == vulnscan.SeverityCritical && seed%3 != 0 {
			continue
		}
		kind, target := "alpine", "os"
		if strings.Contains(pkg.name, "/") {
			kind, target = "gobinary", "usr/local/bin/app"
		}
		status := "fixed"
		if pkg.fixed == "" {
			status = "affected"
		}
		report.Findings = append(report.Findings, vulnscan.Finding{
			ID: "DEMO-2026-" + string(rune('A'+i)) + "0" + string(rune('0'+i%10)), Severity: pkg.severity, Package: pkg.name,
			Installed: pkg.installed, Fixed: pkg.fixed, Status: status, Title: pkg.name + ": " + pkg.title,
			Description: "Demo data. A real scan with Trivy shows the advisory text here.",
			Target:      target, Kind: kind,
		})
	}
	vulnscan.SortFindings(report.Findings)
	return report, nil
}
