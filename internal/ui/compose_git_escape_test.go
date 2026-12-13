package ui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadCloneFileRefusesEscapes(t *testing.T) {
	dir := t.TempDir()
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "secret.yml")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "compose.yml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ok.yml"), []byte("services: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(dir, outside)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"compose.yml", "linked/secret.yml", rel, outside} {
		if data, err := readCloneFile(dir, path); err == nil {
			t.Fatalf("readCloneFile(%q) = %q, want refusal", path, data)
		}
	}
	if data, err := readCloneFile(dir, "ok.yml"); err != nil || string(data) != "services: {}\n" {
		t.Fatalf("regular file: %q, %v", data, err)
	}
}

func TestFindComposeFilesSkipsSymlinks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "real.yml")
	if err := os.WriteFile(target, []byte("services: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "compose.yml")); err != nil {
		t.Fatal(err)
	}
	files, err := findComposeFiles(dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("files = %v, err = %v; want the symlink skipped", files, err)
	}
}
