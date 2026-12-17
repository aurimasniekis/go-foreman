package pulsebus

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/aurimasniekis/go-pulse/pkg/pulse"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-foreman/internal/money"
	"github.com/aurimasniekis/go-foreman/internal/settings"
	"github.com/aurimasniekis/go-foreman/internal/store"
)

// Types of the events Foreman publishes.
const (
	TypeRunStarted  = "foreman.run.started.v1"
	TypeRunFinished = "foreman.run.finished.v1"
)

// RunEvent is the data of a run's event.
type RunEvent struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Task       string     `json:"task"`
	Number     int64      `json:"number"`
	State      string     `json:"state"`
	Reason     string     `json:"reason,omitempty"`
	Trigger    string     `json:"trigger"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Tokens     int64      `json:"tokens"`
	CostUSD    string     `json:"cost_usd"`
	URL        string     `json:"url,omitempty"`
}

// phase is one kind of event, read from the runs in the order of a column.
type phase struct {
	name, column, typ string
}

var phases = []phase{ //nolint:gochecknoglobals // read-only
	{"started", "started_at", TypeRunStarted},
	{"finished", "finished_at", TypeRunFinished},
}

// publisher publishes the runs' events while the connection is up and
// publishing is on. It goes through the runs in order with a stored cursor,
// so nothing is lost while Pulse is away; Pulse drops repeats by event ID.
func (b *Bus) publisher(ctx context.Context) {
	every := b.PublishEvery
	if every <= 0 {
		every = 2 * time.Second
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := b.publishRuns(ctx); err != nil && ctx.Err() == nil {
			b.log.Warn("pulse: publish run events", "error", err)
		}
	}
}

func (b *Bus) publishRuns(ctx context.Context) error {
	cfg, err := settings.Get[settings.Pulse](ctx, b.st.Read())
	if err != nil || !cfg.Enabled {
		return err
	}
	client := b.current()
	for _, p := range phases {
		key := "pulse.publish." + p.name
		if !cfg.Publish {
			// Off: start from now when it is turned on.
			if err := b.dropCursor(ctx, key); err != nil {
				return err
			}
			continue
		}
		if client == nil {
			return nil
		}
		if err := b.publishPhase(ctx, client, cfg.Subject, key, p); err != nil {
			return err
		}
	}
	return nil
}

func (b *Bus) publishPhase(ctx context.Context, client *pulse.Client, prefix, key string, p phase) error {
	atMs, afterID, ok, err := b.cursor(ctx, key)
	if err != nil {
		return err
	}
	if !ok {
		// The first time: events of runs from now on, not the history.
		return b.setCursor(ctx, key, time.Now().UnixMilli(), "")
	}
	rows, err := b.st.Read().QueryContext(ctx, `SELECT r.id, k.slug, r.number, r.state, r.reason, r.trigger_kind, r.started_at, r.finished_at, r.tokens, r.cost
		FROM runs r JOIN tasks k ON k.id = r.task_id
		WHERE r.`+p.column+` > ? OR (r.`+p.column+` = ? AND r.id > ?)
		ORDER BY r.`+p.column+`, r.id LIMIT 200`, atMs, atMs, afterID)
	list, err := store.Collect(rows, err, func(r *sql.Rows) (RunEvent, error) {
		var e RunEvent
		var started, finished, cost int64
		err := r.Scan(&e.ID, &e.Task, &e.Number, &e.State, &e.Reason, &e.Trigger, &started, &finished, &e.Tokens, &cost)
		e.Name = e.Task + "/" + strconv.FormatInt(e.Number, 10)
		e.StartedAt, e.FinishedAt = when(started), when(finished)
		e.CostUSD = money.USD(cost).String()
		if b.BaseURL != "" {
			e.URL = strings.TrimSuffix(b.BaseURL, "/") + "/tasks/" + e.Task + "/runs/" + strconv.FormatInt(e.Number, 10)
		}
		return e, err
	})
	if err != nil {
		return err
	}
	for _, e := range list {
		at := e.StartedAt
		if p.name == "finished" {
			at = e.FinishedAt
		}
		if at == nil {
			continue
		}
		subject := prefix + ".run." + p.name
		if _, err := client.Publish(ctx, subject, p.typ, e, pulse.WithID(e.ID+":"+p.name), pulse.WithTime(*at)); err != nil {
			return fmt.Errorf("publish %s: %w", subject, err)
		}
		if err := b.setCursor(ctx, key, at.UnixMilli(), e.ID); err != nil {
			return err
		}
	}
	return nil
}

func when(ms int64) *time.Time {
	if ms <= 0 {
		return nil
	}
	t := time.UnixMilli(ms).UTC()
	return &t
}

// cursor reads a position: a time in milliseconds and the last ID there.
func (b *Bus) cursor(ctx context.Context, key string) (int64, string, bool, error) {
	var v string
	err := b.st.Read().QueryRowContext(ctx, `SELECT value FROM cursors WHERE name = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", false, nil
	}
	if err != nil {
		return 0, "", false, err
	}
	ms, id, _ := strings.Cut(v, "/")
	n, err := strconv.ParseInt(ms, 10, 64)
	return n, id, err == nil, err
}

func (b *Bus) setCursor(ctx context.Context, key string, ms int64, id string) error {
	return b.st.Tx(ctx, "pulse.cursor", func(tx *sqlitedb.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO cursors (name, value) VALUES (?, ?)
			ON CONFLICT (name) DO UPDATE SET value = excluded.value`, key, strconv.FormatInt(ms, 10)+"/"+id)
		return err
	})
}

func (b *Bus) dropCursor(ctx context.Context, key string) error {
	var n int
	if err := b.st.Read().QueryRowContext(ctx, `SELECT count(*) FROM cursors WHERE name = ?`, key).Scan(&n); err != nil || n == 0 {
		return err
	}
	return b.st.Tx(ctx, "pulse.cursor", func(tx *sqlitedb.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM cursors WHERE name = ?`, key)
		return err
	})
}
