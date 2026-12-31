// Package runs keeps the runs of tasks: creating them, handing them to agents,
// recording their events and files, and deciding how they end. Every change
// of state happens here, as a compare-and-swap with a reason.
package runs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/pubsub"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"

	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/money"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/store"
	"github.com/aurimasniekis/go-foreman/internal/task"
)

// States a run goes through. The spec package names the final ones.
const (
	StateQueued     = "queued"
	StateAssigned   = "assigned"
	StatePreparing  = "preparing"
	StateStarting   = "starting"
	StateRunning    = "running"
	StateFinalizing = "finalizing"
)

// Reasons for states that the runner does not report.
const (
	ReasonSkipped      = "skipped"
	ReasonReplaced     = "replaced"
	ReasonCancelled    = "cancelled_by_user"
	ReasonLeaseLost    = "agent_lost"
	ReasonRetry        = "retrying"
	ReasonNoAgent      = "no_agent"
	ReasonNoCredential = "no_credential" //nolint:gosec // a reason, not a secret
)

// Active reports whether a run in state s may still change.
func Active(s string) bool {
	switch s {
	case StateQueued, StateAssigned, StatePreparing, StateStarting, StateRunning, StateFinalizing:
		return true
	}
	return false
}

// onAgent reports whether an agent works on a run in state s.
func onAgent(s string) bool { return Active(s) && s != StateQueued }

// Trigger is what started a run.
type Trigger struct {
	Kind string          `json:"kind" enum:"manual,schedule,webhook,pulse,rerun,retry"`
	ID   string          `json:"id,omitempty" doc:"The trigger's ID, for automatic triggers"`
	Info json.RawMessage `json:"info,omitempty" doc:"What the trigger recorded, such as the delivery"`
}

// Run is a run as lists show it.
type Run struct {
	ID       string `json:"id"`
	TaskID   string `json:"task_id"`
	TaskSlug string `json:"task_slug"`
	TaskName string `json:"task_name"`
	Number   int64  `json:"number"`
	Name     string `json:"name" doc:"task-slug/number"`
	Revision int64  `json:"revision"`
	OneOff   bool   `json:"one_off,omitempty" doc:"Started without a task, from its own definition"`

	State   string `json:"state" enum:"queued,assigned,preparing,starting,running,finalizing,succeeded,failed,cancelled,timed_out,budget_exceeded,lost"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	// Stopping names the state an agent was asked to end the run in.
	Stopping string `json:"stopping,omitempty"`

	Trigger   Trigger `json:"trigger"`
	CreatedBy string  `json:"created_by,omitempty"`
	RerunOf   string  `json:"rerun_of,omitempty"`

	Model     string `json:"model,omitempty"`
	Attempt   int64  `json:"attempt"`
	AgentID   string `json:"agent_id,omitempty"`
	AgentName string `json:"agent_name,omitempty"`

	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`

	Usage        event.Tokens `json:"usage"`
	Tokens       int64        `json:"tokens"`
	Cost         string       `json:"cost" doc:"US dollars"`
	CostComplete bool         `json:"cost_complete" doc:"False when a model had no price"`
	Turns        int64        `json:"turns"`
	MCPCalls     int64        `json:"mcp_calls"`
	LastSeq      int64        `json:"last_seq" doc:"Sequence of the newest event"`
	LogsRemoved  bool         `json:"logs_removed,omitempty" doc:"Retention removed the run's events, transcript and terminal recording"`
}

// Detail is a run with its configuration, attempts and files.
type Detail struct {
	Run
	Spec      spec.Run    `json:"spec"`
	Policy    spec.Policy `json:"policy"`
	Attempts  []Attempt   `json:"attempts"`
	Artifacts []Artifact  `json:"artifacts"`
	// Definition is what a one-off run was started from. It is to a one-off
	// run what the revision is to a task's run, so the API shows it to those
	// who may read tasks.
	Definition *spec.Task `json:"definition,omitempty" doc:"What a one-off run was started from; shown with the permission tasks:read"`
}

