package tarball_test

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-foreman/internal/tarball"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// A directory written and compressed comes back the same, without its links.
func TestRoundTrip(t *testing.T) {
	src, dst, outside := t.TempDir(), t.TempDir(), t.TempDir()
	must(t, os.MkdirAll(filepath.Join(src, "notes", "deep"), 0o755))
	must(t, os.WriteFile(filepath.Join(src, "MEMORY.md"), []byte("- remember me\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(src, "notes", "deep", "a.txt"), bytes.Repeat([]byte("a"), 100_000), 0o600))
	// WriteFile is filtered by the umask, so the modes are set explicitly.
	must(t, os.WriteFile(filepath.Join(src, "run.sh"), []byte("#!/bin/sh\n"), 0o755))
	must(t, os.Chmod(filepath.Join(src, "run.sh"), os.ModeSetuid|0o755)) // setuid is dropped
	must(t, os.WriteFile(filepath.Join(outside, "secret"), []byte("not for the archive"), 0o600))
	must(t, os.Symlink(filepath.Join(outside, "secret"), filepath.Join(src, "escape")))

	var buf bytes.Buffer
	zw, err := tarball.NewZstdWriter(&buf)
	must(t, err)
	st, err := tarball.Write(t.Context(), src, zw, tarball.Options{Limits: tarball.Limits{Bytes: 1 << 20, Entries: 10}})
	must(t, err)
	must(t, zw.Close())
	if st.Files != 3 || st.Bytes != 100_000+14+10 {
		t.Fatalf("%+v", st)
	}
	if buf.Len() > 2000 {
		t.Errorf("compressed to %d bytes", buf.Len())
	}

	zr, err := tarball.NewZstdReader(&buf)
	must(t, err)
	defer zr.Close()
	got, err := tarball.Extract(t.Context(), zr, dst, tarball.Limits{Bytes: 1 << 20, Entries: 10})
	must(t, err)
	if got != st {
		t.Fatalf("%+v, wrote %+v", got, st)
	}
	b, err := os.ReadFile(filepath.Join(dst, "MEMORY.md"))
	if err != nil || string(b) != "- remember me\n" {
		t.Fatalf("%q %v", b, err)
	}
	if info, err := os.Stat(filepath.Join(dst, "notes", "deep", "a.txt")); err != nil || info.Size() != 100_000 {
		t.Fatalf("%v %v", info, err)
	}
	// Extract creates files with the archive's bits within 0755 (plus 0600),
	// filtered by the umask. The umask is read from a probe file made the same
	// way, so the mode is checked exactly: no setuid, and the bits the umask
	// allows of 0755.
	probe := filepath.Join(t.TempDir(), "probe")
	must(t, os.WriteFile(probe, nil, 0o777))
	pi, err := os.Stat(probe)
	must(t, err)
	want := pi.Mode().Perm() & 0o755
	if info, err := os.Stat(filepath.Join(dst, "run.sh")); err != nil {
		t.Fatal(err)
	} else if info.Mode()&os.ModeSetuid != 0 || info.Mode().Perm() != want {
		t.Fatalf("run.sh: %v, want %o", info.Mode(), want)
	}
	if _, err := os.Lstat(filepath.Join(dst, "escape")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the link was kept: %v", err)
	}
}

// Writing stops at the limits.
func TestWriteLimits(t *testing.T) {
	src := t.TempDir()
	for _, n := range []string{"a", "b", "c"} {
		must(t, os.WriteFile(filepath.Join(src, n), bytes.Repeat([]byte("x"), 1000), 0o600))
	}
	for _, lim := range []tarball.Limits{{Bytes: 2500}, {Entries: 2}} {
		if _, err := tarball.Write(t.Context(), src, io.Discard, tarball.Options{Limits: lim}); !errors.Is(err, tarball.ErrTooLarge) {
			t.Errorf("%+v: %v", lim, err)
		}
	}
}

type entry struct {
	name     string
	typ      byte
	body     string
	size     int64
	linkname string
}

func archive(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: 0o644, Size: int64(len(e.body)), Linkname: e.linkname}
		if e.size != 0 {
			h.Size = e.size
		}
		if e.typ != tar.TypeReg {
			h.Size = 0
		}
		must(t, tw.WriteHeader(h))
		if e.typ == tar.TypeReg {
			_, _ = io.WriteString(tw, e.body)
			if e.size > int64(len(e.body)) {
				_, _ = tw.Write(make([]byte, e.size-int64(len(e.body))))
			}
		}
	}
	must(t, tw.Close())
	return buf.Bytes()
}

// Archives from a run are hostile: nothing they hold may land outside the
// target or be anything but a plain file or directory, and they are bounded.
func TestExtractRefuses(t *testing.T) {
	lim := tarball.Limits{Bytes: 1000, Entries: 5}
	for name, tc := range map[string]struct {
		entries []entry
		want    error
	}{
		"parent":        {[]entry{{name: "../escape", typ: tar.TypeReg, body: "x"}}, tarball.ErrUnsafe},
		"inner parent":  {[]entry{{name: "a/../../escape", typ: tar.TypeReg, body: "x"}}, tarball.ErrUnsafe},
		"absolute":      {[]entry{{name: "/etc/passwd", typ: tar.TypeReg, body: "x"}}, tarball.ErrUnsafe},
		"backslash":     {[]entry{{name: `a\..\..\b`, typ: tar.TypeReg, body: "x"}}, tarball.ErrUnsafe},
		"control":       {[]entry{{name: "a\nb", typ: tar.TypeReg, body: "x"}}, tarball.ErrUnsafe},
		"symlink":       {[]entry{{name: "l", typ: tar.TypeSymlink, linkname: "/etc"}}, tarball.ErrUnsafe},
		"inner symlink": {[]entry{{name: "l", typ: tar.TypeSymlink, linkname: "a"}}, tarball.ErrUnsafe},
		"hard link":     {[]entry{{name: "l", typ: tar.TypeLink, linkname: "/etc/passwd"}}, tarball.ErrUnsafe},
		"device":        {[]entry{{name: "d", typ: tar.TypeChar}}, tarball.ErrUnsafe},
		"block":         {[]entry{{name: "d", typ: tar.TypeBlock}}, tarball.ErrUnsafe},
		"pipe":          {[]entry{{name: "p", typ: tar.TypeFifo}}, tarball.ErrUnsafe},
		"oversized":     {[]entry{{name: "big", typ: tar.TypeReg, size: 1001}}, tarball.ErrTooLarge},
		"oversized sum": {[]entry{{name: "a", typ: tar.TypeReg, size: 600}, {name: "b", typ: tar.TypeReg, size: 600}}, tarball.ErrTooLarge},
		"too many files": {[]entry{{name: "1", typ: tar.TypeDir}, {name: "2", typ: tar.TypeDir}, {name: "3", typ: tar.TypeDir},
			{name: "4", typ: tar.TypeDir}, {name: "5", typ: tar.TypeDir}, {name: "6", typ: tar.TypeDir}}, tarball.ErrTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			dst := filepath.Join(parent, "dst")
			must(t, os.Mkdir(dst, 0o700))
			_, err := tarball.Extract(t.Context(), bytes.NewReader(archive(t, tc.entries...)), dst, lim)
			if !errors.Is(err, tc.want) {
				t.Fatalf("%v, want %v", err, tc.want)
			}
			if _, err := os.Lstat(filepath.Join(parent, "escape")); err == nil {
				t.Error("a file landed outside the target")
			}
		})
	}
}

