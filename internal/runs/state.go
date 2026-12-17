package runs

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/runner"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/store"
	"github.com/aurimasniekis/go-foreman/internal/tarball"
	"github.com/aurimasniekis/go-foreman/internal/task"
)

// KeepVersions is how many versions of each kind a task keeps.
const KeepVersions = 10

// MaxStateFileText is the largest file of a version shown as text.
const MaxStateFileText = 1 << 20

// StateVersion is one saved version of a task's memory or storage.
type StateVersion struct {
	Version      int64     `json:"version"`
	Format       string    `json:"format" doc:"How the archive is stored: tar+zstd"`
	Size         int64     `json:"size" doc:"Bytes of the archive"`
	SHA256       string    `json:"sha256"`
	Files        int       `json:"files"`
	Bytes        int64     `json:"bytes" doc:"Bytes of its files, unpacked"`
	RunID        string    `json:"run_id,omitempty" doc:"The run that left it"`
	RunNumber    int64     `json:"run_number,omitempty"`
	RestoredFrom int64     `json:"restored_from,omitempty" doc:"The version it is a copy of"`
	CreatedBy    string    `json:"created_by"`
	CreatedAt    time.Time `json:"created_at"`

	path string
}

// StateKind is what a task keeps of one kind.
type StateKind struct {
	Kind    string `json:"kind" enum:"memory,storage"`
	Enabled bool   `json:"enabled" doc:"The task's current revision keeps it"`
	Newest  int64  `json:"newest" doc:"The version the next run starts from; 0: none"`
	// Versions are newest first.
	Versions []StateVersion `json:"versions"`
}

// TaskState is what a task keeps between its runs.
type TaskState struct {
	Memory  StateKind `json:"memory"`
	Storage StateKind `json:"storage"`
}

// StateFile is a file in a version.
type StateFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

func checkKind(kind string) error {
	if kind != spec.StateMemory && kind != spec.StateStorage {
		return apperr.New(apperr.CodeInvalid, "unknown kind %q; use memory or storage", kind)
	}
	return nil
}

// stateDir is where a task keeps the versions of a kind, relative to the
// data directory.
func stateDir(taskID, kind string) string { return filepath.Join("tasks", taskID, kind) }

const stateColumns = `s.version, s.format, s.size, s.sha256, s.files, s.bytes, s.run_id, COALESCE(r.number, 0), s.restored_from, s.created_by, s.created_at, s.path`

const stateFrom = ` FROM task_state s LEFT JOIN runs r ON r.id = s.run_id`

func scanState(row func(...any) error) (StateVersion, error) {
	var v StateVersion
	var created int64
	err := row(&v.Version, &v.Format, &v.Size, &v.SHA256, &v.Files, &v.Bytes, &v.RunID, &v.RunNumber, &v.RestoredFrom, &v.CreatedBy, &created, &v.path)
	v.CreatedAt = sqlitedb.FromMillis(created)
	return v, err
}