// Attempt is one try of a run on an agent.
type Attempt struct {
	ID          string          `json:"id"`
	Number      int64           `json:"number"`
	AgentID     string          `json:"agent_id"`
	AgentName   string          `json:"agent_name"`
	State       string          `json:"state"`
	Outcome     string          `json:"outcome,omitempty"`
	Reason      string          `json:"reason,omitempty"`
	Message     string          `json:"message,omitempty"`
	Environment json.RawMessage `json:"environment,omitempty" doc:"Image digest, host and versions the attempt ran with"`
	AssignedAt  time.Time       `json:"assigned_at"`
	StartedAt   *time.Time      `json:"started_at,omitempty"`
	FinishedAt  *time.Time      `json:"finished_at,omitempty"`
}

// Service manages runs.
type Service struct {
	st  *store.Store
	dir string
	log *slog.Logger
	// Wake tells waiting agents that work may be ready: a run was queued or
	// asked to stop.
	Wake *pubsub.Bus[struct{}]
	// Events tells readers of a run's events that more arrived; the topic is
	// the run ID.
	Appended *pubsub.Bus[int64]
	// Lease is how long an attempt stays an agent's without hearing from it.
	Lease time.Duration

	locks sync.Map // run ID → *sync.Mutex for its event file
	term  terminals
	now   func() time.Time
}

// New returns the service. dir is where runs keep their files.
func New(st *store.Store, dir string, log *slog.Logger) *Service {
	return &Service{st: st, dir: dir, log: log, Wake: pubsub.New[struct{}](), Appended: pubsub.New[int64](), Lease: 90 * time.Second, now: time.Now}
}

// Store is the database the service uses.
func (s *Service) Store() *store.Store { return s.st }

const runColumns = `r.id, r.task_id, t.slug, json_extract(r.spec, '$.task_name'), r.number, r.revision, r.state, r.reason, r.message, r.stop,
	r.trigger_kind, r.trigger_id, r.trigger_info, r.created_by, r.rerun_of, r.model, r.attempt, r.agent_id, COALESCE(a.name, ''),
	r.created_at, r.started_at, r.finished_at, r.usage, r.tokens, r.cost, r.cost_complete, r.turns, r.mcp_calls, r.last_seq, r.logs_deleted`

const runFrom = ` FROM runs r JOIN tasks t ON t.id = r.task_id LEFT JOIN agents a ON a.id = r.agent_id`

func millis(v int64) *time.Time {
	if v == 0 {
		return nil
	}
	t := sqlitedb.FromMillis(v)
	return &t
}

func scanRun(row func(...any) error) (Run, error) {
	var r Run
	var info, usage string
	var created, started, finished, cost int64
	err := row(&r.ID, &r.TaskID, &r.TaskSlug, &r.TaskName, &r.Number, &r.Revision, &r.State, &r.Reason, &r.Message, &r.Stopping,
		&r.Trigger.Kind, &r.Trigger.ID, &info, &r.CreatedBy, &r.RerunOf, &r.Model, &r.Attempt, &r.AgentID, &r.AgentName,
		&created, &started, &finished, &usage, &r.Tokens, &cost, &r.CostComplete, &r.Turns, &r.MCPCalls, &r.LastSeq, &r.LogsRemoved)
	if errors.Is(err, sql.ErrNoRows) {
		return r, apperr.New(apperr.CodeNotFound, "no such run")
	}
	if err != nil {
		return r, err
	}
	r.Name = fmt.Sprintf("%s/%d", r.TaskSlug, r.Number)
	r.OneOff = r.TaskID == task.OneOffID
	if info != "{}" && info != "" {
		r.Trigger.Info = json.RawMessage(info)
	}
	r.CreatedAt, r.StartedAt, r.FinishedAt = sqlitedb.FromMillis(created), millis(started), millis(finished)
	r.Cost = money.USD(cost).String()
	return r, json.Unmarshal([]byte(usage), &r.Usage)
}

// Querier reads, inside or outside a transaction.
type Querier = task.Querier

// Find returns a run by ID, or by task (ID or slug) and number.
func Find(ctx context.Context, q Querier, id string) (Run, error) {
	return scanRun(q.QueryRowContext(ctx, `SELECT `+runColumns+runFrom+` WHERE r.id = ?`, id).Scan)
}

