package files

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/domain"
)

// archiveListLimit caps how much of a directory's archive a tool-less
// listing reads before giving up and marking the listing partial.
const archiveListLimit = 64 << 20

// ContainerFS is a container's filesystem, reached through the Docker API.
//
// The API can copy tar archives in and out and stat one path, which work
// for any container, running or stopped, with or without tools. Listing,
// renaming, deleting and changing permissions have no API, so they run the
// container's own find, stat, mv, rm, chmod and chown (as argument lists,
// never a shell string). A container without them (distroless, or stopped)
// is listed from an archive and can't do those; Caps says so.
//
// Commands run as the container's own user. AsRoot returns a view that
// runs them as root, for the "retry as root" offer after a permission
// error. Copies in and out always run as root inside the daemon.
type ContainerFS struct {
	files   app.ContainerFiles
	id      domain.ResourceID
	label   string
	home    string
	running bool
	user    string // "" = the container's user, "0" = root
	owner   UploadOwner
	probe   *toolProbe
}

// toolProbe is shared by a ContainerFS and its root view.
type toolProbe struct {
	once  sync.Once
	tools map[string]bool
	why   string
}

var (
	_ FS     = (*ContainerFS)(nil)
	_ Rooter = (*ContainerFS)(nil)
)

// NewContainerFS opens ctr's filesystem. home is where the pane starts,
// usually the container's working directory; empty means "/".
func NewContainerFS(files app.ContainerFiles, ctr domain.Container, home string) *ContainerFS {
	if home == "" {
		home = "/"
	}
	return &ContainerFS{
		files: files, id: ctr.ID, label: ctr.DisplayName(),
		home: cleanSlash(home), running: ctr.IsRunning() || ctr.State == domain.StatePaused,
		probe: &toolProbe{},
	}
}

// SetUploadOwner chooses who owns files copied into the container.
func (c *ContainerFS) SetUploadOwner(owner UploadOwner) { c.owner = owner }

// AsRoot returns a view of the same container whose commands run as root.
func (c *ContainerFS) AsRoot() FS {
	root := *c
	root.user = "0"
	return &root
}

func (c *ContainerFS) IsRoot() bool { return c.user == "0" }

func (c *ContainerFS) Label() string { return c.label }
func (c *ContainerFS) Home() string  { return c.home }

func (c *ContainerFS) Join(dir, name string) string { return path.Join(cleanSlash(dir), name) }
func (c *ContainerFS) Parent(p string) string       { return path.Dir(cleanSlash(p)) }
func (c *ContainerFS) Base(p string) string         { return path.Base(cleanSlash(p)) }
func (c *ContainerFS) Clean(p string) string {
	if strings.TrimSpace(p) == "" {
		return c.home
	}
	if !strings.HasPrefix(p, "/") {
		p = path.Join(c.home, p)
	}
	return cleanSlash(p)
}

// RealPath stats each component through the API, so it works without any
// tools in the container.
func (c *ContainerFS) RealPath(ctx context.Context, p string) (string, error) {
	return resolveSlash(p, func(p string) (Entry, error) { return c.Stat(ctx, p) })
}

func cleanSlash(p string) string { return path.Clean("/" + strings.TrimPrefix(p, "/")) }

// toolsNeeded are the commands the browser runs in a container.
var toolsNeeded = []string{"find", "stat", "rm", "mv", "cp", "mkdir", "touch", "du", "chmod", "chown"}

// Prepare finds the container's tools. Call it once, with a timeout,
// before anything asks for Caps; later calls return at once.
func (c *ContainerFS) Prepare(ctx context.Context) { c.detectTools(ctx) }

