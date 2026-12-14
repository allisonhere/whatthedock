package app

import (
	"context"
	"io"
	"io/fs"
	"time"

	"github.com/allisonhere/whatthedock/internal/domain"
)

// ContainerFiles is implemented by providers that can reach a container's
// filesystem: run a command in it and copy files in and out as tar
// archives. It is optional and not part of Provider; the file browser
// type-asserts for it, the same way the Systems overlay does for EngineInfo.
//
// The Docker API offers no list, rename or delete for container files, so
// those run as commands through ExecCapture; copying in and out works even
// for a stopped container or one with no tools at all.
type ContainerFiles interface {
	// ExecCapture runs cmd (an argument list, not a shell string) in a
	// running container and returns its output and exit code. A command
	// that isn't present in the image comes back as exit code 126 or 127,
	// not as an error.
	ExecCapture(ctx context.Context, id domain.ResourceID, cmd []string, opts ExecOptions) (ExecResult, error)
	// StatContainerPath reports one path, following no symlinks. A missing
	// path returns an error wrapping fs.ErrNotExist.
	StatContainerPath(ctx context.Context, id domain.ResourceID, path string) (PathStat, error)
	// CopyFromContainer streams path as a tar archive whose top entry is
	// path's base name (a directory is included recursively).
	CopyFromContainer(ctx context.Context, id domain.ResourceID, path string) (io.ReadCloser, error)
	// CopyToContainer unpacks a tar archive into the existing directory
	// dstDir. Files get the owners recorded in the archive unless
	// opts.ContainerUser is set.
	CopyToContainer(ctx context.Context, id domain.ResourceID, dstDir string, archive io.Reader, opts CopyOptions) error
}

// ExecOptions adjusts one ExecCapture call.
type ExecOptions struct {
	// User runs the command as this user ("0" for root). Empty means the
	// container's own user.
	User string
}

// CopyOptions adjusts one CopyToContainer call.
type CopyOptions struct {
	// ContainerUser gives every copied file the container's configured
	// user and group instead of the archive's owners (Docker's CopyUIDGID).
	ContainerUser bool
}

// ExecResult is a finished command's output.
type ExecResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

// PathStat describes one path inside a container.
type PathStat struct {
	Name       string
	Size       int64
	Mode       fs.FileMode
	Mtime      time.Time
	LinkTarget string
}
