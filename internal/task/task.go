// Package task keeps tasks and their revisions, and turns a task into the
// exact configuration of a run.
package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"

	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/store"
	"github.com/aurimasniekis/go-foreman/internal/template"
)

// Task is a task with its current revision.
type Task struct {
	ID        string    `json:"id"`
	Slug      string    `json:"slug"`
	Enabled   bool      `json:"enabled"`
	Revision  int64     `json:"revision"`
	Spec      spec.Task `json:"spec"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by"`
}

// Revision is an immutable version of a task.
type Revision struct {
	Revision  int64      `json:"revision"`
	Note      string     `json:"note,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	CreatedBy string     `json:"created_by"`
	Spec      *spec.Task `json:"spec,omitempty" doc:"Only when one revision is read"`
}

// Input creates or updates a task.
type Input struct {
	Slug    string    `json:"slug" pattern:"^[a-z0-9]+(-[a-z0-9]+)*$" maxLength:"64" doc:"Short unique name, used in run numbers such as parse-feed/11"`
	Enabled bool      `json:"enabled" doc:"A disabled task starts no runs"`
	Spec    spec.Task `json:"spec"`
	Note    string    `json:"note,omitempty" maxLength:"500" doc:"What changed, for the history"`
}

// Service manages tasks.
type Service struct {
	st *store.Store
	// OnDelete runs in the transaction that deletes a task.
	OnDelete []func(ctx context.Context, tx *sqlitedb.Tx, t Task) error
}

// New returns the service.
func New(st *store.Store) *Service { return &Service{st: st} }

const columns = `t.id, t.slug, t.enabled, t.revision, r.spec, t.created_at, t.created_by, t.updated_at, t.updated_by`
const from = ` FROM tasks t JOIN task_revisions r ON r.task_id = t.id AND r.revision = t.revision`

func scan(row func(...any) error) (Task, error) {
	var t Task
	var raw string
	var created, updated int64
	err := row(&t.ID, &t.Slug, &t.Enabled, &t.Revision, &raw, &created, &t.CreatedBy, &updated, &t.UpdatedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return t, apperr.New(apperr.CodeNotFound, "no such task")
	}
	if err != nil {
		return t, err
	}
	t.CreatedAt, t.UpdatedAt = sqlitedb.FromMillis(created), sqlitedb.FromMillis(updated)
	return t, json.Unmarshal([]byte(raw), &t.Spec)
}

// Querier reads, inside or outside a transaction.
type Querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Find returns a task by ID or slug.
func Find(ctx context.Context, q Querier, key string) (Task, error) {
	return scan(q.QueryRowContext(ctx, `SELECT `+columns+from+` WHERE t.deleted_at = 0 AND (t.id = ?1 OR t.slug = ?1)`, key).Scan)
}

// Get returns a task by ID or slug.
func (s *Service) Get(ctx context.Context, key string) (Task, error) {
	return Find(ctx, s.st.Read(), key)
}

// List returns every task by name.
func (s *Service) List(ctx context.Context) ([]Task, error) {
	rows, err := s.st.Read().QueryContext(ctx, `SELECT `+columns+from+` WHERE t.deleted_at = 0 ORDER BY t.name COLLATE NOCASE, t.slug`)
	return store.Collect(rows, err, func(r *sql.Rows) (Task, error) { return scan(r.Scan) })
}

var slugRE = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func (s *Service) check(ctx context.Context, tx *sqlitedb.Tx, in *Input) error {
	var v apperr.Validation
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	v.Check(len(in.Slug) <= 64 && slugRE.MatchString(in.Slug), "slug", "must be lower case words joined by dashes, such as parse-feed")
	if err := validate(ctx, tx, &in.Spec, &v); err != nil {
		return err
	}
	return v.Err()
}

func addRevision(ctx context.Context, tx *sqlitedb.Tx, t Task, note string) error {
	raw, err := json.Marshal(t.Spec)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO task_revisions (task_id, revision, spec, note, created_at, created_by) VALUES (?, ?, ?, ?, ?, ?)`,
		t.ID, t.Revision, string(raw), note, tx.NowMillis(), t.UpdatedBy)
	return err
}

