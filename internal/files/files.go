// Package files is the file browser's filesystem layer: one interface over
// this machine's files (LocalFS), a container's files (ContainerFS) and an
// in-memory tree for demo mode and tests (MemFS), plus the transfer that
// copies between any two of them as a tar stream.
//
// It is modelled on TideFTP's vfs.FS. Everything a pane does goes through
// FS; nothing above this package knows which side it is talking to.
package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"time"
)

var (
	// ErrExists is returned when creating, renaming or copying onto a path
	// that is already there.
	ErrExists = errors.New("already exists")
	// ErrUnsupported is returned for an operation this filesystem can't do,
	// e.g. delete in a container with no rm. Caps says why.
	ErrUnsupported = errors.New("not supported here")
	// ErrRefused is returned for an operation too dangerous to allow, such
	// as deleting / or the home directory.
	ErrRefused = errors.New("refused")
	// ErrTooLarge is returned by ReadFile when the file is over the limit.
	ErrTooLarge = errors.New("file is too large")
	// ErrNotRegular is returned by ReadFile for a directory or special file.
	ErrNotRegular = errors.New("not a regular file")
)

// Kind is what an entry is.
type Kind int

const (
	KindFile Kind = iota
	KindDir
	KindSymlink
	KindOther // device, socket, pipe
)

// Entry is one item in a directory listing.
type Entry struct {
	Name     string
	Kind     Kind
	Size     int64
	Mode     fs.FileMode
	Modified time.Time
	// LinksToDir is set on a symlink that resolves to a directory, so the
	// pane can open it. False means "not known to be a directory".
	LinksToDir bool
	LinkTarget string
	// Uid and Gid are the numeric owner, -1 when unknown. Owner and Group
	// are the names, when the side could resolve them.
	Uid, Gid     int
	Owner, Group string
}

// OwnerKnown reports whether the entry's owner was read.
func (e Entry) OwnerKnown() bool { return e.Uid >= 0 }

// OwnerLabel is "owner:group", with names where known and numbers
// otherwise; empty when the owner wasn't read.
func (e Entry) OwnerLabel() string {
	if !e.OwnerKnown() {
		return ""
	}
	owner, group := e.Owner, e.Group
	if owner == "" {
		owner = itoa(e.Uid)
	}
	if group == "" {
		group = itoa(e.Gid)
	}
	return owner + ":" + group
}

// IsDir reports whether the entry is a real directory.
func (e Entry) IsDir() bool { return e.Kind == KindDir }

// Openable reports whether Enter should navigate into the entry.
func (e Entry) Openable() bool { return e.Kind == KindDir || (e.Kind == KindSymlink && e.LinksToDir) }

// Hidden reports whether the entry is a dotfile.
func (e Entry) Hidden() bool { return strings.HasPrefix(e.Name, ".") }

// Listing is a directory's contents. Partial is set when the filesystem
// could only read part of it (a container with no tools, listed through a
// size-capped archive).
type Listing struct {
	Entries []Entry
	Partial bool
}

// Caps describes what a filesystem can do beyond reading and copying in.
type Caps struct {
	// Modify allows Rename and Remove (and moves, which need both).
	Modify bool
	// Chmod and Chown allow changing permissions and owners.
	Chmod, Chown bool
	// Reason explains a missing capability, for the status line.
	Reason string
}

// Rooter is implemented by a side that can run its commands as root: a
// container, whose commands otherwise run as its own user. AsRoot returns
// a view of the same filesystem that does.
type Rooter interface {
	AsRoot() FS
	IsRoot() bool
}

// AsRoot returns f as root when it supports that and isn't already, and
// whether it did.
func AsRoot(f FS) (FS, bool) {
	if r, ok := f.(Rooter); ok && !r.IsRoot() {
		return r.AsRoot(), true
	}
	return f, false
}

// IsPermission reports a "permission denied" or "operation not permitted"
// failure, which retrying as root may fix.
func IsPermission(err error) bool { return errors.Is(err, fs.ErrPermission) }

// UploadOwner chooses who owns files copied into a container.
type UploadOwner int

