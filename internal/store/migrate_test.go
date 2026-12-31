package store_test

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/aurimasniekis/go-x/keyring"
	"github.com/aurimasniekis/go-x/sqlitedb/sqlitetest"
	"github.com/aurimasniekis/go-x/sqlmigrate"

	"github.com/aurimasniekis/go-foreman/internal/store"
	"github.com/aurimasniekis/go-foreman/migrations"
)

// before0008 is a used database of 0.4.2: a live task called one-off, a deleted
// one, and a run of each with everything a run has.
const before0008 = `
INSERT INTO tasks (id, slug, name, enabled, revision, next_run_number, created_at, created_by, updated_at, updated_by, deleted_at) VALUES
	('tsk_a', 'one-off', 'One-off', 1, 2, 3, 1, 'alice', 2, 'alice', 0), ('tsk_b', 'gone', 'Gone', 0, 1, 2, 1, 'alice', 5, 'alice', 5);
INSERT INTO task_revisions (task_id, revision, spec, created_at, created_by) VALUES
	('tsk_a', 1, '{"name":"One-off","prompt":"Hi."}', 1, 'alice'), ('tsk_a', 2, '{"name":"One-off","prompt":"Hello."}', 2, 'alice'),
	('tsk_b', 1, '{"name":"Gone","prompt":"Bye."}', 1, 'alice');
INSERT INTO agents (id, name, created_at, updated_at) VALUES ('agt_1', 'docker-1', 1, 1);
INSERT INTO triggers (id, task_id, kind, name, config, created_at, updated_at) VALUES ('trg_1', 'tsk_a', 'webhook', 'Hook', '{}', 1, 1);
INSERT INTO runs (id, task_id, number, revision, state, trigger_kind, trigger_id, created_by, rerun_of, spec, policy, model, attempt, attempt_id, agent_id,
	created_at, available_at, started_at, finished_at, tokens, cost) VALUES
	('run_1', 'tsk_a', 1, 1, 'succeeded', 'webhook', 'trg_1', '', '', '{"task_name":"One-off"}', '{}', 'm', 1, 'att_1', 'agt_1', 3, 3, 4, 5, 10, 20),
	('run_2', 'tsk_a', 2, 2, 'running', 'rerun', 'run_1', 'alice', 'run_1', '{"task_name":"One-off"}', '{}', 'm', 1, 'att_2', 'agt_1', 6, 6, 7, 0, 0, 0),
	('run_3', 'tsk_b', 1, 1, 'failed', 'manual', '', 'alice', '', '{"task_name":"Gone"}', '{}', 'm', 1, 'att_3', 'agt_1', 3, 3, 4, 5, 0, 0);
INSERT INTO run_attempts (id, run_id, number, agent_id, agent_name, state, lease_until, assigned_at, state_base) VALUES
	('att_1', 'run_1', 1, 'agt_1', 'docker-1', 'finalizing', 9, 3, '{"memory":0}'), ('att_2', 'run_2', 1, 'agt_1', 'docker-1', 'running', 9, 6, '{}'),
	('att_3', 'run_3', 1, 'agt_1', 'docker-1', 'running', 9, 3, '{}');
INSERT INTO run_event_index (run_id, seq, offset) VALUES ('run_1', 1, 0), ('run_1', 100, 4096), ('run_2', 1, 0);
INSERT INTO artifacts (id, run_id, attempt_id, category, kind, name, media_type, size, sha256, path, created_at) VALUES
	('art_1', 'run_1', 'att_1', 'result', 'file', 'a.txt', 'text/plain', 1, 'x', 'runs/run_1/a.txt', 5),
	('art_2', 'run_3', 'att_3', 'log', 'file', 'b.log', 'text/plain', 1, 'x', 'runs/run_3/b.log', 5);
INSERT INTO mcp_calls (run_id, attempt_id, server, tool, allowed, status, duration_ms, at) VALUES
	('run_1', 'att_1', 'docs', 'search', 1, 'ok', 5, 4), ('run_2', 'att_2', 'docs', 'search', 0, 'denied', 0, 7);
INSERT INTO deliveries (id, trigger_id, external_id, status, run_id, received_at) VALUES ('dlv_1', 'trg_1', 'x', 'started', 'run_1', 3);
INSERT INTO usage_hours (hour, run_id, task_id, model, input) VALUES (0, 'run_1', 'tsk_a', 'm', 10), (0, 'run_deleted', 'tsk_b', 'm', 7);
INSERT INTO task_state (task_id, kind, version, size, sha256, path, run_id, created_at) VALUES ('tsk_a', 'memory', 1, 1, 'x', 'tasks/tsk_a/memory/1.tar.zst', 'run_1', 5);
INSERT INTO task_state_counters (task_id, kind, last) VALUES ('tsk_a', 'memory', 1);`

