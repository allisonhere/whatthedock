package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoadSettingsMissingFileReturnsDefaults(t *testing.T) {
	settings, err := LoadSettings(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatalf("LoadSettings() err = %v, want nil for missing file", err)
	}
	if !reflect.DeepEqual(settings, Settings{}) {
		t.Fatalf("settings = %#v, want zero settings", settings)
	}
}

func TestLoadSettingsInvalidJSONReturnsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("{bad json"), 0o644); err != nil {
		t.Fatalf("WriteFile() err = %v", err)
	}
	if _, err := LoadSettings(path); err == nil {
		t.Fatal("LoadSettings() err = nil, want invalid JSON error")
	}
}

func TestSaveAndLoadSettingsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "settings.json")
	showDeltas := false
	want := Settings{
		GraphStyle:      "braille",
		GraphColor:      "mono",
		LogColor:        "severity",
		ShowDeltas:      &showDeltas,
		StatsRefresh:    "5s",
		DefaultActivity: "stats",
		ActiveSystem:    "jarvis",
		Systems: []System{{
			ID:           "jarvis",
			Name:         "Jarvis",
			Kind:         "ssh",
			SSHHost:      "allie@jarvis",
			RemoteSocket: "/var/run/docker.sock",
			LocalSocket:  "/tmp/jarvis.sock",
		}},
	}
	if err := SaveSettings(path, want); err != nil {
		t.Fatalf("SaveSettings() err = %v", err)
	}
	got, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings() err = %v", err)
	}
	if got.GraphStyle != want.GraphStyle ||
		got.GraphColor != want.GraphColor ||
		got.LogColor != want.LogColor ||
		got.ShowDeltas == nil ||
		*got.ShowDeltas != showDeltas ||
		got.StatsRefresh != want.StatsRefresh ||
		got.DefaultActivity != want.DefaultActivity ||
		!reflect.DeepEqual(got.Systems, want.Systems) ||
		got.ActiveSystem != want.ActiveSystem {
		t.Fatalf("settings = %#v, want %#v", got, want)
	}
}

func TestSaveAndLoadSettingsRoundTripAIFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	want := Settings{
		AIProvider: "openai",
		AIModel:    "gpt-4o-mini",
		AIAPIKey:   "sk-test-secret",
		AIBaseURL:  "http://localhost:11434/v1",
	}
	if err := SaveSettings(path, want); err != nil {
		t.Fatalf("SaveSettings() err = %v", err)
	}
	got, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings() err = %v", err)
	}
	if got.AIProvider != want.AIProvider || got.AIModel != want.AIModel ||
		got.AIAPIKey != want.AIAPIKey || got.AIBaseURL != want.AIBaseURL {
		t.Fatalf("AI fields = %#v, want %#v", got, want)
	}
}

// TestSaveSettingsWritesOwnerOnlyPermissions is the regression test for
// this session's fix: settings.json now holds AIAPIKey, the first secret
// whatthedock ever persists, and must never be left world-readable.
func TestSaveSettingsWritesOwnerOnlyPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := SaveSettings(path, Settings{AIAPIKey: "sk-secret"}); err != nil {
		t.Fatalf("SaveSettings() err = %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat() err = %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("permissions = %o, want 0600", perm)
	}
}

// TestSaveSettingsTightensExistingLoosePermissions guards the actual
// mechanism the fix depends on: os.WriteFile's mode argument only applies
// when a file is newly created, so a settings.json left over from before
// AIAPIKey existed (0644, from every earlier session) needs its permissions
// explicitly tightened on save, not just on files that don't exist yet.
func TestSaveSettingsTightensExistingLoosePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SaveSettings(path, Settings{}); err != nil {
		t.Fatalf("SaveSettings() err = %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat() err = %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("permissions = %o after saving over a pre-existing 0644 file, want 0600", perm)
	}
}