const (
	// OwnerFolder gives copied files the owner of the folder they land in,
	// so an app running as its own user can read and change them.
	OwnerFolder UploadOwner = iota
	// OwnerContainerUser uses the container's configured user (Docker's
	// copy option). Many images configure root and switch user later.
	OwnerContainerUser
	// OwnerRoot makes copied files root's, like `docker cp`.
	OwnerRoot
)

func (o UploadOwner) String() string {
	switch o {
	case OwnerContainerUser:
		return "container user"
	case OwnerRoot:
		return "root"
	}
	return "folder owner"
}

// ParseUploadOwner reads a stored setting; anything unknown is OwnerFolder.
func ParseUploadOwner(value string) UploadOwner {
	switch value {
	case "container user":
		return OwnerContainerUser
	case "root":
		return OwnerRoot
	}
	return OwnerFolder
}

// FS is one side of the file browser. Paths are the filesystem's own form:
// slash-separated for containers, the OS form for LocalFS.
type FS interface {
	// Label names the side for headers, e.g. "this machine" or a container.
	Label() string
	// Home is where the pane starts.
	Home() string
	Join(dir, name string) string
	Parent(p string) string
	Base(p string) string
	Clean(p string) string
	// RealPath resolves every symlink in p, which must exist, so two paths
	// to the same directory compare equal.
	RealPath(ctx context.Context, p string) (string, error)

	List(ctx context.Context, dir string) (Listing, error)
	// Stat reports one path without following a final symlink. A missing
	// path returns an error wrapping fs.ErrNotExist.
	Stat(ctx context.Context, p string) (Entry, error)

	// Mkdir creates one directory; ErrExists if p is already there.
	Mkdir(ctx context.Context, p string) error
	// CreateFile creates an empty file; ErrExists if p is already there.
	CreateFile(ctx context.Context, p string) error
	// Rename moves from to to within this filesystem; ErrExists if to is
	// already there. If it fails and to exists, to may hold the only
	// complete copy (a move across devices copies, then deletes).
	Rename(ctx context.Context, from, to string) error
	// Remove deletes p, recursively for a directory.
	Remove(ctx context.Context, p string) error
	// Copy duplicates from as to within this filesystem, recursively.
	Copy(ctx context.Context, from, to string) error
	// Chmod sets p's permission bits (and setuid/setgid/sticky), and
	// everything under it when recursive.
	Chmod(ctx context.Context, p string, mode fs.FileMode, recursive bool) error
	// Chown sets p's owner from a spec like "1000:1000", "abc:abc",
	// "abc" or ":abc", and everything under it when recursive.
	Chown(ctx context.Context, p, spec string, recursive bool) error

	// ReadFile returns a regular file's contents, or ErrTooLarge if it is
	// over limit bytes.
	ReadFile(ctx context.Context, p string, limit int64) ([]byte, error)
	// WriteFile replaces (or creates) a regular file, keeping an existing
	// file's owner and permissions.
	WriteFile(ctx context.Context, p string, data []byte) error

	// Export streams p as a tar archive whose top entry is Base(p).
	Export(ctx context.Context, p string) (io.ReadCloser, error)
	// Import unpacks a tar archive into the existing directory dir.
	Import(ctx context.Context, dir string, archive io.Reader) error
	// Size is p's total size in bytes, recursively; -1 when unknown.
	Size(ctx context.Context, p string) (int64, error)

	Caps() Caps
}

// IsNotExist reports whether err means the path isn't there.
func IsNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }

// Exists reports whether p exists. Errors other than "not found" count as
// existing, so a caller never overwrites something it couldn't check.
func Exists(ctx context.Context, f FS, p string) bool {
	_, err := f.Stat(ctx, p)
	return err == nil || !IsNotExist(err)
}

// Within reports whether p is dir or somewhere under it. Paths are compared
// as given; use RealPath first when they may go through symlinks.
func Within(f FS, p, dir string) bool {
	for {
		if p == dir {
			return true
		}
		parent := f.Parent(p)
		if parent == p {
			return false
		}
		p = parent
	}
}

