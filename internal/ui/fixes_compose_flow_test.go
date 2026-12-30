package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/catalog"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/domain"
)

func init() {
	// Real timing would add seconds to every test that replaces a container.
	replacementCheck.poll = time.Millisecond
	replacementCheck.settle = 5 * time.Millisecond
	replacementCheck.minHealth = 50 * time.Millisecond
	replacementCheck.maxHealth = 50 * time.Millisecond
}

func writeTestFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// pickComposeFile selects file in the create form's browser and returns the
// model before the load it started has landed.
func pickComposeFile(m Model, file string) (Model, tea.Cmd) {
	m.createBrowsing = true
	m.createFiles = []createFileEntry{{Name: filepath.Base(file), Path: file}}
	m.createFileCursor = 0
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return updated.(Model), cmd
}

func land(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	updated, _ := m.Update(runCmd(t, cmd))
	return updated.(Model)
}

func confirmCreate(m Model) (Model, tea.Cmd) {
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	return updated.(Model), cmd
}

const (
	stackA = "services:\n  web:\n    image: a-web\n  api:\n    image: a-api\n"
	stackB = "services:\n  db:\n    image: b-db\n  cache:\n    image: b-cache\n"
)

func TestPickingAnotherComposeFileReplacesTheLoadedOne(t *testing.T) {
	a := writeTestFile(t, filepath.Join(t.TempDir(), "compose.yml"), stackA)
	b := writeTestFile(t, filepath.Join(t.TempDir(), "compose.yml"), stackB)
	m := testModel()
	m.openCreateOverlay()
	m, cmd := pickComposeFile(m, a)
	m = land(t, m, cmd)
	if m.createDraft.OverrideRaw != stackA {
		t.Fatalf("setup: OverrideRaw = %q, want the first file", m.createDraft.OverrideRaw)
	}

	m, cmd = pickComposeFile(m, b)
	if m.createDraft.OverrideRawSet {
		t.Fatalf("the first file's YAML survived the path change:\n%s", m.createDraft.OverrideRaw)
	}
	if blocked, _ := confirmCreate(m); blocked.createDraft.Confirming || !strings.Contains(blocked.createNotice, "still loading") {
		t.Fatalf("confirming=%v notice=%q, want confirm blocked while the file loads", blocked.createDraft.Confirming, blocked.createNotice)
	}
	m = land(t, m, cmd)
	spec, err := m.createDraft.ComposeSpec(m.activeSystemConfig())
	if err != nil || spec.BaseFile != b || spec.Content != stackB {
		t.Fatalf("spec = %q %q (%v), want the second file's own content", spec.BaseFile, spec.Content, err)
	}
}

func TestPickingAnotherComposeFileDropsLoadedFields(t *testing.T) {
	a := writeTestFile(t, filepath.Join(t.TempDir(), "compose.yml"), "services:\n  web:\n    image: a-web\n    ports: [\"80:80\"]\n")
	b := writeTestFile(t, filepath.Join(t.TempDir(), "compose.yml"), "services: {}\n")
	m := testModel()
	m.openCreateOverlay()
	m, cmd := pickComposeFile(m, a)
	m = land(t, m, cmd)
	m, cmd = pickComposeFile(m, b)
	m = land(t, m, cmd)
	if d := m.createDraft; d.Service == "web" || d.Image == "a-web" || d.Ports != "" {
		t.Fatalf("draft still describes the first file's service: %q %q %q", d.Service, d.Image, d.Ports)
	}
}

func TestTypingAnotherComposeFileLoadsItWhenLeavingTheField(t *testing.T) {
	a := writeTestFile(t, filepath.Join(t.TempDir(), "compose.yml"), stackA)
	b := writeTestFile(t, filepath.Join(t.TempDir(), "compose.yml"), stackB)
	m := testModel()
	m.openCreateOverlay()
	m, cmd := pickComposeFile(m, a)
	m = land(t, m, cmd)

	m.createField = createFieldComposeFile
	m.syncCreateFieldEditor()
	m.setCreateFieldValue(b)
	if m.createDraft.OverrideRawSet {
		t.Fatal("typing a path kept the previous file's YAML")
	}
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = land(t, updated.(Model), cmd)
	if m.createDraft.OverrideRaw != stackB {
		t.Fatalf("OverrideRaw = %q, want the typed file loaded", m.createDraft.OverrideRaw)
	}
}

