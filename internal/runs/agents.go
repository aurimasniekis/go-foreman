package runs

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"

	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/money"
	"github.com/aurimasniekis/go-foreman/internal/settings"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/store"
)

// Agent is an execution agent as the scheduler sees it.
type Agent struct {
	ID, Name string
	Labels   map[string]string
	MaxRuns  int
	// TokenDigest is the stored digest of the token the agent signed in with.
	TokenDigest string
}

// Credentials chooses and opens provider credentials for attempts.
type Credentials interface {
	// Choose picks a credential for a run, or returns "" when none can be used.
	Choose(ctx context.Context, tx *sqlitedb.Tx, p spec.Policy, model string) (string, error)
	// Open returns a credential's kind and secret.
	Open(ctx context.Context, id string) (kind, secret string, err error)
}

// Kinds of credential.
const (
	KindAPIKey     = "api_key"
	KindOAuthToken = "oauth_token" //nolint:gosec // a name, not a secret
)

// Report is what an agent says about an attempt it has.
type Report struct {
	AttemptID string `json:"attempt_id"`
	// LastEvent is the runner's newest event the agent holds.
	LastEvent int64 `json:"last_event"`
}

// Assignment is an attempt the agent should be running.
type Assignment struct {
	AttemptID string `json:"attempt_id"`
	RunID     string `json:"run_id"`
	Attempt   int64  `json:"attempt"`
	// LastEvent is the runner's newest event the server stored; the agent
	// sends the ones after it.
	LastEvent int64        `json:"last_event"`
	Run       spec.Run     `json:"run"`
	Secrets   spec.Secrets `json:"secrets"`
	// Egress are the hosts the container may reach through the agent.
	Egress []string `json:"egress,omitempty"`
	// KeepWorkspace asks for an archive of /workspace after the run.
	KeepWorkspace bool `json:"keep_workspace,omitempty"`
	// State are the versions of the task's memory and storage the attempt
	// starts from, by kind, for the kinds the run keeps; 0: none yet. The
	// agent downloads them before the start.
	State map[string]int64 `json:"state,omitempty"`
	// Stop asks the agent to end the attempt with this outcome.
	Stop *spec.Outcome `json:"stop,omitempty"`
}

