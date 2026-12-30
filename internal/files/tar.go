package files

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// Everything crosses between filesystems as a tar stream: Docker's copy
// API speaks tar, and so the local and in-memory sides do too. A transfer is
// src.Export piped into dst.Import, with the top entry renamed on the way
// when the destination name differs.

// renameTop rewrites a tar stream so its top entry (and everything under
// it) is called to instead of from. Hard link targets are rewritten too.
func renameTop(src io.Reader, from, to string) io.ReadCloser {
	if from == to {
		return io.NopCloser(src)
	}
	reader, writer := io.Pipe()
	go func() {
		tr := tar.NewReader(src)
		tw := tar.NewWriter(writer)
		for {
			header, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				writer.CloseWithError(err)
				return
			}
			header.Name = renamePrefix(header.Name, from, to)
			if header.Typeflag == tar.TypeLink {
				header.Linkname = renamePrefix(header.Linkname, from, to)
			}
			if err := tw.WriteHeader(header); err != nil {
				writer.CloseWithError(err)
				return
			}
			if _, err := io.Copy(tw, tr); err != nil {
				writer.CloseWithError(err)
				return
			}
		}
		writer.CloseWithError(tw.Close())
	}()
	return reader
}

// rewriteOwner rewrites every entry of a tar stream to be owned by uid:gid,
// dropping recorded names so the container resolves the numbers itself.
func rewriteOwner(src io.Reader, uid, gid int) io.ReadCloser {
	reader, writer := io.Pipe()
	go func() {
		tr := tar.NewReader(src)
		tw := tar.NewWriter(writer)
		for {
			header, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				writer.CloseWithError(err)
				return
			}
			header.Uid, header.Gid, header.Uname, header.Gname = uid, gid, "", ""
			if err := tw.WriteHeader(header); err != nil {
				writer.CloseWithError(err)
				return
			}
			if _, err := io.Copy(tw, tr); err != nil {
				writer.CloseWithError(err)
				return
			}
		}
		writer.CloseWithError(tw.Close())
	}()
	return reader
}

// firstHeader reads only the top entry's header of a tar stream.
func firstHeader(src io.Reader) (*tar.Header, error) {
	return tar.NewReader(src).Next()
}

func renamePrefix(name, from, to string) string {
	trimmed := strings.TrimPrefix(name, "./")
	switch {
	case trimmed == from || trimmed == from+"/":
		return to + strings.TrimPrefix(trimmed, from)
	case strings.HasPrefix(trimmed, from+"/"):
		return to + trimmed[len(from):]
	}
	return name
}

// cleanArchiveName validates one tar entry name and returns it cleaned and
// relative, or an error for anything that would land outside the
// destination (absolute paths, "..").
func cleanArchiveName(name string) (string, error) {
	return cleanArchiveNameFor(name, filepath.Separator)
}

// cleanArchiveNameFor is cleanArchiveName for a given path separator. A
// backslash is an ordinary character in a Unix file name; where it separates
// paths, such a name can't be written as is and is refused.
func cleanArchiveNameFor(name string, separator rune) (string, error) {
	cleaned := path.Clean(strings.TrimPrefix(name, "./"))
	switch {
	case separator == '\\' && strings.ContainsRune(name, '\\'):
		return "", fmt.Errorf("archive entry %q has a backslash in its name, which this system can't store", name)
	case cleaned == "." || cleaned == "":
		return "", nil
	case path.IsAbs(cleaned), cleaned == "..", strings.HasPrefix(cleaned, "../"):
		return "", fmt.Errorf("archive entry %q points outside the destination", name)
	}
	return cleaned, nil
}

// extractTo unpacks a tar stream into root on this machine. It refuses any
// entry that would escape root, and never writes through a symlink: an
// entry whose parent path contains a symlink is rejected, and an existing
// symlink at the target is replaced rather than followed. Device files and
// pipes are skipped. Ownership is the current user's.
func extractTo(ctx context.Context, root string, src io.Reader) error {
	rootResolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	type dirTime struct {
		path  string
		mtime time.Time
	}
	var dirTimes []dirTime
	tr := tar.NewReader(src)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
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
		if err := checkNoSymlinkParents(rootResolved, rel); err != nil {
			return err
		}
		target := filepath.Join(rootResolved, filepath.FromSlash(rel))
		perm := fs.FileMode(header.Mode) & fs.ModePerm
		switch header.Typeflag {
		case tar.TypeDir:
			if info, err := os.Lstat(target); err == nil && !info.IsDir() {
				if err := os.Remove(target); err != nil {
					return err
				}
			}
			if err := os.MkdirAll(target, perm|0o700); err != nil {
				return err
			}
			_ = os.Chmod(target, perm|0o700)
			dirTimes = append(dirTimes, dirTime{target, header.ModTime})
		case tar.TypeReg:
			if err := removeIfNotRegular(target); err != nil {
				return err
			}
			file, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm|0o600)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(file, tr)
			closeErr := file.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			_ = os.Chmod(target, perm)
			_ = os.Chtimes(target, header.ModTime, header.ModTime)
		case tar.TypeSymlink:
			if err := removeExisting(target); err != nil {
				return err
			}
			if err := os.Symlink(header.Linkname, target); err != nil {
				return err
			}
		case tar.TypeLink:
			linkRel, err := cleanArchiveName(header.Linkname)
			if err != nil || linkRel == "" {
				return fmt.Errorf("archive hard link %q points outside the destination", header.Linkname)
			}
			if err := checkNoSymlinkParents(rootResolved, linkRel); err != nil {
				return err
			}
			if err := removeExisting(target); err != nil {
				return err
			}
			if err := os.Link(filepath.Join(rootResolved, filepath.FromSlash(linkRel)), target); err != nil {
				return err
			}
		default:
			// Devices, FIFOs and the like are not copied to this machine.
		}
	}
	for i := len(dirTimes) - 1; i >= 0; i-- {
		_ = os.Chtimes(dirTimes[i].path, dirTimes[i].mtime, dirTimes[i].mtime)
	}
	return nil
}

