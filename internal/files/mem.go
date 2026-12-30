package files

import (
	"archive/tar"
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
)

// MemFS is an in-memory, slash-separated filesystem. Demo mode uses it as
// a container's filesystem, and the UI tests use it so they don't need a
// Docker daemon. Its Caps can be set to imitate a container with no tools,
// and SetRequireRoot makes changes fail with "permission denied" unless
// made through AsRoot, to imitate a container running as a non-root user.
type MemFS struct {
	*memState
	root bool
}

type memState struct {
	mu          sync.Mutex
	label       string
	home        string
	caps        Caps
	requireRoot bool
	users       map[int]string
	groups      map[int]string
	nodes       map[string]*memNode
}

type memNode struct {
	kind     Kind
	data     []byte
	mode     fs.FileMode
	mtime    time.Time
	link     string
	uid, gid int
}

var (
	_ FS     = (*MemFS)(nil)
	_ Rooter = (*MemFS)(nil)
)

// NewMemFS returns a filesystem holding only "/". Seed it with MkdirAll
// and Put.
func NewMemFS(label, home string) *MemFS {
	if home == "" {
		home = "/"
	}
	return &MemFS{memState: &memState{
		label: label, home: cleanSlash(home),
		caps:   Caps{Modify: true, Chmod: true, Chown: true},
		users:  map[int]string{0: "root"},
		groups: map[int]string{0: "root"},
		nodes:  map[string]*memNode{"/": {kind: KindDir, mode: fs.ModeDir | 0o755, mtime: time.Unix(0, 0)}},
	}}
}

// SetCaps changes what the filesystem claims it can do; Rename, Remove,
// Chmod and Chown honour it.
func (m *MemFS) SetCaps(c Caps) { m.mu.Lock(); m.caps = c; m.mu.Unlock() }

// SetRequireRoot makes Rename, Remove, Chmod and Chown fail with a
// permission error unless called through AsRoot.
func (m *MemFS) SetRequireRoot(on bool) { m.mu.Lock(); m.requireRoot = on; m.mu.Unlock() }

// AddUser names a uid (and a gid of the same number) for listings and chown.
func (m *MemFS) AddUser(id int, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.users[id], m.groups[id] = name, name
}

// SetOwner sets p's numeric owner.
func (m *MemFS) SetOwner(p string, uid, gid int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if node, ok := m.nodes[cleanSlash(p)]; ok {
		node.uid, node.gid = uid, gid
	}
}

func (m *MemFS) AsRoot() FS   { return &MemFS{memState: m.memState, root: true} }
func (m *MemFS) IsRoot() bool { return m.root }

// MkdirAll creates p and its parents.
func (m *MemFS) MkdirAll(p string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mkdirAllLocked(cleanSlash(p), time.Now())
}

func (m *MemFS) mkdirAllLocked(p string, mtime time.Time) {
	if node, ok := m.nodes[p]; ok && node.kind == KindDir {
		return
	}
	if p != "/" {
		m.mkdirAllLocked(path.Dir(p), mtime)
	}
	m.nodes[p] = &memNode{kind: KindDir, mode: fs.ModeDir | 0o755, mtime: mtime}
}

// Put writes a file, creating its parents.
func (m *MemFS) Put(p string, data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p = cleanSlash(p)
	m.mkdirAllLocked(path.Dir(p), time.Now())
	m.nodes[p] = &memNode{kind: KindFile, data: append([]byte(nil), data...), mode: 0o644, mtime: time.Now()}
}

// Symlink adds a symbolic link.
func (m *MemFS) Symlink(target, p string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p = cleanSlash(p)
	m.mkdirAllLocked(path.Dir(p), time.Now())
	m.nodes[p] = &memNode{kind: KindSymlink, link: target, mode: fs.ModeSymlink | 0o777, mtime: time.Now()}
}

func (m *MemFS) Label() string { return m.label }
func (m *MemFS) Home() string  { return m.home }
func (m *MemFS) Caps() Caps    { m.mu.Lock(); defer m.mu.Unlock(); return m.caps }

