package vulnscan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ErrNoScanner means Trivy isn't installed (or isn't on PATH).
var ErrNoScanner = errors.New("trivy is not installed")

// Trivy runs the trivy binary.
type Trivy struct {
	Path string
	// Env is added to the scanner's environment (tests use it to point at a
	// cache directory).
	Env []string
}

// FindTrivy looks for trivy on PATH and in the usual per-user install
// directories, which a desktop launcher's PATH often leaves out.
func FindTrivy() (Trivy, error) {
	if path, err := exec.LookPath("trivy"); err == nil {
		return Trivy{Path: path}, nil
	}
	var dirs []string
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"), filepath.Join(home, "bin"), filepath.Join(home, "go", "bin"))
	}
	dirs = append(dirs, "/usr/local/bin", "/opt/homebrew/bin", "/home/linuxbrew/.linuxbrew/bin")
	name := "trivy"
	if runtime.GOOS == "windows" {
		name = "trivy.exe"
	}
	for _, dir := range dirs {
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err == nil && !info.IsDir() && (runtime.GOOS == "windows" || info.Mode()&0o111 != 0) {
			return Trivy{Path: path}, nil
		}
	}
	return Trivy{}, ErrNoScanner
}

// InstallHint is how to install Trivy on this OS, for the "not installed"
// screen. WhatTheDock never installs it itself.
func InstallHint() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"brew install trivy"}
	case "windows":
		return []string{"winget install AquaSecurity.Trivy", "scoop install trivy"}
	}
	hints := []string{}
	for _, pm := range []struct{ bin, cmd string }{
		{"pacman", "sudo pacman -S trivy"},
		{"brew", "brew install trivy"},
		{"apt-get", "see https://trivy.dev (apt repository)"},
		{"dnf", "see https://trivy.dev (rpm repository)"},
	} {
		if _, err := exec.LookPath(pm.bin); err == nil {
			hints = append(hints, pm.cmd)
		}
	}
	return append(hints, "curl -sfL https://raw.githubusercontent.com/aquasecurity/trivy/main/contrib/install.sh | sh -s -- -b ~/.local/bin")
}

// Info is the scanner's version and the state of its database.
type Info struct {
	Version string
	// DBUpdated is when the vulnerability database was built; zero when it
	// hasn't been downloaded yet (the first scan downloads it).
	DBUpdated  time.Time
	DBNextDue  time.Time
	Downloaded time.Time
}

// HasDB reports whether a database is already on disk.
func (i Info) HasDB() bool { return !i.DBUpdated.IsZero() }

// Name is "trivy 0.77.0".
func (i Info) Name() string { return strings.TrimSpace("trivy " + i.Version) }

// Info runs `trivy version`.
func (t Trivy) Info(ctx context.Context) (Info, error) {
	out, _, err := t.run(ctx, nil, "version", "--format", "json")
	if err != nil {
		return Info{}, err
	}
	return parseVersion(out)
}

func parseVersion(data []byte) (Info, error) {
	var v struct {
		Version         string
		VulnerabilityDB *struct {
			UpdatedAt, NextUpdate, DownloadedAt time.Time
		}
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return Info{}, fmt.Errorf("reading trivy version: %w", err)
	}
	info := Info{Version: v.Version}
	if db := v.VulnerabilityDB; db != nil {
		info.DBUpdated, info.DBNextDue, info.Downloaded = db.UpdatedAt, db.NextUpdate, db.DownloadedAt
	}
	return info, nil
}

// Source says how the scanner reaches the image.
type Source string

const (
	// SourceDaemon reads the image from a Docker-API socket (Docker, Podman,
	// or an SSH tunnel to a remote daemon, which streams the image).
	SourceDaemon Source = "daemon"
	// SourceRegistry pulls layers straight from the registry by digest.
	SourceRegistry Source = "registry"
)

