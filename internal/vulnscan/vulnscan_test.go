package vulnscan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	oci "github.com/opencontainers/image-spec/specs-go/v1"
)

func load(t *testing.T, name string) Report {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	r, err := ParseTrivy(data)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestParseAlpine(t *testing.T) {
	r := load(t, "trivy-alpine.json")
	if r.OS != "alpine 3.24.4" || !strings.HasPrefix(r.ImageID, "sha256:") {
		t.Fatalf("OS %q ImageID %q", r.OS, r.ImageID)
	}
	c := r.Counts()
	if c.High != 3 || c.Medium != 1 || c.Total() != 4 || c.Fixable != 4 {
		t.Fatalf("counts %+v", c)
	}
	f := r.Findings[0]
	if f.Severity != SeverityHigh || f.Package == "" || f.Installed == "" || f.Fixed == "" || f.URL == "" || f.Target != "os" || f.Kind != "alpine" {
		t.Fatalf("first finding %+v", f)
	}
	if got := c.Summary(); got != "3 high · 1 medium" {
		t.Fatalf("summary %q", got)
	}
}

func TestParseDebianWithComposerAndSorting(t *testing.T) {
	r := load(t, "trivy-debian-composer.json")
	c := r.Counts()
	if c.Critical != 3 || c.Unknown == 0 || c.Fixable == c.Total() {
		t.Fatalf("counts %+v", c)
	}
	var composer, unfixed bool
	for i, f := range r.Findings {
		if i > 0 {
			prev := r.Findings[i-1]
			if prev.Severity < f.Severity || prev.Severity == f.Severity && !prev.Fixable() && f.Fixable() {
				t.Fatalf("not sorted at %d: %v/%v then %v/%v", i, prev.Severity, prev.Fixable(), f.Severity, f.Fixable())
			}
		}
		if f.Kind == "composer-vendor" {
			composer = true
			if f.Target == "os" || f.Target == "" {
				t.Fatalf("composer finding target %q", f.Target)
			}
		}
		if f.Status == "will_not_fix" && !f.Fixable() {
			unfixed = true
		}
	}
	if !composer || !unfixed {
		t.Fatalf("composer %v unfixed %v", composer, unfixed)
	}
	if w, ok := c.Worst(); !ok || w != SeverityCritical {
		t.Fatalf("worst %v %v", w, ok)
	}
}

func TestParseImageWithoutPackages(t *testing.T) {
	r := load(t, "trivy-no-os.json")
	if len(r.Findings) != 0 || r.Counts().Summary() != "no known vulnerabilities" {
		t.Fatalf("%+v", r)
	}
	if _, ok := r.Counts().Worst(); ok {
		t.Fatal("worst on empty report")
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	if _, err := ParseTrivy([]byte("Error: oops")); err == nil {
		t.Fatal("expected error")
	}
}

func TestIgnoreAndCompare(t *testing.T) {
	a := []Finding{
		{ID: "CVE-1", Package: "openssl", Severity: SeverityCritical, Fixed: "2"},
		{ID: "CVE-2", Package: "zlib", Severity: SeverityHigh},
		{ID: "CVE-3", Package: "curl", Severity: SeverityLow},
	}
	b := []Finding{
		{ID: "CVE-3", Package: "curl", Severity: SeverityLow},
		{ID: "CVE-9", Package: "glibc", Severity: SeverityHigh},
	}
	d := Compare(a, b, nil)
	if d.Fixed.Critical != 1 || d.Fixed.High != 1 || d.Fixed.Total() != 2 || d.Added.High != 1 || d.Added.Total() != 1 {
		t.Fatalf("diff %+v", d)
	}
	ignored := map[string]bool{"CVE-1": true, "CVE-9|glibc": true}
	if c := CountFindings(a, ignored); c.Critical != 0 || c.Total() != 2 {
		t.Fatalf("ignored counts %+v", c)
	}
	if d := Compare(a, b, ignored); d.Added.Total() != 0 || d.Fixed.Total() != 1 {
		t.Fatalf("ignored diff %+v", d)
	}
}

func TestCacheRoundTripAndStale(t *testing.T) {
	dir := t.TempDir()
	db := time.Date(2026, 12, 14, 7, 0, 0, 0, time.UTC)
	r := load(t, "trivy-alpine.json")
	r.DBUpdated = db
	c := NewCache(dir)
	if err := c.Put(r); err != nil {
		t.Fatal(err)
	}
	fresh := NewCache(dir)
	got, ok := fresh.Get(r.ImageID)
	if !ok || len(got.Findings) != len(r.Findings) || got.OS != r.OS {
		t.Fatalf("get %v %+v", ok, got)
	}
	if got.Stale(db) || !got.Stale(db.Add(24*time.Hour)) || got.Stale(time.Time{}) {
		t.Fatal("stale logic")
	}
	if _, ok := fresh.Get("sha256:" + strings.Repeat("0", 64)); ok {
		t.Fatal("unexpected hit")
	}
	if err := c.Put(Report{}); err == nil {
		t.Fatal("put without ID should fail")
	}
	// Not a digest: still a safe filename.
	if err := c.Put(Report{ImageID: "../../etc/passwd"}); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), "..") || strings.Contains(e.Name(), "passwd") {
			t.Fatalf("unsafe cache file %q", e.Name())
		}
	}
	mem := NewCache("")
	mem.Put(r)
	if _, ok := mem.Get(r.ImageID); !ok {
		t.Fatal("memory cache miss")
	}
}