// TestSaveSettingsBacksUpCorruptFile guards a data-loss report: a corrupt
// settings.json (parse failure) was loaded as empty, and the next autonomous
// save (the update check) overwrote it with defaults, destroying the only
// copy. SaveSettings must preserve the unparseable original beside it first.
func TestSaveSettingsBacksUpCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	corrupt := []byte(`{"theme": "omarchy",`) // truncated JSON
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := SaveSettings(path, Settings{Theme: "default"}); err != nil {
		t.Fatalf("SaveSettings() err = %v", err)
	}

	backup, err := os.ReadFile(path + ".corrupt")
	if err != nil {
		t.Fatalf("ReadFile(%q) err = %v, want the corrupt original preserved", path+".corrupt", err)
	}
	if string(backup) != string(corrupt) {
		t.Fatalf("backup = %q, want the original corrupt bytes %q", backup, corrupt)
	}
	loaded, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings() after save err = %v, want valid settings", err)
	}
	if loaded.Theme != "default" {
		t.Fatalf("loaded.Theme = %q, want default", loaded.Theme)
	}
}

func TestNormalizeSystemsCreatesLocalDefault(t *testing.T) {
	settings := NormalizeSystems(Settings{})
	if len(settings.Systems) != 1 {
		t.Fatalf("systems = %#v, want one default", settings.Systems)
	}
	if settings.ActiveSystem != "local" || settings.Systems[0] != DefaultSystem() {
		t.Fatalf("settings = %#v, want active local default", settings)
	}
}

func TestNormalizeSystemsDefaultsSSHFields(t *testing.T) {
	settings := NormalizeSystems(Settings{
		Systems: []System{{ID: "jarvis", Name: "Jarvis", Kind: "ssh", SSHHost: "allie@jarvis"}},
	})
	got := settings.Systems[0]
	if got.SSHHost != "jarvis" || got.SSHUser != "allie" {
		t.Fatalf("ssh target = user:%q host:%q, want allie/jarvis", got.SSHUser, got.SSHHost)
	}
	if got.SSHAuth != "config" {
		t.Fatalf("SSHAuth = %q, want config default", got.SSHAuth)
	}
	if got.RemoteSocket != "/var/run/docker.sock" {
		t.Fatalf("RemoteSocket = %q, want Docker socket default", got.RemoteSocket)
	}
	if got.LocalSocket == "" {
		t.Fatal("LocalSocket is empty, want generated temp socket")
	}
	if settings.ActiveSystem != "jarvis" {
		t.Fatalf("ActiveSystem = %q, want jarvis", settings.ActiveSystem)
	}
}

func TestNormalizeSystemsPreservesSeparateSSHUserHostPort(t *testing.T) {
	settings := NormalizeSystems(Settings{
		Systems: []System{{ID: "jarvis", Name: "Jarvis", Kind: "ssh", SSHHost: "jarvis.lan", SSHUser: "allie", SSHPort: "2222"}},
	})
	got := settings.Systems[0]
	if got.SSHHost != "jarvis.lan" || got.SSHUser != "allie" || got.SSHPort != "2222" {
		t.Fatalf("ssh fields = user:%q host:%q port:%q, want allie/jarvis.lan/2222", got.SSHUser, got.SSHHost, got.SSHPort)
	}
}

func TestNormalizeSystemsPreservesSSHPasswordPrompt(t *testing.T) {
	settings := NormalizeSystems(Settings{
		Systems: []System{{ID: "jarvis", Name: "Jarvis", Kind: "ssh", SSHHost: "allie@jarvis", SSHAuth: "password"}},
	})
	if got := settings.Systems[0].SSHAuth; got != "password" {
		t.Fatalf("SSHAuth = %q, want password", got)
	}
}

func TestNormalizeSystemsPreservesSSHKeychainAuth(t *testing.T) {
	settings := NormalizeSystems(Settings{
		Systems: []System{{ID: "jarvis", Name: "Jarvis", Kind: "ssh", SSHHost: "allie@jarvis", SSHAuth: "keychain"}},
	})
	if got := settings.Systems[0].SSHAuth; got != "keychain" {
		t.Fatalf("SSHAuth = %q, want keychain", got)
	}
}

func TestSettingsPathUsesUserConfigDir(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configDir)
	path, err := SettingsPath()
	if err != nil {
		t.Fatalf("SettingsPath() err = %v", err)
	}
	want := filepath.Join(configDir, "whatthedock", settingsFileName)
	if path != want {
		t.Fatalf("SettingsPath() = %q, want %q", path, want)
	}
}

