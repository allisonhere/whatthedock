package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAIKeyScopeSeparatesProvidersAndCustomOrigins(t *testing.T) {
	same := [][2]string{
		{AIKeyScope("", ""), AIKeyScope("anthropic", "https://ignored.example")},
		{AIKeyScope("custom", "https://AI.example/v1"), AIKeyScope("custom", "https://ai.example:443/v2/")},
	}
	for _, pair := range same {
		if pair[0] != pair[1] {
			t.Errorf("scopes %q and %q differ, want equal", pair[0], pair[1])
		}
	}
	seen := map[string]bool{}
	for _, scope := range []string{
		AIKeyScope("anthropic", ""), AIKeyScope("openai", ""), AIKeyScope("gemini", ""), AIKeyScope("custom", ""),
		AIKeyScope("custom", "https://ai.example"), AIKeyScope("custom", "http://ai.example"),
		AIKeyScope("custom", "https://ai.example:8443"), AIKeyScope("custom", "https://ai.example.evil"),
	} {
		if seen[scope] {
			t.Errorf("scope %q covers two different destinations", scope)
		}
		seen[scope] = true
	}
}

func TestLoadSettingsBindsAnOlderKeyToItsSavedProvider(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	for content, want := range map[string]string{
		`{"aiApiKey":"k"}`:                       "anthropic",
		`{"aiApiKey":"k","aiProvider":"openai"}`: "openai",
		`{"aiApiKey":"k","aiProvider":"custom","aiBaseUrl":"http://box:11434/v1"}`: "custom http://box:11434",
		`{"aiApiKey":"k","aiProvider":"openai","aiKeyScope":"gemini"}`:             "gemini",
		`{"aiProvider":"openai"}`: "",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := LoadSettings(path)
		if err != nil || got.AIKeyScope != want {
			t.Errorf("%s: AIKeyScope = %q (err %v), want %q", content, got.AIKeyScope, err, want)
		}
	}
}
