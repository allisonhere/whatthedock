package files

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"testing"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/domain"
)

// fakeDocker stands in for the Docker API: archives and stat go to a
// MemFS, and exec calls are answered by handler and recorded.
type fakeDocker struct {
	mem     *MemFS
	handler func(cmd []string) (app.ExecResult, error)
	execs   [][]string
	users   []string
	// imported records the headers of each archive copied in, and
	// copyOpts the options of each copy.
	imported []*tar.Header
	copyOpts []app.CopyOptions
}

func (f *fakeDocker) ExecCapture(_ context.Context, _ domain.ResourceID, cmd []string, opts app.ExecOptions) (app.ExecResult, error) {
	f.execs = append(f.execs, cmd)
	f.users = append(f.users, opts.User)
	return f.handler(cmd)
}

func (f *fakeDocker) StatContainerPath(c context.Context, _ domain.ResourceID, p string) (app.PathStat, error) {
	entry, err := f.mem.Stat(c, p)
	if err != nil {
		return app.PathStat{}, err
	}
	return app.PathStat{Name: entry.Name, Size: entry.Size, Mode: entry.Mode, Mtime: entry.Modified, LinkTarget: entry.LinkTarget}, nil
}

func (f *fakeDocker) CopyFromContainer(c context.Context, _ domain.ResourceID, p string) (io.ReadCloser, error) {
	return f.mem.Export(c, p)
}

func (f *fakeDocker) CopyToContainer(c context.Context, _ domain.ResourceID, dir string, archive io.Reader, opts app.CopyOptions) error {
	f.copyOpts = append(f.copyOpts, opts)
	reader, writer := io.Pipe()
	go func() {
		tr := tar.NewReader(archive)
		tw := tar.NewWriter(writer)
		for {
			h, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				writer.CloseWithError(err)
				return
			}
			copied := *h
			f.imported = append(f.imported, &copied)
			_ = tw.WriteHeader(h)
			_, _ = io.Copy(tw, tr)
		}
		writer.CloseWithError(tw.Close())
	}()
	return f.mem.Import(c, dir, reader)
}

func ok(stdout string) (app.ExecResult, error) { return app.ExecResult{Stdout: []byte(stdout)}, nil }
func missing() (app.ExecResult, error) {
	return app.ExecResult{ExitCode: 127, Stderr: []byte("executable file not found")}, nil
}

func runningContainer() domain.Container {
	return domain.Container{ID: domain.ResourceID{ID: "c1"}, Name: "web", State: domain.StateRunning}
}

func TestParseStatLinesGNUAndBusybox(t *testing.T) {
	out := "41ed 4096 1700000000 1000 1000 abc abc /config/logs\n" +
		"81a4 4171 1700000100 1000 1000 abc abc /config/config.xml\n" +
		"a1ff 11 1700000200 0 0 root root /config/current\n" +
		"81a4 0 1700000300 4242 4242 UNKNOWN UNKNOWN /config/name with spaces.txt\n" +
		"garbage line\n"
	entries := parseStatLines([]byte(out))
	if len(entries) != 4 {
		t.Fatalf("entries = %+v, want 4 (the garbage line skipped)", entries)
	}
	if entries[0].Name != "logs" || entries[0].Kind != KindDir || entries[0].Mode.Perm() != 0o755 {
		t.Fatalf("dir = %+v", entries[0])
	}
	if entries[1].Kind != KindFile || entries[1].Size != 4171 || entries[1].Modified.Unix() != 1700000100 {
		t.Fatalf("file = %+v", entries[1])
	}
	if entries[2].Kind != KindSymlink {
		t.Fatalf("link = %+v", entries[2])
	}
	if entries[3].Name != "name with spaces.txt" {
		t.Fatalf("name with spaces = %q", entries[3].Name)
	}
	if entries[0].OwnerLabel() != "abc:abc" || entries[3].OwnerLabel() != "4242:4242" {
		t.Fatalf("owners = %q / %q, want names where known, numbers otherwise", entries[0].OwnerLabel(), entries[3].OwnerLabel())
	}
	if mode := unixMode(0o104755); mode&fs.ModeSetuid == 0 || mode.Perm() != 0o755 {
		t.Fatalf("setuid mode = %v", mode)
	}
}