// newest is the version of a kind a run would start from; 0 for none.
func newest(ctx context.Context, q Querier, taskID, kind string) (int64, error) {
	var v int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM task_state WHERE task_id = ? AND kind = ?`, taskID, kind).Scan(&v)
	return v, err
}

// bases are the versions an attempt starts from, by kind.
func bases(ctx context.Context, q Querier, taskID string, p spec.Persistence) (map[string]int64, error) {
	out := map[string]int64{}
	for _, kind := range p.Kinds() {
		v, err := newest(ctx, q, taskID, kind)
		if err != nil {
			return nil, err
		}
		out[kind] = v
	}
	return out, nil
}

func (s *Service) findVersion(ctx context.Context, q Querier, taskID, kind string, version int64) (StateVersion, error) {
	v, err := scanState(q.QueryRowContext(ctx, `SELECT `+stateColumns+stateFrom+` WHERE s.task_id = ? AND s.kind = ? AND s.version = ?`, taskID, kind, version).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return v, apperr.New(apperr.CodeNotFound, "the task has no %s version %d", kind, version)
	}
	return v, err
}

func (s *Service) openVersion(v StateVersion) (*os.File, error) {
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.Open(v.path)
}

// State lists what a task keeps.
func (s *Service) State(ctx context.Context, taskKey string) (TaskState, error) {
	q := s.st.Read()
	t, err := task.Find(ctx, q, taskKey)
	if err != nil {
		return TaskState{}, err
	}
	var out TaskState
	for _, k := range []*StateKind{&out.Memory, &out.Storage} {
		if k == &out.Memory {
			k.Kind, k.Enabled = spec.StateMemory, t.Spec.Persistence.Memory
		} else {
			k.Kind, k.Enabled = spec.StateStorage, t.Spec.Persistence.Storage
		}
		rows, err := q.QueryContext(ctx, `SELECT `+stateColumns+stateFrom+` WHERE s.task_id = ? AND s.kind = ? ORDER BY s.version DESC`, t.ID, k.Kind)
		if k.Versions, err = store.Collect(rows, err, func(r *sql.Rows) (StateVersion, error) { return scanState(r.Scan) }); err != nil {
			return out, err
		}
		if len(k.Versions) > 0 {
			k.Newest = k.Versions[0].Version
		}
	}
	return out, nil
}

// OpenStateVersion opens the archive of a version, for a download.
func (s *Service) OpenStateVersion(ctx context.Context, taskKey, kind string, version int64) (task.Task, StateVersion, *os.File, error) {
	if err := checkKind(kind); err != nil {
		return task.Task{}, StateVersion{}, nil, err
	}
	t, err := task.Find(ctx, s.st.Read(), taskKey)
	if err != nil {
		return t, StateVersion{}, nil, err
	}
	v, err := s.findVersion(ctx, s.st.Read(), t.ID, kind, version)
	if err != nil {
		return t, v, nil, err
	}
	f, err := s.openVersion(v)
	if errors.Is(err, os.ErrNotExist) {
		err = apperr.New(apperr.CodeNotFound, "the archive of %s version %d is missing", kind, version)
	}
	return t, v, f, err
}

// scanVersion reads the files of a version.
func (s *Service) scanVersion(ctx context.Context, taskKey, kind string, version int64, fn func(name string, h *tar.Header, body io.Reader) error) (StateVersion, error) {
	_, v, f, err := s.OpenStateVersion(ctx, taskKey, kind, version)
	if err != nil {
		return v, err
	}
	defer func() { _ = f.Close() }()
	zr, err := tarball.NewZstdReader(f)
	if err != nil {
		return v, err
	}
	defer zr.Close()
	limit := max(v.Bytes, spec.MemoryMaxMB<<20)
	_, err = tarball.Scan(zr, tarball.Limits{Bytes: limit, Entries: spec.StorageMaxFiles}, fn)
	return v, err
}

// StateFiles lists the files of a version.
func (s *Service) StateFiles(ctx context.Context, taskKey, kind string, version int64) ([]StateFile, error) {
	out := []StateFile{}
	_, err := s.scanVersion(ctx, taskKey, kind, version, func(name string, h *tar.Header, _ io.Reader) error {
		if h.Typeflag == tar.TypeReg {
			out = append(out, StateFile{Path: name, Size: h.Size})
		}
		return nil
	})
	return out, err
}

var errFound = errors.New("found")

// StateFileText returns one file of a version, if it is text of at most
// MaxStateFileText bytes.
func (s *Service) StateFileText(ctx context.Context, taskKey, kind string, version int64, name string) (StateVersion, []byte, error) {
	var body []byte
	v, err := s.scanVersion(ctx, taskKey, kind, version, func(n string, h *tar.Header, r io.Reader) error {
		if n != name || h.Typeflag != tar.TypeReg {
			return nil
		}
		if h.Size > MaxStateFileText {
			return apperr.New(apperr.CodeInvalid, "%s has %d bytes; files larger than 1 MB are only in the download", name, h.Size)
		}
		b, err := io.ReadAll(io.LimitReader(r, MaxStateFileText))
		if err != nil {
			return err
		}
		if !utf8.Valid(b) || slices.Contains(b, 0) {
			return apperr.New(apperr.CodeInvalid, "%s is not text; download the version to read it", name)
		}
		body = b
		return errFound
	})
	if errors.Is(err, errFound) {
		return v, body, nil
	}
	if err == nil {
		err = apperr.New(apperr.CodeNotFound, "%s version %d has no file %s", kind, version, name)
	}
	return StateVersion{}, nil, err
}

// linkOrCopy makes dst the same file as src: a hard link, or a copy where
// links are not possible.
func linkOrCopy(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if os.Link(src, dst) == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Sync(), out.Close())
}

// addVersion stores an archive as the next version of a kind and prunes the
// oldest beyond KeepVersions. The file at src is linked, not moved. It
// returns the new version, the file it made, and the files of pruned
// versions to remove after the commit.
func (s *Service) addVersion(ctx context.Context, tx *sqlitedb.Tx, taskID, kind, src string, v StateVersion) (StateVersion, string, []string, error) {
	var last int64
	err := tx.QueryRowContext(ctx, `INSERT INTO task_state_counters (task_id, kind, last) VALUES (?, ?, 1)
		ON CONFLICT (task_id, kind) DO UPDATE SET last = last + 1 RETURNING last`, taskID, kind).Scan(&last)
	if err != nil {
		return v, "", nil, err
	}
	v.Version, v.Format, v.CreatedAt = last, spec.StateFormat, sqlitedb.FromMillis(tx.NowMillis())
	v.path = filepath.ToSlash(filepath.Join(stateDir(taskID, kind), strconv.FormatInt(last, 10)+".tar.zst"))
	made := filepath.Join(s.dir, filepath.FromSlash(v.path))
	_ = os.Remove(made) // left by a transaction that failed
	if err := linkOrCopy(src, made); err != nil {
		return v, "", nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO task_state (task_id, kind, version, format, size, sha256, files, bytes, path, run_id, attempt_id, restored_from, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, taskID, kind, v.Version, v.Format, v.Size, v.SHA256, v.Files, v.Bytes, v.path,
		v.RunID, "", v.RestoredFrom, v.CreatedBy, tx.NowMillis()); err != nil {
		return v, made, nil, err
	}
	rows, err := tx.QueryContext(ctx, `DELETE FROM task_state WHERE task_id = ?1 AND kind = ?2 AND version IN
		(SELECT version FROM task_state WHERE task_id = ?1 AND kind = ?2 ORDER BY version DESC LIMIT -1 OFFSET ?3) RETURNING path`, taskID, kind, KeepVersions)
	pruned, err := store.Collect(rows, err, func(r *sql.Rows) (string, error) { var p string; return p, r.Scan(&p) })
	return v, made, pruned, err
}

func (s *Service) removeState(paths []string) {
	for _, p := range paths {
		if err := os.Remove(filepath.Join(s.dir, filepath.FromSlash(p))); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.log.Warn("remove a state version", "path", p, "error", err)
		}
	}
}

// RestoreStateVersion copies a version as the newest, so that the next run
// starts from it.
func (s *Service) RestoreStateVersion(ctx context.Context, taskKey, kind string, version int64) (StateVersion, error) {
	if err := checkKind(kind); err != nil {
		return StateVersion{}, err
	}
	var out StateVersion
	var made string
	var pruned []string
	err := s.st.Tx(ctx, "task.state.restore", func(tx *sqlitedb.Tx) error {
		t, err := task.Find(ctx, tx, taskKey)
		if err != nil {
			return err
		}
		v, err := s.findVersion(ctx, tx, t.ID, kind, version)
		if err != nil {
			return err
		}
		v.RunID, v.RunNumber, v.RestoredFrom, v.CreatedBy = "", 0, version, store.ActorName(ctx)
		if out, made, pruned, err = s.addVersion(ctx, tx, t.ID, kind, filepath.Join(s.dir, filepath.FromSlash(v.path)), v); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "task", Action: "state.restore", ID: t.ID, Name: t.Slug,
			Details: map[string]any{"kind": kind, "from": version, "version": out.Version}})
	})
	if err != nil {
		if made != "" {
			_ = os.Remove(made)
		}
		return StateVersion{}, err
	}
	s.removeState(pruned)
	return out, nil
}

// ClearState removes every version of a kind. The next run starts empty.
func (s *Service) ClearState(ctx context.Context, taskKey, kind string) error {
	if err := checkKind(kind); err != nil {
		return err
	}
	var gone []string
	err := s.st.Tx(ctx, "task.state.clear", func(tx *sqlitedb.Tx) error {
		t, err := task.Find(ctx, tx, taskKey)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `DELETE FROM task_state WHERE task_id = ? AND kind = ? RETURNING path`, t.ID, kind)
		if gone, err = store.Collect(rows, err, func(r *sql.Rows) (string, error) { var p string; return p, r.Scan(&p) }); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "task", Action: "state.clear", ID: t.ID, Name: t.Slug,
			Details: map[string]any{"kind": kind, "versions": len(gone)}})
	})
	if err == nil {
		s.removeState(gone)
	}
	return err
}

// OpenBase opens the version an attempt starts from, for its agent.
func (s *Service) OpenBase(ctx context.Context, agentID, attemptID, kind string) (StateVersion, *os.File, error) {
	if err := checkKind(kind); err != nil {
		return StateVersion{}, nil, err
	}
	q := s.st.Read()
	c, err := s.current(ctx, q, agentID, attemptID)
	if err != nil {
		return StateVersion{}, nil, err
	}
	var raw, taskID string
	if err := q.QueryRowContext(ctx, `SELECT a.state_base, r.task_id FROM run_attempts a JOIN runs r ON r.id = a.run_id WHERE a.id = ?`, attemptID).Scan(&raw, &taskID); err != nil {
		return StateVersion{}, nil, err
	}
	var base map[string]int64
	if err := json.Unmarshal([]byte(raw), &base); err != nil {
		return StateVersion{}, nil, err
	}
	if base[kind] == 0 {
		return StateVersion{}, nil, apperr.New(apperr.CodeNotFound, "run %s starts without %s", c.runID, kind)
	}
	v, err := s.findVersion(ctx, q, taskID, kind, base[kind])
	if err != nil {
		return v, nil, err
	}
	f, err := s.openVersion(v)
	if errors.Is(err, os.ErrNotExist) {
		err = apperr.New(apperr.CodeNotFound, "the archive of %s version %d is missing", kind, v.Version)
	}
	return v, f, err
}

// upload is an archive of kept state an attempt sent, checked before the
// attempt is finished.
type upload struct {
	path    string
	version StateVersion
	problem string
}

// uploadedState checks what an attempt uploaded of each kind its run keeps.
// It runs outside the transaction: reading a large archive takes a while.
func (s *Service) uploadedState(runID, attemptID string, p spec.Persistence, problems map[string]string) map[string]upload {
	out := map[string]upload{}
	for _, kind := range p.Kinds() {
		u := upload{path: filepath.Join(s.Dir(runID), "attempts", attemptID, kind, runner.StateName(kind))}
		switch {
		case problems[kind] != "":
			u.problem = problems[kind]
		default:
			v, err := checkArchive(u.path, p, kind)
			switch {
			case errors.Is(err, os.ErrNotExist):
				u.problem = "the agent sent no archive of it"
			case err != nil:
				u.problem = "its archive cannot be used: " + err.Error()
			}
			u.version = v
		}
		out[kind] = u
	}
	return out
}

// counted says "1 file" or "2 files".
func counted[N int | int64](n N, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// dropStateUploads removes what an attempt that ended sent of its memory and
// storage, parts of unfinished uploads included.
func (s *Service) dropStateUploads(runID, attemptID string) {
	for _, kind := range []string{spec.StateMemory, spec.StateStorage} {
		if err := os.RemoveAll(filepath.Join(s.Dir(runID), "attempts", attemptID, kind)); err != nil {
			s.log.Warn("removing an attempt's state upload", "run", runID, "attempt", attemptID, "kind", kind, "error", err)
		}
	}
}

// checkArchive reads an uploaded archive whole: it must unpack within the
// kind's limits, as files and directories only.
func checkArchive(name string, p spec.Persistence, kind string) (StateVersion, error) {
	f, err := os.Open(name)
	if err != nil {
		return StateVersion{}, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	counted := &countingReader{r: io.TeeReader(f, h)}
	zr, err := tarball.NewZstdReader(counted)
	if err != nil {
		return StateVersion{}, err
	}
	defer zr.Close()
	limit, entries := p.Limit(kind)
	st, err := tarball.Scan(zr, tarball.Limits{Bytes: limit, Entries: entries}, func(string, *tar.Header, io.Reader) error { return nil })
	if err != nil {
		return StateVersion{}, err
	}
	// The rest of the stream, such as zstd's end, counts for the checksum.
	if _, err := io.Copy(io.Discard, zr); err != nil {
		return StateVersion{}, err
	}
	if _, err := io.Copy(io.Discard, counted); err != nil {
		return StateVersion{}, err
	}
	return StateVersion{Size: counted.n, SHA256: hex.EncodeToString(h.Sum(nil)), Files: st.Files, Bytes: st.Bytes}, nil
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

// saveState keeps what a finished attempt left, when its outcome and the
// task's policy allow it and nothing newer was saved since it started. It
// says what happened in a note per kind and returns the files to remove
// after the commit.
func (s *Service) saveState(ctx context.Context, tx *sqlitedb.Tx, run spec.Run, attemptID, state string, uploads map[string]upload) (notes []string, made, pruned []string, err error) {
	p := run.Persistence
	if !p.Enabled() {
		return nil, nil, nil, nil
	}
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT state_base FROM run_attempts WHERE id = ?`, attemptID).Scan(&raw); err != nil {
		return nil, nil, nil, err
	}
	var base map[string]int64
	if err := json.Unmarshal([]byte(raw), &base); err != nil {
		return nil, nil, nil, err
	}
	for _, kind := range p.Kinds() {
		u := uploads[kind]
		why := ""
		switch {
		case state == spec.StateCancelled:
			why = "cancelled runs never keep it"
		case !p.Saves(state):
			why = fmt.Sprintf("the run ended %s and the task keeps it only from succeeded runs", state)
		case u.problem != "":
			why = u.problem
		}
		if why == "" {
			now, err := newest(ctx, tx, run.TaskID, kind)
			if err != nil {
				return nil, nil, nil, err
			}
			if now != base[kind] {
				why = fmt.Sprintf("the run started from version %d, but version %d was saved since", base[kind], now)
			}
		}
		if why != "" {
			notes = append(notes, fmt.Sprintf("The %s was not kept: %s.", kind, why))
			continue
		}
		v := u.version
		v.RunID, v.CreatedBy = run.RunID, run.Name()
		v, file, gone, err := s.addVersion(ctx, tx, run.TaskID, kind, u.path, v)
		if file != "" {
			made = append(made, file)
		}
		if err != nil {
			return nil, made, nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE task_state SET attempt_id = ? WHERE task_id = ? AND kind = ? AND version = ?`, attemptID, run.TaskID, kind, v.Version); err != nil {
			return nil, made, nil, err
		}
		pruned = append(pruned, gone...)
		notes = append(notes, fmt.Sprintf("Kept the %s as version %d: %s, %s.", kind, v.Version, counted(v.Files, "file"), counted(v.Bytes, "byte")))
	}
	return notes, made, pruned, nil
}

// stateNotes records what saveState said.
func (s *Service) stateNotes(ctx context.Context, runID string, notes []string) {
	for _, n := range notes {
		s.appendServer(ctx, runID, event.Log{Level: "info", Message: n})
	}
}

// finishing checks the state archives of an attempt about to finish, before
// the transaction that finishes it.
func (s *Service) finishing(ctx context.Context, agentID, attemptID string, problems map[string]string) (map[string]upload, error) {
	q := s.st.Read()
	c, err := s.current(ctx, q, agentID, attemptID)
	if err != nil {
		return nil, err
	}
	var sp string
	if err := q.QueryRowContext(ctx, `SELECT spec FROM runs WHERE id = ?`, c.runID).Scan(&sp); err != nil {
		return nil, err
	}
	var run spec.Run
	if err := json.Unmarshal([]byte(sp), &run); err != nil {
		return nil, err
	}
	return s.uploadedState(c.runID, attemptID, run.Persistence, problems), nil
}
