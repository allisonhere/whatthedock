package ui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/allisonhere/whatthedock/internal/files"
)

// unreadableFS fails ReadFile, standing in for a file that grew past the
// edit limit or a read that failed mid-save; everything else is the MemFS.
type unreadableFS struct {
	files.FS
	err error
}

func (f unreadableFS) ReadFile(context.Context, string, int64) ([]byte, error) {
	return nil, f.err
}

func TestFilesEditAsksBeforeOverwritingWhenTheCheckFails(t *testing.T) {
	mem := files.NewMemFS("radarr-1", "/config")
	mem.Put("/config/config.xml", []byte("old"))
	temp := filepath.Join(t.TempDir(), "edit")
	if err := os.WriteFile(temp, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	model := testModel()
	model.filesUI.epoch = 1
	edit := &filesEdit{
		fs:       unreadableFS{FS: mem, err: files.ErrTooLarge},
		path:     "/config/config.xml",
		temp:     temp,
		original: []byte("old"),
	}
	msg := model.filesEditedCmd(edit)()
	if _, ok := msg.(filesEditReadyMsg); !ok {
		t.Fatalf("msg = %#v, want the overwrite question", msg)
	}
	if got, _ := mem.ReadFile(context.Background(), "/config/config.xml", 100); string(got) != "old" {
		t.Fatalf("file was overwritten without asking: %q", got)
	}
}
