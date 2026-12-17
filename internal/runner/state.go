package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/tarball"
)

// StateName is the archive of a kept directory, as a run's file.
func StateName(kind string) string { return kind + ".tar.zst" }

// StateMediaType is the media type of such an archive.
const StateMediaType = "application/zstd"

// Kept is the directory of a kind of kept state, or "" for an unknown kind.
func (d Dirs) Kept(kind string) string {
	switch kind {
	case spec.StateMemory:
		return d.Memory
	case spec.StateStorage:
		return d.Storage
	}
	return ""
}

// kept holds the archives of the kept directories, each written once.
type kept struct {
	mu    sync.Mutex
	files map[string]*archiver
}

func (k *kept) get(kind string) *archiver {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.files == nil {
		k.files = map[string]*archiver{}
	}
	a := k.files[kind]
	if a == nil {
		a = &archiver{}
		k.files[kind] = a
	}
	return a
}

// writable checks that the image provides a kept directory the runtime may
// write to.
func writable(dir string) error {
	f, err := os.CreateTemp(dir, ".foreman-check-*")
	if err != nil {
		return fmt.Errorf("the image has no writable %s; build it FROM foreman-claude, or create %s owned by 10001", dir, dir)
	}
	return errors.Join(f.Close(), os.Remove(f.Name()))
}

// restore empties a kept directory and unpacks a tar.zst stream into it.
func restore(ctx context.Context, body io.Reader, dir string, lim tarball.Limits) (tarball.Stats, error) {
	if err := writable(dir); err != nil {
		return tarball.Stats{}, err
	}
	if err := tarball.Empty(dir); err != nil {
		return tarball.Stats{}, err
	}
	zr, err := tarball.NewZstdReader(body)
	if err != nil {
		return tarball.Stats{}, err
	}
	defer zr.Close()
	st, err := tarball.Extract(ctx, zr, dir, lim)
	if err != nil {
		// Half of an earlier state is worse than none.
		return st, errors.Join(err, tarball.Empty(dir))
	}
	return st, nil
}

// stateHandlers serve the kept directories:
//
//   - PUT /v1/state/{kind}?bytes=N&entries=N, before the start: the state the
//     run starts from, as tar.zst, unpacked within the limits given;
//   - POST /v1/state/{kind}, once finished: archives the directory within the
//     run's limits and describes the archive;
//   - GET /v1/state/{kind}/{name}: the archive, from a byte offset.
func (r *Runner) stateHandlers(mux *http.ServeMux) {
	mux.HandleFunc("PUT /v1/state/{kind}", func(w http.ResponseWriter, q *http.Request) {
		dir := r.Dirs.Kept(q.PathValue("kind"))
		if dir == "" {
			http.NotFound(w, q)
			return
		}
		if r.Status().Phase != PhaseWaiting {
			http.Error(w, "the state is restored before the start", http.StatusConflict)
			return
		}
		var lim tarball.Limits
		var err error
		if lim.Bytes, err = strconv.ParseInt(q.URL.Query().Get("bytes"), 10, 64); err == nil {
			lim.Entries, err = strconv.Atoi(q.URL.Query().Get("entries"))
		}
		if err != nil || lim.Bytes <= 0 || lim.Entries <= 0 {
			http.Error(w, "bytes and entries must be positive numbers", http.StatusBadRequest)
			return
		}
		st, err := restore(q.Context(), q.Body, dir, lim)
		if err != nil {
			http.Error(w, fmt.Sprintf("%s could not be restored: %v", dir, err), http.StatusUnprocessableEntity)
			return
		}
		writeJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("POST /v1/state/{kind}", func(w http.ResponseWriter, q *http.Request) {
		kind := q.PathValue("kind")
		dir := r.Dirs.Kept(kind)
		if dir == "" {
			http.NotFound(w, q)
			return
		}
		if r.Status().Phase != PhaseFinished {
			http.Error(w, "the state is archived after the attempt has finished", http.StatusConflict)
			return
		}
		r.mu.Lock()
		p := r.run.Persistence
		r.mu.Unlock()
		if !slices.Contains(p.Kinds(), kind) {
			http.Error(w, "the task does not keep "+kind, http.StatusConflict)
			return
		}
		a := r.kept.get(kind)
		a.once.Do(func() {
			a.file, a.err = archiveState(context.WithoutCancel(q.Context()), dir, filepath.Join(r.Dirs.State, StateName(kind)), kind, p)
		})
		if a.err != nil {
			http.Error(w, a.err.Error(), http.StatusUnprocessableEntity)
			return
		}
		writeJSON(w, http.StatusOK, a.file)
	})
	mux.HandleFunc("GET /v1/state/{kind}/{name}", func(w http.ResponseWriter, q *http.Request) {
		kind := q.PathValue("kind")
		if r.Dirs.Kept(kind) == "" || q.PathValue("name") != StateName(kind) || r.kept.get(kind).file.Name == "" {
			http.NotFound(w, q)
			return
		}
		f, err := os.Open(filepath.Join(r.Dirs.State, StateName(kind))) //nolint:gosec // kind is memory or storage, checked above
		serveFile(w, q, f, err)
	})
}

// archiveState writes a kept directory as tar.zst, within its limits.
func archiveState(ctx context.Context, dir, dest, kind string, p spec.Persistence) (spec.File, error) {
	bytes, entries := p.Limit(kind)
	f, st, err := writeArchive(dest, func(w io.Writer) (tarball.Stats, error) {
		zw, err := tarball.NewZstdWriter(w)
		if err != nil {
			return tarball.Stats{}, err
		}
		st, err := tarball.Write(ctx, dir, zw, tarball.Options{Limits: tarball.Limits{Bytes: bytes, Entries: entries}})
		return st, errors.Join(err, zw.Close())
	})
	if errors.Is(err, tarball.ErrTooLarge) {
		return spec.File{}, fmt.Errorf("%s holds more than its limit of %d MB and %d files", dir, bytes>>20, entries)
	}
	if err != nil {
		return spec.File{}, fmt.Errorf("%s could not be archived: %w", dir, err)
	}
	f.Name, f.Kind, f.MediaType = StateName(kind), "archive", StateMediaType
	f.Description = fmt.Sprintf("%s when the run ended: %d files, %d bytes", dir, st.Files, st.Bytes)
	return f, nil
}

// Restore sends the state a run starts from, as tar.zst, before the start.
func (c *Client) Restore(ctx context.Context, kind string, lim tarball.Limits, body io.Reader) error {
	q := url.Values{"bytes": {strconv.FormatInt(lim.Bytes, 10)}, "entries": {strconv.Itoa(lim.Entries)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, "http://runner/v1/state/"+url.PathEscape(kind)+"?"+q.Encode(), body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", StateMediaType)
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode >= http.StatusBadRequest {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 2000))
		return &Error{res.StatusCode, strings.TrimSpace(string(msg))}
	}
	return nil
}

// ArchiveState asks the finished runner to archive a kept directory.
func (c *Client) ArchiveState(ctx context.Context, kind string) (spec.File, error) {
	res, err := c.do(ctx, http.MethodPost, "state/"+url.PathEscape(kind), nil, nil)
	if err != nil {
		return spec.File{}, err
	}
	defer func() { _ = res.Body.Close() }()
	var f spec.File
	return f, json.NewDecoder(res.Body).Decode(&f)
}

// StateFile opens the archive of a kept directory from offset on.
func (c *Client) StateFile(ctx context.Context, kind string, offset int64) (io.ReadCloser, error) {
	return c.open(ctx, "state/"+url.PathEscape(kind), StateName(kind), offset)
}
