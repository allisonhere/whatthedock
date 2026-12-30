package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"syscall"
)

// LocalFS is this machine's filesystem: the computer running WhatTheDock,
// whatever system the containers are on.
type LocalFS struct {
	home string
}

var _ FS = (*LocalFS)(nil)

// NewLocalFS starts at home, or the user's home directory when empty.
func NewLocalFS(home string) *LocalFS {
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = h
		} else {
			home = string(filepath.Separator)
		}
	}
	return &LocalFS{home: filepath.Clean(home)}
}

func (l *LocalFS) Label() string { return "this machine" }
func (l *LocalFS) Home() string  { return l.home }
func (l *LocalFS) Caps() Caps    { return Caps{Modify: true, Chmod: true} }

func (l *LocalFS) Join(dir, name string) string { return filepath.Join(dir, name) }
func (l *LocalFS) Parent(p string) string       { return filepath.Dir(filepath.Clean(p)) }
func (l *LocalFS) Base(p string) string         { return filepath.Base(filepath.Clean(p)) }

func (l *LocalFS) Clean(p string) string {
	if p == "" {
		return l.home
	}
	if p == "~" || len(p) > 1 && p[:2] == "~"+string(filepath.Separator) {
		p = filepath.Join(l.home, p[1:])
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(l.home, p)
	}
	return filepath.Clean(p)
}

func (l *LocalFS) RealPath(_ context.Context, p string) (string, error) {
	return filepath.EvalSymlinks(p)
}

func (l *LocalFS) List(ctx context.Context, dir string) (Listing, error) {
	items, err := os.ReadDir(dir)
	if err != nil {
		return Listing{}, err
	}
	entries := make([]Entry, 0, len(items))
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return Listing{}, err
		}
		info, err := item.Info()
		if err != nil {
			continue // vanished between ReadDir and Info
		}
		entries = append(entries, localEntry(filepath.Join(dir, item.Name()), info))
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return Listing{Entries: entries}, nil
}

func localEntry(full string, info fs.FileInfo) Entry {
	entry := Entry{Name: info.Name(), Size: info.Size(), Mode: info.Mode(), Modified: info.ModTime(), Uid: -1, Gid: -1}
	entry.Kind = kindOf(info.Mode())
	if uid, gid, ok := fileOwner(info); ok {
		entry.Uid, entry.Gid = uid, gid
		entry.Owner, entry.Group = localUserName(uid), localGroupName(gid)
	}
	if entry.Kind == KindSymlink {
		entry.LinkTarget, _ = os.Readlink(full)
		if target, err := os.Stat(full); err == nil && target.IsDir() {
			entry.LinksToDir = true
		}
	}
	return entry
}

func (l *LocalFS) Stat(_ context.Context, p string) (Entry, error) {
	info, err := os.Lstat(p)
	if err != nil {
		return Entry{}, err
	}
	return localEntry(p, info), nil
}

func (l *LocalFS) Mkdir(_ context.Context, p string) error {
	err := os.Mkdir(p, 0o755)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s: %w", l.Base(p), ErrExists)
	}
	return err
}

func (l *LocalFS) CreateFile(_ context.Context, p string) error {
	file, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s: %w", l.Base(p), ErrExists)
	}
	if err != nil {
		return err
	}
	return file.Close()
}

func (l *LocalFS) Rename(ctx context.Context, from, to string) error {
	if l.protected(from) {
		return fmt.Errorf("rename %s: %w", from, ErrRefused)
	}
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s: %w", l.Base(to), ErrExists)
	}
	err := os.Rename(from, to)
	if errors.Is(err, syscall.EXDEV) {
		// Across filesystems: copy, then remove the original.
		if err := l.Copy(ctx, from, to); err != nil {
			if !errors.Is(err, ErrExists) {
				_ = os.RemoveAll(to) // the partial copy; from is untouched
			}
			return err
		}
		return os.RemoveAll(from)
	}
	return err
}

// protected reports the paths too dangerous to delete or move away: the
// root and the home directory.
func (l *LocalFS) protected(p string) bool {
	clean := filepath.Clean(p)
	return clean == l.home || clean == filepath.VolumeName(clean)+string(filepath.Separator)
}

func (l *LocalFS) Remove(_ context.Context, p string) error {
	clean := filepath.Clean(p)
	if l.protected(clean) {
		return fmt.Errorf("delete %s: %w", clean, ErrRefused)
	}
	return os.RemoveAll(clean)
}

func (l *LocalFS) Copy(ctx context.Context, from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s: %w", l.Base(to), ErrExists)
	}
	archive := renameTop(exportLocal(ctx, from), l.Base(from), l.Base(to))
	defer archive.Close()
	return extractTo(ctx, l.Parent(to), archive)
}

// Chmod sets permissions; recursively it walks the tree but leaves
// symlinks alone (chmod on a link would change its target).
func (l *LocalFS) Chmod(ctx context.Context, p string, mode fs.FileMode, recursive bool) error {
	if !recursive {
		return os.Chmod(p, mode)
	}
	return filepath.WalkDir(p, func(current string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		return os.Chmod(current, mode)
	})
}

// Chown isn't offered on this machine: changing a file's owner needs root,
// and WhatTheDock doesn't run as root.
func (l *LocalFS) Chown(context.Context, string, string, bool) error {
	return fmt.Errorf("change owner on this machine: %w (needs root; use chown in a terminal)", ErrUnsupported)
}

func (l *LocalFS) ReadFile(_ context.Context, p string, limit int64) ([]byte, error) {
	info, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	if info.Size() > limit {
		return nil, ErrTooLarge
	}
	file, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	return data, nil
}

// WriteFile writes in place, so an existing file keeps its owner, mode and
// hard links.
func (l *LocalFS) WriteFile(_ context.Context, p string, data []byte) error {
	file, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func (l *LocalFS) Export(ctx context.Context, p string) (io.ReadCloser, error) {
	if _, err := os.Lstat(p); err != nil {
		return nil, err
	}
	return exportLocal(ctx, filepath.Clean(p)), nil
}

func (l *LocalFS) Import(ctx context.Context, dir string, archive io.Reader) error {
	return extractTo(ctx, dir, archive)
}

func (l *LocalFS) Size(ctx context.Context, p string) (int64, error) {
	var total int64
	err := filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	if err != nil {
		return -1, err
	}
	return total, nil
}

// localNames caches uid/gid → name lookups for listings.
var localNames sync.Map

func localUserName(uid int) string {
	key := "u" + strconv.Itoa(uid)
	if v, ok := localNames.Load(key); ok {
		return v.(string)
	}
	name := ""
	if u, err := user.LookupId(strconv.Itoa(uid)); err == nil {
		name = u.Username
	}
	localNames.Store(key, name)
	return name
}

func localGroupName(gid int) string {
	key := "g" + strconv.Itoa(gid)
	if v, ok := localNames.Load(key); ok {
		return v.(string)
	}
	name := ""
	if g, err := user.LookupGroupId(strconv.Itoa(gid)); err == nil {
		name = g.Name
	}
	localNames.Store(key, name)
	return name
}