// contents reads the rows of tables, with the columns each has in cols.
func contents(t *testing.T, db *sql.DB, cols map[string][]string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for table, names := range cols {
		rows, err := db.QueryContext(t.Context(), `SELECT `+strings.Join(names, ", ")+` FROM `+table)
		out[table], err = store.Collect(rows, err, func(r *sql.Rows) (string, error) {
			row, into := make([]any, len(names)), make([]any, len(names))
			for i := range row {
				into[i] = &row[i]
			}
			err := r.Scan(into...)
			return fmt.Sprint(row), err
		})
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(out[table])
	}
	return out
}

// Migration 0008 keeps every row of a database that 0.4.2 used.
func TestMigrateOneOff(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.Open(t)
	old := fstest.MapFS{}
	for _, name := range must(fs.Glob(migrations.Files, "*.sql"))(t) {
		if name < "0008" {
			old[name] = &fstest.MapFile{Data: must(fs.ReadFile(migrations.Files, name))(t)}
		}
	}
	m := must(sqlmigrate.New(must(sqlmigrate.Load(old))(t)))(t)
	if res := must(m.Up(ctx, db.Write()))(t); res.To != 7 {
		t.Fatalf("the old schema is version %d", res.To)
	}
	if _, err := db.Write().ExecContext(ctx, before0008); err != nil {
		t.Fatal(err)
	}
	cols := map[string][]string{}
	for _, table := range []string{"tasks", "task_revisions", "agents", "triggers", "runs", "run_attempts", "run_event_index", "artifacts",
		"mcp_calls", "deliveries", "usage_hours", "task_state", "task_state_counters"} {
		rows, err := db.Read().QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
		cols[table] = must(store.Collect(rows, err, func(r *sql.Rows) (string, error) { var v string; return v, r.Scan(&v) }))(t)
	}
	before := contents(t, db.Read(), cols)
	for table, rows := range before {
		if len(rows) == 0 {
			t.Errorf("the example has no %s", table)
		}
	}

	kek := must(keyring.NewLocalWrapper(keyring.GenerateKEK()))(t)
	open := func(ctx context.Context) {
		t.Helper()
		if _, err := store.New(ctx, db, kek, slog.New(slog.DiscardHandler)); err != nil {
			t.Fatal(err)
		}
	}
	open(ctx)
	open(ctx) // a second start changes nothing

	after := contents(t, db.Read(), cols)
	after["tasks"] = slices.DeleteFunc(after["tasks"], func(row string) bool { return strings.HasPrefix(row, "[tsk_one_off ") })
	for table := range before {
		if !slices.Equal(before[table], after[table]) {
			t.Errorf("%s changed:\n%v\n%v", table, before[table], after[table])
		}
	}
	for query, want := range map[string]int{
		`SELECT COUNT(*) FROM pragma_foreign_key_check`:                                                               0,
		`SELECT COUNT(*) FROM runs WHERE definition <> ''`:                                                            0,
		`SELECT COUNT(*) FROM tasks WHERE id = 'tsk_one_off' AND slug = 'one_off' AND enabled = 0 AND deleted_at > 0`: 1,
		`SELECT COUNT(*) FROM task_revisions WHERE task_id = 'tsk_one_off'`:                                           0,
	} {
		var n int
		if err := db.Read().QueryRowContext(ctx, query).Scan(&n); err != nil || n != want {
			t.Errorf("%s: %d, want %d (%v)", query, n, want, err)
		}
	}
	if err := db.IntegrityCheck(ctx); err != nil {
		t.Error(err)
	}
	// The copy to go back with.
	copies, err := os.ReadDir(filepath.Join(filepath.Dir(db.Path()), "snapshots"))
	if err != nil || !slices.ContainsFunc(copies, func(e os.DirEntry) bool { return strings.Contains(e.Name(), "v7-to-v8") }) {
		t.Errorf("no copy from before the migration: %v %v", copies, err)
	}
}

// must returns v, or fails the test it is then given.
func must[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}
