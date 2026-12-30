package ui

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/files"
)

// brokenFS is a filesystem whose exports stop partway, or whose renames or
// deletes fail for chosen paths.
type brokenFS struct {
	files.FS
	exportEnds func() error
	renameErr  func(from, to string) error
	removeErr  func(p string) error
}

func (f *brokenFS) Export(ctx context.Context, p string) (io.ReadCloser, error) {
	archive, err := f.FS.Export(ctx, p)
	if err != nil || f.exportEnds == nil {
		return archive, err
	}
	defer archive.Close()
	data, err := io.ReadAll(archive)
	if err != nil {
		return nil, err
	}
	// The header and part of the contents arrive, then the stream breaks.
	return io.NopCloser(io.MultiReader(strings.NewReader(string(data[:600])), endReader(f.exportEnds))), nil
}

func (f *brokenFS) Rename(ctx context.Context, from, to string) error {
	if f.renameErr != nil {
		if err := f.renameErr(from, to); err != nil {
			return err
		}
	}
	return f.FS.Rename(ctx, from, to)
}

func (f *brokenFS) Remove(ctx context.Context, p string) error {
	if f.removeErr != nil {
		if err := f.removeErr(p); err != nil {
			return err
		}
	}
	return f.FS.Remove(ctx, p)
}

type endReader func() error

func (r endReader) Read([]byte) (int, error) { return 0, r() }