func TestContainerFSDetectsToolsThroughSh(t *testing.T) {
	fake := &fakeDocker{mem: NewMemFS("web", "/"), handler: func(cmd []string) (app.ExecResult, error) {
		if cmd[0] == "sh" {
			return ok("find\nstat\nrm\nmv\ncp\n")
		}
		return ok("")
	}}
	cfs := NewContainerFS(fake, runningContainer(), "/")
	cfs.Prepare(ctx(t))
	if caps := cfs.Caps(); !caps.Modify {
		t.Fatalf("caps = %+v, want Modify", caps)
	}
	if !cfs.has(ctx(t), "cp") || cfs.has(ctx(t), "du") {
		t.Fatalf("tools = %v", cfs.probe.tools)
	}
	if len(fake.execs) != 1 {
		t.Fatalf("execs = %v, want a single sh probe", fake.execs)
	}
}

func TestContainerFSProbesEachToolWithoutSh(t *testing.T) {
	fake := &fakeDocker{mem: NewMemFS("web", "/"), handler: func(cmd []string) (app.ExecResult, error) {
		switch cmd[0] {
		case "sh", "mv":
			return missing()
		}
		return app.ExecResult{ExitCode: 1}, nil // present, --help just complained
	}}
	cfs := NewContainerFS(fake, runningContainer(), "/")
	cfs.Prepare(ctx(t))
	caps := cfs.Caps()
	if caps.Modify || !strings.Contains(caps.Reason, "no rm/mv") {
		t.Fatalf("caps = %+v, want no Modify because mv is missing", caps)
	}
	if !cfs.probe.tools["rm"] || cfs.probe.tools["mv"] {
		t.Fatalf("tools = %v", cfs.probe.tools)
	}
}

func TestContainerFSListsWithFindAndResolvesDirectoryLinks(t *testing.T) {
	fake := &fakeDocker{mem: NewMemFS("web", "/"), handler: func(cmd []string) (app.ExecResult, error) {
		switch {
		case cmd[0] == "sh":
			return ok("find\nstat\nrm\nmv\n")
		case cmd[0] == "find":
			if cmd[1] != "/config" {
				return app.ExecResult{ExitCode: 1, Stderr: []byte("find: /x: No such file or directory")}, nil
			}
			return ok("81a4 10 1700000000 0 0 root root /config/b.xml\n41ed 4096 1700000000 0 0 root root /config/a\na1ff 4 1700000000 0 0 root root /config/logs\n")
		case cmd[0] == "stat" && cmd[1] == "-L":
			return ok("41ed 4096 1700000000 0 0 root root /config/logs\n")
		}
		return ok("")
	}}
	cfs := NewContainerFS(fake, runningContainer(), "/config")
	listing, err := cfs.List(ctx(t), "/config")
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Entries) != 3 || listing.Entries[0].Name != "a" || listing.Partial {
		t.Fatalf("listing = %+v, want 3 sorted entries", listing)
	}
	if links := listing.Entries[2]; links.Name != "logs" || !links.Openable() {
		t.Fatalf("logs link = %+v, want openable", links)
	}
	if _, err := cfs.List(ctx(t), "/missing"); !IsNotExist(err) {
		t.Fatalf("missing dir err = %v, want not-exist", err)
	}
}

func TestContainerFSWithoutToolsListsFromTheArchiveAndRefusesChanges(t *testing.T) {
	mem := NewMemFS("web", "/")
	mem.Put("/app/main", []byte("binary"))
	mem.MkdirAll("/app/static/css")
	fake := &fakeDocker{mem: mem, handler: func([]string) (app.ExecResult, error) { return missing() }}
	cfs := NewContainerFS(fake, runningContainer(), "/app")
	c := ctx(t)
	listing, err := cfs.List(c, "/app")
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Entries) != 2 || listing.Entries[0].Name != "main" || listing.Entries[1].Name != "static" || !listing.Entries[1].IsDir() {
		t.Fatalf("archive listing = %+v, want only the direct children", listing.Entries)
	}
	if err := cfs.Remove(c, "/app/main"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("remove err = %v, want ErrUnsupported", err)
	}
	if err := cfs.Rename(c, "/app/main", "/app/x"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("rename err = %v, want ErrUnsupported", err)
	}
	// Creating still works, through the archive API.
	if err := cfs.Mkdir(c, "/app/new"); err != nil {
		t.Fatal(err)
	}
	if err := cfs.CreateFile(c, "/app/new/empty"); err != nil {
		t.Fatal(err)
	}
	if err := cfs.Mkdir(c, "/app/new"); !errors.Is(err, ErrExists) {
		t.Fatalf("second mkdir err = %v, want ErrExists", err)
	}
	if !Exists(c, mem, "/app/new/empty") {
		t.Fatal("new file was not created")
	}
	// Copy within the container falls back to an archive round trip.
	if err := cfs.Copy(c, "/app/static", "/app/static2"); err != nil {
		t.Fatal(err)
	}
	if !Exists(c, mem, "/app/static2/css") {
		t.Fatal("archive copy didn't copy the tree")
	}
}

