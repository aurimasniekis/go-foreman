package runner

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/tarball"
)

// ArchiveName is the workspace archive's name, as a run's file.
const ArchiveName = "workspace.tar.gz"

// MaxArchive is the most the workspace archive may hold, before compression.
const MaxArchive = 1 << 30

// archiver writes the workspace archive once, when the agent first asks.
type archiver struct {
	once sync.Once
	file spec.File
	err  error
}

// archive writes /workspace into the state directory as a gzip'd tar: files,
// directories and symbolic links (not followed), in a stable order.
func archive(ctx context.Context, work, dest string) (spec.File, error) {
	var gz *gzip.Writer
	f, _, err := writeArchive(dest, func(w io.Writer) (tarball.Stats, error) {
		gz, _ = gzip.NewWriterLevel(w, gzip.BestSpeed)
		st, err := tarball.Write(ctx, work, gz, tarball.Options{Links: true, Limits: tarball.Limits{Bytes: MaxArchive}})
		if errors.Is(err, tarball.ErrTooLarge) {
			err = fmt.Errorf("/workspace holds more than %d bytes", MaxArchive)
		}
		return st, errors.Join(err, gz.Close())
	})
	if err != nil {
		return spec.File{}, err
	}
	f.Name, f.Kind, f.MediaType, f.Description = ArchiveName, "archive", "application/gzip", "The /workspace directory when the run ended"
	return f, nil
}

// writeArchive writes an archive next to dest and moves it there once it is
// complete, and measures what was written.
func writeArchive(dest string, write func(io.Writer) (tarball.Stats, error)) (spec.File, tarball.Stats, error) {
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".archive-*")
	if err != nil {
		return spec.File{}, tarball.Stats{}, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() //nolint:gosec // a temporary file of our own
	h := sha256.New()
	counted := &counter{w: io.MultiWriter(tmp, h)}
	st, err := write(counted)
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return spec.File{}, st, err
	}
	if err := os.Rename(tmp.Name(), dest); err != nil { //nolint:gosec // dest is the runner's own state file
		return spec.File{}, st, err
	}
	return spec.File{Size: counted.n, SHA256: hex.EncodeToString(h.Sum(nil))}, st, nil
}

type counter struct {
	w io.Writer
	n int64
}

func (c *counter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// archiveHandlers serve POST /v1/workspace, which writes the archive once the
// attempt has finished and describes it, and GET /v1/workspace/{name}, which
// serves it from a byte offset.
func (r *Runner) archiveHandlers(mux *http.ServeMux) {
	dest := func() string { return filepath.Join(r.Dirs.State, ArchiveName) }
	mux.HandleFunc("POST /v1/workspace", func(w http.ResponseWriter, q *http.Request) {
		if r.Status().Phase != PhaseFinished {
			http.Error(w, "the workspace is archived after the attempt has finished", http.StatusConflict)
			return
		}
		r.archive.once.Do(func() {
			r.archive.file, r.archive.err = archive(context.WithoutCancel(q.Context()), r.Dirs.Work, dest())
		})
		if r.archive.err != nil {
			http.Error(w, "the workspace cannot be archived: "+r.archive.err.Error(), http.StatusUnprocessableEntity)
			return
		}
		writeJSON(w, http.StatusOK, r.archive.file)
	})
	mux.HandleFunc("GET /v1/workspace/{name}", func(w http.ResponseWriter, q *http.Request) {
		if q.PathValue("name") != ArchiveName || r.archive.file.Name == "" {
			http.NotFound(w, q)
			return
		}
		f, err := os.Open(dest())
		serveFile(w, q, f, err)
	})
}

// Archive asks the runner to archive /workspace and describes the archive.
func (c *Client) Archive(ctx context.Context) (spec.File, error) {
	res, err := c.do(ctx, http.MethodPost, "workspace", nil, nil)
	if err != nil {
		return spec.File{}, err
	}
	defer func() { _ = res.Body.Close() }()
	var f spec.File
	return f, json.NewDecoder(res.Body).Decode(&f)
}

// ArchiveFile opens the workspace archive from offset on.
func (c *Client) ArchiveFile(ctx context.Context, offset int64) (io.ReadCloser, error) {
	return c.open(ctx, "workspace", ArchiveName, offset)
}