// Target is one image to scan.
type Target struct {
	// Ref is what the scanner is given: an image ID or name for the daemon,
	// repo@sha256:… for a registry.
	Ref    string
	Source Source
	// DockerHost is the daemon socket (unix:///…, tcp://…) for SourceDaemon.
	DockerHost string
	// Username and Password are registry credentials for SourceRegistry.
	Username, Password string
	// Image and ImageID label the report.
	Image, ImageID string
	// Platform picks the image out of a multi-platform registry reference;
	// the scanner assumes linux/amd64 without it.
	Platform string
	// ConfigID is the configuration digest a registry copy must have, when
	// known. ImageID can't serve: some daemons use a manifest digest there.
	ConfigID string
}

// ScanError is a failed scan with the scanner's own explanation.
type ScanError struct {
	Message string
	// Auth is set when the registry refused the credentials (or needs some).
	Auth bool
	// NotFound is set when the daemon or registry has no such image.
	NotFound bool
}

func (e *ScanError) Error() string { return e.Message }

// Scan runs one scan. progress, when not nil, receives its stage as it
// changes, including database download progress.
func (t Trivy) Scan(ctx context.Context, target Target, progress func(Progress)) (Report, error) {
	if t.Path == "" {
		return Report{}, ErrNoScanner
	}
	if strings.HasPrefix(target.Ref, "-") || target.Ref == "" {
		return Report{}, fmt.Errorf("invalid image reference %q", target.Ref)
	}
	env := []string{}
	// Progress output stays on: trivy's download bar is how the database
	// download can be shown (see trivyProgress).
	args := []string{"image", "--format", "json", "--scanners", "vuln"}
	switch target.Source {
	case SourceRegistry:
		args = append(args, "--image-src", "remote")
		if target.Platform != "" {
			args = append(args, "--platform", target.Platform)
		}
		if target.Username != "" {
			env = append(env, "TRIVY_USERNAME="+target.Username, "TRIVY_PASSWORD="+target.Password)
		}
	default:
		args = append(args, "--image-src", "docker")
		if target.DockerHost != "" {
			env = append(env, "DOCKER_HOST="+target.DockerHost)
		}
	}
	args = append(args, "--", target.Ref)
	var watcher io.Writer
	if progress != nil {
		watcher = newTrivyProgress(target, progress)
	}
	out, stderr, err := t.run(ctx, &scanEnv{env: env, progress: watcher}, args...)
	if err != nil {
		if ctx.Err() != nil {
			return Report{}, ctx.Err()
		}
		return Report{}, scanFailure(stderr, err)
	}
	report, err := ParseTrivy(out)
	if err != nil {
		return Report{}, err
	}
	if target.Source == SourceRegistry && target.ConfigID != "" && report.ImageID != "" && report.ImageID != target.ConfigID {
		return Report{}, &ScanError{Message: "the registry copy is a different image or platform"}
	}
	if target.ImageID != "" {
		report.ImageID = target.ImageID
	}
	if target.Image != "" {
		report.Image = target.Image
	}
	report.Source = string(target.Source)
	if report.Source == "" {
		report.Source = string(SourceDaemon)
	}
	if info, err := t.Info(ctx); err == nil {
		report.Scanner, report.DBUpdated = info.Name(), info.DBUpdated
	}
	return report, nil
}

type scanEnv struct {
	env      []string
	progress io.Writer
}

func (t Trivy) run(ctx context.Context, opts *scanEnv, args ...string) ([]byte, string, error) {
	cmd := exec.CommandContext(ctx, t.Path, args...)
	cmd.Env = append(os.Environ(), "TRIVY_SKIP_VERSION_CHECK=true", "TRIVY_DISABLE_VEX_NOTICE=true")
	cmd.Env = append(cmd.Env, t.Env...)
	var stdout bytes.Buffer
	var stderr tailBuffer
	cmd.Stdout = &stdout
	var errOut io.Writer = &stderr
	if opts != nil {
		cmd.Env = append(cmd.Env, opts.env...)
		if opts.progress != nil {
			errOut = io.MultiWriter(&stderr, opts.progress)
		}
	}
	cmd.Stderr = errOut
	err := cmd.Run()
	return stdout.Bytes(), stderr.String(), err
}