// maxLinkHops matches Linux's limit on symlinks followed in one path.
const maxLinkHops = 40

// resolveSlash resolves the symlinks in a slash-separated path through
// stat, for the sides that have no realpath of their own.
func resolveSlash(p string, stat func(string) (Entry, error)) (string, error) {
	resolved, rest, hops := "/", strings.TrimPrefix(cleanSlash(p), "/"), 0
	for rest != "" {
		var part string
		part, rest, _ = strings.Cut(rest, "/")
		next := path.Join(resolved, part)
		entry, err := stat(next)
		if err != nil {
			return "", err
		}
		if entry.Kind != KindSymlink {
			resolved = next
			continue
		}
		if hops++; hops > maxLinkHops {
			return "", fmt.Errorf("%s: too many symbolic links", p)
		}
		target := entry.LinkTarget
		if !strings.HasPrefix(target, "/") {
			target = path.Join(resolved, target)
		}
		// The target can go through links itself, so start over from /.
		resolved, rest = "/", strings.TrimPrefix(path.Join(cleanSlash(target), rest), "/")
	}
	return resolved, nil
}

// KeepBothName returns a name based on name that doesn't exist in dir, for
// the "keep both" conflict choice: "notes copy.txt", "notes copy 2.txt", …
func KeepBothName(ctx context.Context, f FS, dir, name string) string {
	stem, ext := splitExt(name)
	for i := 1; ; i++ {
		candidate := stem + " copy" + ext
		if i > 1 {
			candidate = stem + " copy " + itoa(i) + ext
		}
		if !Exists(ctx, f, f.Join(dir, candidate)) {
			return candidate
		}
	}
}

// splitExt splits "a.tar.gz" into "a.tar" and ".gz"; a dotfile like
// ".env" has no extension.
func splitExt(name string) (string, string) {
	i := strings.LastIndex(name, ".")
	if i <= 0 {
		return name, ""
	}
	return name[:i], name[i:]
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// ValidChownSpec reports whether spec is a user, user:group or :group made
// of plain name characters, so it can't smuggle options to chown.
func ValidChownSpec(spec string) bool {
	if spec == "" || spec == ":" || strings.HasPrefix(spec, "-") {
		return false
	}
	colons := 0
	for _, r := range spec {
		switch {
		case r == ':':
			colons++
		case r == '.' || r == '_' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
		default:
			return false
		}
	}
	return colons <= 1
}

// OctalMode formats a mode's permission and special bits as chmod's octal
// argument, e.g. "0755" or "4755".
func OctalMode(mode fs.FileMode) string {
	bits := uint32(mode.Perm())
	if mode&fs.ModeSetuid != 0 {
		bits |= 0o4000
	}
	if mode&fs.ModeSetgid != 0 {
		bits |= 0o2000
	}
	if mode&fs.ModeSticky != 0 {
		bits |= 0o1000
	}
	out := ""
	for i := 0; i < 4; i++ {
		out = string(rune('0'+bits&7)) + out
		bits >>= 3
	}
	return out
}

// ParseOctalMode reads "644", "0755" or "4755" into a file mode.
func ParseOctalMode(text string) (fs.FileMode, bool) {
	if len(text) < 3 || len(text) > 4 {
		return 0, false
	}
	var bits uint32
	for _, r := range text {
		if r < '0' || r > '7' {
			return 0, false
		}
		bits = bits<<3 | uint32(r-'0')
	}
	mode := fs.FileMode(bits & 0o777)
	if bits&0o4000 != 0 {
		mode |= fs.ModeSetuid
	}
	if bits&0o2000 != 0 {
		mode |= fs.ModeSetgid
	}
	if bits&0o1000 != 0 {
		mode |= fs.ModeSticky
	}
	return mode, true
}

// kindOf maps a file mode to a Kind.
func kindOf(mode fs.FileMode) Kind {
	switch {
	case mode.IsDir():
		return KindDir
	case mode&fs.ModeSymlink != 0:
		return KindSymlink
	case mode.IsRegular():
		return KindFile
	default:
		return KindOther
	}
}