// detectTools finds which commands the container has, once. It tries a
// single sh probe first and falls back to running each tool, so an image
// with tools but no shell still works.
func (c *ContainerFS) detectTools(ctx context.Context) {
	probe := c.probe
	probe.once.Do(func() {
		probe.tools = map[string]bool{}
		if !c.running {
			probe.why = "the container is stopped: browse and copy only"
			return
		}
		script := "for t in " + strings.Join(toolsNeeded, " ") + "; do command -v $t >/dev/null 2>&1 && echo $t; done"
		result, err := c.exec(ctx, []string{"sh", "-c", script})
		if err == nil && !missingCommand(result) {
			for _, tool := range strings.Fields(string(result.Stdout)) {
				probe.tools[tool] = true
			}
		} else {
			for _, tool := range toolsNeeded {
				check, err := c.exec(ctx, []string{tool, "--help"})
				if err == nil && !missingCommand(check) {
					probe.tools[tool] = true
				}
			}
		}
		if !probe.tools["rm"] || !probe.tools["mv"] {
			probe.why = "this container has no rm/mv: browse and copy only"
		}
	})
}

// missingCommand reports an exec that failed because the command isn't in
// the image (exit 126/127, the shell and runtime convention).
func missingCommand(result app.ExecResult) bool {
	return result.ExitCode == 126 || result.ExitCode == 127
}

func (c *ContainerFS) has(ctx context.Context, tool string) bool {
	c.detectTools(ctx)
	return c.probe.tools[tool]
}

func (c *ContainerFS) Caps() Caps {
	c.detectTools(context.Background())
	tools := c.probe.tools
	return Caps{
		Modify: tools["rm"] && tools["mv"],
		Chmod:  tools["chmod"],
		Chown:  tools["chown"],
		Reason: c.probe.why,
	}
}

func (c *ContainerFS) exec(ctx context.Context, cmd []string) (app.ExecResult, error) {
	return c.files.ExecCapture(ctx, c.id, cmd, app.ExecOptions{User: c.user})
}

// run executes cmd and turns a non-zero exit into an error carrying the
// command's own message, wrapping fs.ErrNotExist or fs.ErrPermission when
// that's what it says.
func (c *ContainerFS) run(ctx context.Context, cmd ...string) (app.ExecResult, error) {
	result, err := c.exec(ctx, cmd)
	if err != nil {
		return result, err
	}
	if result.ExitCode != 0 {
		msg := strings.TrimSpace(string(result.Stderr))
		if msg == "" {
			msg = fmt.Sprintf("exit status %d", result.ExitCode)
		}
		switch {
		case strings.Contains(msg, "No such file"):
			return result, fmt.Errorf("%s: %w", msg, fs.ErrNotExist)
		case strings.Contains(msg, "Permission denied"), strings.Contains(msg, "Operation not permitted"):
			return result, fmt.Errorf("%s: %w", msg, fs.ErrPermission)
		}
		return result, errors.New(msg)
	}
	return result, nil
}

func (c *ContainerFS) List(ctx context.Context, dir string) (Listing, error) {
	dir = cleanSlash(dir)
	if c.has(ctx, "find") && c.has(ctx, "stat") {
		listing, err := c.listWithTools(ctx, dir)
		if err == nil || IsNotExist(err) || IsPermission(err) {
			return listing, err
		}
		// Fall through to the archive: e.g. a busybox find without -exec +.
	}
	archive, err := c.files.CopyFromContainer(ctx, c.id, dir)
	if err != nil {
		return Listing{}, err
	}
	defer archive.Close()
	listing, err := listArchive(archive, archiveListLimit)
	sortEntries(listing.Entries)
	return listing, err
}

// statFormat prints raw mode (hex), size, mtime, numeric and named owner,
// and the path, one line per entry. GNU coreutils and busybox both
// support it.
const statFormat = "%f %s %Y %u %g %U %G %n"