func (m *MemFS) Join(dir, name string) string { return path.Join(cleanSlash(dir), name) }
func (m *MemFS) Parent(p string) string       { return path.Dir(cleanSlash(p)) }
func (m *MemFS) Base(p string) string         { return path.Base(cleanSlash(p)) }
func (m *MemFS) Clean(p string) string {
	if strings.TrimSpace(p) == "" {
		return m.home
	}
	if !strings.HasPrefix(p, "/") {
		p = path.Join(m.home, p)
	}
	return cleanSlash(p)
}

func (m *MemFS) RealPath(ctx context.Context, p string) (string, error) {
	return resolveSlash(p, func(p string) (Entry, error) { return m.Stat(ctx, p) })
}

func notFound(p string) error { return fmt.Errorf("%s: %w", p, fs.ErrNotExist) }

// allowedLocked applies Caps and the require-root switch to a change.
func (m *MemFS) allowedLocked(what string, capable bool, p string) error {
	if !capable {
		return fmt.Errorf("%s: %w (%s)", what, ErrUnsupported, m.caps.Reason)
	}
	if m.requireRoot && !m.root {
		return fmt.Errorf("%s %s: Permission denied: %w", what, p, fs.ErrPermission)
	}
	return nil
}

func (m *MemFS) entryLocked(p string, node *memNode) Entry {
	entry := Entry{
		Name: path.Base(p), Kind: node.kind, Size: int64(len(node.data)), Mode: node.mode, Modified: node.mtime,
		LinkTarget: node.link, Uid: node.uid, Gid: node.gid, Owner: m.users[node.uid], Group: m.groups[node.gid],
	}
	if node.kind == KindDir {
		entry.Size = 0
	}
	if node.kind == KindSymlink {
		target := node.link
		if !strings.HasPrefix(target, "/") {
			target = path.Join(path.Dir(p), target)
		}
		if resolved, ok := m.nodes[cleanSlash(target)]; ok && resolved.kind == KindDir {
			entry.LinksToDir = true
		}
	}
	return entry
}