func writeLocal(t *testing.T, p, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func wantLocal(t *testing.T, p, want string) {
	t.Helper()
	if data, err := os.ReadFile(p); err != nil || string(data) != want {
		t.Fatalf("%s = %q, %v, want %q", p, data, err, want)
	}
}

// wantNoTemps checks that a replace cleaned up after itself in dir.
func wantNoTemps(t *testing.T, f files.FS, dir string) {
	t.Helper()
	listing, err := f.List(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range listing.Entries {
		if strings.HasPrefix(entry.Name, ".whatthedock-") {
			t.Fatalf("temporary copy %s left in %s", entry.Name, dir)
		}
	}
}

func runReplace(ctx context.Context, op *filesOp) (int, error) {
	op.resolution = make([]filesResolution, len(op.items))
	for i := range op.resolution {
		op.resolution[i] = filesReplace
	}
	_, failed, err := runFilesOp(ctx, op, &filesProgress{}, 0)
	return failed, err
}

func TestFilesReplaceKeepsTheOriginalWhenTheTransferStops(t *testing.T) {
	for _, kind := range []filesOpKind{filesOpCopy, filesOpMove} {
		for _, cancelled := range []bool{false, true} {
			home := t.TempDir()
			target := filepath.Join(home, "config.xml")
			writeLocal(t, target, "original")
			mem := files.NewMemFS("radarr-1", "/config")
			mem.Put("/config/config.xml", []byte(strings.Repeat("new", 1000)))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			src := &brokenFS{FS: mem, exportEnds: func() error {
				if cancelled {
					cancel()
				}
				return errors.New("connection lost")
			}}
			local := files.NewLocalFS(t.TempDir())
			_, err := runReplace(ctx, &filesOp{kind: kind, src: src, dst: local, dstDir: home,
				items: []filesItem{{src: "/config/config.xml", name: "config.xml"}}})
			if err == nil {
				t.Fatal("a broken transfer reported success")
			}
			wantLocal(t, target, "original")
			wantNoTemps(t, local, home)
			if !files.Exists(context.Background(), mem, "/config/config.xml") {
				t.Fatal("a failed move deleted its source")
			}
		}
	}
}

func TestFilesReplaceUndoesAFailedSwap(t *testing.T) {
	for _, kind := range []filesOpKind{filesOpCopy, filesOpMove} {
		for _, across := range []bool{false, true} {
			home := t.TempDir()
			source, target := filepath.Join(home, "from", "a.txt"), filepath.Join(home, "to", "a.txt")
			writeLocal(t, source, "new")
			writeLocal(t, target, "original")
			local := files.NewLocalFS(t.TempDir())
			dst := &brokenFS{FS: local, renameErr: func(from, to string) error {
				if to == target && strings.HasSuffix(from, ".new") {
					return errors.New("disk trouble")
				}
				return nil
			}}
			op := &filesOp{kind: kind, src: dst, dst: dst, dstDir: filepath.Dir(target), items: []filesItem{{src: source, name: "a.txt"}}}
			if across {
				op.src = local
			}
			if _, err := runReplace(context.Background(), op); err == nil {
				t.Fatal("a failed swap reported success")
			}
			wantLocal(t, target, "original")
			wantLocal(t, source, "new")
			wantNoTemps(t, local, filepath.Dir(source))
			wantNoTemps(t, local, filepath.Dir(target))
		}
	}
}

func TestFilesReplaceSwapsInTheNewCopy(t *testing.T) {
	for _, kind := range []filesOpKind{filesOpCopy, filesOpMove} {
		home := t.TempDir()
		source, target := filepath.Join(home, "from", "site"), filepath.Join(home, "to", "site")
		writeLocal(t, filepath.Join(source, "new.txt"), "new")
		writeLocal(t, filepath.Join(target, "old.txt"), "old")
		local := files.NewLocalFS(t.TempDir())
		if _, err := runReplace(context.Background(), &filesOp{kind: kind, src: local, dst: local, dstDir: filepath.Dir(target),
			items: []filesItem{{src: source, name: "site", isDir: true}}}); err != nil {
			t.Fatal(err)
		}
		wantLocal(t, filepath.Join(target, "new.txt"), "new")
		wantNoTemps(t, local, filepath.Dir(target))
		if _, err := os.Stat(filepath.Join(target, "old.txt")); err == nil {
			t.Fatal("replace merged into the old folder")
		}
		if _, err := os.Stat(source); (err == nil) != (kind == filesOpCopy) {
			t.Fatalf("source after %v: %v", kind, err)
		}
	}
}

func TestFilesReplaceSaysWhereAnUndeletableOriginalIs(t *testing.T) {
	mem := files.NewMemFS("radarr-1", "/config")
	mem.Put("/config/a", []byte("old"))
	mem.Put("/data/a", []byte("new"))
	dst := &brokenFS{FS: mem, removeErr: func(string) error { return fs.ErrPermission }}
	op := &filesOp{src: dst, dst: dst, dstDir: "/config", items: []filesItem{{src: "/data/a", name: "a"}}}
	failed, err := runReplace(context.Background(), op)
	if len(op.trash) != 1 || !strings.Contains(friendlyFilesError(err), op.trash[0]) {
		t.Fatalf("err = %v, trash = %v, want the old copy's path in the message", err, op.trash)
	}
	// The item itself is done, so a retry must not copy it again.
	if failed != 1 || !files.IsPermission(err) {
		t.Fatalf("failed = %d, err = %v, want a permission error past the item", failed, err)
	}
	if data, _ := mem.ReadFile(context.Background(), "/config/a", 100); string(data) != "new" {
		t.Fatalf("replaced file = %q", data)
	}
	dst.removeErr = nil
	if _, _, err := runFilesOp(context.Background(), op, &filesProgress{}, failed); err != nil {
		t.Fatal(err)
	}
	wantNoTemps(t, mem, "/config")
}

func TestFilesReplaceRefusesTheSameFileSeenFromBothSides(t *testing.T) {
	// Two filesystems over one folder, as with a container's bind mount.
	home := t.TempDir()
	target := filepath.Join(home, "config.xml")
	writeLocal(t, target, "only copy")
	local := files.NewLocalFS(t.TempDir())
	_, err := runReplace(context.Background(), &filesOp{kind: filesOpMove, src: files.NewLocalFS(t.TempDir()), dst: local, dstDir: home,
		items: []filesItem{{src: target, name: "config.xml"}}})
	if err == nil {
		t.Fatal("a file was moved onto itself")
	}
	wantLocal(t, target, "only copy")
	wantNoTemps(t, local, home)
}

func TestFilesMoveIntoItselfAcrossSidesKeepsTheSource(t *testing.T) {
	// Two values over one tree, as with a container's bind mount.
	c := context.Background()
	mem := files.NewMemFS("radarr-1", "/config")
	mem.Put("/config/app/data/a.txt", []byte("only copy"))
	op := &filesOp{kind: filesOpMove, src: mem, dst: mem.AsRoot(), dstDir: "/config/app/data",
		items: []filesItem{{src: "/config/app", name: "app", isDir: true}}, resolution: []filesResolution{filesProceed}}
	if _, _, err := runFilesOp(c, op, &filesProgress{}, 0); err == nil || !strings.Contains(err.Error(), "into itself") {
		t.Fatalf("err = %v, want the move refused", err)
	}
	if data, err := mem.ReadFile(c, "/config/app/data/a.txt", 100); err != nil || string(data) != "only copy" {
		t.Fatalf("source = %q, %v", data, err)
	}
	wantNoTemps(t, mem, "/config")

	// On disk the copy runs into its own output until the path is too long;
	// the source must survive that too. A long name gets there quickly.
	home, app := t.TempDir(), strings.Repeat("app", 70)
	writeLocal(t, filepath.Join(home, app, "data", "a.txt"), "only copy")
	op = &filesOp{kind: filesOpMove, src: files.NewLocalFS(t.TempDir()), dst: files.NewLocalFS(t.TempDir()), dstDir: filepath.Join(home, app, "data"),
		items: []filesItem{{src: filepath.Join(home, app), name: app, isDir: true}}, resolution: []filesResolution{filesProceed}}
	if _, _, err := runFilesOp(c, op, &filesProgress{}, 0); err == nil {
		t.Fatal("a folder was moved into itself")
	}
	wantLocal(t, filepath.Join(home, app, "data", "a.txt"), "only copy")
	wantNoTemps(t, op.src, home)
}

func TestFilesMoveKeepsASourceItCannotRemove(t *testing.T) {
	c := context.Background()
	for _, step := range []string{"rename", "remove"} {
		mem := files.NewMemFS("radarr-1", "/config")
		mem.Put("/config/a", []byte("data"))
		src := &brokenFS{FS: mem}
		if step == "rename" {
			src.renameErr = func(string, string) error { return fs.ErrPermission }
		} else {
			src.removeErr = func(string) error { return fs.ErrPermission }
		}
		home := t.TempDir()
		local := files.NewLocalFS(t.TempDir())
		op := &filesOp{kind: filesOpMove, src: src, dst: local, dstDir: home,
			items: []filesItem{{src: "/config/a", name: "a"}}, resolution: []filesResolution{filesKeepBoth}}
		writeLocal(t, filepath.Join(home, "a"), "other")
		_, failed, err := runFilesOp(c, op, &filesProgress{}, 0)
		if !files.IsPermission(err) || !strings.Contains(friendlyFilesError(err), "copy is complete") {
			t.Fatalf("%s: err = %v, want a retryable error saying the copy is complete", step, err)
		}
		if !files.Exists(c, mem, "/config/a") {
			t.Fatalf("%s: the source is gone from its own name", step)
		}
		wantNoTemps(t, mem, "/config")
		// The retry removes the source without copying again.
		src.renameErr, src.removeErr = nil, nil
		if _, _, err := runFilesOp(c, op, &filesProgress{}, failed); err != nil {
			t.Fatal(err)
		}
		wantLocal(t, filepath.Join(home, "a copy"), "data")
		if files.Exists(c, local, filepath.Join(home, "a copy 2")) || files.Exists(c, mem, "/config/a") {
			t.Fatalf("%s: the retry copied again or left the source", step)
		}
		wantNoTemps(t, mem, "/config")
	}
}

func TestFilesCopyThroughALinkToItsOwnFolderKeepsTheSource(t *testing.T) {
	for _, kind := range []filesOpKind{filesOpCopy, filesOpMove} {
		model, home, _ := filesModel(t)
		writeLocal(t, filepath.Join(home, "data", "site", "index.html"), "only copy")
		if err := os.Symlink("data", filepath.Join(home, "alias")); err != nil {
			t.Fatal(err)
		}
		local := model.filesUI.panes[filesLeft].fs
		site := filesItem{src: filepath.Join(home, "data", "site"), name: "site", isDir: true}
		model, cmd := model.filesStartOp(&filesOp{kind: kind, src: local, dst: local, dstDir: filepath.Join(home, "alias"), items: []filesItem{site}})
		model = drainAll(t, model, cmd)
		if model.filesUI.conflict == nil || !model.filesUI.conflict.samePath[0] {
			t.Fatalf("copying onto itself through a link wasn't recognized (status %q)", model.status)
		}
		model = filesKey(t, model, runes("o")) // replace isn't possible: keeps both
		if kind == filesOpCopy {
			wantLocal(t, filepath.Join(home, "data", "site", "index.html"), "only copy")
		}
		wantLocal(t, filepath.Join(home, "data", "site copy", "index.html"), "only copy")

		// Into itself through the link is refused.
		writeLocal(t, filepath.Join(home, "data", "site", "sub", "x"), "x")
		model, cmd = model.filesStartOp(&filesOp{kind: kind, src: local, dst: local, dstDir: filepath.Join(home, "alias", "site", "sub"), items: []filesItem{site}})
		model = drainAll(t, model, cmd)
		if !model.statusErr || !strings.Contains(model.status, "into itself") {
			t.Fatalf("status = %q, want it refused", model.status)
		}
	}
}

func TestFilesReplacingAFolderThatHoldsTheSourceKeepsBoth(t *testing.T) {
	model, _, mem := filesModel(t)
	mem.Put("/srv/app/app/main", []byte("inner"))
	model, cmd := model.filesStartOp(&filesOp{kind: filesOpCopy, src: mem, dst: mem, dstDir: "/srv",
		items: []filesItem{{src: "/srv/app/app", name: "app", isDir: true}}})
	model = drainAll(t, model, cmd)
	filesKey(t, model, runes("o"))
	for _, p := range []string{"/srv/app/app/main", "/srv/app copy/main"} {
		if !files.Exists(context.Background(), mem, p) {
			t.Fatalf("%s is missing", p)
		}
	}
}

func TestFilesReplaceRetriesAsRoot(t *testing.T) {
	model, home, mem := filesModel(t)
	c := context.Background()
	mem.SetRequireRoot(true)
	writeLocal(t, filepath.Join(home, "config.xml"), "<New/>")
	model = filesKey(t, model, runes("r"))
	model = filesCursorTo(t, model, filesLeft, "config.xml")
	model = filesKey(t, model, runes("m"))
	model = filesKey(t, model, runes("o"))
	if model.filesUI.retry == nil {
		t.Fatalf("no retry offer (status %q)", model.status)
	}
	if data, _ := mem.ReadFile(c, "/config/config.xml", 100); string(data) != "<Config/>" {
		t.Fatalf("original = %q after a denied replace", data)
	}
	wantLocal(t, filepath.Join(home, "config.xml"), "<New/>")
	model = filesKey(t, model, runes("y"))
	if data, _ := mem.ReadFile(c, "/config/config.xml", 100); string(data) != "<New/>" || model.statusErr {
		t.Fatalf("replaced file = %q (status %q)", data, model.status)
	}
	wantNoTemps(t, mem, "/config")
	if _, err := os.Stat(filepath.Join(home, "config.xml")); err == nil {
		t.Fatal("the move left its source behind")
	}
}

func TestFilesPromptsActWhereTheyWereOpened(t *testing.T) {
	c := context.Background()
	for _, tc := range []struct {
		key  tea.KeyMsg
		want string
		gone string
	}{
		{tea.KeyMsg{Type: tea.KeyF2}, "/config/renamed", "/config/config.xml"},
		{runes("n"), "/config/renamed", "/data/renamed"},
		{runes("N"), "/config/renamed", "/data/renamed"},
	} {
		model, _, mem := filesModel(t)
		mem.Put("/data/config.xml", []byte("other"))
		model = filesCursorTo(t, model, filesRight, "config.xml")
		pending := model.filesNavigate("/data", "")
		model = filesKey(t, model, tc.key)
		// The listing asked for before the prompt opened arrives now.
		model = drainAll(t, model, pending)
		if dir := model.filesUI.panes[filesRight].dir; dir != "/data" {
			t.Fatalf("pane is in %q, want /data", dir)
		}
		model.filesUI.prompt.text = "renamed"
		model = filesKey(t, model, tea.KeyMsg{Type: tea.KeyEnter})
		if !files.Exists(c, mem, tc.want) || files.Exists(c, mem, tc.gone) || !files.Exists(c, mem, "/data/config.xml") {
			t.Fatalf("%v acted in the wrong folder (status %q)", tc.key, model.status)
		}
	}
}