func (c *ContainerFS) listWithTools(ctx context.Context, dir string) (Listing, error) {
	result, err := c.run(ctx, "find", dir, "-mindepth", "1", "-maxdepth", "1", "-exec", "stat", "-c", statFormat, "{}", "+")
	if err != nil {
		return Listing{}, err
	}
	entries := parseStatLines(result.Stdout)
	var links []string
	for _, entry := range entries {
		if entry.Kind == KindSymlink {
			links = append(links, path.Join(dir, entry.Name))
		}
	}
	if len(links) > 0 {
		// Which links point at directories. Dangling links make stat exit
		// non-zero but it still prints the others, so the error is ignored.
		args := append([]string{"stat", "-L", "-c", statFormat}, links...)
		if resolved, err := c.exec(ctx, args); err == nil {
			dirs := map[string]bool{}
			for _, target := range parseStatLines(resolved.Stdout) {
				if target.Kind == KindDir {
					dirs[target.Name] = true
				}
			}
			for i := range entries {
				if entries[i].Kind == KindSymlink && dirs[entries[i].Name] {
					entries[i].LinksToDir = true
				}
			}
		}
	}
	sortEntries(entries)
	return Listing{Entries: entries}, nil
}

// parseStatLines parses statFormat output. A line that doesn't parse (a
// file name containing a newline) is skipped rather than failing the
// whole listing.
func parseStatLines(out []byte) []Entry {
	var entries []Entry
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.SplitN(line, " ", 8)
		if len(fields) != 8 {
			continue
		}
		raw, err1 := strconv.ParseUint(fields[0], 16, 32)
		size, err2 := strconv.ParseInt(fields[1], 10, 64)
		mtime, err3 := strconv.ParseInt(fields[2], 10, 64)
		uid, err4 := strconv.Atoi(fields[3])
		gid, err5 := strconv.Atoi(fields[4])
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil {
			continue
		}
		mode := unixMode(uint32(raw))
		entry := Entry{
			Name: path.Base(fields[7]), Size: size, Mode: mode, Modified: time.Unix(mtime, 0),
			Uid: uid, Gid: gid, Owner: statName(fields[5]), Group: statName(fields[6]),
		}
		entry.Kind = kindOf(mode)
		entries = append(entries, entry)
	}
	return entries
}

// statName drops stat's placeholder for an id with no name.
func statName(name string) string {
	if name == "UNKNOWN" || name == "?" {
		return ""
	}
	return name
}

// unixMode converts a raw st_mode (type bits plus permissions) to a Go
// file mode.
func unixMode(raw uint32) fs.FileMode {
	mode := fs.FileMode(raw & 0o777)
	switch raw & 0o170000 {
	case 0o040000:
		mode |= fs.ModeDir
	case 0o120000:
		mode |= fs.ModeSymlink
	case 0o010000:
		mode |= fs.ModeNamedPipe
	case 0o140000:
		mode |= fs.ModeSocket
	case 0o020000:
		mode |= fs.ModeDevice | fs.ModeCharDevice
	case 0o060000:
		mode |= fs.ModeDevice
	}
	if raw&0o4000 != 0 {
		mode |= fs.ModeSetuid
	}
	if raw&0o2000 != 0 {
		mode |= fs.ModeSetgid
	}
	if raw&0o1000 != 0 {
		mode |= fs.ModeSticky
	}
	return mode
}

func sortEntries(entries []Entry) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
}

func (c *ContainerFS) Stat(ctx context.Context, p string) (Entry, error) {
	stat, err := c.files.StatContainerPath(ctx, c.id, cleanSlash(p))
	if err != nil {
		return Entry{}, err
	}
	entry := Entry{Name: c.Base(p), Size: stat.Size, Mode: stat.Mode, Modified: stat.Mtime, LinkTarget: stat.LinkTarget, Uid: -1, Gid: -1}
	entry.Kind = kindOf(stat.Mode)
	return entry, nil
}

func (c *ContainerFS) exists(ctx context.Context, p string) error {
	if Exists(ctx, c, p) {
		return fmt.Errorf("%s: %w", c.Base(p), ErrExists)
	}
	return nil
}

