package runner

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"github.com/aurimasniekis/go-foreman/internal/spec"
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
	root, err := os.OpenRoot(work)
	if err != nil {
		return spec.File{}, err
	}
	defer func() { _ = root.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".archive-*")
	if err != nil {
		return spec.File{}, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	h := sha256.New()
	counted := &counter{w: io.MultiWriter(tmp, h)}
	gz, _ := gzip.NewWriterLevel(counted, gzip.BestSpeed)
	tw := tar.NewWriter(gz)
	var total int64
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
		case info.Mode()&fs.ModeSymlink != 0:
			if link, err = root.Readlink(name); err != nil {
				return err
			}
		case info.IsDir(), info.Mode().IsRegular():
		default:
			return nil // devices, sockets and pipes are not kept
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		hdr.Name, hdr.Uname, hdr.Gname = name, "", ""
		if info.IsDir() {
			hdr.Name += "/"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if total += info.Size(); total > MaxArchive {
			return fmt.Errorf("/workspace holds more than %d bytes", MaxArchive)
		}
		f, err := root.Open(name)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		_, err = io.CopyN(tw, f, info.Size())
		return err
	})
	err = errors.Join(err, tw.Close(), gz.Close(), tmp.Sync(), tmp.Close())
	if err != nil {
		return spec.File{}, err
	}
	if err := os.Rename(tmp.Name(), dest); err != nil {
		return spec.File{}, err
	}
	return spec.File{Name: ArchiveName, Kind: "archive", MediaType: "application/gzip", Size: counted.n, SHA256: hex.EncodeToString(h.Sum(nil)),
		Description: "The /workspace directory when the run ended"}, nil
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
