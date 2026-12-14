package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/domain"
)

// execOutputLimit caps what ExecCapture keeps from each stream. A directory
// listing is far below it; the cap only stops a runaway command from eating
// memory.
const execOutputLimit = 32 << 20

var _ app.ContainerFiles = (*LocalProvider)(nil)

// ExecCapture runs cmd in the container without a TTY and collects stdout,
// stderr and the exit code.
func (p *LocalProvider) ExecCapture(ctx context.Context, id domain.ResourceID, cmd []string, opts app.ExecOptions) (app.ExecResult, error) {
	if len(cmd) == 0 {
		return app.ExecResult{}, errors.New("exec: empty command")
	}
	created, err := p.cli.ContainerExecCreate(ctx, id.ID, container.ExecOptions{
		Cmd:          cmd,
		User:         opts.User,
		AttachStdout: true,
		AttachStderr: true,
	})
	if err != nil {
		return app.ExecResult{}, err
	}
	attach, err := p.cli.ContainerExecAttach(ctx, created.ID, container.ExecAttachOptions{})
	if err != nil {
		return app.ExecResult{}, err
	}
	defer attach.Close()

	stdout := &limitedBuffer{limit: execOutputLimit}
	stderr := &limitedBuffer{limit: execOutputLimit}
	done := make(chan error, 1)
	go func() {
		_, copyErr := stdcopy.StdCopy(stdout, stderr, attach.Reader)
		done <- copyErr
	}()
	select {
	case <-ctx.Done():
		return app.ExecResult{}, ctx.Err()
	case copyErr := <-done:
		if copyErr != nil && !errors.Is(copyErr, io.EOF) {
			return app.ExecResult{}, copyErr
		}
	}
	inspect, err := p.cli.ContainerExecInspect(ctx, created.ID)
	if err != nil {
		return app.ExecResult{}, err
	}
	return app.ExecResult{Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), ExitCode: inspect.ExitCode}, nil
}

// StatContainerPath reports one path inside the container.
func (p *LocalProvider) StatContainerPath(ctx context.Context, id domain.ResourceID, path string) (app.PathStat, error) {
	stat, err := p.cli.ContainerStatPath(ctx, id.ID, path)
	if err != nil {
		return app.PathStat{}, notExist(err, path)
	}
	return app.PathStat{Name: stat.Name, Size: stat.Size, Mode: stat.Mode, Mtime: stat.Mtime, LinkTarget: stat.LinkTarget}, nil
}

// CopyFromContainer streams path out of the container as a tar archive.
func (p *LocalProvider) CopyFromContainer(ctx context.Context, id domain.ResourceID, path string) (io.ReadCloser, error) {
	reader, _, err := p.cli.CopyFromContainer(ctx, id.ID, path)
	if err != nil {
		return nil, notExist(err, path)
	}
	return reader, nil
}

// CopyToContainer unpacks archive into dstDir inside the container.
func (p *LocalProvider) CopyToContainer(ctx context.Context, id domain.ResourceID, dstDir string, archive io.Reader, opts app.CopyOptions) error {
	err := p.cli.CopyToContainer(ctx, id.ID, dstDir, archive, container.CopyToContainerOptions{CopyUIDGID: opts.ContainerUser})
	return notExist(err, dstDir)
}

// notExist maps the daemon's "not found" to fs.ErrNotExist so callers can
// test for a missing path the usual way.
func notExist(err error, path string) error {
	if err != nil && client.IsErrNotFound(err) {
		return fmt.Errorf("%s: %w", path, fs.ErrNotExist)
	}
	return err
}

// limitedBuffer keeps the first limit bytes written and silently drops the
// rest, so a reader is never blocked by a full buffer.
type limitedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.Len(); room > 0 {
		if len(p) > room {
			b.Buffer.Write(p[:room])
		} else {
			b.Buffer.Write(p)
		}
	}
	return len(p), nil
}