// Get returns a run with everything about it.
func (s *Service) Get(ctx context.Context, id string) (Detail, error) {
	q := s.st.Read()
	r, err := Find(ctx, q, id)
	if err != nil {
		return Detail{}, err
	}
	d := Detail{Run: r}
	var sp, pol, def string
	if err := q.QueryRowContext(ctx, `SELECT spec, policy, definition FROM runs WHERE id = ?`, id).Scan(&sp, &pol, &def); err != nil {
		return d, err
	}
	if def != "" {
		if err := json.Unmarshal([]byte(def), &d.Definition); err != nil {
			return d, err
		}
	}
	if err := json.Unmarshal([]byte(sp), &d.Spec); err != nil {
		return d, err
	}
	if err := json.Unmarshal([]byte(pol), &d.Policy); err != nil {
		return d, err
	}
	rows, err := q.QueryContext(ctx, `SELECT id, number, agent_id, agent_name, state, outcome, reason, message, environment, assigned_at, started_at, finished_at
		FROM run_attempts WHERE run_id = ? ORDER BY number`, id)
	if d.Attempts, err = store.Collect(rows, err, func(r *sql.Rows) (Attempt, error) {
		var a Attempt
		var env string
		var assigned, started, finished int64
		err := r.Scan(&a.ID, &a.Number, &a.AgentID, &a.AgentName, &a.State, &a.Outcome, &a.Reason, &a.Message, &env, &assigned, &started, &finished)
		if env != "{}" {
			a.Environment = json.RawMessage(env)
		}
		a.AssignedAt, a.StartedAt, a.FinishedAt = sqlitedb.FromMillis(assigned), millis(started), millis(finished)
		return a, err
	}); err != nil {
		return d, err
	}
	d.Artifacts, err = s.Artifacts(ctx, id)
	return d, err
}

// taskKey is the ID or slug to look runs up by. The slug of one-off runs is
// their task's although that is stored as deleted.
func taskKey(key string) string {
	if key == task.OneOffSlug {
		return task.OneOffID
	}
	return key
}

// ByNumber returns the ID of a task's run.
func (s *Service) ByNumber(ctx context.Context, key string, n int64) (string, error) {
	var id string
	err := s.st.Read().QueryRowContext(ctx, `SELECT r.id FROM runs r JOIN tasks t ON t.id = r.task_id
		WHERE (t.id = ?1 OR (t.slug = ?1 AND t.deleted_at = 0)) AND r.number = ?2`, taskKey(key), n).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", apperr.New(apperr.CodeNotFound, "no such run")
	}
	return id, err
}

// Filter selects runs.
type Filter struct {
	Task   string   `query:"task" doc:"Task ID or slug; one_off: one-off runs"`
	States []string `query:"state" doc:"Only runs in these states; active means any unfinished one"`
	Before string   `query:"before" doc:"Cursor: the ID of the last run of the previous page"`
	// FinishedAfter keeps runs that ended after the time.
	FinishedAfter time.Time `query:"finished_after" doc:"Only runs that ended after this time, such as 2026-12-17T08:00:00Z"`
	Limit         int       `query:"limit" minimum:"1" maximum:"200" default:"50"`
}

// Page is runs, newest first, and the cursor of the next page.
type Page struct {
	Items []Run  `json:"items"`
	Next  string `json:"next,omitempty"`
}

// List returns runs, newest first.
func (s *Service) List(ctx context.Context, f Filter) (Page, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	where, args := []string{"1 = 1"}, []any{}
	if f.Task = taskKey(f.Task); f.Task != "" {
		where, args = append(where, "(t.id = ? OR (t.slug = ? AND t.deleted_at = 0))"), append(args, f.Task, f.Task)
	}
	if len(f.States) > 0 {
		var states []string
		for _, st := range f.States {
			if st == "active" {
				states = append(states, StateQueued, StateAssigned, StatePreparing, StateStarting, StateRunning, StateFinalizing)
			} else {
				states = append(states, st)
			}
		}
		where = append(where, "r.state IN ("+strings.TrimSuffix(strings.Repeat("?,", len(states)), ",")+")")
		for _, st := range states {
			args = append(args, st)
		}
	}
	if f.Before != "" {
		where, args = append(where, "r.id < ?"), append(args, f.Before)
	}
	if !f.FinishedAfter.IsZero() {
		where, args = append(where, "r.finished_at > ?"), append(args, f.FinishedAfter.UnixMilli())
	}
	rows, err := s.st.Read().QueryContext(ctx, `SELECT `+runColumns+runFrom+` WHERE `+strings.Join(where, " AND ")+` ORDER BY r.id DESC LIMIT ?`, append(args, f.Limit+1)...)
	items, err := store.Collect(rows, err, func(r *sql.Rows) (Run, error) { return scanRun(r.Scan) })
	if err != nil {
		return Page{}, err
	}
	p := Page{Items: items}
	if len(items) > f.Limit {
		p.Items, p.Next = items[:f.Limit], items[f.Limit-1].ID
	}
	return p, nil
}

