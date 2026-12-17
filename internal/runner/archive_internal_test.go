package runner

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// The archive holds the workspace's files, directories and links, without
// following links out of it, and describes itself correctly.
func TestArchive(t *testing.T) {
	work, state, outside := t.TempDir(), t.TempDir(), t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(outside, "secret"), []byte("not for the archive"), 0o600))
	must(os.MkdirAll(filepath.Join(work, "src", "pkg"), 0o755))
	must(os.WriteFile(filepath.Join(work, "README.md"), []byte("# Hi\n"), 0o644))
	must(os.WriteFile(filepath.Join(work, "src", "pkg", "main.go"), []byte("package main\n"), 0o644))
	must(os.Symlink(filepath.Join(outside, "secret"), filepath.Join(work, "escape")))
	must(os.Symlink("README.md", filepath.Join(work, "readme")))

	dest := filepath.Join(state, ArchiveName)
	f, err := archive(t.Context(), work, dest)
	must(err)
	b, err := os.ReadFile(dest)
	must(err)
	sum := sha256.Sum256(b)
	if f.Size != int64(len(b)) || f.SHA256 != hex.EncodeToString(sum[:]) || f.Name != ArchiveName {
		t.Fatalf("%+v, file of %d bytes", f, len(b))
	}

	gz, err := gzip.NewReader(bytes.NewReader(b))
	must(err)
	tr := tar.NewReader(gz)
	got := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		must(err)
		body, _ := io.ReadAll(tr)
		switch h.Typeflag {
		case tar.TypeSymlink:
			got[h.Name] = "-> " + h.Linkname
		case tar.TypeDir:
			got[h.Name] = "dir"
		default:
			got[h.Name] = string(body)
		}
	}
	want := map[string]string{
		"README.md": "# Hi\n", "readme": "-> README.md", "escape": "-> " + filepath.Join(outside, "secret"),
		"src/": "dir", "src/pkg/": "dir", "src/pkg/main.go": "package main\n",
	}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q", k, got[k], v)
		}
	}
}
