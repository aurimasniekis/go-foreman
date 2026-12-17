package runs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/store"
)

// Days files are kept when a policy says 0, as in a new installation.
const (
	defaultLogsDays      = 30
	defaultArtifactsDays = 90
	defaultWorkspaceDays = 7
)

const day = int64(24 * time.Hour / time.Millisecond)

// Retained counts what one pass of Retain removed.
type Retained struct {
	Logs  int `json:"logs"`
	Files int `json:"files"`
	Runs  int `json:"runs"`
}

// Retain applies retention. A run that ended gets its deadlines once, from
// the retention its policy took from the task and the settings when it was
// created: changing them later applies to new runs. Then what is due is
// removed: the logs (events, transcript, terminal recording and log files),
// results and workspace archives. With runsDays above 0, runs that ended that
// long ago are deleted with everything they have.
func (s *Service) Retain(ctx context.Context, now time.Time, runsDays int) (Retained, error) {
	var out Retained
	if err := s.planRetention(ctx); err != nil {
		return out, err
	}
	ms := now.UnixMilli()
	n, err := s.removeLogs(ctx, ms)
	out.Logs = n
	if err != nil {
		return out, err
	}
	if out.Files, err = s.removeFiles(ctx, ms); err != nil {
		return out, err
	}
	if runsDays > 0 {
		out.Runs, err = s.deleteRuns(ctx, ms-int64(runsDays)*day)
	}
	return out, err
}

// until is when something kept for days after end is due; -1 is never.
func until(end int64, days, fallback int) int64 {
	switch {
	case days < 0:
		return -1
	case days == 0:
		days = fallback
	}
	return end + int64(days)*day
}