// Start describes a run to create.
type Start struct {
	Task    string          `json:"-"`
	Input   json.RawMessage `json:"input,omitempty" doc:"Input matching the task's input schema"`
	Trigger Trigger         `json:"-"`
	RerunOf string          `json:"-"`
	// Claim runs in the transaction that creates the run, so what started
	// it (a delivery) is recorded together with it or not at all.
	Claim func(ctx context.Context, tx *sqlitedb.Tx, runID, state string) error `json:"-"`
}

// Create queues a run of a task, or records it as skipped when the task does
// not allow it to overlap with one that is still going.
func (s *Service) Create(ctx context.Context, in Start) (Run, error) {
	id, err := ulid.NewPrefixed("run")
	if err != nil {
		return Run{}, err
	}
	if in.Trigger.Kind == "" {
		in.Trigger.Kind = "manual"
	}
	var stopped []string
	err = s.st.Tx(ctx, "run.create", func(tx *sqlitedb.Tx) error {
		t, err := task.Find(ctx, tx, in.Task)
		if err != nil {
			return err
		}
		if !t.Enabled {
			return apperr.New(apperr.CodeConflict, "%s is disabled; enable it to run it", t.Spec.Name)
		}
		number, err := nextNumber(ctx, tx, t.ID)
		if err != nil {
			return err
		}
		run, policy, err := task.Resolve(ctx, tx, t, in.Input, task.RunMeta{ID: id, Number: number, TriggerKind: in.Trigger.Kind, TriggerName: in.Trigger.ID})
		if err != nil {
			return err
		}
		state, reason, message := StateQueued, "", ""
		var others []string
		rows, err := tx.QueryContext(ctx, `SELECT id FROM runs WHERE task_id = ? AND state IN (?, ?, ?, ?, ?, ?)`, t.ID,
			StateQueued, StateAssigned, StatePreparing, StateStarting, StateRunning, StateFinalizing)
		if others, err = store.Collect(rows, err, func(r *sql.Rows) (string, error) { var v string; return v, r.Scan(&v) }); err != nil {
			return err
		}
		if len(others) > 0 {
			switch policy.Concurrency.Overlap {
			case spec.OverlapSkip:
				state, reason, message = spec.StateCancelled, ReasonSkipped, "Another run of this task was still going."
			case spec.OverlapReplace:
				for _, o := range others {
					if err := s.stop(ctx, tx, o, spec.StateCancelled, ReasonReplaced, "A newer run replaced this one."); err != nil {
						return err
					}
				}
				stopped = others
			}
		}
		if err := insert(ctx, tx, newRun{run: run, policy: policy, trigger: in.Trigger, rerunOf: in.RerunOf, state: state, reason: reason, message: message}); err != nil {
			return err
		}
		if in.Claim != nil {
			if err := in.Claim(ctx, tx, id, state); err != nil {
				return err
			}
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "run", Action: "create", ID: id, Name: run.Name(), Version: 1,
			Details: map[string]any{"task": t.Slug, "number": number, "trigger": in.Trigger.Kind, "state": state}})
	})
	if err != nil {
		return Run{}, err
	}
	r, err := s.created(ctx, id)
	if err != nil {
		return r, err
	}
	for _, o := range stopped {
		s.appendServer(ctx, o, event.RunState{State: StateFinalizing, Reason: ReasonReplaced, Message: "A newer run replaced this one."})
	}
	return r, nil
}

// nextNumber takes the next run number of a task.
func nextNumber(ctx context.Context, tx *sqlitedb.Tx, taskID string) (int64, error) {
	var n int64
	err := tx.QueryRowContext(ctx, `UPDATE tasks SET next_run_number = next_run_number + 1 WHERE id = ? RETURNING next_run_number - 1`, taskID).Scan(&n)
	return n, err
}

// newRun is a run to store.
type newRun struct {
	run                    spec.Run
	policy                 spec.Policy
	trigger                Trigger
	rerunOf                string
	state, reason, message string
	// definition is what a one-off run is started from, as JSON.
	definition string
}

