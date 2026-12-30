package files

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func ctx(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return c
}

type tarEntry struct {
	name, link string
	typ        byte
	data       string
}

func makeTar(t *testing.T, entries ...tarEntry) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		header := &tar.Header{Name: e.name, Typeflag: e.typ, Linkname: e.link, Mode: 0o644, Size: int64(len(e.data))}
		if e.typ == tar.TypeDir {
			header.Mode, header.Size = 0o755, 0
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if e.typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.data)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

func TestExtractRefusesEntriesOutsideTheDestination(t *testing.T) {
	for _, name := range []string{"../evil", "/etc/evil", "a/../../evil"} {
		root := t.TempDir()
		err := extractTo(ctx(t), root, makeTar(t, tarEntry{name: name, typ: tar.TypeReg, data: "x"}))
		if err == nil {
			t.Fatalf("%q: extract succeeded, want it refused", name)
		}
		if _, statErr := os.Stat(filepath.Join(filepath.Dir(root), "evil")); statErr == nil {
			t.Fatalf("%q: a file was written outside the destination", name)
		}
	}
}

func TestExtractKeepsABackslashInAFileName(t *testing.T) {
	if filepath.Separator == '\\' {
		t.Skip("a backslash separates paths here")
	}
	root := t.TempDir()
	archive := makeTar(t,
		tarEntry{name: "logs/", typ: tar.TypeDir},
		tarEntry{name: "logs/old.txt", typ: tar.TypeReg, data: "nested"},
		tarEntry{name: `logs\old.txt`, typ: tar.TypeReg, data: "literal"},
	)
	if err := extractTo(ctx(t), root, archive); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"logs/old.txt": "nested", `logs\old.txt`: "literal"} {
		if data, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(data) != want {
			t.Fatalf("%s = %q, %v, want %q", name, data, err, want)
		}
	}
	for _, name := range []string{`logs\old.txt`, `..\evil`, `C:\evil`} {
		if got, err := cleanArchiveNameFor(name, '\\'); err == nil {
			t.Fatalf("%q became %q where a backslash separates paths, want it refused", name, got)
		}
	}
}

func TestRealPathResolvesLinkedFolders(t *testing.T) {
	c := ctx(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "data", "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("data", filepath.Join(home, "alias")); err != nil {
		t.Fatal(err)
	}
	mem := NewMemFS("web", "/")
	mem.MkdirAll("/srv/data/logs")
	mem.Symlink("data", "/srv/alias")
	mem.Symlink("/srv/alias", "/top")
	mem.Symlink("/loop", "/loop")
	container, _ := toolsContainer(t, mem, nil)
	for _, tc := range []struct {
		fs      FS
		p, want string
	}{
		{NewLocalFS(home), filepath.Join(home, "alias", "logs"), filepath.Join(home, "data", "logs")},
		{mem, "/srv/data/logs", "/srv/data/logs"},
		{mem, "/top/logs", "/srv/data/logs"},
		{container, "/top/logs", "/srv/data/logs"},
		{container, "/", "/"},
	} {
		if got, err := tc.fs.RealPath(c, tc.p); err != nil || got != tc.want {
			t.Fatalf("%T %s = %q, %v, want %q", tc.fs, tc.p, got, err, tc.want)
		}
	}
	if _, err := mem.RealPath(c, "/loop"); err == nil {
		t.Fatal("a symlink loop resolved")
	}
	if _, err := mem.RealPath(c, "/missing"); !IsNotExist(err) {
		t.Fatalf("missing path err = %v, want not-exist", err)
	}
}