func slugTaken(err error, slug string) error {
	if sqlitedb.IsConstraint(err) {
		return apperr.New(apperr.CodeAlreadyExists, "a task with the slug %q exists", slug)
	}
	return err
}

func (s *Service) record(ctx context.Context, tx *sqlitedb.Tx, action string, t Task, details map[string]any) error {
	return s.st.Record(ctx, tx, store.Change{Kind: "task", Action: action, ID: t.ID, Name: t.Slug, Version: t.Revision, Details: details})
}

// Create adds a task with revision 1.
func (s *Service) Create(ctx context.Context, in Input) (Task, error) {
	id, err := ulid.NewPrefixed("tsk")
	if err != nil {
		return Task{}, err
	}
	by := store.ActorName(ctx)
	err = s.st.Tx(ctx, "task.create", func(tx *sqlitedb.Tx) error {
		if err := s.check(ctx, tx, &in); err != nil {
			return err
		}
		now := tx.NowMillis()
		if _, err := tx.ExecContext(ctx, `INSERT INTO tasks (id, slug, name, enabled, revision, created_at, created_by, updated_at, updated_by)
			VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?)`, id, in.Slug, in.Spec.Name, in.Enabled, now, by, now, by); err != nil {
			return slugTaken(err, in.Slug)
		}
		t := Task{ID: id, Slug: in.Slug, Revision: 1, Spec: in.Spec, UpdatedBy: by}
		if err := addRevision(ctx, tx, t, in.Note); err != nil {
			return err
		}
		return s.record(ctx, tx, "create", t, nil)
	})
	if err != nil {
		return Task{}, err
	}
	return s.Get(ctx, id)
}

// Update changes a task. A changed specification becomes a new revision.
func (s *Service) Update(ctx context.Context, key string, in Input, match func(Task) error) (Task, error) {
	var id string
	by := store.ActorName(ctx)
	err := s.st.Tx(ctx, "task.update", func(tx *sqlitedb.Tx) error {
		cur, err := Find(ctx, tx, key)
		if err != nil {
			return err
		}
		if match != nil {
			if err := match(cur); err != nil {
				return err
			}
		}
		if err := s.check(ctx, tx, &in); err != nil {
			return err
		}
		before, _ := json.Marshal(cur.Spec)
		after, _ := json.Marshal(in.Spec)
		next := cur
		next.Slug, next.Enabled, next.Spec, next.UpdatedBy = in.Slug, in.Enabled, in.Spec, by
		id = cur.ID
		details := map[string]any{"enabled": in.Enabled}
		if string(before) != string(after) {
			next.Revision++
			details["revision"] = next.Revision
			if err := addRevision(ctx, tx, next, in.Note); err != nil {
				return err
			}
		} else if cur.Slug == in.Slug && cur.Enabled == in.Enabled {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET slug = ?, name = ?, enabled = ?, revision = ?, updated_at = ?, updated_by = ? WHERE id = ?`,
			next.Slug, next.Spec.Name, next.Enabled, next.Revision, tx.NowMillis(), by, id); err != nil {
			return slugTaken(err, in.Slug)
		}
		return s.record(ctx, tx, "update", next, details)
	})
	if err != nil {
		return Task{}, err
	}
	return s.Get(ctx, id)
}

// Delete hides a task for good. Its runs stay readable; its slug is free
// again.
func (s *Service) Delete(ctx context.Context, key string) error {
	return s.st.Tx(ctx, "task.delete", func(tx *sqlitedb.Tx) error {
		t, err := Find(ctx, tx, key)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET deleted_at = ?, enabled = 0 WHERE id = ?`, tx.NowMillis(), t.ID); err != nil {
			return err
		}
		for _, f := range s.OnDelete {
			if err := f(ctx, tx, t); err != nil {
				return err
			}
		}
		return s.record(ctx, tx, "delete", t, nil)
	})
}

