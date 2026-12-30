package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/allisonhere/whatthedock/internal/config"
)

func TestWatchSystemsSelection(t *testing.T) {
	settings := config.Settings{Systems: []config.System{
		{ID: "local", Name: "local", Kind: "local"},
		{ID: "nope", Name: "nope", Kind: "ssh", SSHAuth: "agent"},
		{ID: "pw", Name: "prompted", Kind: "ssh", SSHAuth: "password"},
	}}
	selected, skipped := watchSystems(settings, "")
	if len(selected) != 2 || len(skipped) != 1 || skipped[0] != "prompted" {
		t.Fatalf("selected=%v skipped=%v", selected, skipped)
	}
	selected, _ = watchSystems(settings, "nope")
	if len(selected) != 1 || selected[0].ID != "nope" {
		t.Fatalf("-system nope selected %v", selected)
	}
	selected, _ = watchSystems(config.Settings{}, "")
	if len(selected) != 1 || selected[0].Kind != "local" {
		t.Fatalf("no systems configured should watch local Docker: %v", selected)
	}
}

func TestWriteWatchServiceUnit(t *testing.T) {
	dir := t.TempDir()
	path, err := writeWatchService(dir, "/opt/my apps/whatthedock")
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, "systemd", "user", "whatthedock-watch.service") {
		t.Fatalf("path = %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	unit := string(data)
	for _, want := range []string{`ExecStart="/opt/my apps/whatthedock" watch`, "Restart=on-failure", "WantedBy=default.target", "KillMode=mixed\n", "TimeoutStopSec=1800\n"} {
		if !strings.Contains(unit, want) {
			t.Fatalf("unit lacks %q:\n%s", want, unit)
		}
	}
}