func TestContainerFSStoppedContainerRunsNoCommands(t *testing.T) {
	mem := NewMemFS("web", "/")
	mem.Put("/data/a", []byte("x"))
	fake := &fakeDocker{mem: mem, handler: func(cmd []string) (app.ExecResult, error) {
		return app.ExecResult{}, fmt.Errorf("container is not running")
	}}
	stopped := runningContainer()
	stopped.State = domain.StateStopped
	cfs := NewContainerFS(fake, stopped, "/data")
	listing, err := cfs.List(ctx(t), "/data")
	if err != nil || len(listing.Entries) != 1 {
		t.Fatalf("listing = %+v, %v", listing, err)
	}
	if len(fake.execs) != 0 {
		t.Fatalf("execs = %v, want none for a stopped container", fake.execs)
	}
	if caps := cfs.Caps(); caps.Modify || !strings.Contains(caps.Reason, "stopped") {
		t.Fatalf("caps = %+v", caps)
	}
}

func TestContainerFSRunsArgumentListsAndRefusesRoot(t *testing.T) {
	mem := NewMemFS("web", "/")
	mem.Put("/srv/a b.txt", []byte("x"))
	fake := &fakeDocker{mem: mem, handler: func(cmd []string) (app.ExecResult, error) {
		if cmd[0] == "sh" {
			return ok("find\nstat\nrm\nmv\ncp\nmkdir\ntouch\n")
		}
		return ok("")
	}}
	cfs := NewContainerFS(fake, runningContainer(), "/srv")
	c := ctx(t)
	if err := cfs.Rename(c, "/srv/a b.txt", "/srv/c d.txt"); err != nil {
		t.Fatal(err)
	}
	if err := cfs.Remove(c, "/srv/c d.txt"); err != nil {
		t.Fatal(err)
	}
	if err := cfs.Remove(c, "/"); !errors.Is(err, ErrRefused) {
		t.Fatalf("remove / err = %v, want ErrRefused", err)
	}
	var got []string
	for _, cmd := range fake.execs[1:] {
		got = append(got, fmt.Sprintf("%q", cmd))
	}
	want := []string{`["mv" "--" "/srv/a b.txt" "/srv/c d.txt"]`, `["rm" "-rf" "--" "/srv/c d.txt"]`}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("execs = %v, want %v", got, want)
	}
}

func TestContainerFSWriteFileKeepsOwnerAndMode(t *testing.T) {
	mem := NewMemFS("web", "/")
	fake := &fakeDocker{mem: mem, handler: func([]string) (app.ExecResult, error) { return missing() }}
	c := ctx(t)
	// An existing file with mode 0600. MemFS doesn't keep owners, so the
	// wrapper reports uid 1000 on exported headers, as Docker would.
	if err := mem.Import(c, "/", singleFileArchive("app.conf", []byte("old"), 0o600, 0, 0, mem.nodes["/"].mtime)); err != nil {
		t.Fatal(err)
	}
	cfs := NewContainerFS(&ownerFake{fakeDocker: fake, uid: 1000}, runningContainer(), "/")
	if err := cfs.WriteFile(c, "/app.conf", []byte("new")); err != nil {
		t.Fatal(err)
	}
	last := fake.imported[len(fake.imported)-1]
	if last.Uid != 1000 || last.Gid != 1000 || last.Mode&0o777 != 0o600 {
		t.Fatalf("written header uid/gid/mode = %d/%d/%o, want 1000/1000/600", last.Uid, last.Gid, last.Mode)
	}
	if data, _ := mem.ReadFile(c, "/app.conf", 100); string(data) != "new" {
		t.Fatalf("contents = %q", data)
	}
}

// ownerFake reports uid/gid on exported headers, as Docker does.
type ownerFake struct {
	*fakeDocker
	uid int
}

func (o *ownerFake) CopyFromContainer(c context.Context, id domain.ResourceID, p string) (io.ReadCloser, error) {
	src, err := o.fakeDocker.CopyFromContainer(c, id, p)
	if err != nil {
		return nil, err
	}
	reader, writer := io.Pipe()
	go func() {
		tr := tar.NewReader(src)
		tw := tar.NewWriter(writer)
		for {
			h, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				writer.CloseWithError(err)
				return
			}
			h.Uid, h.Gid = o.uid, o.uid
			_ = tw.WriteHeader(h)
			_, _ = io.Copy(tw, tr)
		}
		writer.CloseWithError(tw.Close())
	}()
	return reader, nil
}