// Revisions lists a task's history, newest first, without specifications.
func (s *Service) Revisions(ctx context.Context, key string) ([]Revision, error) {
	t, err := s.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	rows, err := s.st.Read().QueryContext(ctx, `SELECT revision, note, created_at, created_by FROM task_revisions WHERE task_id = ? ORDER BY revision DESC`, t.ID)
	return store.Collect(rows, err, func(r *sql.Rows) (Revision, error) {
		var v Revision
		var at int64
		err := r.Scan(&v.Revision, &v.Note, &at, &v.CreatedBy)
		v.CreatedAt = sqlitedb.FromMillis(at)
		return v, err
	})
}

// Revision reads one version.
func (s *Service) Revision(ctx context.Context, key string, n int64) (Revision, error) {
	t, err := s.Get(ctx, key)
	if err != nil {
		return Revision{}, err
	}
	v := Revision{Spec: &spec.Task{}}
	var raw string
	var at int64
	err = s.st.Read().QueryRowContext(ctx, `SELECT revision, note, created_at, created_by, spec FROM task_revisions WHERE task_id = ? AND revision = ?`, t.ID, n).
		Scan(&v.Revision, &v.Note, &at, &v.CreatedBy, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return v, apperr.New(apperr.CodeNotFound, "this task has no revision %d", n)
	}
	if err != nil {
		return v, err
	}
	v.CreatedAt = sqlitedb.FromMillis(at)
	return v, json.Unmarshal([]byte(raw), v.Spec)
}

// Restore makes an old revision the current one, as a new revision.
func (s *Service) Restore(ctx context.Context, key string, n int64, match func(Task) error) (Task, error) {
	old, err := s.Revision(ctx, key, n)
	if err != nil {
		return Task{}, err
	}
	cur, err := s.Get(ctx, key)
	if err != nil {
		return Task{}, err
	}
	return s.Update(ctx, cur.ID, Input{Slug: cur.Slug, Enabled: cur.Enabled, Spec: *old.Spec, Note: fmt.Sprintf("Restored revision %d", n)}, match)
}

// Preview is what a run of a task would be given, without saving anything.
type Preview struct {
	Prompt    string          `json:"prompt" doc:"The prompt with placeholders replaced"`
	Harness   string          `json:"harness" doc:"The complete system instructions"`
	Input     json.RawMessage `json:"input" doc:"The input with defaults filled in"`
	Variables []string        `json:"variables" doc:"Placeholders used by the prompt and instructions"`
	Run       spec.Run        `json:"run" doc:"The whole configuration a run would get"`
}

// Preview checks a specification and renders it with an input.
func (s *Service) Preview(ctx context.Context, slug string, t spec.Task, input json.RawMessage) (Preview, error) {
	q := s.st.Read()
	var v apperr.Validation
	if err := validate(ctx, q, &t, &v); err != nil {
		return Preview{}, err
	}
	if err := v.Err(); err != nil {
		return Preview{}, err
	}
	if slug == "" {
		slug = "preview"
	}
	run, _, err := Resolve(ctx, q, Task{ID: "tsk_preview", Slug: slug, Revision: 1, Spec: t}, input, RunMeta{ID: "run_preview", Number: 1, TriggerKind: "manual"})
	if err != nil {
		return Preview{}, err
	}
	vars := []string{}
	for _, text := range []string{t.Prompt, t.Instructions} {
		names, _ := template.Vars(text)
		for _, n := range names {
			if !slices.Contains(vars, n) {
				vars = append(vars, n)
			}
		}
	}
	return Preview{Prompt: run.Prompt, Harness: run.Harness, Input: run.Input, Variables: vars, Run: run}, nil
}