func insert(ctx context.Context, tx *sqlitedb.Tx, n newRun) error {
	now := tx.NowMillis()
	finished := int64(0)
	if !Active(n.state) {
		finished = now
	}
	sp, _ := json.Marshal(n.run)
	pol, _ := json.Marshal(n.policy)
	info := string(n.trigger.Info)
	if info == "" {
		info = "{}"
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO runs (id, task_id, number, revision, state, reason, message, trigger_kind, trigger_id, trigger_info,
		created_by, rerun_of, spec, policy, definition, model, created_at, available_at, finished_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.run.RunID, n.run.TaskID, n.run.Number, n.run.Revision, n.state, n.reason, n.message, n.trigger.Kind, n.trigger.ID, info,
		store.ActorName(ctx), n.rerunOf, string(sp), string(pol), n.definition, n.run.Runtime.Model, now, now, finished)
	return err
}

// created tells the agents about a run that was stored, and writes its first
// event.
func (s *Service) created(ctx context.Context, id string) (Run, error) {
	s.Wake.Publish("", struct{}{})
	r, err := Find(ctx, s.st.Read(), id)
	if err != nil {
		return r, err
	}
	s.appendServer(ctx, id, event.RunState{State: r.State, Reason: r.Reason, Message: r.Message})
	return r, nil
}

// Rerun starts a run of a task again, with the task's current revision and the
// same input. One-off runs are not found: they need [Service.RerunOneOff].
func (s *Service) Rerun(ctx context.Context, id string) (Run, error) {
	d, err := s.Get(ctx, id)
	if err != nil {
		return Run{}, err
	}
	return s.Create(ctx, Start{Task: d.TaskID, Input: d.Spec.Input, Trigger: Trigger{Kind: "rerun", ID: d.ID}, RerunOf: d.ID})
}

// Cancel ends a run: at once when no agent has it, otherwise by asking the
// agent to stop it.
func (s *Service) Cancel(ctx context.Context, id string) (Run, error) {
	var final bool
	err := s.st.Tx(ctx, "run.cancel", func(tx *sqlitedb.Tx) error {
		r, err := Find(ctx, tx, id)
		if err != nil {
			return err
		}
		if !Active(r.State) {
			return apperr.New(apperr.CodeConflict, "%s has already ended", r.Name)
		}
		final = r.State == StateQueued
		if err := s.stop(ctx, tx, id, spec.StateCancelled, ReasonCancelled, "Cancelled by "+store.ActorName(ctx)+"."); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "run", Action: "cancel", ID: id, Name: r.Name})
	})
	if err != nil {
		return Run{}, err
	}
	s.Wake.Publish("", struct{}{})
	r, err := Find(ctx, s.st.Read(), id)
	if err == nil {
		if final {
			s.appendServer(ctx, id, event.RunState{State: r.State, Reason: r.Reason, Message: r.Message})
		} else {
			s.appendServer(ctx, id, event.Log{Level: "info", Message: r.Message + " Waiting for the agent to stop the run."})
		}
	}
	return r, err
}

// stop ends a queued run at once, or asks the agent of an active one to end
// it in state.
func (s *Service) stop(ctx context.Context, tx *sqlitedb.Tx, id, state, reason, message string) error {
	now := tx.NowMillis()
	if _, err := tx.ExecContext(ctx, `UPDATE runs SET state = ?, reason = ?, message = ?, finished_at = ? WHERE id = ? AND state = ?`,
		state, reason, message, now, id, StateQueued); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE runs SET stop = ?, reason = ?, message = ? WHERE id = ? AND state IN (?, ?, ?, ?, ?) AND stop = ''`,
		state, reason, message, id, StateAssigned, StatePreparing, StateStarting, StateRunning, StateFinalizing)
	return err
}

// StopFor asks the agent of a run to end it, for budgets the server enforces.
func (s *Service) StopFor(ctx context.Context, id, state, code, message string) error {
	err := s.st.Tx(ctx, "run.stop", func(tx *sqlitedb.Tx) error {
		if err := s.stop(ctx, tx, id, state, code, message); err != nil {
			return err
		}
		return s.st.Notify(ctx, tx, store.Change{Kind: "run", Action: "update", ID: id})
	})
	if err == nil {
		s.Wake.Publish("", struct{}{})
	}
	return err
}
