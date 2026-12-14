package files

import (
	"context"
	"io"
	"sync/atomic"
)

// Progress is a transfer's running total. Total is -1 when the source's
// size isn't known (a container without du); Done still counts up.
type Progress struct {
	Done  int64
	Total int64
}

// Transfer copies srcPath from src into the directory dstDir on dst, named
// name (which may differ from the source's base name, for "keep both").
// Directories are copied recursively; an existing directory of the same
// name is merged into. onProgress, if set, is called as bytes move.
//
// Done counts archive bytes, which run a little over the file bytes
// because of tar headers, so it is clamped to Total.
func Transfer(ctx context.Context, src FS, srcPath string, dst FS, dstDir, name string, onProgress func(Progress)) error {
	total, err := src.Size(ctx, srcPath)
	if err != nil {
		total = -1
	}
	archive, err := src.Export(ctx, srcPath)
	if err != nil {
		return err
	}
	defer archive.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Closing the source when the context ends unblocks a stalled read.
	go func() {
		<-ctx.Done()
		archive.Close()
	}()
	var stream io.Reader = archive
	if onProgress != nil {
		stream = &progressReader{r: archive, total: total, report: onProgress}
		onProgress(Progress{Total: total})
	}
	renamed := renameTop(stream, src.Base(srcPath), name)
	defer renamed.Close()
	if err := dst.Import(ctx, dstDir, renamed); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if onProgress != nil && total >= 0 {
		onProgress(Progress{Done: total, Total: total})
	}
	return ctx.Err()
}

type progressReader struct {
	r      io.Reader
	done   atomic.Int64
	total  int64
	report func(Progress)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		done := p.done.Add(int64(n))
		if p.total >= 0 && done > p.total {
			done = p.total
		}
		p.report(Progress{Done: done, Total: p.total})
	}
	return n, err
}
