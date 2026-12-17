package runs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"

	"github.com/aurimasniekis/go-foreman/internal/schema"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/store"
)

// Categories of files a run keeps.
const (
	CategoryResult    = "result"
	CategoryLog       = "log"
	CategoryWorkspace = "workspace"
)

// Artifact is a file a run kept.
type Artifact struct {
	ID          string    `json:"id"`
	AttemptID   string    `json:"attempt_id"`
	Category    string    `json:"category" enum:"result,log,workspace"`
	Kind        string    `json:"kind"`
	Name        string    `json:"name"`
	MediaType   string    `json:"media_type"`
	Size        int64     `json:"size"`
	SHA256      string    `json:"sha256"`
	Description string    `json:"description,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	Expired     bool      `json:"expired,omitempty" doc:"Removed by retention; only the record is left"`
}

// cleanName accepts plain relative paths only.
func cleanName(name string) (string, error) {
	switch {
	case name == "" || len(name) > 200 || !utf8.ValidString(name):
		return "", apperr.New(apperr.CodeInvalid, "a file name must be 1 to 200 bytes of UTF-8")
	case name == "." || name != path.Clean(name) || !filepath.IsLocal(name) || strings.ContainsAny(name, "\\:"):
		return "", apperr.New(apperr.CodeInvalid, "%q is not a plain relative path", name)
	case strings.ContainsFunc(name, func(c rune) bool { return c < ' ' || c == 0x7f }):
		return "", apperr.New(apperr.CodeInvalid, "the file name contains control characters")
	}
	return name, nil
}

// Upload describes a file an agent sends.
type Upload struct {
	Category, Kind, Name, MediaType, Description, SHA256 string
	Size                                                 int64
}

// Keep stores a file of an attempt. It is written next to its final place,
// checked against the size and checksum the agent announced, then moved.
func (s *Service) Keep(ctx context.Context, agentID, attemptID string, u Upload, body io.Reader) (Artifact, error) {
	c, err := s.current(ctx, s.st.Read(), agentID, attemptID)
	if err != nil {
		return Artifact{}, err
	}
	if u.Category != CategoryResult && u.Category != CategoryLog && u.Category != CategoryWorkspace {
		return Artifact{}, apperr.New(apperr.CodeInvalid, "unknown file category %q", u.Category)
	}
	if u.Name, err = cleanName(u.Name); err != nil {
		return Artifact{}, err
	}
	if u.MediaType == "" {
		u.MediaType = mime.TypeByExtension(path.Ext(u.Name))
		if u.MediaType == "" {
			u.MediaType = "application/octet-stream"
		}
	}
	if u.Kind == "" {
		u.Kind = "file"
	}
	dir := filepath.Join(s.Dir(c.runID), "attempts", attemptID, u.Category)
	final := filepath.Join(dir, filepath.FromSlash(u.Name))
	if err := os.MkdirAll(filepath.Dir(final), 0o700); err != nil {
		return Artifact{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(final), ".upload-*")
	if err != nil {
		return Artifact{}, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(body, u.Size+1))
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return Artifact{}, fmt.Errorf("receive %s: %w", u.Name, err)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if n != u.Size || (u.SHA256 != "" && !strings.EqualFold(sum, u.SHA256)) {
		return Artifact{}, apperr.New(apperr.CodeInvalid, "%s arrived with %d bytes and checksum %s, not as announced", u.Name, n, sum)
	}
	if err := os.Rename(tmp.Name(), final); err != nil {
		return Artifact{}, err
	}
	id, err := ulid.NewPrefixed("art")
	if err != nil {
		return Artifact{}, err
	}
	rel, _ := filepath.Rel(s.dir, final)
	err = s.st.Tx(ctx, "run.artifact", func(tx *sqlitedb.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO artifacts (id, run_id, attempt_id, category, kind, name, media_type, size, sha256, description, path, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (attempt_id, category, name) DO UPDATE SET kind = excluded.kind, media_type = excluded.media_type, size = excluded.size,
				sha256 = excluded.sha256, description = excluded.description, path = excluded.path, created_at = excluded.created_at, deleted_at = 0`,
			id, c.runID, attemptID, u.Category, u.Kind, u.Name, u.MediaType, n, sum, u.Description, filepath.ToSlash(rel), tx.NowMillis())
		if err != nil {
			return err
		}
		return s.st.Notify(ctx, tx, store.Change{Kind: "run", Action: "update", ID: c.runID})
	})
	if err != nil {
		return Artifact{}, err
	}
	return Artifact{ID: id, AttemptID: attemptID, Category: u.Category, Kind: u.Kind, Name: u.Name, MediaType: u.MediaType, Size: n, SHA256: sum, Description: u.Description, CreatedAt: s.now()}, nil
}