func TestExtractNeverWritesThroughASymlink(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	archive := makeTar(t,
		tarEntry{name: "link", typ: tar.TypeSymlink, link: outside},
		tarEntry{name: "link/planted", typ: tar.TypeReg, data: "x"},
	)
	if err := extractTo(ctx(t), root, archive); err == nil {
		t.Fatal("extract wrote through a symlink it had just created")
	}
	if _, err := os.Stat(filepath.Join(outside, "planted")); err == nil {
		t.Fatal("file landed outside the destination through the symlink")
	}

	// An existing symlink at a file's target is replaced, not followed.
	root2 := t.TempDir()
	victim := filepath.Join(outside, "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(root2, "file")); err != nil {
		t.Fatal(err)
	}
	if err := extractTo(ctx(t), root2, makeTar(t, tarEntry{name: "file", typ: tar.TypeReg, data: "new"})); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(victim); string(data) != "keep" {
		t.Fatalf("symlink target was overwritten: %q", data)
	}
}

func TestExtractRefusesHardLinksOutsideTheDestination(t *testing.T) {
	err := extractTo(ctx(t), t.TempDir(), makeTar(t, tarEntry{name: "h", typ: tar.TypeLink, link: "../../etc/passwd"}))
	if err == nil {
		t.Fatal("hard link outside the destination was allowed")
	}
}

func TestRenameTopRewritesTheWholeTree(t *testing.T) {
	src := makeTar(t,
		tarEntry{name: "config/", typ: tar.TypeDir},
		tarEntry{name: "config/a.txt", typ: tar.TypeReg, data: "a"},
		tarEntry{name: "config-other.txt", typ: tar.TypeReg, data: "b"},
		tarEntry{name: "config/h", typ: tar.TypeLink, link: "config/a.txt"},
	)
	tr := tar.NewReader(renameTop(src, "config", "config copy"))
	var names, links []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
		if h.Linkname != "" {
			links = append(links, h.Linkname)
		}
	}
	want := "config copy/ config copy/a.txt config-other.txt config copy/h"
	if got := strings.Join(names, " "); got != want {
		t.Fatalf("names = %q, want %q (a sibling sharing the prefix must not be renamed)", got, want)
	}
	if len(links) != 1 || links[0] != "config copy/a.txt" {
		t.Fatalf("hard link = %v", links)
	}
}

func TestLocalFSBasicOperations(t *testing.T) {
	c := ctx(t)
	home := t.TempDir()
	local := NewLocalFS(home)
	dir := local.Join(home, "dir")
	if err := local.Mkdir(c, dir); err != nil {
		t.Fatal(err)
	}
	if err := local.Mkdir(c, dir); !errors.Is(err, ErrExists) {
		t.Fatalf("second mkdir err = %v, want ErrExists", err)
	}
	file := local.Join(dir, "a.txt")
	if err := local.CreateFile(c, file); err != nil {
		t.Fatal(err)
	}
	if err := local.CreateFile(c, file); !errors.Is(err, ErrExists) {
		t.Fatalf("second create err = %v, want ErrExists", err)
	}
	if err := local.WriteFile(c, file, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if data, err := local.ReadFile(c, file, 100); err != nil || string(data) != "hello" {
		t.Fatalf("read = %q, %v", data, err)
	}
	if _, err := local.ReadFile(c, file, 3); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("read over limit err = %v, want ErrTooLarge", err)
	}
	if _, err := local.ReadFile(c, dir, 100); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("read dir err = %v, want ErrNotRegular", err)
	}
	if err := local.Copy(c, dir, local.Join(home, "dir2")); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(home, "dir2", "a.txt")); string(data) != "hello" {
		t.Fatalf("copy contents = %q", data)
	}
	if err := local.Rename(c, local.Join(home, "dir2"), dir); !errors.Is(err, ErrExists) {
		t.Fatalf("rename onto existing err = %v, want ErrExists", err)
	}
	if err := local.Rename(c, local.Join(home, "dir2"), local.Join(home, "dir3")); err != nil {
		t.Fatal(err)
	}
	if size, err := local.Size(c, dir); err != nil || size != 5 {
		t.Fatalf("size = %d, %v", size, err)
	}
	listing, err := local.List(c, home)
	if err != nil || len(listing.Entries) != 2 || listing.Entries[0].Name != "dir" || !listing.Entries[0].IsDir() {
		t.Fatalf("listing = %+v, %v", listing, err)
	}
	if err := local.Remove(c, local.Join(home, "dir3")); err != nil {
		t.Fatal(err)
	}
	for _, refused := range []string{"/", home} {
		if err := local.Remove(c, refused); !errors.Is(err, ErrRefused) {
			t.Fatalf("remove %q err = %v, want ErrRefused", refused, err)
		}
	}
}