// The default path is usually missing, which offers to create the file. That
// must not carry over to a typed path that exists.
func TestTypedExistingComposeFileIsNotOfferedAsNew(t *testing.T) {
	b := writeTestFile(t, filepath.Join(t.TempDir(), "compose.yml"), stackB)
	m := testModel()
	m.openCreateOverlay()
	m.createDraft.BaseFileMissing = true
	m.createDraft.Service, m.createDraft.Image = "extra", "nginx"
	m.createField = createFieldComposeFile
	m.setCreateFieldValue(b)
	m, _ = confirmCreate(m)
	if !m.createDraft.Confirming || m.createDraft.BaseFileMissing {
		t.Fatalf("confirming=%v missing=%v, want an ordinary confirm for an existing file", m.createDraft.Confirming, m.createDraft.BaseFileMissing)
	}
}

func TestChangingComposeFileKeepsEditedAndCatalogYAML(t *testing.T) {
	b := writeTestFile(t, filepath.Join(t.TempDir(), "compose.yml"), stackB)
	for name, prepare := range map[string]func(*createDraft){
		"hand-edited": func(d *createDraft) { d.OverrideLoaded = false },
		"catalog":     func(d *createDraft) { d.OverrideLoaded, d.catalogLoaded = true, true },
	} {
		t.Run(name, func(t *testing.T) {
			m := testModel()
			m.openCreateOverlay()
			m.createDraft.OverrideRaw, m.createDraft.OverrideRawSet = stackA, true
			prepare(&m.createDraft)
			m, _ = pickComposeFile(m, b)
			if m.createDraft.OverrideRaw != stackA || !m.createDraft.OverrideRawSet {
				t.Fatalf("OverrideRaw = %q, want the draft's own YAML kept", m.createDraft.OverrideRaw)
			}
			if !strings.Contains(m.createNotice, "kept this draft's YAML") {
				t.Fatalf("notice = %q, want it to say the YAML was kept", m.createNotice)
			}
		})
	}
}

func TestComposeFileResultsFromAnotherHostAreIgnored(t *testing.T) {
	m := testModel()
	m.openCreateOverlay()
	m.systemEpoch = 2
	m.createDraft.ComposeFile = "/srv/compose.yml"
	for _, msg := range []tea.Msg{
		createSelectedComposeFileMsg{epoch: 1, path: "/srv/compose.yml", content: stackA},
		createOverrideCheckMsg{epoch: 1, base: "/srv/compose.yml", service: m.createDraft.Service, content: stackA, found: true},
	} {
		updated, _ := m.Update(msg)
		if updated.(Model).createDraft.OverrideRawSet {
			t.Fatalf("%T from the previous host was applied", msg)
		}
	}
}

func TestStackLoadForAPreviousComposeFileIsIgnored(t *testing.T) {
	m := testModel()
	m.openCreateOverlayWithDraft(createDraft{Mode: createModeCompose, Editing: true, Project: "media", ComposeFile: "/srv/b.yml", composeStackEdit: true})
	for name, msg := range map[string]createStackFileCheckMsg{
		"path":  {project: "media", path: "/srv/a.yml", content: stackA},
		"epoch": {epoch: 9, project: "media", path: "/srv/b.yml", content: stackA},
	} {
		updated, _ := m.Update(msg)
		if updated.(Model).createDraft.OverrideRawSet {
			t.Fatalf("stale %s: the first stack's YAML was applied to another file", name)
		}
	}
	updated, _ := m.Update(createStackFileCheckMsg{project: "media", path: "/srv/b.yml", content: stackB})
	if updated.(Model).createDraft.OverrideRaw != stackB {
		t.Fatal("the current file's content was not applied")
	}
}

func withFakeComposeCommand(t *testing.T, run func(spec composeCreateSpec, args ...string) error) {
	t.Helper()
	original := composeCommand
	t.Cleanup(func() { composeCommand = original })
	composeCommand = func(_ context.Context, spec composeCreateSpec, args ...string) error { return run(spec, args...) }
}