func TestTargets(t *testing.T) {
	img := Image{
		ID:          "sha256:aaa",
		Name:        "ghcr.io/acme/web:1.2",
		RepoDigests: []string{"mirror.example/acme/web@sha256:111", "ghcr.io/acme/web@sha256:222", "bogus"},
		Platform:    "linux/arm64",
	}
	local := Targets(img, Where{DockerHost: "unix:///run/docker.sock"})
	if len(local) != 1 || local[0].Source != SourceDaemon || local[0].Ref != "sha256:aaa" || local[0].DockerHost != "unix:///run/docker.sock" {
		t.Fatalf("local %+v", local)
	}
	login := func(host string) (string, string, bool) {
		if host == "ghcr.io" {
			return "me", "tok", true
		}
		return "", "", false
	}
	remote := Targets(img, Where{DockerHost: "unix:///tmp/tunnel.sock", Remote: true, Login: login})
	if len(remote) != 3 {
		t.Fatalf("remote %+v", remote)
	}
	if remote[0].Ref != "ghcr.io/acme/web@sha256:222" || remote[0].Username != "me" || remote[0].Source != SourceRegistry {
		t.Fatalf("first %+v", remote[0])
	}
	if remote[0].Platform != "linux/arm64" || remote[0].ConfigID != img.ID {
		t.Fatalf("first platform or configuration %+v", remote[0])
	}
	if remote[1].Ref != "mirror.example/acme/web@sha256:111" || remote[1].Username != "" {
		t.Fatalf("second %+v", remote[1])
	}
	if remote[2].Source != SourceDaemon || remote[2].DockerHost != "unix:///tmp/tunnel.sock" {
		t.Fatalf("fallback %+v", remote[2])
	}
	built := Targets(Image{ID: "sha256:bbb", Name: "myapp:dev"}, Where{Remote: true})
	if len(built) != 1 || built[0].Source != SourceDaemon {
		t.Fatalf("locally built %+v", built)
	}
}

type fakeScanner struct {
	fail  map[string]error
	tried []string
}

func (f *fakeScanner) Info(context.Context) (Info, error) { return Info{Version: "0.0"}, nil }
func (f *fakeScanner) Scan(_ context.Context, t Target, _ func(Progress)) (Report, error) {
	f.tried = append(f.tried, t.Ref)
	if err := f.fail[t.Ref]; err != nil {
		return Report{}, err
	}
	return Report{ImageID: t.ImageID, Source: string(t.Source)}, nil
}

func TestScanImageFallsBack(t *testing.T) {
	f := &fakeScanner{fail: map[string]error{"r@sha256:1": &ScanError{Auth: true, Message: "login"}}}
	targets := []Target{{Ref: "r@sha256:1", Source: SourceRegistry}, {Ref: "sha256:x", Source: SourceDaemon}}
	r, err := ScanImage(context.Background(), f, targets, nil)
	if err != nil || r.Source != "daemon" || len(f.tried) != 2 {
		t.Fatalf("%+v %v %v", r, err, f.tried)
	}
	f = &fakeScanner{fail: map[string]error{"a": ErrNoScanner}}
	if _, err := ScanImage(context.Background(), f, []Target{{Ref: "a"}, {Ref: "b"}}, nil); !errors.Is(err, ErrNoScanner) || len(f.tried) != 1 {
		t.Fatalf("no scanner should stop: %v %v", err, f.tried)
	}
}