func TestLocalFSListsSymlinksToDirectoriesAsOpenable(t *testing.T) {
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "real"), filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	listing, err := NewLocalFS(home).List(ctx(t), home)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range listing.Entries {
		if e.Name == "link" && (e.Kind != KindSymlink || !e.Openable()) {
			t.Fatalf("link entry = %+v, want an openable symlink", e)
		}
	}
}

func TestTransferBetweenLocalAndMemoryBothWays(t *testing.T) {
	c := ctx(t)
	home := t.TempDir()
	local := NewLocalFS(home)
	if err := os.MkdirAll(filepath.Join(home, "site", "css"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "site", "index.html"), []byte("<h1>hi</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "site", "css", "a.css"), []byte("body{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	mem := NewMemFS("demo", "/srv")
	mem.MkdirAll("/srv")

	var last Progress
	if err := Transfer(c, local, filepath.Join(home, "site"), mem, "/srv", "site", func(p Progress) { last = p }); err != nil {
		t.Fatal(err)
	}
	if data, err := mem.ReadFile(c, "/srv/site/css/a.css", 100); err != nil || string(data) != "body{}" {
		t.Fatalf("uploaded file = %q, %v", data, err)
	}
	if last.Total != 17 || last.Done != 17 {
		t.Fatalf("final progress = %+v, want 17/17", last)
	}

	// Back the other way, under a new name.
	if err := Transfer(c, mem, "/srv/site", local, home, "site copy", nil); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(home, "site copy", "index.html")); string(data) != "<h1>hi</h1>" {
		t.Fatalf("downloaded file = %q", data)
	}
	if info, _ := os.Stat(filepath.Join(home, "site copy", "css", "a.css")); info == nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("download lost the file mode: %v", info)
	}
}

func TestTransferStopsWhenCancelled(t *testing.T) {
	mem := NewMemFS("demo", "/")
	mem.Put("/big", bytes.Repeat([]byte("x"), 1<<20))
	c, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Transfer(c, mem, "/big", NewLocalFS(t.TempDir()), t.TempDir(), "big", nil); err == nil {
		t.Fatal("cancelled transfer reported success")
	}
}

func TestKeepBothName(t *testing.T) {
	mem := NewMemFS("demo", "/")
	mem.Put("/notes.txt", nil)
	mem.Put("/notes copy.txt", nil)
	mem.MkdirAll("/.env")
	c := ctx(t)
	if got := KeepBothName(c, mem, "/", "notes.txt"); got != "notes copy 2.txt" {
		t.Fatalf("got %q", got)
	}
	if got := KeepBothName(c, mem, "/", ".env"); got != ".env copy" {
		t.Fatalf("dotfile got %q", got)
	}
}

func TestMemFSHonoursCaps(t *testing.T) {
	mem := NewMemFS("demo", "/")
	mem.Put("/a", nil)
	mem.SetCaps(Caps{Reason: "no tools"})
	c := ctx(t)
	if err := mem.Remove(c, "/a"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("remove err = %v, want ErrUnsupported", err)
	}
	if err := mem.Rename(c, "/a", "/b"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("rename err = %v, want ErrUnsupported", err)
	}
	if !IsNotExist(func() error { _, err := mem.Stat(c, "/missing"); return err }()) {
		t.Fatal("missing path isn't reported as not existing")
	}
	_ = fs.ModePerm
}