func TestLocalStackApplyBacksUpTheFile(t *testing.T) {
	withFakeComposeCommand(t, func(composeCreateSpec, ...string) error { return nil })
	base := writeTestFile(t, filepath.Join(t.TempDir(), "compose.yml"), stackA)
	if err := defaultApplyComposeStack(context.Background(), composeCreateSpec{Project: "p", BaseFile: base, Content: stackB}); err != nil {
		t.Fatal(err)
	}
	backups, err := composeBackups(base)
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups = %v (%v), want one", backups, err)
	}
	if data, _ := os.ReadFile(backups[0]); string(data) != stackA {
		t.Fatalf("backup = %q, want the previous content", data)
	}
}

func TestRemoteBackupDistinguishesMissingFromUnreachable(t *testing.T) {
	system := config.System{Kind: "ssh", SSHHost: "jarvis"}
	fake := withFakeSSHRun(t)
	fake.respond(remoteMissingScript("/srv/compose.yml"), "", errors.New("ssh: connection refused"))
	if err := backupComposeBaseRemote(context.Background(), system, "/srv/compose.yml"); err == nil {
		t.Fatal("a failed connection was treated as a missing file")
	}
	fake.respond(remoteMissingScript("/srv/compose.yml"), remoteMissingToken+"\n", nil)
	if err := backupComposeBaseRemote(context.Background(), system, "/srv/compose.yml"); err != nil {
		t.Fatalf("missing file: %v, want nothing to back up", err)
	}
	for _, call := range fake.calls {
		if strings.HasPrefix(call, "cp ") {
			t.Fatalf("copied a missing file: %q", call)
		}
	}
}

func TestRemoteOverrideCheckReportsAFailedConnection(t *testing.T) {
	fake := withFakeSSHRun(t)
	fake.respond(remoteMissingScript("/srv/compose.yml"), "", errors.New("ssh: connection refused"))
	msg := runCmd(t, checkRemoteOverrideCmd(config.System{Kind: "ssh"}, "/srv/compose.yml", "web", 0)).(createOverrideCheckMsg)
	if msg.err == nil || msg.baseFileMissing {
		t.Fatalf("msg = %+v, want an error, not a missing file", msg)
	}
}