// checkNoSymlinkParents rejects rel if any directory above it inside root
// is a symlink, so an archive can't plant a link and then write through it.
func checkNoSymlinkParents(root, rel string) error {
	parts := strings.Split(rel, "/")
	current := root
	for _, part := range parts[:len(parts)-1] {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("archive entry %q would be written through a symlink", rel)
		}
	}
	return nil
}

func removeIfNotRegular(target string) error {
	info, err := os.Lstat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode().IsRegular() {
		return nil
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a directory", target)
	}
	return os.Remove(target)
}

func removeExisting(target string) error {
	info, err := os.Lstat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a directory", target)
	}
	return os.Remove(target)
}

// exportLocal streams a local path as a tar archive whose top entry is its
// base name. Symlinks are stored as links, not followed. Owners are written
// as root (0:0), matching `docker cp` without -a.
func exportLocal(ctx context.Context, p string) io.ReadCloser {
	reader, writer := io.Pipe()
	go func() {
		tw := tar.NewWriter(writer)
		parent := filepath.Dir(p)
		err := filepath.WalkDir(p, func(current string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			link := ""
			if info.Mode()&fs.ModeSymlink != 0 {
				if link, err = os.Readlink(current); err != nil {
					return err
				}
			}
			if !info.Mode().IsRegular() && !info.IsDir() && info.Mode()&fs.ModeSymlink == 0 {
				return nil // sockets, devices, pipes
			}
			header, err := tar.FileInfoHeader(info, link)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(parent, current)
			if err != nil {
				return err
			}
			header.Name = filepath.ToSlash(rel)
			if info.IsDir() {
				header.Name += "/"
			}
			header.Uid, header.Gid, header.Uname, header.Gname = 0, 0, "", ""
			if err := tw.WriteHeader(header); err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			file, err := os.Open(current)
			if err != nil {
				return err
			}
			defer file.Close()
			_, err = io.Copy(tw, file)
			return err
		})
		if err != nil {
			writer.CloseWithError(err)
			return
		}
		writer.CloseWithError(tw.Close())
	}()
	return reader
}

// singleFileArchive is a tar holding one regular file.
func singleFileArchive(name string, data []byte, mode fs.FileMode, uid, gid int, mtime time.Time) *bytes.Buffer {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg, Name: name, Size: int64(len(data)),
		Mode: int64(mode & fs.ModePerm), Uid: uid, Gid: gid, ModTime: mtime,
	})
	_, _ = tw.Write(data)
	_ = tw.Close()
	return &buf
}

// singleDirArchive is a tar holding one empty directory.
func singleDirArchive(name string, mode fs.FileMode, mtime time.Time) *bytes.Buffer {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: name + "/", Mode: int64(mode & fs.ModePerm), ModTime: mtime})
	_ = tw.Close()
	return &buf
}

// readFirstFile reads the top entry of a tar stream, which must be a
// regular file no bigger than limit.
func readFirstFile(src io.Reader, limit int64) (*tar.Header, []byte, error) {
	tr := tar.NewReader(src)
	header, err := tr.Next()
	if err != nil {
		return nil, nil, err
	}
	if header.Typeflag != tar.TypeReg {
		return header, nil, ErrNotRegular
	}
	if header.Size > limit {
		return header, nil, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(tr, limit+1))
	if err != nil {
		return header, nil, err
	}
	if int64(len(data)) > limit {
		return header, nil, ErrTooLarge
	}
	return header, data, nil
}

// listArchive lists the direct children of a directory from its tar
// stream (top entry = the directory itself). It stops once maxBytes have
// been read and reports Partial, so a huge directory can't stall the pane.
func listArchive(src io.Reader, maxBytes int64) (Listing, error) {
	counter := &countingReader{r: src}
	tr := tar.NewReader(counter)
	var listing Listing
	top := ""
	for {
		if counter.n > maxBytes {
			listing.Partial = true
			break
		}
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return listing, err
		}
		name := strings.TrimSuffix(strings.TrimPrefix(header.Name, "./"), "/")
		if top == "" {
			top = name
			continue
		}
		rel := strings.TrimPrefix(name, top+"/")
		if rel == name || rel == "" || strings.Contains(rel, "/") {
			continue
		}
		entry := Entry{
			Name: rel, Size: header.Size, Mode: header.FileInfo().Mode(),
			Modified: header.ModTime, LinkTarget: header.Linkname,
			Uid: header.Uid, Gid: header.Gid, Owner: header.Uname, Group: header.Gname,
		}
		entry.Kind = kindOf(entry.Mode)
		listing.Entries = append(listing.Entries, entry)
	}
	return listing, nil
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}
