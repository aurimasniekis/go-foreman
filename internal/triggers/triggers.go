// Package triggers starts runs without a person: on a schedule, when a
// webhook is called, or when an event arrives from Pulse. Every arrival is a
// delivery; a delivery that was seen before starts nothing, and the delivery
// and its run are recorded in one transaction.
package triggers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/cron"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"

	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/store"
	"github.com/aurimasniekis/go-foreman/internal/task"
	"github.com/aurimasniekis/go-foreman/internal/template"
)

// Kinds of trigger.
const (
	KindSchedule = "schedule"
	KindWebhook  = "webhook"
	KindPulse    = "pulse"
)

// Delivery outcomes.
const (
	DeliveryStarted  = "started"
	DeliverySkipped  = "skipped"
	DeliveryRejected = "rejected"
	// DeliveryFiltered is a delivery whose trigger's condition was not met.
	DeliveryFiltered = "filtered"
)

// Schedule fires on a cron expression in a time zone.
type Schedule struct {
	Cron     string `json:"cron" maxLength:"100" doc:"Five fields, or a macro such as @daily"`
	Timezone string `json:"timezone,omitempty" maxLength:"64" doc:"An IANA zone such as Europe/Vilnius; empty: UTC"`
	// Missed says what happens to runs that fell into a time Foreman was
	// down: skip them, or start the latest one once.
	Missed string `json:"missed,omitempty" enum:"skip,once" doc:"After downtime: skip the missed runs, or start the latest one once"`
}

// Webhook is called over HTTP with a secret.
type Webhook struct {
	// DedupeHeader names the header that identifies a delivery, such as
	// X-GitHub-Delivery. Empty: Idempotency-Key or X-Request-Id when sent.
	DedupeHeader string `json:"dedupe_header,omitempty" maxLength:"64" doc:"Header that identifies a delivery; a repeated value starts nothing"`
}

// Pulse listens for events on the bus.
type Pulse struct {
	Subject string `json:"subject" maxLength:"200" doc:"NATS subject filter, such as evt.feed.*.created"`
}

// Config is what a trigger does, as stored.
type Config struct {
	Schedule *Schedule `json:"schedule,omitempty"`
	Webhook  *Webhook  `json:"webhook,omitempty"`
	Pulse    *Pulse    `json:"pulse,omitempty"`
	// Input is the run's input, with {{ placeholders }} filled from the
	// delivery.
	Input json.RawMessage `json:"input,omitempty"`
	// Condition, when set, must be true for a delivery to start a run.
	Condition string `json:"condition,omitempty" maxLength:"2000" doc:"Webhooks and Pulse: an expr-lang expression over the delivery that must be true for a run to start, such as event.data.value >= 30 or payload.action == \"opened\". It sees what the input mapping sees: payload, headers and query for webhooks, event for Pulse, and trigger. Empty: every delivery starts a run"`
}

// Trigger is a trigger as the API shows it.
type Trigger struct {
	ID       string `json:"id"`
	TaskID   string `json:"task_id"`
	TaskSlug string `json:"task_slug"`
	Kind     string `json:"kind" enum:"schedule,webhook,pulse"`
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	Config
	// Path is where a webhook is called, under the server's address.
	Path       string      `json:"path,omitempty" doc:"Webhooks: the path to POST to"`
	URL        string      `json:"url,omitempty" doc:"Webhooks: the address to POST to, when Foreman's external address is configured"`
	SecretHint string      `json:"secret_hint,omitempty" doc:"Webhooks: the end of the secret"`
	Upcoming   []time.Time `json:"upcoming,omitempty" doc:"Schedules: the next times it fires"`
	LastAt     *time.Time  `json:"last_at,omitempty"`
	LastError  string      `json:"last_error,omitempty"`
	CreatedAt  time.Time   `json:"created_at"`
	UpdatedAt  time.Time   `json:"updated_at"`
}

// VersionOf is what a trigger's version covers: what a person changes, not
// when it last fired, so firing never refuses an edit.
func (t Trigger) VersionOf() any {
	return struct {
		ID, Kind, Name string
		Enabled        bool
		Config         Config
		Updated        time.Time
	}{t.ID, t.Kind, t.Name, t.Enabled, t.Config, t.UpdatedAt}
}