func TestDeleteFailsWhenTheComposeFileCannotBeRead(t *testing.T) {
	removed := false
	withFakeComposeCommand(t, func(composeCreateSpec, ...string) error { removed = true; return nil })

	// A directory in the file's place can't be read, whoever runs the test.
	base := filepath.Join(t.TempDir(), "compose.yml")
	if err := os.Mkdir(base, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := defaultApplyComposeDelete(context.Background(), composeCreateSpec{Service: "web", BaseFile: base}); err == nil || removed {
		t.Fatalf("local: err=%v removed=%v, want an error before anything is removed", err, removed)
	}

	fake := withFakeSSHRun(t)
	fake.respond("cat '/srv/compose.yml'", "", errors.New("permission denied"))
	spec := composeCreateSpec{Service: "web", BaseFile: "/srv/compose.yml", System: config.System{Kind: "ssh"}}
	if err := applyComposeDeleteRemote(context.Background(), spec); err == nil || removed {
		t.Fatalf("remote: err=%v removed=%v, want an error before anything is removed", err, removed)
	}
	fake.respond(remoteMissingScript("/srv/compose.yml"), remoteMissingToken+"\n", nil)
	if err := applyComposeDeleteRemote(context.Background(), spec); err != nil {
		t.Fatalf("remote, file gone: %v, want success", err)
	}
}

// replacementProvider reports a started replacement the way the test says.
type replacementProvider struct {
	*fakeProvider
	shape func(*domain.Container)
}

func (p replacementProvider) isStarted(id domain.ResourceID) bool {
	for _, started := range p.started {
		if started == id {
			return strings.HasPrefix(id.ID, "created-")
		}
	}
	return false
}

func (p replacementProvider) Container(ctx context.Context, id domain.ResourceID) (domain.Container, error) {
	ctr, err := p.fakeProvider.Container(ctx, id)
	if p.isStarted(id) {
		p.shape(&ctr)
	}
	return ctr, err
}

func (p replacementProvider) Snapshot(context.Context) (domain.Snapshot, error) {
	var all []domain.Container
	for id, ctr := range p.containers {
		if p.isStarted(domain.ResourceID{Host: "local", ID: id}) {
			p.shape(&ctr)
		}
		all = append(all, ctr)
	}
	return domain.BuildSnapshot(p.host, all, time.Now()), nil
}

func TestReplaceContainerVerifiesBeforeRemovingTheOriginal(t *testing.T) {
	exited := func(status string) func(*domain.Container) {
		return func(c *domain.Container) { c.State, c.Status = domain.StateExited, status }
	}
	health := func(state domain.HealthState) func(*domain.Container) {
		return func(c *domain.Container) {
			c.Health = state
			c.HealthCheck = &domain.HealthCheck{Test: []string{"CMD", "true"}}
		}
	}
	for name, tt := range map[string]struct {
		policy string
		shape  func(*domain.Container)
		keep   string // expected error; empty means the replacement is kept
	}{
		"stays up":           {"always", func(*domain.Container) {}, ""},
		"healthy":            {"always", health(domain.HealthHealthy), ""},
		"one-shot":           {"no", exited("Exited (0) 1 second ago"), ""},
		"crashes":            {"no", exited("Exited (1) 1 second ago"), "Exited (1)"},
		"exits, must run":    {"always", exited("Exited (0) 1 second ago"), "stopped after starting"},
		"restart loop":       {"always", func(c *domain.Container) { c.RestartCount = 1 }, "keeps restarting"},
		"unhealthy":          {"always", health(domain.HealthUnhealthy), "unhealthy"},
		"never gets healthy": {"always", health(domain.HealthStarting), "did not become healthy"},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeProvider()
			provider := replacementProvider{fake, tt.shape}
			original := domain.ResourceID{Host: "local", ID: "1"}
			spec := app.ContainerCreateSpec{Name: "radarr-1", Image: "radarr", RestartPolicy: tt.policy, Start: true}
			_, err := replaceContainerInPlace(context.Background(), provider, original, spec, false, nil)
			kept, originalExists := fake.containers[original.ID]
			if tt.keep == "" {
				if err != nil || originalExists {
					t.Fatalf("err=%v original exists=%v, want the replacement kept", err, originalExists)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.keep) {
				t.Fatalf("err = %v, want %q", err, tt.keep)
			}
			if !originalExists || kept.Name != "radarr-1" || fake.started[len(fake.started)-1] != original || len(fake.containers) != 2 {
				t.Fatalf("original not restored: exists=%v name=%q started=%v", originalExists, kept.Name, fake.started)
			}
		})
	}
}

func TestMatchingCatalogEntryUsesSystemAndPaths(t *testing.T) {
	entry := func(id, name, system string, paths ...string) catalog.Entry {
		return catalog.Entry{ID: id, Name: name, SourceSystem: system, SourcePaths: paths}
	}
	stack := composeStackEntry{Project: "media", SystemID: "b", SourcePaths: []string{"/srv/compose.yml", "/srv/compose.override.yml"}}
	for name, tt := range map[string]struct {
		entries []catalog.Entry
		want    string
	}{
		"another host":        {[]catalog.Entry{entry("a", "media", "a", stack.SourcePaths...)}, ""},
		"unknown host":        {[]catalog.Entry{entry("legacy", "media", "", stack.SourcePaths...)}, ""},
		"shares one file":     {[]catalog.Entry{entry("other", "other", "b", "/srv/compose.yml", "/srv/other.yml")}, ""},
		"renamed, old order":  {[]catalog.Entry{entry("mine", "my media", "b", "/srv/compose.override.yml", "/srv/compose.yml")}, "mine"},
		"layer added since":   {[]catalog.Entry{entry("mine", "media", "b", "/srv/compose.yml")}, "mine"},
		"same files win over": {[]catalog.Entry{entry("partial", "media", "b", "/srv/compose.yml"), entry("exact", "x", "b", stack.SourcePaths...)}, "exact"},
	} {
		if got, ok := matchingCatalogEntry(tt.entries, stack); got.ID != tt.want || ok != (tt.want != "") {
			t.Errorf("%s: matched %q (%v), want %q", name, got.ID, ok, tt.want)
		}
	}
}

