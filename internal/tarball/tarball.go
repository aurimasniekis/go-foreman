// Package tarball writes directories as tar streams and reads them back
// safely. What it reads may come from a hostile run: names are checked,
// links, devices and pipes are refused, sizes and counts are bounded, and
// files are written through os.Root so nothing lands outside the target.
package tarball

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"
)

// Limits bound an archive: the bytes of its files before compression and
// the number of its entries. Zero means no limit.
type Limits struct {
	Bytes   int64
	Entries int
}

// Stats describe an archive.
type Stats struct {
	Files int   `json:"files"` // regular files
	Bytes int64 `json:"bytes"` // their size before compression
}

// ErrTooLarge is returned when an archive or a directory exceeds its limits.
var ErrTooLarge = errors.New("too large")

// ErrUnsafe is returned for an entry that is not a plain relative file or
// directory.
var ErrUnsafe = errors.New("unsafe archive entry")

// Options of Write.
type Options struct {
	Limits
	// Links keeps symbolic links (not followed). Without it they are left
	// out, like devices, sockets and pipes.
	Links bool
}

// Write writes the directory dir to w as a tar stream of its files,
// directories and, with Links, symbolic links, in a stable order.
func Write(ctx context.Context, dir string, w io.Writer, o Options) (Stats, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Stats{}, err
	}
	defer func() { _ = root.Close() }()
	tw := tar.NewWriter(w)
	var st Stats
	entries := 0
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		link := ""
		switch {
		case info.Mode()&fs.ModeSymlink != 0 && o.Links:
			if link, err = root.Readlink(name); err != nil {
				return err
			}
		case info.IsDir(), info.Mode().IsRegular():
		default:
			return nil // devices, sockets, pipes and maybe links are not kept
		}
		if entries++; o.Entries > 0 && entries > o.Entries {
			return fmt.Errorf("%w: more than %d files and directories", ErrTooLarge, o.Entries)
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		hdr.Name, hdr.Uname, hdr.Gname, hdr.Uid, hdr.Gid = name, "", "", 0, 0
		if info.IsDir() {
			hdr.Name += "/"
		}
		if !info.Mode().IsRegular() {
			return tw.WriteHeader(hdr)
		}
		st.Files++
		if st.Bytes += info.Size(); o.Bytes > 0 && st.Bytes > o.Bytes {
			return fmt.Errorf("%w: more than %d MB", ErrTooLarge, o.Bytes>>20)
		}
		f, err := root.Open(name)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err = io.CopyN(tw, f, info.Size())
		return err
	})
	return st, errors.Join(err, tw.Close())
}

// Clean checks an entry's name and returns it without a trailing slash.
func Clean(name string) (string, error) {
	n := strings.TrimSuffix(name, "/")
	switch {
	case n == "" || len(n) > 1024 || !utf8.ValidString(n):
		return "", fmt.Errorf("%w: a name must be 1 to 1024 bytes of UTF-8", ErrUnsafe)
	case n != path.Clean(n) || !filepath.IsLocal(n) || strings.HasPrefix(n, "/") || strings.ContainsRune(n, '\\'):
		return "", fmt.Errorf("%w: %q is not a plain relative path", ErrUnsafe, name)
	case strings.ContainsFunc(n, func(c rune) bool { return c < ' ' || c == 0x7f }):
		return "", fmt.Errorf("%w: %q holds control characters", ErrUnsafe, name)
	}
	return n, nil
}

// Scan reads a tar stream and calls fn with each entry, its cleaned name and,
// for a regular file, its content. It fails at the first entry that is not a
// directory or regular file, has an unsafe name, or exceeds the limits. fn may
// leave the content unread.
func Scan(r io.Reader, lim Limits, fn func(name string, h *tar.Header, body io.Reader) error) (Stats, error) {
	tr := tar.NewReader(r)
	var st Stats
	for entries := 1; ; entries++ {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return st, nil
		}
		if err != nil {
			return st, err
		}
		if lim.Entries > 0 && entries > lim.Entries {
			return st, fmt.Errorf("%w: more than %d files and directories", ErrTooLarge, lim.Entries)
		}
		name, err := Clean(h.Name)
		if err != nil {
			return st, err
		}
		switch h.Typeflag {
		case tar.TypeDir:
		case tar.TypeReg:
			if h.Size < 0 {
				return st, fmt.Errorf("%w: %s has a negative size", ErrUnsafe, name)
			}
			st.Files++
			if st.Bytes += h.Size; lim.Bytes > 0 && st.Bytes > lim.Bytes {
				return st, fmt.Errorf("%w: more than %d MB", ErrTooLarge, lim.Bytes>>20)
			}
		default:
			return st, fmt.Errorf("%w: %s is a link, device or pipe", ErrUnsafe, name)
		}
		if err := fn(name, h, tr); err != nil {
			return st, err
		}
	}
}

// Extract unpacks a tar stream into dir, which should be empty. Directories
// and files only; modes keep their permission bits, never more, and the owner
// can always read and write.
func Extract(ctx context.Context, r io.Reader, dir string, lim Limits) (Stats, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Stats{}, err
	}
	defer func() { _ = root.Close() }()
	return Scan(r, lim, func(name string, h *tar.Header, body io.Reader) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if h.Typeflag == tar.TypeDir {
			if err := root.MkdirAll(name, 0o700); err != nil {
				return err
			}
			return root.Chmod(name, fs.FileMode(h.Mode)&0o755|0o700) //nolint:gosec // permission bits only
		}
		if parent := path.Dir(name); parent != "." {
			if err := root.MkdirAll(parent, 0o755); err != nil {
				return err
			}
		}
		f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fs.FileMode(h.Mode)&0o755|0o600) //nolint:gosec // permission bits only
		if err != nil {
			return err
		}
		n, err := io.Copy(f, body)
		if err == nil && n != h.Size {
			err = fmt.Errorf("%s ended after %d of %d bytes", name, n, h.Size)
		}
		return errors.Join(err, f.Close())
	})
}

// Empty removes what dir holds, but not dir itself.
func Empty(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := root.RemoveAll(e.Name()); err != nil {
			return err
		}
	}
	return nil
}

// ZstdLevel compresses well without slowing a run's end much.
const ZstdLevel = zstd.SpeedBetterCompression

// NewZstdWriter compresses to w.
func NewZstdWriter(w io.Writer) (*zstd.Encoder, error) {
	return zstd.NewWriter(w, zstd.WithEncoderLevel(ZstdLevel), zstd.WithEncoderConcurrency(1))
}

// maxWindow bounds the memory the decoder may need for one stream.
const maxWindow = 64 << 20

// NewZstdReader decompresses r with bounded memory. Close it after use.
func NewZstdReader(r io.Reader) (*zstd.Decoder, error) {
	return zstd.NewReader(r, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(maxWindow), zstd.WithDecoderMaxWindow(maxWindow))
}