// Input is a trigger to create or change.
type Input struct {
	Name    string `json:"name" maxLength:"100"`
	Kind    string `json:"kind" enum:"schedule,webhook,pulse"`
	Enabled bool   `json:"enabled"`
	Config
}

// Created is a new trigger with its webhook secret, shown once.
type Created struct {
	Trigger Trigger `json:"trigger"`
	Secret  string  `json:"secret,omitempty" doc:"Webhooks: send it as a bearer token or sign the body with it; it is not shown again"`
}

// Delivery is one arrival of a trigger.
type Delivery struct {
	ID         string    `json:"id"`
	ExternalID string    `json:"external_id" doc:"What identifies the delivery: the event ID, the scheduled time or the dedupe header"`
	Status     string    `json:"status" enum:"started,skipped,rejected,filtered"`
	RunID      string    `json:"run_id,omitempty"`
	RunName    string    `json:"run_name,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	Payload    string    `json:"payload,omitempty" doc:"What arrived, shortened; only for runs:sensitive"`
	ReceivedAt time.Time `json:"received_at"`
}

// Service manages triggers and fires them.
type Service struct {
	st   *store.Store
	runs *runs.Service
	log  *slog.Logger
	// Changed is told when triggers change, for listeners that keep
	// subscriptions (Pulse).
	Changed func()
	// ExternalURL is Foreman's configured external address, if any.
	ExternalURL string
}

// New returns the service.
func New(st *store.Store, r *runs.Service, log *slog.Logger) *Service {
	return &Service{st: st, runs: r, log: log, Changed: func() {}}
}

// HookPrefix is where webhooks are called.
const HookPrefix = "/hooks/"

const columns = `t.id, t.task_id, k.slug, t.kind, t.name, t.enabled, t.config, t.secret, t.last_at, t.last_error, t.created_at, t.updated_at`

func (s *Service) scan(row func(...any) error) (Trigger, error) {
	var t Trigger
	var config string
	var secret []byte
	var last, created, updated int64
	err := row(&t.ID, &t.TaskID, &t.TaskSlug, &t.Kind, &t.Name, &t.Enabled, &config, &secret, &last, &t.LastError, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return t, apperr.New(apperr.CodeNotFound, "no such trigger")
	}
	if err != nil {
		return t, err
	}
	if err := json.Unmarshal([]byte(config), &t.Config); err != nil {
		return t, err
	}
	if last != 0 {
		v := sqlitedb.FromMillis(last)
		t.LastAt = &v
	}
	t.CreatedAt, t.UpdatedAt = sqlitedb.FromMillis(created), sqlitedb.FromMillis(updated)
	switch t.Kind {
	case KindWebhook:
		t.Path = HookPrefix + t.ID
		if s.ExternalURL != "" {
			t.URL = strings.TrimRight(s.ExternalURL, "/") + t.Path
		}
		if plain, err := s.open(t.ID, secret); err == nil {
			t.SecretHint = "…" + plain[len(plain)-4:]
		}
	case KindSchedule:
		if sc, err := schedule(t.Schedule); err == nil && t.Enabled {
			t.Upcoming = sc.Upcoming(time.Now(), 5)
		}
	}
	return t, nil
}

// List returns the triggers of a task, or of every task when task is empty.
func (s *Service) List(ctx context.Context, taskKey string) ([]Trigger, error) {
	q := `SELECT ` + columns + ` FROM triggers t JOIN tasks k ON k.id = t.task_id`
	var args []any
	if taskKey != "" {
		tk, err := task.Find(ctx, s.st.Read(), taskKey)
		if err != nil {
			return nil, err
		}
		q += ` WHERE t.task_id = ?`
		args = append(args, tk.ID)
	}
	rows, err := s.st.Read().QueryContext(ctx, q+` ORDER BY k.slug, t.name`, args...)
	return store.Collect(rows, err, func(r *sql.Rows) (Trigger, error) { return s.scan(r.Scan) })
}

// Listening returns the enabled Pulse triggers, which keep subscriptions.
func (s *Service) Listening(ctx context.Context) ([]Trigger, error) {
	rows, err := s.st.Read().QueryContext(ctx, `SELECT `+columns+` FROM triggers t JOIN tasks k ON k.id = t.task_id
		WHERE t.kind = 'pulse' AND t.enabled = 1 ORDER BY t.id`)
	return store.Collect(rows, err, func(r *sql.Rows) (Trigger, error) { return s.scan(r.Scan) })
}

// SetError records why a trigger cannot listen, or clears it with "". It
// tells listeners of the change only when the text changes.
func (s *Service) SetError(ctx context.Context, id, msg string) error {
	return s.st.Tx(ctx, "triggers.error", func(tx *sqlitedb.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE triggers SET last_error = ? WHERE id = ? AND last_error <> ?`, msg, id, msg)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		return s.st.Notify(ctx, tx, store.Change{Kind: "trigger", Action: "update", ID: id})
	})
}