// TestNormalizeSystemsGivesCollidingNamesDistinctIDs guards against two
// systems whose names slugify to the same id: they used to share a
// LocalSocket and keychain service entry, so one could reuse the other's
// tunnel and stored password.
func TestNormalizeSystemsGivesCollidingNamesDistinctIDs(t *testing.T) {
	settings := NormalizeSystems(Settings{
		Systems: []System{
			{Name: "Prod", Kind: "ssh", SSHHost: "a.example"},
			{Name: "prod", Kind: "ssh", SSHHost: "b.example"},
		},
	})

	first, second := settings.Systems[0], settings.Systems[1]
	if first.ID == second.ID {
		t.Fatalf("colliding names share id %q", first.ID)
	}
	if first.LocalSocket == second.LocalSocket {
		t.Fatalf("colliding names share LocalSocket %q", first.LocalSocket)
	}
}

// TestNormalizeSystemsGeneratedIDAvoidsExplicit checks a name-derived id
// steps aside for an explicitly configured id, regardless of order.
func TestNormalizeSystemsGeneratedIDAvoidsExplicit(t *testing.T) {
	settings := NormalizeSystems(Settings{
		Systems: []System{
			{Name: "prod", Kind: "ssh", SSHHost: "a.example"},              // would slug to "prod"
			{ID: "prod", Name: "other", Kind: "ssh", SSHHost: "b.example"}, // explicit "prod"
		},
	})
	if settings.Systems[0].ID == "prod" {
		t.Fatal("generated id collided with the explicit one")
	}
	if settings.Systems[1].ID != "prod" {
		t.Fatalf("explicit id = %q, want it left untouched", settings.Systems[1].ID)
	}
}

// A save that can't be completed must leave the previous settings readable;
// writing in place truncated them first. A hard link sees an in-place write
// but not a replacement.
func TestSaveSettingsReplacesTheFileInsteadOfTruncatingIt(t *testing.T) {
	dir := t.TempDir()
	path, before := filepath.Join(dir, "settings.json"), filepath.Join(dir, "before")
	if err := SaveSettings(path, Settings{Theme: "old"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, before); err != nil {
		t.Skip("no hard links here:", err)
	}
	if err := SaveSettings(path, Settings{Theme: "new"}); err != nil {
		t.Fatal(err)
	}
	old, err := LoadSettings(before)
	if err != nil || old.Theme != "old" {
		t.Fatalf("original file = %q (err %v), want it untouched by the save", old.Theme, err)
	}
	if saved, err := LoadSettings(path); err != nil || saved.Theme != "new" {
		t.Fatalf("saved theme = %q (err %v), want new", saved.Theme, err)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(dir, ".settings-*")); len(leftovers) != 0 {
		t.Fatalf("temporary files left behind: %v", leftovers)
	}
}

func TestSaveSettingsKeepsASymlinkedSettingsFile(t *testing.T) {
	for name, existing := range map[string]string{"existing target": "{}", "corrupt target": "{bad", "dangling": ""} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dotfiles := filepath.Join(root, "dotfiles")
			if err := os.Mkdir(dotfiles, 0o755); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(dotfiles, "wtd.json")
			if existing != "" {
				if err := os.WriteFile(target, []byte(existing), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			link := filepath.Join(root, "settings.json")
			if err := os.Symlink(filepath.Join("dotfiles", "wtd.json"), link); err != nil {
				t.Fatal(err)
			}
			if err := SaveSettings(link, Settings{Theme: "new"}); err != nil {
				t.Fatal(err)
			}
			if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("settings.json is no longer a symlink (err %v)", err)
			}
			if saved, err := LoadSettings(target); err != nil || saved.Theme != "new" {
				t.Fatalf("target theme = %q (err %v), want new", saved.Theme, err)
			}
			if name == "corrupt target" {
				if backup, err := os.ReadFile(target + ".corrupt"); err != nil || string(backup) != existing {
					t.Fatalf("backup = %q (err %v), want the corrupt original", backup, err)
				}
			}
		})
	}
}
