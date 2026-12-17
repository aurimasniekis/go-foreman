package runner

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/tarball"
)

// What a run leaves in /storage is archived within its limit and restored
// into the next run's empty directory.
func TestStateRoundTrip(t *testing.T) {
	storage, state, next := t.TempDir(), t.TempDir(), t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(storage, "cache"), 0o755))
	must(os.WriteFile(filepath.Join(storage, "note.txt"), []byte("left by run 1\n"), 0o644))
	must(os.WriteFile(filepath.Join(storage, "cache", "x.json"), []byte("{}"), 0o644))
	p := spec.Persistence{Storage: true, StorageMB: 1}

	dest := filepath.Join(state, StateName(spec.StateStorage))
	f, err := archiveState(t.Context(), storage, dest, spec.StateStorage, p)
	must(err)
	b, err := os.ReadFile(dest)
	must(err)
	sum := sha256.Sum256(b)
	if f.Name != "storage.tar.zst" || f.MediaType != StateMediaType || f.Size != int64(len(b)) || f.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("%+v", f)
	}

	// The next run's directory may hold leftovers of a failed earlier try.
	must(os.WriteFile(filepath.Join(next, "stale"), nil, 0o600))
	limit, entries := p.Limit(spec.StateStorage)
	st, err := restore(t.Context(), bytes.NewReader(b), next, tarball.Limits{Bytes: limit, Entries: entries})
	must(err)
	if st.Files != 2 {
		t.Errorf("%+v", st)
	}
	if got, _ := os.ReadFile(filepath.Join(next, "note.txt")); string(got) != "left by run 1\n" {
		t.Errorf("note.txt: %q", got)
	}
	if _, err := os.Stat(filepath.Join(next, "stale")); err == nil {
		t.Error("the directory was not emptied first")
	}

	// More than the limit is not archived, and says so.
	must(os.WriteFile(filepath.Join(storage, "big"), make([]byte, 2<<20), 0o644))
	if _, err := archiveState(t.Context(), storage, dest+"2", spec.StateStorage, p); err == nil || !strings.Contains(err.Error(), "more than its limit of 1 MB") {
		t.Errorf("%v", err)
	}
}

// An image without the directory fails clearly.
func TestStateNeedsTheDirectory(t *testing.T) {
	err := writable(filepath.Join(t.TempDir(), "storage"))
	if err == nil || !strings.Contains(err.Error(), "FROM foreman-claude") {
		t.Errorf("%v", err)
	}
}
