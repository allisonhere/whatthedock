package files

import (
	"archive/tar"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/allisonhere/whatthedock/internal/app"
)

func toolsContainer(t *testing.T, mem *MemFS, extra func(cmd []string) (app.ExecResult, error)) (*ContainerFS, *fakeDocker) {
	t.Helper()
	fake := &fakeDocker{mem: mem, handler: func(cmd []string) (app.ExecResult, error) {
		if cmd[0] == "sh" {
			return ok("find\nstat\nrm\nmv\ncp\nmkdir\ntouch\nchmod\nchown\n")
		}
		if extra != nil {
			return extra(cmd)
		}
		return ok("")
	}}
	return NewContainerFS(fake, runningContainer(), "/"), fake
}

func TestOctalModeRoundTrip(t *testing.T) {
	for _, text := range []string{"644", "0755", "4755", "2775", "1777", "0600"} {
		mode, valid := ParseOctalMode(text)
		if !valid {
			t.Fatalf("%q rejected", text)
		}
		want := text
		if len(want) == 3 {
			want = "0" + want
		}
		if got := OctalMode(mode); got != want {
			t.Fatalf("%q round-trips to %q", text, got)
		}
	}
	for _, bad := range []string{"", "64", "888", "75555", "rwx", "-755"} {
		if _, valid := ParseOctalMode(bad); valid {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestValidChownSpec(t *testing.T) {
	for _, good := range []string{"1000:1000", "abc:abc", "abc", ":users", "www-data:www-data", "a.b_c"} {
		if !ValidChownSpec(good) {
			t.Fatalf("%q rejected", good)
		}
	}
	for _, bad := range []string{"", ":", "-R", "--reference=/etc", "a:b:c", "a b", "a;rm", "$(id)"} {
		if ValidChownSpec(bad) {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestContainerChmodAndChownRunArgumentLists(t *testing.T) {
	cfs, fake := toolsContainer(t, NewMemFS("web", "/"), nil)
	c := ctx(t)
	if err := cfs.Chmod(c, "/srv/a b", 0o640, false); err != nil {
		t.Fatal(err)
	}
	if err := cfs.Chmod(c, "/srv", fs.ModeSetgid|0o775, true); err != nil {
		t.Fatal(err)
	}
	if err := cfs.Chown(c, "/srv", "abc:abc", true); err != nil {
		t.Fatal(err)
	}
	if err := cfs.Chown(c, "/srv", "--reference=/etc/shadow", false); err == nil {
		t.Fatal("an option-looking owner spec was passed to chown")
	}
	var got []string
	for _, cmd := range fake.execs[1:] {
		got = append(got, fmt.Sprintf("%q", cmd))
	}
	want := []string{
		`["chmod" "0640" "--" "/srv/a b"]`,
		`["chmod" "-R" "2775" "--" "/srv"]`,
		`["chown" "-R" "abc:abc" "--" "/srv"]`,
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("execs = %v\nwant    %v", got, want)
	}
	if caps := cfs.Caps(); !caps.Chmod || !caps.Chown {
		t.Fatalf("caps = %+v, want chmod and chown", caps)
	}
}

func TestContainerWithoutChownSaysSo(t *testing.T) {
	fake := &fakeDocker{mem: NewMemFS("web", "/"), handler: func(cmd []string) (app.ExecResult, error) {
		if cmd[0] == "sh" {
			return ok("rm\nmv\n")
		}
		return ok("")
	}}
	cfs := NewContainerFS(fake, runningContainer(), "/")
	if err := cfs.Chown(ctx(t), "/x", "abc", false); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("chown err = %v, want ErrUnsupported", err)
	}
	if caps := cfs.Caps(); caps.Chown || caps.Chmod {
		t.Fatalf("caps = %+v, want neither", caps)
	}
}

func TestPermissionDeniedIsRecognisedAndRetryRunsAsRoot(t *testing.T) {
	cfs, fake := toolsContainer(t, NewMemFS("web", "/"), func(cmd []string) (app.ExecResult, error) {
		return app.ExecResult{ExitCode: 1, Stderr: []byte("rm: can't remove '/srv/x': Permission denied")}, nil
	})
	c := ctx(t)
	err := cfs.Remove(c, "/srv/x")
	if !IsPermission(err) {
		t.Fatalf("err = %v, want a permission error", err)
	}
	root, swapped := AsRoot(cfs)
	if !swapped || !root.(Rooter).IsRoot() {
		t.Fatal("AsRoot didn't give a root view")
	}
	_ = root.Remove(c, "/srv/x")
	if last := fake.users[len(fake.users)-1]; last != "0" {
		t.Fatalf("retry ran as %q, want root (0)", last)
	}
	if fake.users[1] != "" {
		t.Fatalf("first try ran as %q, want the container's own user", fake.users[1])
	}
	probes := 0
	for _, cmd := range fake.execs {
		if cmd[0] == "sh" {
			probes++
		}
	}
	if probes != 1 {
		t.Fatalf("tool probe ran %d times, want once (shared with the root view)", probes)
	}
	if _, again := AsRoot(root); again {
		t.Fatal("AsRoot of a root view should do nothing")
	}
	if _, local := AsRoot(NewLocalFS(t.TempDir())); local {
		t.Fatal("this machine has no root view")
	}
}

func uploadHeaders(t *testing.T, owner UploadOwner, dirOwner string) (*fakeDocker, []*tar.Header) {
	t.Helper()
	mem := NewMemFS("web", "/")
	mem.MkdirAll("/config")
	cfs, fake := toolsContainer(t, mem, func(cmd []string) (app.ExecResult, error) {
		if cmd[0] == "stat" && cmd[2] == "%u %g" {
			return ok(dirOwner)
		}
		return ok("")
	})
	cfs.SetUploadOwner(owner)
	archive := singleFileArchive("app.conf", []byte("x"), 0o640, 501, 20, time.Now())
	if err := cfs.Import(ctx(t), "/config", archive); err != nil {
		t.Fatal(err)
	}
	return fake, fake.imported
}

func TestUploadOwnerChoices(t *testing.T) {
	fake, headers := uploadHeaders(t, OwnerFolder, "1000 1001\n")
	if h := headers[0]; h.Uid != 1000 || h.Gid != 1001 || fake.copyOpts[0].ContainerUser {
		t.Fatalf("folder owner: uid/gid %d/%d opts %+v, want 1000/1001 from the folder", h.Uid, h.Gid, fake.copyOpts[0])
	}
	if headers[0].Mode&0o777 != 0o640 {
		t.Fatalf("folder owner changed the mode to %o", headers[0].Mode)
	}
	fake, headers = uploadHeaders(t, OwnerRoot, "1000 1000\n")
	if h := headers[0]; h.Uid != 0 || h.Gid != 0 || fake.copyOpts[0].ContainerUser {
		t.Fatalf("root: uid/gid %d/%d, want 0/0", h.Uid, h.Gid)
	}
	fake, _ = uploadHeaders(t, OwnerContainerUser, "1000 1000\n")
	if !fake.copyOpts[0].ContainerUser {
		t.Fatal("container user: Docker's copy option wasn't set")
	}
	if ParseUploadOwner("root") != OwnerRoot || ParseUploadOwner("container user") != OwnerContainerUser || ParseUploadOwner("") != OwnerFolder {
		t.Fatal("ParseUploadOwner mismatch")
	}
	for _, o := range []UploadOwner{OwnerFolder, OwnerContainerUser, OwnerRoot} {
		if ParseUploadOwner(o.String()) != o {
			t.Fatalf("%v doesn't round-trip", o)
		}
	}
}

func TestUploadOwnerFallsBackToTheFolderArchiveWithoutStat(t *testing.T) {
	mem := NewMemFS("web", "/")
	mem.MkdirAll("/config")
	mem.SetOwner("/config", 911, 912)
	fake := &fakeDocker{mem: mem, handler: func([]string) (app.ExecResult, error) { return missing() }}
	cfs := NewContainerFS(fake, runningContainer(), "/")
	if err := cfs.Import(ctx(t), "/config", singleFileArchive("a", nil, 0o644, 0, 0, time.Now())); err != nil {
		t.Fatal(err)
	}
	if h := fake.imported[0]; h.Uid != 911 || h.Gid != 912 {
		t.Fatalf("uid/gid = %d/%d, want the folder's 911/912 read from its archive", h.Uid, h.Gid)
	}
}

func TestLocalChmodAndOwner(t *testing.T) {
	home := t.TempDir()
	local := NewLocalFS(home)
	c := ctx(t)
	dir := filepath.Join(home, "d")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "sub", "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := local.Chmod(c, dir, 0o700, true); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(file); info.Mode().Perm() != 0o700 {
		t.Fatalf("recursive chmod left %v", info.Mode())
	}
	if err := local.Chown(c, file, "root", false); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("local chown err = %v, want ErrUnsupported", err)
	}
	entry, err := local.Stat(c, file)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && (!entry.OwnerKnown() || entry.Uid != os.Getuid()) {
		t.Fatalf("entry owner = %d (%q), want this user %d", entry.Uid, entry.OwnerLabel(), os.Getuid())
	}
}

func TestMemFSRequireRootAndChown(t *testing.T) {
	mem := NewMemFS("web", "/")
	mem.AddUser(1000, "abc")
	mem.Put("/srv/a", nil)
	mem.SetRequireRoot(true)
	c := ctx(t)
	if err := mem.Chown(c, "/srv/a", "abc:abc", false); !IsPermission(err) {
		t.Fatalf("non-root chown err = %v, want permission denied", err)
	}
	root, _ := AsRoot(mem)
	if err := root.Chown(c, "/srv", "abc:abc", true); err != nil {
		t.Fatal(err)
	}
	if err := root.Chmod(c, "/srv/a", 0o600, false); err != nil {
		t.Fatal(err)
	}
	entry, _ := mem.Stat(c, "/srv/a")
	if entry.OwnerLabel() != "abc:abc" || entry.Mode.Perm() != 0o600 {
		t.Fatalf("entry = %q %v", entry.OwnerLabel(), entry.Mode)
	}
	if err := root.Chown(c, "/srv/a", "nobody", false); err == nil {
		t.Fatal("unknown user accepted")
	}
}