// Sync renews the leases of the attempts an agent reports, hands it new ones
// while it has room, and returns every attempt it should be running. An
// attempt that is missing from the answer is no longer the agent's.
func (s *Service) Sync(ctx context.Context, a Agent, reports []Report, creds Credentials) ([]Assignment, error) {
	var out []Assignment
	var assigned []string
	err := s.st.Tx(ctx, "run.sync", func(tx *sqlitedb.Tx) error {
		// The agent is read here: a sync may have waited since it signed in.
		var digest string
		var enabled, draining bool
		err := tx.QueryRowContext(ctx, `SELECT token_id, enabled, draining FROM agents WHERE id = ?`, a.ID).Scan(&digest, &enabled, &draining)
		if errors.Is(err, sql.ErrNoRows) || err == nil && digest != a.TokenDigest {
			return apperr.New(apperr.CodeUnauthenticated, "this agent token is not valid")
		}
		if err != nil {
			return err
		}
		now := tx.NowMillis()
		lease := now + s.Lease.Milliseconds()
		for _, r := range reports {
			if _, err := tx.ExecContext(ctx, `UPDATE run_attempts SET lease_until = ? WHERE id = ? AND agent_id = ? AND finished_at = 0`, lease, r.AttemptID, a.ID); err != nil {
				return err
			}
		}
		// A disabled or draining agent keeps what it has but gets nothing new.
		if enabled && !draining {
			if assigned, err = s.claim(ctx, tx, a, creds, lease); err != nil {
				return err
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT a.id, r.id, a.number, a.last_event, r.spec, r.stop, r.reason, r.message, a.credential_id,
			COALESCE(json_extract(r.policy, '$.retention.keep_workspace'), 0), a.state_base
			FROM run_attempts a JOIN runs r ON r.attempt_id = a.id
			WHERE a.agent_id = ? AND a.finished_at = 0 AND r.state IN (?, ?, ?, ?, ?)`,
			a.ID, StateAssigned, StatePreparing, StateStarting, StateRunning, StateFinalizing)
		out, err = store.Collect(rows, err, func(rs *sql.Rows) (Assignment, error) {
			var as Assignment
			var sp, stop, reason, message, cred, base string
			if err := rs.Scan(&as.AttemptID, &as.RunID, &as.Attempt, &as.LastEvent, &sp, &stop, &reason, &message, &cred, &as.KeepWorkspace, &base); err != nil {
				return as, err
			}
			if base != "{}" {
				if err := json.Unmarshal([]byte(base), &as.State); err != nil {
					return as, err
				}
			}
			if stop != "" {
				as.Stop = &spec.Outcome{State: stop, Code: reason, Message: message}
			}
			as.Secrets.Token = cred // replaced below, outside the scan
			return as, json.Unmarshal([]byte(sp), &as.Run)
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	for i := range out {
		as := &out[i]
		cred := as.Secrets.Token
		token, err := s.RunToken(as.AttemptID)
		if err != nil {
			return nil, err
		}
		as.Secrets = spec.Secrets{Token: token}
		as.Egress = slices.Clone(as.Run.Container.Network.Hosts)
		if cred != "" && creds != nil {
			kind, secret, err := creds.Open(ctx, cred)
			if err != nil {
				return nil, err
			}
			if kind == KindOAuthToken {
				// Claude Code signs in itself; its traffic leaves unchanged
				// through the egress proxy, to the provider only.
				as.Secrets.OAuthToken = secret
				as.Egress = append(as.Egress, "api.anthropic.com")
			}
		}
	}
	for _, id := range assigned {
		s.appendServer(ctx, id, event.RunState{State: StateAssigned, Message: "Assigned to " + a.Name + "."})
	}
	return out, nil
}

// RunToken identifies an attempt to the gateways. It is derived, not stored,
// so the same assignment can be sent again.
func (s *Service) RunToken(attemptID string) (string, error) {
	mac, err := s.st.Keys.MAC(store.KeySecret, []byte("run-token:"+attemptID))
	if err != nil {
		return "", err
	}
	return "frt_" + base64.RawURLEncoding.EncodeToString(mac), nil
}

// claim assigns queued runs to the agent while it, its tasks and Foreman as a
// whole have room.
func (s *Service) claim(ctx context.Context, tx *sqlitedb.Tx, a Agent, creds Credentials, lease int64) ([]string, error) {
	var mine, all int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FILTER (WHERE agent_id = ?), COUNT(*) FROM runs WHERE state IN (?, ?, ?, ?, ?)`,
		a.ID, StateAssigned, StatePreparing, StateStarting, StateRunning, StateFinalizing).Scan(&mine, &all); err != nil {
		return nil, err
	}
	general, err := settings.Get[settings.General](ctx, tx)
	if err != nil {
		return nil, err
	}
	room := a.MaxRuns - mine
	if general.MaxRuns > 0 {
		room = min(room, general.MaxRuns-all)
	}
	if room <= 0 {
		return nil, nil
	}
	type queued struct {
		id, task, model string
		attempt         int64
		policy          spec.Policy
		persistence     spec.Persistence
	}
	now := tx.NowMillis()
	rows, err := tx.QueryContext(ctx, `SELECT id, task_id, model, attempt, policy, COALESCE(json_extract(spec, '$.persistence'), '{}')
		FROM runs WHERE state = ? AND available_at <= ? ORDER BY available_at, id LIMIT 200`, StateQueued, now)
	waiting, err := store.Collect(rows, err, func(r *sql.Rows) (queued, error) {
		var q queued
		var pol, pers string
		if err := r.Scan(&q.id, &q.task, &q.model, &q.attempt, &pol, &pers); err != nil {
			return q, err
		}
		return q, errors.Join(json.Unmarshal([]byte(pol), &q.policy), json.Unmarshal([]byte(pers), &q.persistence))
	})
	if err != nil {
		return nil, err
	}
	others, err := s.peers(ctx, tx, a.ID, now)
	if err != nil {
		return nil, err
	}
	var got []string
	for _, q := range waiting {
		if len(got) == room {
			break
		}
		if !fits(a, q.policy.Placement) {
			continue
		}
		// Work spreads: a run is left to an online agent that fits it and is
		// less busy, which takes it at its own sync.
		load := float64(mine+len(got)) / float64(a.MaxRuns)
		if slices.ContainsFunc(others, func(o peer) bool {
			return o.running < o.MaxRuns && float64(o.running)/float64(o.MaxRuns) < load && fits(o.Agent, q.policy.Placement)
		}) {
			continue
		}
		limit := q.policy.Concurrency.MaxRuns
		if limit == 0 && q.policy.Concurrency.Overlap != spec.OverlapParallel {
			limit = 1
		}
		if limit > 0 {
			var busy int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE task_id = ? AND state IN (?, ?, ?, ?, ?)`,
				q.task, StateAssigned, StatePreparing, StateStarting, StateRunning, StateFinalizing).Scan(&busy); err != nil {
				return nil, err
			}
			if busy >= limit {
				continue
			}
		}
		cred := ""
		if creds != nil {
			if cred, err = creds.Choose(ctx, tx, q.policy, q.model); err != nil {
				return nil, err
			}
			if cred == "" {
				if _, err := tx.ExecContext(ctx, `UPDATE runs SET reason = ?, message = ? WHERE id = ? AND reason <> ?`,
					ReasonNoCredential, "No AI provider credential can be used. Add one in Settings → Credentials.", q.id, ReasonNoCredential); err != nil {
					return nil, err
				}
				continue
			}
		}
		attemptID, err := ulid.NewPrefixed("att")
		if err != nil {
			return nil, err
		}
		n := q.attempt + 1
		// The attempt starts from the newest kept state; it keeps its own
		// only if that is still the newest when it ends.
		base, err := bases(ctx, tx, q.task, q.persistence)
		if err != nil {
			return nil, err
		}
		baseJSON, _ := json.Marshal(base)
		if _, err := tx.ExecContext(ctx, `INSERT INTO run_attempts (id, run_id, number, agent_id, agent_name, credential_id, state, lease_until, assigned_at, state_base)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, attemptID, q.id, n, a.ID, a.Name, cred, StateAssigned, lease, now, string(baseJSON)); err != nil {
			return nil, err
		}
		if ok, err := store.Changed(ctx, tx, `UPDATE runs SET state = ?, reason = '', message = '', attempt = ?, attempt_id = ?, agent_id = ? WHERE id = ? AND state = ?`,
			StateAssigned, n, attemptID, a.ID, q.id, StateQueued); err != nil || !ok {
			return nil, errors.Join(err, fmt.Errorf("run %s changed while it was assigned", q.id))
		}
		if err := s.st.Notify(ctx, tx, store.Change{Kind: "run", Action: "update", ID: q.id}); err != nil {
			return nil, err
		}
		got = append(got, q.id)
	}
	return got, nil
}

// explainPlacement says why a queued run waits when agents are online but
// none of them fits its placement, and takes the message back once one does.
func (s *Service) explainPlacement(ctx context.Context, tx *sqlitedb.Tx, now int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, reason, json_extract(policy, '$.placement') FROM runs
		WHERE state = ? AND available_at <= ? AND reason IN ('', ?) AND json_extract(policy, '$.placement') IS NOT NULL LIMIT 500`,
		StateQueued, now, ReasonNoAgent)
	type waiting struct {
		id, reason string
		placement  spec.Placement
	}
	list, err := store.Collect(rows, err, func(r *sql.Rows) (waiting, error) {
		var w waiting
		var p string
		if err := r.Scan(&w.id, &w.reason, &p); err != nil {
			return w, err
		}
		return w, json.Unmarshal([]byte(p), &w.placement)
	})
	if err != nil || len(list) == 0 {
		return err
	}
	agents, err := s.peers(ctx, tx, "", now)
	if err != nil {
		return err
	}
	for _, w := range list {
		fit := slices.ContainsFunc(agents, func(o peer) bool { return fits(o.Agent, w.placement) })
		var changed bool
		switch {
		case !fit && w.reason == "":
			changed, err = store.Changed(ctx, tx, `UPDATE runs SET reason = ?, message = ? WHERE id = ? AND state = ?`, ReasonNoAgent,
				"No online execution agent fits the run's placement, which asks for "+placementText(w.placement)+". Start a matching agent or change an agent's labels, or start a new run with another placement (for a task, change the task's placement first).",
				w.id, StateQueued)
		case fit && w.reason == ReasonNoAgent:
			changed, err = store.Changed(ctx, tx, `UPDATE runs SET reason = '', message = '' WHERE id = ? AND state = ?`, w.id, StateQueued)
		}
		if err != nil {
			return err
		}
		if changed {
			if err := s.st.Notify(ctx, tx, store.Change{Kind: "run", Action: "update", ID: w.id}); err != nil {
				return err
			}
		}
	}
	return nil
}

// peer is another agent that takes runs, and how many it has.
type peer struct {
	Agent
	running int
}

// online is how recently an agent must have synced to count as online.
const online = time.Minute

// peers lists the other agents that are online and take new runs.
func (s *Service) peers(ctx context.Context, tx *sqlitedb.Tx, self string, now int64) ([]peer, error) {
	rows, err := tx.QueryContext(ctx, `SELECT a.id, a.name, a.labels, a.max_runs,
		(SELECT COUNT(*) FROM runs r WHERE r.agent_id = a.id AND r.state IN (?, ?, ?, ?, ?))
		FROM agents a WHERE a.enabled = 1 AND a.draining = 0 AND a.last_seen_at > ? AND a.id <> ?`,
		StateAssigned, StatePreparing, StateStarting, StateRunning, StateFinalizing, now-online.Milliseconds(), self)
	return store.Collect(rows, err, func(r *sql.Rows) (peer, error) {
		var p peer
		var labels string
		if err := r.Scan(&p.ID, &p.Name, &labels, &p.MaxRuns, &p.running); err != nil {
			return p, err
		}
		return p, json.Unmarshal([]byte(labels), &p.Labels)
	})
}

// placementText says what a placement asks for, for a waiting run's message.
func placementText(p spec.Placement) string {
	var parts []string
	if len(p.Agents) > 0 {
		parts = append(parts, "one of the agents "+strings.Join(p.Agents, ", "))
	}
	if len(p.Labels) > 0 {
		var ls []string
		for _, k := range slices.Sorted(maps.Keys(p.Labels)) {
			ls = append(ls, k+"="+p.Labels[k])
		}
		parts = append(parts, "the labels "+strings.Join(ls, ", "))
	}
	return strings.Join(parts, " and ")
}

// fits reports whether an agent may take runs placed with p.
func fits(a Agent, p spec.Placement) bool {
	if len(p.Agents) > 0 && !slices.Contains(p.Agents, a.ID) && !slices.Contains(p.Agents, a.Name) {
		return false
	}
	for k, v := range p.Labels {
		if a.Labels[k] != v {
			return false
		}
	}
	return true
}

// current is an attempt an agent may still write for.
type current struct {
	runID, state, stop, credential string
	number, lastEvent              int64
}

// errSuperseded tells an agent to drop an attempt.
var errSuperseded = apperr.New(apperr.CodeConflict, "this attempt is no longer current")

// ErrSuperseded reports whether err means the attempt is no longer the agent's.
func ErrSuperseded(err error) bool { return errors.Is(err, errSuperseded) }

func (s *Service) current(ctx context.Context, q Querier, agentID, attemptID string) (current, error) {
	var c current
	err := q.QueryRowContext(ctx, `SELECT r.id, r.state, r.stop, a.number, a.last_event, a.credential_id FROM run_attempts a JOIN runs r ON r.attempt_id = a.id
		WHERE a.id = ? AND a.agent_id = ? AND a.finished_at = 0`, attemptID, agentID).Scan(&c.runID, &c.state, &c.stop, &c.number, &c.lastEvent, &c.credential)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !onAgent(c.state) {
		return c, errSuperseded
	}
	return c, err
}

// order is how far each agent state is along.
var order = map[string]int{StateAssigned: 0, StatePreparing: 1, StateStarting: 2, StateRunning: 3, StateFinalizing: 4}

// Progress moves an attempt forward: preparing while the image is pulled,
// starting once the container exists, running once the runtime works.
func (s *Service) Progress(ctx context.Context, agentID, attemptID, state, message string, environment json.RawMessage) error {
	if _, ok := order[state]; !ok || state == StateAssigned {
		return apperr.New(apperr.CodeInvalid, "an agent cannot move an attempt to %q", state)
	}
	var runID string
	var moved bool
	err := s.st.Tx(ctx, "run.progress", func(tx *sqlitedb.Tx) error {
		c, err := s.current(ctx, tx, agentID, attemptID)
		if err != nil {
			return err
		}
		runID = c.runID
		if order[state] <= order[c.state] {
			return nil
		}
		now := tx.NowMillis()
		if len(environment) > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE run_attempts SET environment = ? WHERE id = ?`, string(environment), attemptID); err != nil {
				return err
			}
		}
		started := ""
		if state == StateRunning {
			started = ", started_at = CASE WHEN started_at = 0 THEN ?2 ELSE started_at END"
		}
		if _, err := tx.ExecContext(ctx, `UPDATE run_attempts SET state = ?1`+started+` WHERE id = ?3`, state, now, attemptID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE runs SET state = ?1`+started+` WHERE id = ?3`, state, now, c.runID); err != nil {
			return err
		}
		moved = true
		return s.st.Notify(ctx, tx, store.Change{Kind: "run", Action: "update", ID: c.runID})
	})
	if err == nil && moved {
		s.appendServer(ctx, runID, event.RunState{State: state, Message: message})
	}
	return err
}

// Record stores runner events of an attempt that the server does not have
// yet, and returns the newest runner event it holds.
func (s *Service) Record(ctx context.Context, agentID, attemptID string, events []event.Event) (int64, error) {
	c, err := s.current(ctx, s.st.Read(), agentID, attemptID)
	if err != nil {
		return 0, err
	}
	var drafts []event.Draft
	last := c.lastEvent
	var usage *event.Usage
	for _, e := range events {
		if e.Seq <= last {
			continue
		}
		last = e.Seq
		drafts = append(drafts, event.Draft{Time: e.Time, Type: e.Type, Source: e.Source, Correlation: e.Correlation, Payload: e.Payload})
		if e.Type == event.TypeUsage {
			var u event.Usage
			if json.Unmarshal(e.Payload, &u) == nil {
				usage = &u
			}
		}
	}
	if len(drafts) == 0 {
		return last, nil
	}
	if _, err := s.appendEvents(ctx, c.runID, int(c.number), drafts); err != nil {
		return 0, err
	}
	err = s.st.Tx(ctx, "run.events.ack", func(tx *sqlitedb.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE run_attempts SET last_event = MAX(last_event, ?) WHERE id = ?`, last, attemptID); err != nil {
			return err
		}
		if usage != nil && !s.brokered(ctx, tx, c.credential) {
			return s.setUsage(ctx, tx, c.runID, usage.Models)
		}
		return nil
	})
	return last, err
}