// Get returns a trigger.
func (s *Service) Get(ctx context.Context, id string) (Trigger, error) {
	return s.scan(s.st.Read().QueryRowContext(ctx, `SELECT `+columns+` FROM triggers t JOIN tasks k ON k.id = t.task_id WHERE t.id = ?`, id).Scan)
}

var headerRE = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

func schedule(sc *Schedule) (cron.Schedule, error) {
	if sc == nil {
		return cron.Schedule{}, errors.New("no schedule")
	}
	return cron.Parse(sc.Cron, cmpOr(sc.Timezone, "UTC"))
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// check validates an input and keeps only the kind's own configuration.
func check(in *Input) error {
	var v apperr.Validation
	in.Name = strings.TrimSpace(in.Name)
	v.Check(in.Name != "", "name", "enter a name")
	c := Config{Input: in.Input, Condition: strings.TrimSpace(in.Condition)}
	if c.Condition != "" {
		if _, err := compileCondition(in.Kind, c.Condition); err != nil {
			v.Add("condition", "%s", err.Error())
		}
	}
	switch in.Kind {
	case KindSchedule:
		if in.Schedule == nil {
			v.Add("schedule", "enter when it runs")
			break
		}
		sc := *in.Schedule
		sc.Cron, sc.Timezone = strings.TrimSpace(sc.Cron), strings.TrimSpace(sc.Timezone)
		sc.Missed = cmpOr(sc.Missed, "skip")
		if _, err := time.LoadLocation(cmpOr(sc.Timezone, "UTC")); err != nil {
			v.Add("schedule.timezone", "is not a time zone")
		} else if _, err := cron.Parse(sc.Cron, cmpOr(sc.Timezone, "UTC")); err != nil {
			v.Add("schedule.cron", "is not a cron expression: %s", strings.TrimPrefix(err.Error(), "cron: "))
		}
		v.Check(sc.Missed == "skip" || sc.Missed == "once", "schedule.missed", "must be skip or once")
		c.Schedule = &sc
	case KindWebhook:
		wh := Webhook{}
		if in.Webhook != nil {
			wh = *in.Webhook
		}
		wh.DedupeHeader = strings.TrimSpace(wh.DedupeHeader)
		v.Check(wh.DedupeHeader == "" || headerRE.MatchString(wh.DedupeHeader), "webhook.dedupe_header", "is not a header name")
		c.Webhook = &wh
	case KindPulse:
		if in.Pulse == nil || strings.TrimSpace(in.Pulse.Subject) == "" {
			v.Add("pulse.subject", "enter the subjects to listen to")
			break
		}
		p := Pulse{Subject: strings.TrimSpace(in.Pulse.Subject)}
		v.Check(validSubject(p.Subject), "pulse.subject", "is not a subject filter: use dot-separated tokens, * for one token and a final > for the rest")
		c.Pulse = &p
	default:
		v.Add("kind", "must be schedule, webhook or pulse")
	}
	if len(in.Input) > 0 && string(in.Input) != "null" {
		var obj map[string]any
		v.Check(json.Unmarshal(in.Input, &obj) == nil, "input", "must be a JSON object")
	} else {
		c.Input = nil
	}
	in.Config = c
	return v.Err()
}

// validSubject checks a NATS subject filter.
func validSubject(s string) bool {
	if len(s) > 200 || !utf8.ValidString(s) {
		return false
	}
	toks := strings.Split(s, ".")
	for i, t := range toks {
		switch {
		case t == "":
			return false
		case t == ">" && i != len(toks)-1:
			return false
		case strings.ContainsAny(t, " \t\r\n") || (len(t) > 1 && strings.ContainsAny(t, "*>")):
			return false
		}
	}
	return true
}

func newSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "fwh_" + base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *Service) seal(id, secret string) ([]byte, error) {
	return s.st.Keys.Seal(store.KeySecret, []byte("trigger:"+id), []byte(secret))
}