func TestScanFailureMessages(t *testing.T) {
	missing := "2026-12-14T07:46:44-06:00\tFATAL\tFatal error\trun error: image scan error: scan error: unable to initialize a scan service: unable to find the specified image \"x\" in [\"docker\"]: 1 error occurred:\n\t* docker error: unable to inspect the image (x): Error response from daemon: No such image: does-not-exist:nope\n"
	var se *ScanError
	if err := scanFailure(missing, errors.New("exit status 1")); !errors.As(err, &se) || !se.NotFound || !strings.Contains(se.Message, "No such image: does-not-exist:nope") {
		t.Fatalf("%#v", err)
	}
	if err := scanFailure("FATAL ... UNAUTHORIZED: authentication required", errors.New("exit 1")); !errors.As(err, &se) || !se.Auth {
		t.Fatalf("%#v", err)
	}
	if err := scanFailure("", errors.New("exit status 2")); err.Error() != "exit status 2" {
		t.Fatalf("%v", err)
	}
}

func TestParseVersion(t *testing.T) {
	info, err := parseVersion([]byte(`{"Version":"0.77.0","VulnerabilityDB":{"Version":2,"NextUpdate":"2026-12-15T07:10:27Z","UpdatedAt":"2026-12-14T07:10:27Z","DownloadedAt":"2026-12-14T13:44:52Z"}}`))
	if err != nil || info.Version != "0.77.0" || !info.HasDB() || info.Name() != "trivy 0.77.0" {
		t.Fatalf("%+v %v", info, err)
	}
	info, _ = parseVersion([]byte(`{"Version":"0.77.0"}`))
	if info.HasDB() {
		t.Fatal("no DB yet")
	}
}

// fakeTrivy writes a shell script standing in for trivy that records its
// arguments and environment and prints a canned report.
func fakeTrivy(t *testing.T, report string) (Trivy, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script")
	}
	stderrFixture, _ := filepath.Abs(filepath.Join("testdata", "trivy-stderr-db-download.txt"))
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	script := "#!/bin/sh\nif [ \"$1\" = version ]; then echo '{\"Version\":\"9.9\",\"VulnerabilityDB\":{\"UpdatedAt\":\"2026-12-14T07:10:27Z\"}}'; exit 0; fi\n" +
		"printf '%s\\n' \"$@\" > " + log + "\necho \"DOCKER_HOST=$DOCKER_HOST USER=$TRIVY_USERNAME SKIP=$TRIVY_SKIP_VERSION_CHECK\" >> " + log + "\n" +
		"cat " + stderrFixture + " >&2\ncat " + report + "\n"
	path := filepath.Join(dir, "trivy")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return Trivy{Path: path}, log
}

func TestTrivyCommandLine(t *testing.T) {
	report, _ := filepath.Abs(filepath.Join("testdata", "trivy-alpine.json"))
	tr, log := fakeTrivy(t, report)
	var updates []Progress
	r, err := tr.Scan(context.Background(), Target{Ref: "sha256:abc", Source: SourceDaemon, DockerHost: "unix:///x.sock", Image: "nginx:alpine", ImageID: "sha256:abc"}, func(p Progress) { updates = append(updates, p) })
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(log)
	want := "image\n--format\njson\n--scanners\nvuln\n--image-src\ndocker\n--\nsha256:abc\nDOCKER_HOST=unix:///x.sock USER= SKIP=true\n"
	if string(got) != want {
		t.Fatalf("args:\n%s\nwant:\n%s", got, want)
	}
	if r.ImageID != "sha256:abc" || r.Image != "nginx:alpine" || r.Scanner != "trivy 9.9" || r.DBUpdated.IsZero() || r.Source != "daemon" {
		t.Fatalf("report %+v", r)
	}
	if len(updates) < 2 || updates[0].Stage != StagePreparing || updates[0].Ref != "sha256:abc" || updates[len(updates)-1].Stage != StageDetecting {
		t.Fatalf("progress %+v", updates)
	}
	if _, err := tr.Scan(context.Background(), Target{Ref: "nginx@sha256:1", Source: SourceRegistry, Username: "me", Password: "pw"}, nil); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(log)
	if !strings.Contains(string(got), "--image-src\nremote\n--\nnginx@sha256:1\n") || !strings.Contains(string(got), "USER=me") {
		t.Fatalf("registry args:\n%s", got)
	}
	if _, err := tr.Scan(context.Background(), Target{Ref: "--help"}, nil); err == nil {
		t.Fatal("flag-like ref accepted")
	}
}