func TestSavingAStackKeepsAnotherHostsEntry(t *testing.T) {
	m, composePath := composeCuratorModel(t)
	other, err := catalog.SaveStack(m.catalogDir, "media", "", "other-host", []string{composePath}, []catalog.FileContent{{Name: "compose.yml", Content: stackA, Primary: true}})
	if err != nil {
		t.Fatal(err)
	}
	updated, _ := m.openComposeCuration()
	updated, cmd := updated.(Model).saveCurrentComposeStack("")
	m = land(t, updated.(Model), cmd)
	entries, _ := catalog.Load(m.catalogDir)
	content, _ := catalog.Read(m.catalogDir, other.ID)
	if len(entries) != 2 || content != stackA {
		t.Fatalf("entries=%d other host's content=%q (err=%q), want it untouched beside a new entry", len(entries), content, m.composeCuratorErr)
	}
}

func TestComposeStackKeepsRecordedFileOrder(t *testing.T) {
	files := []string{"/srv/compose.yml", "/srv/compose.override.yml"}
	container := func(id, service string) domain.Container {
		return domain.Container{ID: domain.ResourceID{ID: id}, Name: id, Compose: domain.ComposeRef{Project: "p", Service: service, ConfigFiles: strings.Join(files, ",")}}
	}
	snapshot := domain.BuildSnapshot(domain.Host{}, []domain.Container{container("1", "web"), container("2", "api")}, time.Now())
	stacks := composeStacksFromSnapshot(snapshot, config.System{ID: "local"})
	if len(stacks) != 1 || strings.Join(stacks[0].SourcePaths, ",") != strings.Join(files, ",") {
		t.Fatalf("stacks = %+v, want files in Compose's order %v", stacks, files)
	}
}

// editEnv loads content's only service into a draft, rewrites its Env field
// and returns what applying the draft to content would write.
func editEnv(t *testing.T, content string, edit func(string) string) string {
	t.Helper()
	d := createDraft{Mode: createModeCompose, Project: "p", ComposeFile: "/srv/compose.yml", Service: "web", Restart: "always"}
	d.OverrideRaw, d.OverrideRawSet, d.OverrideLoaded, d.OverrideRawBase = content, true, true, true
	d.loadFields(content)
	d.Env = edit(d.Env)
	spec, err := d.ComposeSpec(config.System{})
	if err != nil {
		t.Fatal(err)
	}
	merged, err := mergeBaseFields([]byte(content), spec)
	if err != nil {
		t.Fatal(err)
	}
	return string(merged)
}