func (s *Service) open(id string, sealed []byte) (string, error) {
	if len(sealed) == 0 {
		return "", errors.New("no secret")
	}
	plain, err := s.st.Keys.Open(store.KeySecret, []byte("trigger:"+id), sealed)
	if err != nil || len(plain) < 8 {
		return "", errors.New("no secret")
	}
	return string(plain), nil
}

// nextAt is when a schedule fires next after t; 0 when it is off.
func nextAt(kind string, enabled bool, c Config, t time.Time) int64 {
	if kind != KindSchedule || !enabled {
		return 0
	}
	sc, err := schedule(c.Schedule)
	if err != nil {
		return 0
	}
	n := sc.Next(t)
	if n.IsZero() {
		return 0
	}
	return sqlitedb.Millis(n)
}

// Create adds a trigger to a task.
func (s *Service) Create(ctx context.Context, taskKey string, in Input) (Created, error) {
	if err := check(&in); err != nil {
		return Created{}, err
	}
	id, err := ulid.NewPrefixed("trg")
	if err != nil {
		return Created{}, err
	}
	var secret string
	var sealed []byte
	if in.Kind == KindWebhook {
		if secret, err = newSecret(); err != nil {
			return Created{}, err
		}
		if sealed, err = s.seal(id, secret); err != nil {
			return Created{}, err
		}
	}
	config, _ := json.Marshal(in.Config)
	err = s.st.Tx(ctx, "trigger.create", func(tx *sqlitedb.Tx) error {
		t, err := task.Find(ctx, tx, taskKey)
		if err != nil {
			return err
		}
		now := tx.NowMillis()
		if _, err := tx.ExecContext(ctx, `INSERT INTO triggers (id, task_id, kind, name, enabled, config, secret, next_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, t.ID, in.Kind, in.Name, in.Enabled, string(config), sealed,
			nextAt(in.Kind, in.Enabled, in.Config, sqlitedb.FromMillis(now)), now, now); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "trigger", Action: "create", ID: id, Name: t.Slug + " · " + in.Name,
			Details: map[string]any{"kind": in.Kind, "task": t.Slug}})
	})
	if err != nil {
		return Created{}, err
	}
	s.Changed()
	tr, err := s.Get(ctx, id)
	return Created{Trigger: tr, Secret: secret}, err
}

// Update changes a trigger; its kind stays.
func (s *Service) Update(ctx context.Context, id string, in Input, match func(Trigger) error) (Trigger, error) {
	cur, err := s.Get(ctx, id)
	if err != nil {
		return Trigger{}, err
	}
	in.Kind = cur.Kind
	if err := check(&in); err != nil {
		return Trigger{}, err
	}
	if match != nil {
		if err := match(cur); err != nil {
			return Trigger{}, err
		}
	}
	config, _ := json.Marshal(in.Config)
	err = s.st.Tx(ctx, "trigger.update", func(tx *sqlitedb.Tx) error {
		now := tx.NowMillis()
		if _, err := tx.ExecContext(ctx, `UPDATE triggers SET name = ?, enabled = ?, config = ?, next_at = ?, last_error = '', updated_at = ? WHERE id = ?`,
			in.Name, in.Enabled, string(config), nextAt(cur.Kind, in.Enabled, in.Config, sqlitedb.FromMillis(now)), now, cur.ID); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "trigger", Action: "update", ID: cur.ID, Name: cur.TaskSlug + " · " + in.Name,
			Details: map[string]any{"enabled": in.Enabled}})
	})
	if err != nil {
		return Trigger{}, err
	}
	s.Changed()
	return s.Get(ctx, cur.ID)
}

// RotateSecret gives a webhook a new secret; the old one stops working.
func (s *Service) RotateSecret(ctx context.Context, id string) (Created, error) {
	cur, err := s.Get(ctx, id)
	if err != nil {
		return Created{}, err
	}
	if cur.Kind != KindWebhook {
		return Created{}, apperr.New(apperr.CodeConflict, "only webhooks have a secret")
	}
	secret, err := newSecret()
	if err != nil {
		return Created{}, err
	}
	sealed, err := s.seal(cur.ID, secret)
	if err != nil {
		return Created{}, err
	}
	err = s.st.Tx(ctx, "trigger.rotate", func(tx *sqlitedb.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE triggers SET secret = ?, updated_at = ? WHERE id = ?`, sealed, tx.NowMillis(), cur.ID); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "trigger", Action: "rotate_secret", ID: cur.ID, Name: cur.TaskSlug + " · " + cur.Name})
	})
	if err != nil {
		return Created{}, err
	}
	tr, err := s.Get(ctx, cur.ID)
	return Created{Trigger: tr, Secret: secret}, err
}