func TestSortByIDNumberAndFixedFor(t *testing.T) {
	f := []Finding{
		{ID: "CVE-2026-8376", Severity: SeverityHigh, Fixed: "1"},
		{ID: "CVE-2025-99999", Severity: SeverityHigh, Fixed: "1"},
		{ID: "CVE-2026-58016", Severity: SeverityHigh, Fixed: "1"},
		{ID: "GHSA-abcd-efgh-ijkl", Severity: SeverityHigh, Fixed: "1"},
	}
	SortFindings(f)
	got := []string{f[0].ID, f[1].ID, f[2].ID}
	if got[0] != "CVE-2026-58016" || got[1] != "CVE-2026-8376" || got[2] != "CVE-2025-99999" {
		t.Fatalf("order %v (%s)", got, f[3].ID)
	}
	for _, c := range []struct{ installed, fixed, want string }{
		{"v3.14.2", "2.0.0, 3.0.0, 3.26.0", "3.26.0"},
		{"1.2.3", "2.0.0, 3.0.0", "2.0.0, 3.0.0"},
		{"5.40.1-6", "5.40.1-6+deb13u1", "5.40.1-6+deb13u1"},
		{"", "", ""},
	} {
		if got := (Finding{Installed: c.installed, Fixed: c.fixed}).FixedFor(); got != c.want {
			t.Errorf("FixedFor(%q, %q) = %q, want %q", c.installed, c.fixed, got, c.want)
		}
	}
}