// A link already in the target cannot lead a file outside it.
func TestExtractStaysInRoot(t *testing.T) {
	dst, outside := t.TempDir(), t.TempDir()
	must(t, os.Symlink(outside, filepath.Join(dst, "out")))
	_, err := tarball.Extract(t.Context(), bytes.NewReader(archive(t, entry{name: "out/x", typ: tar.TypeReg, body: "x"})), dst, tarball.Limits{})
	if err == nil {
		t.Fatal("wrote through a link")
	}
	if _, err := os.Stat(filepath.Join(outside, "x")); err == nil {
		t.Error("the file landed outside the target")
	}
}

// A zstd stream that would need a huge window is refused.
func TestZstdBounded(t *testing.T) {
	// A frame header announcing a 2 GiB window (exponent 21 + 10 = 31).
	frame := []byte{0x28, 0xb5, 0x2f, 0xfd, 0x00, 0xa8}
	zr, err := tarball.NewZstdReader(bytes.NewReader(append(frame, make([]byte, 16)...)))
	must(t, err)
	defer zr.Close()
	if _, err := io.ReadAll(zr); err == nil || !strings.Contains(strings.ToLower(err.Error()), "window") {
		t.Errorf("%v", err)
	}
}

func TestEmpty(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	must(t, os.MkdirAll(filepath.Join(dir, "a", "b"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "a", "b", "c"), nil, 0o600))
	must(t, os.WriteFile(filepath.Join(outside, "keep"), nil, 0o600))
	must(t, os.Symlink(outside, filepath.Join(dir, "link")))
	must(t, tarball.Empty(dir))
	if es, _ := os.ReadDir(dir); len(es) != 0 {
		t.Errorf("%v", es)
	}
	if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
		t.Errorf("emptied through a link: %v", err)
	}
}