// Mkdir uses the container's mkdir when it has one, so the directory
// belongs to the user running it; otherwise it copies in an empty
// directory, owned per the upload-owner setting.
func (c *ContainerFS) Mkdir(ctx context.Context, p string) error {
	p = cleanSlash(p)
	if err := c.exists(ctx, p); err != nil {
		return err
	}
	if c.has(ctx, "mkdir") {
		_, err := c.run(ctx, "mkdir", "--", p)
		return err
	}
	return c.Import(ctx, c.Parent(p), singleDirArchive(c.Base(p), 0o755, time.Now()))
}

// CreateFile is like Mkdir: touch when available, otherwise an empty file
// copied in.
func (c *ContainerFS) CreateFile(ctx context.Context, p string) error {
	p = cleanSlash(p)
	if err := c.exists(ctx, p); err != nil {
		return err
	}
	if c.has(ctx, "touch") {
		_, err := c.run(ctx, "touch", "--", p)
		return err
	}
	return c.Import(ctx, c.Parent(p), singleFileArchive(c.Base(p), nil, 0o644, 0, 0, time.Now()))
}

func (c *ContainerFS) Rename(ctx context.Context, from, to string) error {
	if !c.has(ctx, "mv") {
		return fmt.Errorf("rename: %w (%s)", ErrUnsupported, c.probe.why)
	}
	from, to = cleanSlash(from), cleanSlash(to)
	if err := c.exists(ctx, to); err != nil {
		return err
	}
	_, err := c.run(ctx, "mv", "--", from, to)
	return err
}

func (c *ContainerFS) Remove(ctx context.Context, p string) error {
	if !c.has(ctx, "rm") {
		return fmt.Errorf("delete: %w (%s)", ErrUnsupported, c.probe.why)
	}
	p = cleanSlash(p)
	if p == "/" {
		return fmt.Errorf("delete /: %w", ErrRefused)
	}
	_, err := c.run(ctx, "rm", "-rf", "--", p)
	return err
}

// Copy uses cp -a inside the container when it can, which keeps owners and
// never moves the data through this machine; otherwise it round-trips the
// archive, keeping the owners recorded in it.
func (c *ContainerFS) Copy(ctx context.Context, from, to string) error {
	from, to = cleanSlash(from), cleanSlash(to)
	if err := c.exists(ctx, to); err != nil {
		return err
	}
	if c.has(ctx, "cp") {
		_, err := c.run(ctx, "cp", "-a", "--", from, to)
		return err
	}
	archive, err := c.files.CopyFromContainer(ctx, c.id, from)
	if err != nil {
		return err
	}
	defer archive.Close()
	renamed := renameTop(archive, c.Base(from), c.Base(to))
	defer renamed.Close()
	return c.files.CopyToContainer(ctx, c.id, c.Parent(to), renamed, app.CopyOptions{})
}

func (c *ContainerFS) Chmod(ctx context.Context, p string, mode fs.FileMode, recursive bool) error {
	if !c.has(ctx, "chmod") {
		return fmt.Errorf("change permissions: %w (this container has no chmod)", ErrUnsupported)
	}
	args := []string{"chmod"}
	if recursive {
		args = append(args, "-R")
	}
	_, err := c.run(ctx, append(args, OctalMode(mode), "--", cleanSlash(p))...)
	return err
}

func (c *ContainerFS) Chown(ctx context.Context, p, spec string, recursive bool) error {
	if !c.has(ctx, "chown") {
		return fmt.Errorf("change owner: %w (this container has no chown)", ErrUnsupported)
	}
	if !ValidChownSpec(spec) {
		return fmt.Errorf("owner %q: use user, user:group or :group", spec)
	}
	args := []string{"chown"}
	if recursive {
		args = append(args, "-R")
	}
	_, err := c.run(ctx, append(args, spec, "--", cleanSlash(p))...)
	return err
}

func (c *ContainerFS) ReadFile(ctx context.Context, p string, limit int64) ([]byte, error) {
	archive, err := c.files.CopyFromContainer(ctx, c.id, cleanSlash(p))
	if err != nil {
		return nil, err
	}
	defer archive.Close()
	_, data, err := readFirstFile(archive, limit)
	return data, err
}