// Delete removes a trigger and its deliveries; runs it started stay.
func (s *Service) Delete(ctx context.Context, id string) error {
	cur, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	err = s.st.Tx(ctx, "trigger.delete", func(tx *sqlitedb.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM triggers WHERE id = ?`, cur.ID); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "trigger", Action: "delete", ID: cur.ID, Name: cur.TaskSlug + " · " + cur.Name})
	})
	if err == nil {
		s.Changed()
	}
	return err
}

// Deliveries returns a trigger's latest deliveries, newest first.
func (s *Service) Deliveries(ctx context.Context, id string, limit int, payloads bool) ([]Delivery, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.st.Read().QueryContext(ctx, `SELECT d.id, d.external_id, d.status, d.run_id, COALESCE(k.slug || '/' || r.number, ''), d.reason, d.payload, d.received_at
		FROM deliveries d LEFT JOIN runs r ON r.id = d.run_id LEFT JOIN tasks k ON k.id = r.task_id
		WHERE d.trigger_id = ? ORDER BY d.received_at DESC, d.id DESC LIMIT ?`, id, limit)
	return store.Collect(rows, err, func(r *sql.Rows) (Delivery, error) {
		var d Delivery
		var at int64
		err := r.Scan(&d.ID, &d.ExternalID, &d.Status, &d.RunID, &d.RunName, &d.Reason, &d.Payload, &at)
		d.ReceivedAt = sqlitedb.FromMillis(at)
		if !payloads {
			d.Payload = ""
		}
		return d, err
	})
}

// Arrival is one delivery to handle.
type Arrival struct {
	// ExternalID identifies the delivery; empty means it cannot repeat.
	ExternalID string
	// Data fills the input mapping's placeholders.
	Data map[string]any
	// Payload is kept with the delivery, shortened.
	Payload []byte
	// Info is recorded with the run as its trigger information.
	Info map[string]any
	// admit, when set, runs in the transaction that stores the delivery, and
	// an error from it stores nothing.
	admit func(context.Context, *sqlitedb.Tx) error
}

// Outcome is what a delivery did.
type Outcome struct {
	Delivery string `json:"delivery"`
	Status   string `json:"status" enum:"started,skipped,rejected,duplicate"`
	Run      string `json:"run,omitempty" doc:"The run's name, such as parse-feed/12"`
	Reason   string `json:"reason,omitempty"`
}

const maxPayload = 16 << 10

// Fire handles one delivery of a trigger: it maps the input and starts a
// run, unless the delivery was seen before. A refused input is recorded as
// rejected, not returned as an error.
func (s *Service) Fire(ctx context.Context, tr Trigger, a Arrival) (Outcome, error) {
	did, err := ulid.NewPrefixed("dlv")
	if err != nil {
		return Outcome{}, err
	}
	ext := a.ExternalID
	if ext == "" {
		ext = did
	}
	payload := string(a.Payload)
	if len(payload) > maxPayload {
		payload = strings.ToValidUTF8(payload[:maxPayload], "") + "…"
	}
	if prev, ok, err := s.seen(ctx, tr.ID, ext); err != nil || ok {
		return prev, err
	}
	admit := a.admit
	if admit == nil {
		admit = func(context.Context, *sqlitedb.Tx) error { return nil }
	}
	if ok, cerr := matches(tr.Kind, tr.Condition, a.Data); !ok {
		reason := "The condition is false."
		if cerr != nil {
			reason = "The condition could not be evaluated: " + cerr.Error()
		}
		err := s.st.Tx(ctx, "trigger.delivery", func(tx *sqlitedb.Tx) error {
			if err := admit(ctx, tx); err != nil {
				return err
			}
			return s.filtered(ctx, tx, tr, did, ext, reason, cerr != nil, payload)
		})
		if sqlitedb.IsConstraint(err) {
			prev, _, err := s.seen(ctx, tr.ID, ext)
			return prev, err
		}
		return Outcome{Delivery: did, Status: DeliveryFiltered, Reason: reason}, err
	}
	var input json.RawMessage
	if len(tr.Input) > 0 {
		var mapping any
		if err := json.Unmarshal(tr.Input, &mapping); err != nil {
			return Outcome{}, err
		}
		input, _ = json.Marshal(template.RenderValue(mapping, a.Data))
	}
	info := map[string]any{"trigger": tr.Name, "delivery": did}
	if a.ExternalID != "" {
		info["external_id"] = a.ExternalID
	}
	for k, v := range a.Info {
		info[k] = v
	}
	infoJSON, _ := json.Marshal(info)
	ctx = store.WithActor(ctx, audit.Actor{Kind: audit.KindSystem, ID: tr.ID, Name: tr.Kind + " " + tr.Name})
	out := Outcome{Delivery: did}
	run, err := s.runs.Create(ctx, runs.Start{Task: tr.TaskID, Input: input, Trigger: runs.Trigger{Kind: tr.Kind, ID: tr.ID, Info: infoJSON},
		Claim: func(ctx context.Context, tx *sqlitedb.Tx, runID, state string) error {
			status := DeliveryStarted
			if state == spec.StateCancelled {
				status = DeliverySkipped
			}
			out.Status = status
			if err := admit(ctx, tx); err != nil {
				return err
			}
			return s.record(ctx, tx, tr, did, ext, status, runID, "", payload)
		}})
	var ae *apperr.Error
	switch {
	case err == nil:
		out.Run = run.Name
		if out.Status == DeliverySkipped {
			out.Reason = run.Message
		}
		return out, nil
	case errors.As(err, &ae) && ae.Code != apperr.CodeInternal:
		// The run was refused: a disabled task or an input that does not
		// fit. The delivery is kept with the reason.
		reason := refusal(err)
		rerr := s.st.Tx(ctx, "trigger.delivery", func(tx *sqlitedb.Tx) error {
			if err := admit(ctx, tx); err != nil {
				return err
			}
			return s.record(ctx, tx, tr, did, ext, DeliveryRejected, "", reason, payload)
		})
		if sqlitedb.IsConstraint(rerr) {
			prev, _, err := s.seen(ctx, tr.ID, ext)
			return prev, err
		}
		return Outcome{Delivery: did, Status: DeliveryRejected, Reason: reason}, rerr
	case sqlitedb.IsConstraint(err):
		// Another delivery with this ID won the race.
		prev, _, err := s.seen(ctx, tr.ID, ext)
		return prev, err
	default:
		return Outcome{}, err
	}
}

// refusal explains an API error in one line, with field errors.
func refusal(err error) string {
	var ae *apperr.Error
	if !errors.As(err, &ae) {
		return err.Error()
	}
	msg := ae.Message
	var parts []string
	for _, f := range ae.Fields {
		// A message that names the field already is not repeated.
		if p := f.Field + ": " + f.Message; !strings.Contains(msg, p) {
			parts = append(parts, p)
		}
	}
	if len(parts) > 0 {
		msg += " (" + strings.Join(parts, "; ") + ")"
	}
	return msg
}

func (s *Service) seen(ctx context.Context, triggerID, ext string) (Outcome, bool, error) {
	var o Outcome
	var runID string
	err := s.st.Read().QueryRowContext(ctx, `SELECT d.id, d.run_id, COALESCE(k.slug || '/' || r.number, ''), d.reason FROM deliveries d
		LEFT JOIN runs r ON r.id = d.run_id LEFT JOIN tasks k ON k.id = r.task_id WHERE d.trigger_id = ? AND d.external_id = ?`, triggerID, ext).
		Scan(&o.Delivery, &runID, &o.Run, &o.Reason)
	if errors.Is(err, sql.ErrNoRows) {
		return o, false, nil
	}
	o.Status = "duplicate"
	return o, err == nil, err
}

// keepFiltered is how many filtered deliveries a trigger keeps: a condition
// on a busy subject would otherwise fill the table. They are kept at all so a
// repeated event is still recognised, and to show why nothing started.
const keepFiltered = 100

// filtered records a delivery whose condition was not met, and drops the
// trigger's oldest filtered deliveries past keepFiltered. A condition that
// could not be evaluated is the trigger's last error until a delivery starts
// a run or is refused.
func (s *Service) filtered(ctx context.Context, tx *sqlitedb.Tx, tr Trigger, did, ext, reason string, failed bool, payload string) error {
	now := tx.NowMillis()
	if _, err := tx.ExecContext(ctx, `INSERT INTO deliveries (id, trigger_id, external_id, status, run_id, reason, payload, received_at) VALUES (?, ?, ?, ?, '', ?, ?, ?)`,
		did, tr.ID, ext, DeliveryFiltered, reason, payload, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM deliveries WHERE trigger_id = ? AND status = ? AND id NOT IN
		(SELECT id FROM deliveries WHERE trigger_id = ? AND status = ? ORDER BY received_at DESC, id DESC LIMIT ?)`,
		tr.ID, DeliveryFiltered, tr.ID, DeliveryFiltered, keepFiltered); err != nil {
		return err
	}
	if failed {
		if _, err := tx.ExecContext(ctx, `UPDATE triggers SET last_at = ?, last_error = ? WHERE id = ?`, now, reason, tr.ID); err != nil {
			return err
		}
	}
	return s.st.Notify(ctx, tx, store.Change{Kind: "trigger", Action: "update", ID: tr.ID})
}

func (s *Service) record(ctx context.Context, tx *sqlitedb.Tx, tr Trigger, did, ext, status, runID, reason, payload string) error {
	now := tx.NowMillis()
	if _, err := tx.ExecContext(ctx, `INSERT INTO deliveries (id, trigger_id, external_id, status, run_id, reason, payload, received_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		did, tr.ID, ext, status, runID, reason, payload, now); err != nil {
		return err
	}
	lastError := ""
	if status == DeliveryRejected {
		lastError = reason
	}
	if _, err := tx.ExecContext(ctx, `UPDATE triggers SET last_at = ?, last_error = ? WHERE id = ?`, now, lastError, tr.ID); err != nil {
		return err
	}
	return s.st.Notify(ctx, tx, store.Change{Kind: "trigger", Action: "update", ID: tr.ID})
}

// PreviewSchedule returns the next times a schedule fires.
func PreviewSchedule(sc Schedule, n int) ([]time.Time, error) {
	in := Input{Name: "preview", Kind: KindSchedule, Config: Config{Schedule: &sc}}
	if err := check(&in); err != nil {
		return nil, err
	}
	parsed, _ := schedule(in.Schedule)
	return parsed.Upcoming(time.Now(), n), nil
}