// brokered reports whether the server's broker counts a credential's usage
// itself. For subscription tokens only the runner sees the traffic.
func (s *Service) brokered(ctx context.Context, tx *sqlitedb.Tx, credential string) bool {
	var kind string
	_ = tx.QueryRowContext(ctx, `SELECT kind FROM credentials WHERE id = ?`, credential).Scan(&kind)
	return kind == KindAPIKey
}

// setUsage replaces a run's usage with the runner's count and prices it.
func (s *Service) setUsage(ctx context.Context, tx *sqlitedb.Tx, runID string, models map[string]event.Tokens) error {
	var total event.Tokens
	var cost money.USD
	complete := true
	for _, m := range slices.Sorted(maps.Keys(models)) {
		t := models[m]
		total = total.Add(t)
		p, ok, err := Price(ctx, tx, m)
		if err != nil {
			return err
		}
		// The runner reports totals so far; usage_hours gets what is new.
		had, err := recordedUsage(ctx, tx, runID, m)
		if err != nil {
			return err
		}
		more := event.Tokens{Input: max(0, t.Input-had.Input), Output: max(0, t.Output-had.Output),
			CacheRead: max(0, t.CacheRead-had.CacheRead), CacheWrite: max(0, t.CacheWrite-had.CacheWrite)}
		var c, moreCost money.USD
		if ok {
			if c, err = p.Cost(t); err != nil {
				return err
			}
			if moreCost, err = p.Cost(more); err != nil {
				return err
			}
			cost += c
		} else {
			complete = false
		}
		if err := recordUsage(ctx, tx, runID, m, more, moreCost, ok, 0); err != nil {
			return err
		}
	}
	body, _ := json.Marshal(total)
	_, err := tx.ExecContext(ctx, `UPDATE runs SET usage = ?, tokens = ?, cost = ?, cost_complete = ? WHERE id = ?`,
		string(body), total.Input+total.Output+total.CacheWrite, int64(cost), complete, runID)
	return err
}