func TestEnvironmentEditTouchesOnlyThatVariable(t *testing.T) {
	for name, content := range map[string]string{
		"map":  "services:\n  web:\n    image: nginx\n    environment:\n      # from the host\n      TOKEN:\n      MODE: \"old\" # mode\n      PORT: 8080\n      GONE: x\n",
		"list": "services:\n  web:\n    image: nginx\n    environment:\n      # from the host\n      - TOKEN\n      - \"MODE=old\" # mode\n      - PORT=8080\n      - GONE=x\n",
	} {
		t.Run(name, func(t *testing.T) {
			got := editEnv(t, content, func(env string) string {
				if !strings.Contains(env, "GONE=x") {
					t.Fatalf("form env = %q", env)
				}
				env = strings.Replace(env, "MODE=old", "MODE=new", 1)
				return strings.TrimPrefix(strings.Replace(env, "GONE=x", "", 1), ", ")
			})
			want := strings.Replace(content, "old", "new", 1)
			want = strings.Replace(strings.Replace(want, "      GONE: x\n", "", 1), "      - GONE=x\n", "", 1)
			if got != want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestEnvironmentEditWithAnchors(t *testing.T) {
	content := "x-env: &env\n  A: \"1\"\n  B: \"2\"\nservices:\n  web:\n    image: nginx\n    environment:\n      <<: *env\n      C: \"3\"\n"
	got := editEnv(t, content, func(env string) string { return strings.Replace(env, "A=1, ", "", 1) })
	if d := environmentOf(t, got); d["A"] != "" || d["B"] != "B=2" || d["C"] != "C=3" {
		t.Fatalf("environment = %v, want only A removed:\n%s", d, got)
	}
	if !strings.Contains(got, "x-env: &env\n  A: \"1\"") {
		t.Fatalf("the shared anchor changed:\n%s", got)
	}

	content = "x-env: &env\n  A: \"1\"\nservices:\n  web:\n    image: nginx\n    environment: *env\n"
	got = editEnv(t, content, func(string) string { return "A=9" })
	if environmentOf(t, got)["A"] != "A=9" || !strings.Contains(got, "x-env: &env\n  A: \"1\"") {
		t.Fatalf("want the service changed and the shared anchor kept:\n%s", got)
	}
}

func environmentOf(t *testing.T, content string) map[string]string {
	t.Helper()
	fields, ok := composeServiceFieldsFromContent(content, "web")
	if !ok {
		t.Fatalf("unreadable result:\n%s", content)
	}
	return envByName(normalizeComposeEnvironment(fields.Environment))
}

// A variable the form never loaded (its prefill lost the race with an edit)
// must not be deleted by adding another.
func TestEnvironmentEditKeepsVariablesTheFormNeverLoaded(t *testing.T) {
	base := "services:\n  web:\n    image: nginx\n    environment:\n      - KEEP=me\n"
	merged, err := mergeBaseFields([]byte(base), composeCreateSpec{
		Service: "web", Content: "services:\n  web:\n    environment:\n      - NEW=1\n",
		ChangedFields: composeFieldEnvironment, LoadedEnvironment: []string{},
	})
	if err != nil || !strings.Contains(string(merged), "KEEP=me") || !strings.Contains(string(merged), "NEW=1") {
		t.Fatalf("merged (%v):\n%s", err, merged)
	}
}

func TestGeneratedOverrideKeepsInheritedVariables(t *testing.T) {
	d := createDraft{Mode: createModeCompose, Service: "web"}
	d.loadFields("services:\n  web:\n    image: nginx\n    environment:\n      TOKEN:\n      EMPTY: \"\"\n")
	got := environmentOf(t, d.composeOverrideContent())
	if got["TOKEN"] != "TOKEN" || got["EMPTY"] != "EMPTY=" {
		t.Fatalf("environment = %v, want TOKEN inherited and EMPTY empty", got)
	}

	folded, err := foldOverrideIntoBase([]byte("services:\n  web:\n    environment:\n      TOKEN:\n      A: old\n"), "web", "services:\n  web:\n    environment:\n      A: new\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := environmentOf(t, string(folded)); got["TOKEN"] != "TOKEN" || got["A"] != "A=new" {
		t.Fatalf("folded environment = %v, want TOKEN still inherited", got)
	}
}

func TestComposeEnvRejectsNewBareNames(t *testing.T) {
	if err := validateComposeEnv("TOKEN, A=1", "TOKEN"); err != nil {
		t.Fatalf("loaded inherited variable rejected: %v", err)
	}
	if err := validateComposeEnv("OPTS=a,b", ""); err == nil {
		t.Fatal("an unquoted comma became an inherited variable")
	}
}

func TestSavingAStackDoesNotReadFilesInUpdate(t *testing.T) {
	fake := withFakeSSHRun(t)
	fake.respond("cat '/srv/compose.yml'", stackA, nil)
	m, _ := composeCuratorModel(t)
	m.connectedSystem = config.System{ID: "nas", Name: "nas", Kind: "ssh", SSHHost: "nas"}
	m.activeSystem = "nas"
	updated, _ := m.openComposeCuration()
	m = updated.(Model)
	m.composeRunning = []composeStackEntry{{Project: "media", SystemID: "nas", SourcePaths: []string{"/srv/compose.yml"}}}

	updated, cmd := m.Update(keyRunes("s"))
	m = updated.(Model)
	if len(fake.calls) != 0 || cmd == nil || !strings.Contains(m.composeCuratorMessage, "saving media") {
		t.Fatalf("calls=%v cmd=%v message=%q, want the read left to a command", fake.calls, cmd != nil, m.composeCuratorMessage)
	}
	if _, again := m.Update(keyRunes("s")); again != nil {
		t.Fatal("a second save started while the first was running")
	}
	msg := runCmd(t, cmd)

	for name, change := range map[string]func(*Model){
		"reopened":     func(m *Model) { next, _ := m.openComposeCuration(); *m = next.(Model) },
		"another host": func(m *Model) { m.systemEpoch++ },
	} {
		other := m
		change(&other)
		before := other.composeCuratorMessage
		updated, _ := other.Update(msg)
		if got := updated.(Model).composeCuratorMessage; got != before {
			t.Fatalf("%s: message became %q", name, got)
		}
	}
	updated, _ = m.Update(msg)
	m = updated.(Model)
	if m.composeCuratorSaving || !strings.Contains(m.composeCuratorMessage, "saved compose entry media") || len(m.composeCatalogEntries) != 1 {
		t.Fatalf("saving=%v message=%q err=%q entries=%d", m.composeCuratorSaving, m.composeCuratorMessage, m.composeCuratorErr, len(m.composeCatalogEntries))
	}
}

func TestLateGitUpdateLeavesAnOpenEditorAlone(t *testing.T) {
	m, _ := composeCuratorModel(t)
	entry, err := catalog.SaveStack(m.catalogDir, "web", "", "", nil, []catalog.FileContent{{Name: "compose.yml", Content: composeV1, Primary: true}})
	if err != nil {
		t.Fatal(err)
	}
	updated, _ := m.openComposeCuration()
	m = updated.(Model)
	msg := composeGitUpdateMsg{origin: m.curatorOrigin(), entry: entry, content: composeV2}

	updated, _ = m.openComposeCatalogEditor(entry)
	editing := updated.(Model)
	editing.composeCuratorEditor.SetValue("unsaved")
	updated, _ = editing.Update(msg)
	got := updated.(Model)
	if got.composeCuratorMode != composeCuratorEditFile || got.composeCuratorEditor.Value() != "unsaved" {
		t.Fatalf("mode=%v value=%q, want the editor untouched", got.composeCuratorMode, got.composeCuratorEditor.Value())
	}
	if !strings.Contains(got.composeCuratorMessage, "finished") {
		t.Fatalf("message = %q, want a note about the finished check", got.composeCuratorMessage)
	}

	reopened, _ := m.openComposeCuration()
	updated, _ = reopened.(Model).Update(msg)
	if updated.(Model).composeCuratorMode != composeCuratorList {
		t.Fatal("a result from an earlier curator session opened the confirm screen")
	}
	updated, _ = m.Update(msg)
	if updated.(Model).composeCuratorMode != composeCuratorGitUpdate {
		t.Fatal("the list that asked did not get the confirm screen")
	}
}

func TestLateCuratorResultsLeaveTheScreenAlone(t *testing.T) {
	for name, tt := range map[string]struct {
		mode    composeCuratorMode // where the command was started
		entry   bool               // the result is a saved entry
		message string
		msg     func(origin curatorOrigin, entry catalog.Entry, clone string) tea.Msg
	}{
		"library open": {composeCuratorList, true, "saved compose entry late", func(o curatorOrigin, e catalog.Entry, _ string) tea.Msg {
			return composeLibraryOpenMsg{origin: o, entry: e}
		}},
		"import": {composeCuratorAddSource, true, "added draft late", func(o curatorOrigin, e catalog.Entry, _ string) tea.Msg {
			return composeCatalogImportMsg{origin: o, entry: e}
		}},
		"git clone": {composeCuratorGit, false, "press G to clone it again", func(o curatorOrigin, _ catalog.Entry, clone string) tea.Msg {
			return composeGitCloneMsg{origin: o, dir: clone, url: "https://example.com/r.git", files: []string{"compose.yml"}}
		}},
	} {
		for where, move := range map[string]func(*testing.T, *Model, catalog.Entry){
			"open editor": func(t *testing.T, m *Model, open catalog.Entry) {
				updated, _ := m.openComposeCatalogEditor(open)
				*m = updated.(Model)
				m.composeCuratorEditor.SetValue("unsaved")
			},
			"another session": func(_ *testing.T, m *Model, _ catalog.Entry) {
				mode := m.composeCuratorMode
				updated, _ := m.openComposeCuration()
				*m = updated.(Model)
				m.composeCuratorMode = mode
			},
			"another host": func(_ *testing.T, m *Model, _ catalog.Entry) { m.systemEpoch++ },
			"closed":       func(_ *testing.T, m *Model, _ catalog.Entry) { m.overlay = overlayNone },
		} {
			t.Run(name+"/"+where, func(t *testing.T) {
				m, _ := composeCuratorModel(t)
				save := func(name string) catalog.Entry {
					entry, err := catalog.SaveStack(m.catalogDir, name, "", "", nil, []catalog.FileContent{{Name: "compose.yml", Content: composeV1, Primary: true}})
					if err != nil {
						t.Fatal(err)
					}
					return entry
				}
				open := save("open")
				updated, _ := m.openComposeCuration()
				m = updated.(Model)
				m.composeCuratorMode = tt.mode
				origin := m.curatorOrigin()
				move(t, &m, open)
				clone := t.TempDir()
				msg := tt.msg(origin, save("late"), clone)

				updated, _ = m.Update(msg)
				got := updated.(Model)
				if got.overlay != m.overlay || got.composeCuratorMode != m.composeCuratorMode || got.composeCuratorTab != m.composeCuratorTab || got.composeCuratorEditEntryID != m.composeCuratorEditEntryID {
					t.Fatalf("screen changed: overlay=%v mode=%v tab=%v entry=%q", got.overlay, got.composeCuratorMode, got.composeCuratorTab, got.composeCuratorEditEntryID)
				}
				if where == "open editor" && got.composeCuratorEditor.Value() != "unsaved" {
					t.Fatalf("editor = %q, want the unsaved edit kept", got.composeCuratorEditor.Value())
				}
				feedback := got.composeCuratorMessage
				if where == "closed" {
					feedback = got.status
				}
				if !strings.Contains(feedback, tt.message) {
					t.Fatalf("feedback = %q, want %q", feedback, tt.message)
				}
				if tt.entry && where != "closed" && len(got.composeCatalogEntries) != 2 {
					t.Fatalf("catalog list has %d entries, want the late one added", len(got.composeCatalogEntries))
				}
				if _, err := os.Stat(clone); !tt.entry && !os.IsNotExist(err) {
					t.Fatalf("unused clone directory left behind (stat err = %v)", err)
				}
			})
		}
	}
}

func TestOverrideCheckFailureStopsDeleteAndReplicate(t *testing.T) {
	ran := false
	withFakeComposeCommand(t, func(composeCreateSpec, ...string) error { ran = true; return nil })
	fake := withFakeSSHRun(t)
	override := "/srv/compose.whatthedock.web.yml"
	fake.respond(remoteMissingScript(override), "", errors.New("ssh: connection refused"))
	spec := composeCreateSpec{Project: "p", Service: "web", BaseFile: "/srv/compose.yml", OverrideFile: override, System: config.System{Kind: "ssh"}}
	layered := spec
	layered.AdditionalFiles = []string{"/srv/prod.yml"}
	for name, run := range map[string]func() error{
		"delete":          func() error { return defaultApplyComposeDelete(context.Background(), spec) },
		"layered delete":  func() error { return defaultApplyComposeDelete(context.Background(), layered) },
		"replicate":       func() error { return defaultApplyComposeReplicate(context.Background(), spec) },
		"stack replicate": func() error { return defaultApplyComposeStackReplicate(context.Background(), spec) },
	} {
		if err := run(); err == nil || !strings.Contains(err.Error(), "connection refused") || ran {
			t.Fatalf("%s: err=%v ran compose=%v, want the SSH error before any command", name, err, ran)
		}
	}
}