// scanFailure turns trivy's log output into one readable reason.
func scanFailure(stderr string, err error) error {
	lower := strings.ToLower(stderr)
	e := &ScanError{}
	switch {
	case strings.Contains(lower, "unauthorized") || strings.Contains(lower, "authentication required") || strings.Contains(lower, "denied: requested access"):
		e.Auth = true
		e.Message = "the registry needs a login for this image"
	case strings.Contains(lower, "no such image") || strings.Contains(lower, "manifest unknown") || strings.Contains(lower, "not found"):
		e.NotFound = true
		e.Message = "image not found"
	case strings.Contains(lower, "failed to download vulnerability db") || strings.Contains(lower, "db error"):
		e.Message = "couldn't download the vulnerability database (offline?)"
	}
	detail := lastErrorLine(stderr)
	switch {
	case e.Message == "" && detail != "":
		e.Message = detail
	case e.Message == "":
		e.Message = err.Error()
	case detail != "":
		e.Message += ": " + detail
	}
	return e
}

func lastErrorLine(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimLeft(strings.TrimSpace(lines[i]), "*\t ")
		if line == "" {
			continue
		}
		// Trivy's FATAL line is a long chain of "unable to …:" wrappers;
		// the innermost cause is what's useful.
		for _, marker := range []string{"Error response from daemon: ", "\tFatal error\t"} {
			if j := strings.LastIndex(line, marker); j >= 0 {
				line = line[j+len(marker):]
			}
		}
		if parts := strings.Split(line, ": "); len(parts) > 2 {
			line = strings.Join(parts[len(parts)-2:], ": ")
		}
		line = strings.TrimSuffix(strings.TrimSpace(line), ":")
		if len(line) > 200 {
			line = line[:200] + "…"
		}
		return line
	}
	return ""
}

// tailBuffer keeps the last 16 KB written to it.
type tailBuffer struct{ b []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if over := len(t.b) - 16<<10; over > 0 {
		t.b = t.b[over:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.b) }

// trivyReport is the part of trivy's JSON this package reads.
type trivyReport struct {
	ArtifactName string
	Metadata     struct {
		OS *struct {
			Family, Name string
		}
		ImageID     string
		RepoDigests []string
	}
	Results []struct {
		Target          string
		Class           string
		Type            string
		Vulnerabilities []struct {
			VulnerabilityID  string
			PkgName          string
			PkgPath          string
			InstalledVersion string
			FixedVersion     string
			Status           string
			Severity         string
			Title            string
			Description      string
			PrimaryURL       string
		}
	}
}

// ParseTrivy reads `trivy image --format json` output.
func ParseTrivy(data []byte) (Report, error) {
	var raw trivyReport
	if err := json.Unmarshal(data, &raw); err != nil {
		return Report{}, fmt.Errorf("reading trivy output: %w", err)
	}
	report := Report{Image: raw.ArtifactName, ImageID: raw.Metadata.ImageID, ScannedAt: time.Now().UTC()}
	if osInfo := raw.Metadata.OS; osInfo != nil {
		report.OS = strings.TrimSpace(osInfo.Family + " " + osInfo.Name)
	}
	seen := map[string]bool{}
	for _, result := range raw.Results {
		target := result.Target
		if result.Class == "os-pkgs" {
			target = "os"
		}
		for _, v := range result.Vulnerabilities {
			f := Finding{
				ID:          v.VulnerabilityID,
				Severity:    ParseSeverity(v.Severity),
				Package:     v.PkgName,
				Installed:   v.InstalledVersion,
				Fixed:       v.FixedVersion,
				Status:      v.Status,
				Title:       oneLine(v.Title),
				Description: strings.TrimSpace(v.Description),
				URL:         v.PrimaryURL,
				Target:      target,
				Kind:        result.Type,
			}
			if v.PkgPath != "" {
				f.Target = v.PkgPath
			}
			// The same CVE can be listed once per binary that vendors a
			// package; one row per CVE+package+version is enough.
			key := f.Key() + "|" + f.Installed + "|" + f.Target
			if f.ID == "" || seen[key] {
				continue
			}
			seen[key] = true
			report.Findings = append(report.Findings, f)
		}
	}
	SortFindings(report.Findings)
	return report, nil
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
