package runs

import (
	"context"
	"database/sql"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/money"
	"github.com/aurimasniekis/go-foreman/internal/store"
)

// Overview is what the home page shows about runs.
type Overview struct {
	// Active counts unfinished runs by state.
	Active map[string]int `json:"active"`
	// Waiting is how long the oldest queued run that may start has waited.
	WaitingSeconds int64 `json:"waiting_seconds"`
	// WaitingSince is when the oldest queued run that may start became due;
	// absent when no run is waiting for an agent.
	WaitingSince *time.Time `json:"waiting_since,omitempty" doc:"When the oldest run that may start was queued; absent when none waits"`
	// QueuedLater are queued runs not due yet, such as retries in backoff.
	QueuedLater int64 `json:"queued_later" doc:"Queued runs that may not start yet, such as retries waiting out their backoff"`
	// Day covers runs that ended in the last 24 hours.
	Day Totals `json:"day"`
	// Days are the last 14 days, oldest first, by the day runs ended in the
	// time zone asked for.
	Days []DayTotals `json:"days"`
}

// Totals are runs that ended, by outcome, and what they used.
type Totals struct {
	Outcomes map[string]int `json:"outcomes"`
	Tokens   int64          `json:"tokens"`
	Cost     string         `json:"cost" doc:"US dollars, as an exact decimal"`
	// CostComplete is false when some usage had no price.
	CostComplete bool `json:"cost_complete"`
}

// DayTotals are one day's totals.
type DayTotals struct {
	Date string `json:"date" doc:"YYYY-MM-DD"`
	Totals
}

// Overview sums up runs, with days in loc.
func (s *Service) Overview(ctx context.Context, loc *time.Location, now time.Time) (Overview, error) {
	q := s.st.Read()
	o := Overview{Active: map[string]int{}}
	for _, st := range []string{StateQueued, StateAssigned, StatePreparing, StateStarting, StateRunning, StateFinalizing} {
		o.Active[st] = 0
	}
	type count struct {
		state string
		n     int
	}
	rows, err := q.QueryContext(ctx, `SELECT state, COUNT(*) FROM runs WHERE finished_at = 0 GROUP BY state`)
	active, err := store.Collect(rows, err, func(r *sql.Rows) (count, error) { var c count; return c, r.Scan(&c.state, &c.n) })
	if err != nil {
		return o, err
	}
	for _, c := range active {
		o.Active[c.state] = c.n
	}
	var oldest sql.NullInt64
	if err := q.QueryRowContext(ctx, `SELECT MIN(available_at) FROM runs WHERE state = ? AND available_at <= ?`, StateQueued, now.UnixMilli()).Scan(&oldest); err != nil {
		return o, err
	}
	if oldest.Valid {
		o.WaitingSeconds = max(0, (now.UnixMilli()-oldest.Int64)/1000)
		since := time.UnixMilli(oldest.Int64).UTC()
		o.WaitingSince = &since
	}
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE state = ? AND available_at > ?`, StateQueued, now.UnixMilli()).Scan(&o.QueuedLater); err != nil {
		return o, err
	}

	// One pass over the runs that ended in the last 14 days.
	today := time.Date(now.In(loc).Year(), now.In(loc).Month(), now.In(loc).Day(), 0, 0, 0, 0, loc)
	start := today.AddDate(0, 0, -13)
	type ended struct {
		state    string
		finished int64
		tokens   int64
		cost     money.USD
		complete bool
	}
	rows, err = q.QueryContext(ctx, `SELECT state, finished_at, tokens, cost, cost_complete FROM runs WHERE finished_at >= ?`,
		min(start.UnixMilli(), now.Add(-24*time.Hour).UnixMilli()))
	list, err := store.Collect(rows, err, func(r *sql.Rows) (ended, error) {
		var e ended
		return e, r.Scan(&e.state, &e.finished, &e.tokens, &e.cost, &e.complete)
	})
	if err != nil {
		return o, err
	}
	newTotals := func() Totals { return Totals{Outcomes: map[string]int{}, CostComplete: true} }
	days := make([]DayTotals, 14)
	costs := make([]money.USD, 14)
	for i := range days {
		days[i] = DayTotals{Date: start.AddDate(0, 0, i).Format(time.DateOnly), Totals: newTotals()}
	}
	o.Day = newTotals()
	var dayCost money.USD
	add := func(t *Totals, cost *money.USD, e ended) {
		t.Outcomes[e.state]++
		t.Tokens += e.tokens
		*cost += e.cost
		t.CostComplete = t.CostComplete && e.complete
	}
	since := now.Add(-24 * time.Hour).UnixMilli()
	for _, e := range list {
		if e.finished >= since {
			add(&o.Day, &dayCost, e)
		}
		at := time.UnixMilli(e.finished).In(loc)
		day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, loc)
		if i := int(day.Sub(start).Hours()+12) / 24; !day.Before(start) && i < 14 {
			add(&days[i].Totals, &costs[i], e)
		}
	}
	o.Day.Cost = dayCost.String()
	for i := range days {
		days[i].Cost = costs[i].String()
	}
	o.Days = days
	return o, nil
}