// WriteFile replaces a file by copying in a one-file archive. For an
// existing file the archive carries that file's own mode and owner (read
// from its archive header), so editing a config owned by the app's user
// doesn't hand it to root. A new file follows the upload-owner setting.
func (c *ContainerFS) WriteFile(ctx context.Context, p string, data []byte) error {
	p = cleanSlash(p)
	archive, err := c.files.CopyFromContainer(ctx, c.id, p)
	if err != nil {
		if !IsNotExist(err) {
			return err
		}
		return c.Import(ctx, c.Parent(p), singleFileArchive(c.Base(p), data, 0o644, 0, 0, time.Now()))
	}
	header, _, readErr := readFirstFile(archive, 0)
	archive.Close()
	if errors.Is(readErr, ErrNotRegular) {
		return fmt.Errorf("%s: %w", c.Base(p), ErrNotRegular)
	}
	if header == nil {
		return readErr
	}
	return c.files.CopyToContainer(ctx, c.id, c.Parent(p),
		singleFileArchive(c.Base(p), data, fs.FileMode(header.Mode), header.Uid, header.Gid, time.Now()), app.CopyOptions{})
}

func (c *ContainerFS) Export(ctx context.Context, p string) (io.ReadCloser, error) {
	return c.files.CopyFromContainer(ctx, c.id, cleanSlash(p))
}

// Import copies an archive in, setting owners per the upload-owner
// setting: the destination folder's owner, the container's user, or root.
func (c *ContainerFS) Import(ctx context.Context, dir string, archive io.Reader) error {
	dir = cleanSlash(dir)
	switch c.owner {
	case OwnerContainerUser:
		return c.files.CopyToContainer(ctx, c.id, dir, archive, app.CopyOptions{ContainerUser: true})
	case OwnerRoot:
		owned := rewriteOwner(archive, 0, 0)
		defer owned.Close()
		return c.files.CopyToContainer(ctx, c.id, dir, owned, app.CopyOptions{})
	default:
		uid, gid := c.dirOwner(ctx, dir)
		owned := rewriteOwner(archive, uid, gid)
		defer owned.Close()
		return c.files.CopyToContainer(ctx, c.id, dir, owned, app.CopyOptions{})
	}
}

// dirOwner is a directory's numeric owner: from stat when the container
// has it, otherwise from the first header of the directory's archive
// (closed straight after). Root when neither works.
func (c *ContainerFS) dirOwner(ctx context.Context, dir string) (int, int) {
	if c.has(ctx, "stat") {
		if result, err := c.run(ctx, "stat", "-c", "%u %g", "--", dir); err == nil {
			fields := strings.Fields(string(result.Stdout))
			if len(fields) == 2 {
				uid, err1 := strconv.Atoi(fields[0])
				gid, err2 := strconv.Atoi(fields[1])
				if err1 == nil && err2 == nil {
					return uid, gid
				}
			}
		}
	}
	archive, err := c.files.CopyFromContainer(ctx, c.id, dir)
	if err != nil {
		return 0, 0
	}
	defer archive.Close()
	if header, err := firstHeader(archive); err == nil {
		return header.Uid, header.Gid
	}
	return 0, 0
}

// Size uses du when the container has it; a single file's size comes from
// stat; otherwise it is unknown (-1) and progress shows bytes without a
// total.
func (c *ContainerFS) Size(ctx context.Context, p string) (int64, error) {
	entry, err := c.Stat(ctx, p)
	if err != nil {
		return -1, err
	}
	if entry.Kind != KindDir {
		return entry.Size, nil
	}
	if !c.has(ctx, "du") {
		return -1, nil
	}
	result, err := c.run(ctx, "du", "-sk", "--", cleanSlash(p))
	if err != nil {
		return -1, nil
	}
	fields := bytes.Fields(result.Stdout)
	if len(fields) == 0 {
		return -1, nil
	}
	kib, err := strconv.ParseInt(string(fields[0]), 10, 64)
	if err != nil {
		return -1, nil
	}
	return kib * 1024, nil
}