func (s *Service) planRetention(ctx context.Context) error {
	for {
		type plan struct {
			id  string
			end int64
			ret spec.Retention
		}
		rows, err := s.st.Read().QueryContext(ctx, `SELECT id, finished_at, policy FROM runs WHERE finished_at > 0 AND logs_until = 0 LIMIT 200`)
		plans, err := store.Collect(rows, err, func(r *sql.Rows) (plan, error) {
			var p plan
			var raw string
			if err := r.Scan(&p.id, &p.end, &raw); err != nil {
				return p, err
			}
			var pol spec.Policy
			_ = json.Unmarshal([]byte(raw), &pol) // a policy that cannot be read keeps the defaults
			p.ret = pol.Retention
			return p, nil
		})
		if err != nil || len(plans) == 0 {
			return err
		}
		err = s.st.Tx(ctx, "runs.retention.plan", func(tx *sqlitedb.Tx) error {
			for _, p := range plans {
				if _, err := tx.ExecContext(ctx, `UPDATE runs SET logs_until = ? WHERE id = ?`, until(p.end, p.ret.LogsDays, defaultLogsDays), p.id); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE artifacts SET expires_at = CASE category WHEN 'log' THEN ?1 WHEN 'result' THEN ?2 ELSE ?3 END
					WHERE run_id = ?4 AND expires_at = 0 AND deleted_at = 0`,
					until(p.end, p.ret.LogsDays, defaultLogsDays), until(p.end, p.ret.ArtifactsDays, defaultArtifactsDays),
					until(p.end, p.ret.WorkspaceDays, defaultWorkspaceDays), p.id); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
}

// removeLogs removes the logs of runs whose log retention ended.
func (s *Service) removeLogs(ctx context.Context, now int64) (int, error) {
	rows, err := s.st.Read().QueryContext(ctx, `SELECT id FROM runs WHERE logs_deleted = 0 AND logs_until > 0 AND logs_until <= ? LIMIT 500`, now)
	ids, err := store.Collect(rows, err, func(r *sql.Rows) (string, error) {
		var id string
		return id, r.Scan(&id)
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		if err := s.removeRunLogs(ctx, id, now); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func (s *Service) removeRunLogs(ctx context.Context, id string, now int64) error {
	unlock := s.lock(id)
	defer unlock()
	rows, err := s.st.Read().QueryContext(ctx, `SELECT path FROM artifacts WHERE run_id = ? AND category = 'log' AND deleted_at = 0`, id)
	paths, err := store.Collect(rows, err, func(r *sql.Rows) (string, error) {
		var p string
		return p, r.Scan(&p)
	})
	if err != nil {
		return err
	}
	// The record first: the API stops offering what is about to go.
	err = s.st.Tx(ctx, "runs.retention.logs", func(tx *sqlitedb.Tx) error {
		for _, q := range []string{
			`UPDATE runs SET logs_deleted = 1, events_size = 0 WHERE id = ?`,
			`DELETE FROM run_event_index WHERE run_id = ?`,
		} {
			if _, err := tx.ExecContext(ctx, q, id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE artifacts SET deleted_at = ? WHERE run_id = ? AND category = 'log' AND deleted_at = 0`, now, id); err != nil {
			return err
		}
		return s.st.Notify(ctx, tx, store.Change{Kind: "run", Action: "update", ID: id})
	})
	if err != nil {
		return err
	}
	dir := s.Dir(id)
	errs := []error{rmFile(filepath.Join(dir, "events.ndjson")), os.RemoveAll(filepath.Join(dir, "terminal"))}
	for _, p := range paths {
		errs = append(errs, s.rmRel(p))
	}
	if err := errors.Join(errs...); err != nil {
		s.log.Warn("retention: remove the logs of a run", "run", id, "error", err)
	}
	return nil
}

// removeFiles removes results and workspace archives that are due.
func (s *Service) removeFiles(ctx context.Context, now int64) (int, error) {
	type due struct{ id, run, path string }
	rows, err := s.st.Read().QueryContext(ctx, `SELECT id, run_id, path FROM artifacts WHERE deleted_at = 0 AND expires_at > 0 AND expires_at <= ? LIMIT 500`, now)
	list, err := store.Collect(rows, err, func(r *sql.Rows) (due, error) {
		var d due
		return d, r.Scan(&d.id, &d.run, &d.path)
	})
	if err != nil || len(list) == 0 {
		return 0, err
	}
	err = s.st.Tx(ctx, "runs.retention.files", func(tx *sqlitedb.Tx) error {
		seen := map[string]bool{}
		for _, d := range list {
			if _, err := tx.ExecContext(ctx, `UPDATE artifacts SET deleted_at = ? WHERE id = ?`, now, d.id); err != nil {
				return err
			}
			if !seen[d.run] {
				seen[d.run] = true
				if err := s.st.Notify(ctx, tx, store.Change{Kind: "run", Action: "update", ID: d.run}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, d := range list {
		if err := s.rmRel(d.path); err != nil {
			s.log.Warn("retention: remove a file", "run", d.run, "error", err)
		}
	}
	return len(list), nil
}

// deleteRuns deletes runs that ended before cutoff, with their files.
func (s *Service) deleteRuns(ctx context.Context, cutoff int64) (int, error) {
	rows, err := s.st.Read().QueryContext(ctx, `SELECT id FROM runs WHERE finished_at > 0 AND finished_at < ? ORDER BY finished_at LIMIT 200`, cutoff)
	ids, err := store.Collect(rows, err, func(r *sql.Rows) (string, error) {
		var id string
		return id, r.Scan(&id)
	})
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	err = s.st.Tx(ctx, "runs.retention.runs", func(tx *sqlitedb.Tx) error {
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `DELETE FROM runs WHERE id = ?`, id); err != nil {
				return err
			}
			if err := s.st.Notify(ctx, tx, store.Change{Kind: "run", Action: "delete", ID: id}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := os.RemoveAll(s.Dir(id)); err != nil {
			s.log.Warn("retention: remove a run's files", "run", id, "error", err)
		}
		s.locks.Delete(id)
	}
	return len(ids), nil
}

// rmRel removes a file by its path under the storage directory.
func (s *Service) rmRel(rel string) error {
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.Remove(filepath.FromSlash(rel)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func rmFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