const artifactColumns = `id, attempt_id, category, kind, name, media_type, size, sha256, description, created_at, deleted_at`

func scanArtifact(row func(...any) error) (Artifact, error) {
	var a Artifact
	var created, deleted int64
	err := row(&a.ID, &a.AttemptID, &a.Category, &a.Kind, &a.Name, &a.MediaType, &a.Size, &a.SHA256, &a.Description, &created, &deleted)
	a.CreatedAt, a.Expired = sqlitedb.FromMillis(created), deleted != 0
	return a, err
}

// Artifacts lists the files of a run: of every attempt, results first.
func (s *Service) Artifacts(ctx context.Context, runID string) ([]Artifact, error) {
	rows, err := s.st.Read().QueryContext(ctx, `SELECT `+artifactColumns+` FROM artifacts WHERE run_id = ?
		ORDER BY CASE category WHEN 'result' THEN 0 WHEN 'workspace' THEN 1 ELSE 2 END, attempt_id DESC, name`, runID)
	return store.Collect(rows, err, func(r *sql.Rows) (Artifact, error) { return scanArtifact(r.Scan) })
}

// Open opens a file of a run.
func (s *Service) Open(ctx context.Context, runID, artifactID string) (Artifact, *os.File, error) {
	var rel string
	a, err := scanArtifact(func(dst ...any) error {
		return s.st.Read().QueryRowContext(ctx, `SELECT `+artifactColumns+`, path FROM artifacts WHERE id = ? AND run_id = ?`, artifactID, runID).
			Scan(append(dst, &rel)...)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return a, nil, apperr.New(apperr.CodeNotFound, "no such file")
	}
	if err != nil {
		return a, nil, err
	}
	if a.Expired {
		return a, nil, apperr.New(apperr.CodeNotFound, "%s was removed when its retention ended", a.Name)
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return a, nil, err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(filepath.FromSlash(rel))
	return a, f, err
}

// checkJSON validates a JSON result against its schema on the server.
func (s *Service) checkJSON(ctx context.Context, tx *sqlitedb.Tx, attemptID string, want spec.Result, files []spec.File) string {
	if want.Type != spec.ResultJSON || len(want.Schema) == 0 {
		return ""
	}
	sch, err := schema.Compile(want.Schema)
	if err != nil {
		return "The task's result schema cannot be used: " + err.Error()
	}
	for _, f := range files {
		if f.Kind != "json" {
			continue
		}
		var rel string
		if err := tx.QueryRowContext(ctx, `SELECT path FROM artifacts WHERE attempt_id = ? AND category = 'result' AND name = ?`, attemptID, f.Name).Scan(&rel); err != nil {
			return fmt.Sprintf("The result file %s did not arrive.", f.Name)
		}
		b, err := os.ReadFile(filepath.Join(s.dir, filepath.FromSlash(rel)))
		if err != nil {
			return fmt.Sprintf("The result file %s cannot be read.", f.Name)
		}
		if _, err := sch.Check(b); err != nil {
			return "The result does not match its schema: " + err.Error()
		}
	}
	return ""
}