func TestCriticalIntroduced(t *testing.T) {
	crit := func(id, pkg string) Finding { return Finding{ID: id, Package: pkg, Severity: SeverityCritical} }
	low := func(id, pkg string) Finding { return Finding{ID: id, Package: pkg, Severity: SeverityLow} }
	var fiveLows []Finding
	for _, id := range []string{"CVE-1", "CVE-2", "CVE-3", "CVE-4", "CVE-5"} {
		fiveLows = append(fiveLows, low(id, "p"+id))
	}
	cases := []struct {
		name          string
		current, next []Finding
		ignored       map[string]bool
		want          []string // IDs, with "^" marking an escalation
	}{
		{"new critical", nil, []Finding{crit("CVE-9", "openssl")}, nil, []string{"CVE-9"}},
		{"fixing five lows doesn't offset a new critical", fiveLows, []Finding{crit("CVE-9", "openssl")}, nil, []string{"CVE-9"}},
		{"existing high becomes critical", []Finding{{ID: "CVE-7", Package: "libpq", Severity: SeverityHigh}}, []Finding{crit("CVE-7", "libpq")}, nil, []string{"CVE-7^"}},
		{"unknown becomes critical", []Finding{{ID: "CVE-7", Package: "libpq"}}, []Finding{crit("CVE-7", "libpq")}, nil, []string{"CVE-7^"}},
		{"unchanged critical", []Finding{crit("CVE-5", "glibc")}, []Finding{crit("CVE-5", "glibc")}, nil, nil},
		{"same CVE, other package is new", []Finding{crit("CVE-5", "glibc")}, []Finding{crit("CVE-5", "glibc"), crit("CVE-5", "musl")}, nil, []string{"CVE-5"}},
		{"critical lowered or fixed", []Finding{crit("CVE-5", "glibc")}, []Finding{low("CVE-5", "glibc")}, nil, nil},
		{"new high isn't critical", nil, []Finding{{ID: "CVE-8", Package: "zlib", Severity: SeverityHigh}}, nil, nil},
		{"ignored by ID", nil, []Finding{crit("CVE-9", "openssl")}, map[string]bool{"CVE-9": true}, nil},
		{"duplicate rows count at their worst", []Finding{{ID: "CVE-6", Package: "x", Severity: SeverityHigh}, crit("CVE-6", "x")}, []Finding{crit("CVE-6", "x")}, nil, nil},
	}
	for _, c := range cases {
		var got []string
		for _, ch := range CriticalIntroduced(c.current, c.next, c.ignored) {
			id := ch.ID
			if ch.Escalated {
				id += "^"
			}
			got = append(got, id)
		}
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	// Compare still counts the same way.
	d := Compare(fiveLows, []Finding{crit("CVE-9", "openssl")}, nil)
	if d.Fixed.Low != 5 || d.Added.Critical != 1 {
		t.Fatalf("compare %+v", d)
	}
}

func TestUpdateTarget(t *testing.T) {
	login := func(host string) (string, string, bool) { return "me", "pw", host == "ghcr.io" }
	tg, ok := UpdateTarget("ghcr.io/acme/web", "sha256:"+strings.Repeat("a", 64), "sha256:bbb", "web (update)", login)
	if !ok || tg.Source != SourceRegistry || tg.Ref != "ghcr.io/acme/web@sha256:"+strings.Repeat("a", 64) || tg.Username != "me" || tg.ImageID != "sha256:bbb" {
		t.Fatalf("%+v %v", tg, ok)
	}
	if _, ok := UpdateTarget("ghcr.io/acme/web", "", "sha256:bbb", "", nil); ok {
		t.Fatal("no digest should not be scannable")
	}
}

func TestTargetsNeedAPlatformAndAKnownConfiguration(t *testing.T) {
	index := "sha256:" + strings.Repeat("a", 64)
	where := Where{Remote: true}
	// A containerd store's image ID is the digest the registry knows it by.
	img := Image{ID: index, Name: "nginx", RepoDigests: []string{"nginx@" + index}, Platform: "linux/arm64"}
	if targets := Targets(img, where); len(targets) != 2 || targets[0].Source != SourceRegistry || targets[0].ConfigID != "" {
		t.Fatalf("containerd image: %+v", targets)
	}
	img.Platform = ""
	if targets := Targets(img, where); len(targets) != 1 || targets[0].Source != SourceDaemon {
		t.Fatalf("unknown platform: %+v", targets)
	}
}

func TestPlatformName(t *testing.T) {
	for want, p := range map[string]oci.Platform{
		"linux/amd64":  {OS: "linux", Architecture: "amd64"},
		"linux/arm64":  {OS: "linux", Architecture: "arm64", Variant: "v8"},
		"linux/arm/v7": {OS: "linux", Architecture: "arm", Variant: "v7"},
		"":             {OS: "linux"},
	} {
		if got := PlatformName(p); got != want {
			t.Errorf("PlatformName(%+v) = %q, want %q", p, got, want)
		}
	}
}

func TestRegistryScanAsksForPlatformAndRejectsAnotherImage(t *testing.T) {
	report, _ := filepath.Abs(filepath.Join("testdata", "trivy-alpine.json"))
	tr, log := fakeTrivy(t, report)
	const reported = "sha256:1ee6c31b82039c826580f846927c8a7150b5a7f828225f033abbef92b2e9c10a"
	target := Target{Ref: "nginx@sha256:1", Source: SourceRegistry, ImageID: "sha256:running", Platform: "linux/arm64", ConfigID: "sha256:running"}
	fallback := Target{Ref: "sha256:running", Source: SourceDaemon, ImageID: "sha256:running", ConfigID: "sha256:running"}
	if _, err := tr.Scan(t.Context(), target, nil); err == nil {
		t.Fatal("another platform's report was accepted for the running image")
	}
	if got, _ := os.ReadFile(log); !strings.Contains(string(got), "--platform\nlinux/arm64\n") {
		t.Fatalf("args:\n%s", got)
	}
	if r, err := ScanImage(t.Context(), tr, []Target{target, fallback}, nil); err != nil || r.Source != string(SourceDaemon) {
		t.Fatalf("no daemon fallback: %+v %v", r, err)
	}
	for _, config := range []string{reported, ""} {
		target.ConfigID = config
		if r, err := tr.Scan(t.Context(), target, nil); err != nil || r.ImageID != "sha256:running" {
			t.Fatalf("configuration %q: %+v %v", config, r, err)
		}
	}
}