// childrenLocked returns the paths directly under dir.
func (m *MemFS) childrenLocked(dir string) []string {
	var out []string
	for p := range m.nodes {
		if p != dir && path.Dir(p) == dir {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// subtreeLocked returns p and everything under it, parents first.
func (m *MemFS) subtreeLocked(p string) []string {
	var out []string
	for candidate := range m.nodes {
		if candidate == p || strings.HasPrefix(candidate, strings.TrimSuffix(p, "/")+"/") {
			out = append(out, candidate)
		}
	}
	sort.Strings(out)
	return out
}

func (m *MemFS) List(_ context.Context, dir string) (Listing, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	dir = cleanSlash(dir)
	node, ok := m.nodes[dir]
	if !ok {
		return Listing{}, notFound(dir)
	}
	if node.kind != KindDir {
		return Listing{}, fmt.Errorf("%s: not a directory", dir)
	}
	var listing Listing
	for _, child := range m.childrenLocked(dir) {
		listing.Entries = append(listing.Entries, m.entryLocked(child, m.nodes[child]))
	}
	return listing, nil
}

func (m *MemFS) Stat(_ context.Context, p string) (Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p = cleanSlash(p)
	node, ok := m.nodes[p]
	if !ok {
		return Entry{}, notFound(p)
	}
	return m.entryLocked(p, node), nil
}

func (m *MemFS) createLocked(p string, node *memNode) error {
	if _, ok := m.nodes[p]; ok {
		return fmt.Errorf("%s: %w", path.Base(p), ErrExists)
	}
	parent, ok := m.nodes[path.Dir(p)]
	if !ok || parent.kind != KindDir {
		return notFound(path.Dir(p))
	}
	m.nodes[p] = node
	return nil
}

func (m *MemFS) Mkdir(_ context.Context, p string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.createLocked(cleanSlash(p), &memNode{kind: KindDir, mode: fs.ModeDir | 0o755, mtime: time.Now()})
}

func (m *MemFS) CreateFile(_ context.Context, p string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.createLocked(cleanSlash(p), &memNode{kind: KindFile, mode: 0o644, mtime: time.Now()})
}

func (m *MemFS) Rename(_ context.Context, from, to string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.allowedLocked("rename", m.caps.Modify, from); err != nil {
		return err
	}
	from, to = cleanSlash(from), cleanSlash(to)
	if _, ok := m.nodes[from]; !ok {
		return notFound(from)
	}
	if _, ok := m.nodes[to]; ok {
		return fmt.Errorf("%s: %w", path.Base(to), ErrExists)
	}
	if strings.HasPrefix(to, from+"/") {
		return errors.New("can't move a directory into itself")
	}
	for _, p := range m.subtreeLocked(from) {
		m.nodes[to+strings.TrimPrefix(p, from)] = m.nodes[p]
		delete(m.nodes, p)
	}
	return nil
}

func (m *MemFS) Remove(_ context.Context, p string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.allowedLocked("delete", m.caps.Modify, p); err != nil {
		return err
	}
	p = cleanSlash(p)
	if p == "/" {
		return fmt.Errorf("delete /: %w", ErrRefused)
	}
	if _, ok := m.nodes[p]; !ok {
		return notFound(p)
	}
	for _, sub := range m.subtreeLocked(p) {
		delete(m.nodes, sub)
	}
	return nil
}

func (m *MemFS) Copy(_ context.Context, from, to string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	from, to = cleanSlash(from), cleanSlash(to)
	if _, ok := m.nodes[from]; !ok {
		return notFound(from)
	}
	if _, ok := m.nodes[to]; ok {
		return fmt.Errorf("%s: %w", path.Base(to), ErrExists)
	}
	if strings.HasPrefix(to, from+"/") {
		return errors.New("can't copy a directory into itself")
	}
	for _, p := range m.subtreeLocked(from) {
		node := *m.nodes[p]
		node.data = append([]byte(nil), node.data...)
		m.nodes[to+strings.TrimPrefix(p, from)] = &node
	}
	return nil
}

// targetsLocked is p alone, or p and everything under it.
func (m *MemFS) targetsLocked(p string, recursive bool) ([]*memNode, error) {
	p = cleanSlash(p)
	if _, ok := m.nodes[p]; !ok {
		return nil, notFound(p)
	}
	if !recursive {
		return []*memNode{m.nodes[p]}, nil
	}
	var out []*memNode
	for _, sub := range m.subtreeLocked(p) {
		out = append(out, m.nodes[sub])
	}
	return out, nil
}

func (m *MemFS) Chmod(_ context.Context, p string, mode fs.FileMode, recursive bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.allowedLocked("chmod", m.caps.Chmod, p); err != nil {
		return err
	}
	nodes, err := m.targetsLocked(p, recursive)
	if err != nil {
		return err
	}
	keep := fs.ModeDir | fs.ModeSymlink
	for _, node := range nodes {
		if node.kind == KindSymlink {
			continue
		}
		node.mode = node.mode&keep | mode&(fs.ModePerm|fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky)
	}
	return nil
}

func (m *MemFS) Chown(_ context.Context, p, spec string, recursive bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.allowedLocked("chown", m.caps.Chown, p); err != nil {
		return err
	}
	if !ValidChownSpec(spec) {
		return fmt.Errorf("owner %q: use user, user:group or :group", spec)
	}
	userPart, groupPart, _ := strings.Cut(spec, ":")
	uid, err := m.lookupLocked(m.users, userPart)
	if err != nil {
		return err
	}
	gid, err := m.lookupLocked(m.groups, groupPart)
	if err != nil {
		return err
	}
	nodes, err := m.targetsLocked(p, recursive)
	if err != nil {
		return err
	}
	for _, node := range nodes {
		if uid >= 0 {
			node.uid = uid
		}
		if gid >= 0 {
			node.gid = gid
		}
	}
	return nil
}

// lookupLocked resolves a user or group name or number; "" is -1 (keep).
func (m *MemFS) lookupLocked(names map[int]string, value string) (int, error) {
	if value == "" {
		return -1, nil
	}
	if id, err := strconv.Atoi(value); err == nil {
		return id, nil
	}
	for id, name := range names {
		if name == value {
			return id, nil
		}
	}
	return -1, fmt.Errorf("chown: invalid user: %q", value)
}

func (m *MemFS) ReadFile(_ context.Context, p string, limit int64) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	node, ok := m.nodes[cleanSlash(p)]
	if !ok {
		return nil, notFound(p)
	}
	if node.kind != KindFile {
		return nil, ErrNotRegular
	}
	if int64(len(node.data)) > limit {
		return nil, ErrTooLarge
	}
	return append([]byte(nil), node.data...), nil
}

func (m *MemFS) WriteFile(_ context.Context, p string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p = cleanSlash(p)
	if node, ok := m.nodes[p]; ok {
		if node.kind != KindFile {
			return ErrNotRegular
		}
		node.data, node.mtime = append([]byte(nil), data...), time.Now()
		return nil
	}
	return m.createLocked(p, &memNode{kind: KindFile, data: append([]byte(nil), data...), mode: 0o644, mtime: time.Now()})
}

func (m *MemFS) Export(_ context.Context, p string) (io.ReadCloser, error) {
	m.mu.Lock()
	p = cleanSlash(p)
	if _, ok := m.nodes[p]; !ok {
		m.mu.Unlock()
		return nil, notFound(p)
	}
	type item struct {
		name string
		node memNode
	}
	var items []item
	base := path.Dir(p)
	for _, sub := range m.subtreeLocked(p) {
		rel := strings.TrimPrefix(strings.TrimPrefix(sub, base), "/")
		items = append(items, item{rel, *m.nodes[sub]})
	}
	m.mu.Unlock()

	reader, writer := io.Pipe()
	go func() {
		tw := tar.NewWriter(writer)
		for _, it := range items {
			header := &tar.Header{
				Name: it.name, Mode: int64(it.node.mode & fs.ModePerm), ModTime: it.node.mtime,
				Uid: it.node.uid, Gid: it.node.gid,
			}
			switch it.node.kind {
			case KindDir:
				header.Typeflag, header.Name = tar.TypeDir, it.name+"/"
			case KindSymlink:
				header.Typeflag, header.Linkname = tar.TypeSymlink, it.node.link
			default:
				header.Typeflag, header.Size = tar.TypeReg, int64(len(it.node.data))
			}
			if err := tw.WriteHeader(header); err != nil {
				writer.CloseWithError(err)
				return
			}
			if header.Typeflag == tar.TypeReg {
				if _, err := tw.Write(it.node.data); err != nil {
					writer.CloseWithError(err)
					return
				}
			}
		}
		writer.CloseWithError(tw.Close())
	}()
	return reader, nil
}

// Import unpacks an archive, keeping the owners it records.
func (m *MemFS) Import(ctx context.Context, dir string, archive io.Reader) error {
	dir = cleanSlash(dir)
	m.mu.Lock()
	node, ok := m.nodes[dir]
	m.mu.Unlock()
	if !ok || node.kind != KindDir {
		return notFound(dir)
	}
	tr := tar.NewReader(archive)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		rel, err := cleanArchiveName(header.Name)
		if err != nil {
			return err
		}
		if rel == "" {
			continue
		}
		target := path.Join(dir, rel)
		mode := fs.FileMode(header.Mode) & fs.ModePerm
		m.mu.Lock()
		m.mkdirAllLocked(path.Dir(target), header.ModTime)
		switch header.Typeflag {
		case tar.TypeDir:
			if existing, ok := m.nodes[target]; !ok || existing.kind != KindDir {
				m.nodes[target] = &memNode{kind: KindDir, mode: fs.ModeDir | mode, mtime: header.ModTime, uid: header.Uid, gid: header.Gid}
			}
		case tar.TypeSymlink:
			m.nodes[target] = &memNode{kind: KindSymlink, link: header.Linkname, mode: fs.ModeSymlink | 0o777, mtime: header.ModTime, uid: header.Uid, gid: header.Gid}
		case tar.TypeReg:
			m.mu.Unlock()
			data, err := io.ReadAll(tr)
			if err != nil {
				return err
			}
			m.mu.Lock()
			m.nodes[target] = &memNode{kind: KindFile, data: data, mode: mode, mtime: header.ModTime, uid: header.Uid, gid: header.Gid}
		}
		m.mu.Unlock()
	}
}

func (m *MemFS) Size(_ context.Context, p string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p = cleanSlash(p)
	if _, ok := m.nodes[p]; !ok {
		return -1, notFound(p)
	}
	var total int64
	for _, sub := range m.subtreeLocked(p) {
		total += int64(len(m.nodes[sub].data))
	}
	return total, nil
}