// Price finds a model's price: the prices table first, then the list prices.
func Price(ctx context.Context, q Querier, model string) (money.Price, bool, error) {
	p := money.Price{Model: model}
	err := q.QueryRowContext(ctx, `SELECT input, output, cache_read, cache_write, cache_write_1h FROM prices WHERE model = ?`, model).
		Scan(&p.Input, &p.Output, &p.CacheRead, &p.CacheWrite, &p.CacheWrite1h)
	if err == nil {
		return p, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return p, false, err
	}
	p, ok := money.DefaultPrice(model)
	return p, ok, nil
}

// Finish ends an attempt with the runner's outcome. The server checks the
// result again; an attempt that failed for a reason outside the task is
// tried again while the task's retries allow it.
//
// A run that keeps memory or storage leaves a new version of each when its
// outcome and the task allow it and the attempt started from the newest one.
// problems say why the agent could not send a kind's archive.
func (s *Service) Finish(ctx context.Context, agentID, attemptID string, out spec.Outcome, problems map[string]string) (Run, error) {
	var runID string
	var number int64
	var final event.RunState
	uploads, err := s.finishing(ctx, agentID, attemptID, problems)
	if err != nil {
		return Run{}, err
	}
	var notes, made, pruned []string
	err = s.st.Tx(ctx, "run.finish", func(tx *sqlitedb.Tx) error {
		notes, made, pruned = nil, nil, nil
		c, err := s.current(ctx, tx, agentID, attemptID)
		if err != nil {
			return err
		}
		runID, number = c.runID, c.number
		var sp, pol string
		if err := tx.QueryRowContext(ctx, `SELECT spec, policy FROM runs WHERE id = ?`, c.runID).Scan(&sp, &pol); err != nil {
			return err
		}
		var run spec.Run
		var policy spec.Policy
		if err := errors.Join(json.Unmarshal([]byte(sp), &run), json.Unmarshal([]byte(pol), &policy)); err != nil {
			return err
		}
		if out.State == spec.StateSucceeded {
			if problem := s.checkResult(ctx, tx, attemptID, run.Result, out.Files); problem != "" {
				out = spec.Outcome{State: spec.StateFailed, Code: "result_invalid", Message: problem, Turns: out.Turns}
			}
		}
		if !slices.Contains([]string{spec.StateSucceeded, spec.StateFailed, spec.StateCancelled, spec.StateTimedOut, spec.StateBudgetExceeded}, out.State) {
			out = spec.Outcome{State: spec.StateFailed, Code: spec.CodeInternal, Message: fmt.Sprintf("The agent reported the state %q.", out.State)}
		}
		if c.stop != "" && out.State != spec.StateSucceeded {
			// Stopped on purpose: the stop's state wins over how the runner saw it.
			var reason, message string
			if err := tx.QueryRowContext(ctx, `SELECT reason, message FROM runs WHERE id = ?`, c.runID).Scan(&reason, &message); err != nil {
				return err
			}
			out.State, out.Code, out.Message = c.stop, reason, message
		}
		now := tx.NowMillis()
		if _, err := tx.ExecContext(ctx, `UPDATE run_attempts SET state = ?, outcome = ?, reason = ?, message = ?, finished_at = ? WHERE id = ?`,
			out.State, out.State, out.Code, out.Message, now, attemptID); err != nil {
			return err
		}
		if out.Retryable && c.stop == "" && out.State != spec.StateSucceeded {
			if wait, ok, err := s.retry(ctx, tx, policy, c.number); err != nil {
				return err
			} else if ok {
				final = event.RunState{State: StateQueued, Reason: ReasonRetry, Message: fmt.Sprintf("Attempt %d ended: %s Trying again in %s.", c.number, out.Message, wait)}
				if run.Persistence.Enabled() {
					notes = append(notes, "The memory and storage of the attempt were not kept: it will be tried again.")
				}
				_, err := tx.ExecContext(ctx, `UPDATE runs SET state = ?, reason = ?, message = ?, available_at = ?, agent_id = '', stop = '', turns = turns + ? WHERE id = ?`,
					StateQueued, ReasonRetry, final.Message, now+wait.Milliseconds(), out.Turns, c.runID)
				if err != nil {
					return err
				}
				return s.st.Notify(ctx, tx, store.Change{Kind: "run", Action: "update", ID: c.runID})
			}
		}
		final = event.RunState{State: out.State, Reason: out.Code, Message: out.Message}
		if notes, made, pruned, err = s.saveState(ctx, tx, run, attemptID, out.State, uploads); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE runs SET state = ?, reason = ?, message = ?, finished_at = ?, turns = turns + ?,
			started_at = CASE WHEN started_at = 0 THEN ? ELSE started_at END WHERE id = ?`,
			out.State, out.Code, out.Message, now, out.Turns, now, c.runID); err != nil {
			return err
		}
		return s.st.Notify(ctx, tx, store.Change{Kind: "run", Action: "update", ID: c.runID})
	})
	if err != nil {
		for _, f := range made {
			_ = os.Remove(f)
		}
		return Run{}, err
	}
	// What was kept is linked into a version; the rest, half-sent parts
	// included, goes.
	s.dropStateUploads(runID, attemptID)
	s.removeState(pruned)
	s.closeTerminal(runID, number)
	s.stateNotes(ctx, runID, notes)
	s.appendServer(ctx, runID, final)
	s.Wake.Publish("", struct{}{})
	return Find(ctx, s.st.Read(), runID)
}

// retry says whether a run may have another attempt and how long it waits.
func (s *Service) retry(ctx context.Context, tx *sqlitedb.Tx, p spec.Policy, attempt int64) (time.Duration, bool, error) {
	if p.Retry.MaxAttempts == 0 || p.Retry.BackoffSeconds == 0 {
		def, err := settings.Get[settings.Runs](ctx, tx)
		if err != nil {
			return 0, false, err
		}
		if p.Retry.MaxAttempts == 0 {
			p.Retry.MaxAttempts = def.Retry.MaxAttempts
		}
		if p.Retry.BackoffSeconds == 0 {
			p.Retry.BackoffSeconds = def.Retry.BackoffSeconds
		}
	}
	if attempt >= int64(p.Retry.MaxAttempts) {
		return 0, false, nil
	}
	wait := time.Duration(p.Retry.BackoffSeconds) * time.Second << min(attempt-1, 10)
	return min(wait, 24*time.Hour), true, nil
}

// Sweep ends attempts whose agent stopped renewing their lease, and asks
// agents to stop runs that are past their time.
func (s *Service) Sweep(ctx context.Context) error {
	s.closeEndedTerminals(ctx)
	type lost struct {
		attempt, run string
		number       int64
		policy       spec.Policy
		stop         string
	}
	var events []struct {
		run string
		ev  event.RunState
	}
	var ended []lost
	err := s.st.Tx(ctx, "run.sweep", func(tx *sqlitedb.Tx) error {
		ended = nil
		now := tx.NowMillis()
		rows, err := tx.QueryContext(ctx, `SELECT a.id, r.id, a.number, r.policy, r.stop FROM run_attempts a JOIN runs r ON r.attempt_id = a.id
			WHERE a.finished_at = 0 AND a.lease_until < ? AND r.state IN (?, ?, ?, ?, ?)`,
			now, StateAssigned, StatePreparing, StateStarting, StateRunning, StateFinalizing)
		gone, err := store.Collect(rows, err, func(r *sql.Rows) (lost, error) {
			var l lost
			var pol string
			if err := r.Scan(&l.attempt, &l.run, &l.number, &pol, &l.stop); err != nil {
				return l, err
			}
			return l, json.Unmarshal([]byte(pol), &l.policy)
		})
		if err != nil {
			return err
		}
		ended = gone
		for _, l := range gone {
			msg := "The agent stopped answering."
			if _, err := tx.ExecContext(ctx, `UPDATE run_attempts SET state = ?, outcome = ?, reason = ?, message = ?, finished_at = ? WHERE id = ?`,
				spec.StateLost, spec.StateLost, ReasonLeaseLost, msg, now, l.attempt); err != nil {
				return err
			}
			ev := event.RunState{State: spec.StateLost, Reason: ReasonLeaseLost, Message: msg}
			if l.stop != "" {
				ev.State = l.stop
			} else if wait, ok, err := s.retry(ctx, tx, l.policy, l.number); err != nil {
				return err
			} else if ok {
				ev = event.RunState{State: StateQueued, Reason: ReasonRetry, Message: fmt.Sprintf("%s Trying again in %s.", msg, wait)}
				if _, err := tx.ExecContext(ctx, `UPDATE runs SET state = ?, reason = ?, message = ?, available_at = ?, agent_id = '' WHERE id = ?`,
					StateQueued, ReasonRetry, ev.Message, now+wait.Milliseconds(), l.run); err != nil {
					return err
				}
			}
			if ev.State != StateQueued {
				if _, err := tx.ExecContext(ctx, `UPDATE runs SET state = ?, reason = ?, message = ?, finished_at = ? WHERE id = ?`,
					ev.State, ev.Reason, ev.Message, now, l.run); err != nil {
					return err
				}
			}
			if err := s.st.Notify(ctx, tx, store.Change{Kind: "run", Action: "update", ID: l.run}); err != nil {
				return err
			}
			events = append(events, struct {
				run string
				ev  event.RunState
			}{l.run, ev})
		}
		// Say why queued runs wait when no agent could take them; a claim
		// clears it.
		var online int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM agents WHERE enabled = 1 AND draining = 0 AND last_seen_at > ?`,
			now-time.Minute.Milliseconds()).Scan(&online); err != nil {
			return err
		}
		if online == 0 {
			rows, err := tx.QueryContext(ctx, `UPDATE runs SET reason = ?, message = ? WHERE state = ? AND reason = '' AND available_at <= ? RETURNING id`,
				ReasonNoAgent, "No execution agent is online to take the run. Add one in Settings → Execution Agents, or start it.", StateQueued, now)
			waiting, err := store.Collect(rows, err, func(r *sql.Rows) (string, error) { var id string; return id, r.Scan(&id) })
			if err != nil {
				return err
			}
			for _, id := range waiting {
				if err := s.st.Notify(ctx, tx, store.Change{Kind: "run", Action: "update", ID: id}); err != nil {
					return err
				}
			}
		} else if err := s.explainPlacement(ctx, tx, now); err != nil {
			return err
		}
		// A run past its time limit and a grace period is stopped by the
		// server, in case the runner's own clock failed.
		rows, err = tx.QueryContext(ctx, `SELECT id, CAST(json_extract(spec, '$.limits.timeout_seconds') AS INTEGER) FROM runs
			WHERE state = ? AND stop = '' AND started_at > 0`, StateRunning)
		type running struct {
			id      string
			timeout int64
		}
		late, err := store.Collect(rows, err, func(r *sql.Rows) (running, error) { var v running; return v, r.Scan(&v.id, &v.timeout) })
		if err != nil {
			return err
		}
		for _, r := range late {
			if r.timeout <= 0 {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE runs SET stop = ?, reason = 'timeout', message = 'The run took longer than its time limit.'
				WHERE id = ? AND stop = '' AND started_at + ? < ?`, spec.StateTimedOut, r.id, (r.timeout+120)*1000, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		// A lost attempt's memory and storage are never kept.
		for _, l := range ended {
			s.dropStateUploads(l.run, l.attempt)
		}
	}
	for _, e := range events {
		s.appendServer(ctx, e.run, e.ev)
	}
	if len(events) > 0 {
		s.Wake.Publish("", struct{}{})
	}
	return err
}

// checkResult validates submitted files again on the server: they arrived,
// match what the runner described, and fit the task's result.
func (s *Service) checkResult(ctx context.Context, tx *sqlitedb.Tx, attemptID string, want spec.Result, files []spec.File) string {
	if want.Type == spec.ResultNone || want.Type == "" {
		return ""
	}
	if len(files) == 0 {
		return "The run ended without a result."
	}
	var total int64
	names := map[string]bool{}
	for _, f := range files {
		var size int64
		var sum string
		err := tx.QueryRowContext(ctx, `SELECT size, sha256 FROM artifacts WHERE attempt_id = ? AND category = 'result' AND name = ? AND deleted_at = 0`,
			attemptID, f.Name).Scan(&size, &sum)
		if err != nil {
			return fmt.Sprintf("The result file %s did not arrive.", f.Name)
		}
		if size != f.Size || !strings.EqualFold(sum, f.SHA256) {
			return fmt.Sprintf("The result file %s arrived changed.", f.Name)
		}
		total += size
		names[f.Name] = true
	}
	if want.MaxFiles > 0 && len(files) > want.MaxFiles {
		return fmt.Sprintf("The result has %d files; at most %d are allowed.", len(files), want.MaxFiles)
	}
	if want.MaxBytes > 0 && total > want.MaxBytes {
		return fmt.Sprintf("The result has %d bytes; at most %d are allowed.", total, want.MaxBytes)
	}
	for _, r := range want.Required {
		if !names[r] {
			return fmt.Sprintf("The required file %s is missing.", r)
		}
	}
	return s.checkJSON(ctx, tx, attemptID, want, files)
}
