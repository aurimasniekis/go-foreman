package runs

import (
	"context"
	"database/sql"
	"math"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/aurimasniekis/go-foreman/internal/store"
)

// Collector reports runs and agents to Prometheus, read from the database at
// each scrape so the figures are never out of step with the web app.
type Collector struct {
	s *Service

	runs, oldest, finished, tokens, cost, agents, agentRuns, agentCapacity *prometheus.Desc
}

// NewCollector describes the metrics under namespace, such as "foreman".
func NewCollector(s *Service, namespace string) *Collector {
	d := func(name, help string, labels ...string) *prometheus.Desc {
		return prometheus.NewDesc(namespace+"_"+name, help, labels, nil)
	}
	return &Collector{s: s,
		runs:          d("runs", "Runs not yet ended, by state.", "state"),
		oldest:        d("runs_queued_oldest_seconds", "How long the oldest queued run that may start has waited."),
		finished:      d("runs_finished", "Runs that ended in the last 24 hours, by outcome.", "state"),
		tokens:        d("run_tokens_24h", "Tokens used by runs that ended in the last 24 hours."),
		cost:          d("run_cost_usd_24h", "Cost in US dollars of runs that ended in the last 24 hours, where priced."),
		agents:        d("agents", "Execution agents, by status: online, offline, draining or disabled.", "status"),
		agentRuns:     d("agent_runs", "Runs an online agent holds.", "agent"),
		agentCapacity: d("agent_capacity", "Runs an online agent takes at once.", "agent"),
	}
}

// Describe implements prometheus.Collector.
func (c *Collector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{c.runs, c.oldest, c.finished, c.tokens, c.cost, c.agents, c.agentRuns, c.agentCapacity} {
		ch <- d
	}
}

// Collect implements prometheus.Collector. A failed query leaves its metrics
// out of the scrape rather than reporting zeros.
func (c *Collector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	q := c.s.st.Read()
	now := time.Now().UnixMilli()
	gauge := func(d *prometheus.Desc, v float64, labels ...string) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, labels...)
	}

	type count struct {
		state string
		n     float64
	}
	scanCount := func(r *sql.Rows) (count, error) {
		var c count
		return c, r.Scan(&c.state, &c.n)
	}
	rows, err := q.QueryContext(ctx, `SELECT state, COUNT(*) FROM runs WHERE finished_at = 0 GROUP BY state`)
	if active, err := store.Collect(rows, err, scanCount); err == nil {
		counts := map[string]float64{}
		for _, st := range []string{StateQueued, StateAssigned, StatePreparing, StateStarting, StateRunning, StateFinalizing} {
			counts[st] = 0
		}
		for _, a := range active {
			counts[a.state] = a.n
		}
		for st, n := range counts {
			gauge(c.runs, n, st)
		}
	}
	var oldest *int64
	if q.QueryRowContext(ctx, `SELECT MIN(available_at) FROM runs WHERE state = ? AND available_at <= ?`, StateQueued, now).Scan(&oldest) == nil {
		age := 0.0
		if oldest != nil {
			age = math.Max(0, float64(now-*oldest)/1000)
		}
		gauge(c.oldest, age)
	}

	since := now - (24 * time.Hour).Milliseconds()
	rows, err = q.QueryContext(ctx, `SELECT state, COUNT(*) FROM runs WHERE finished_at > ? GROUP BY state`, since)
	if ended, err := store.Collect(rows, err, scanCount); err == nil {
		for _, e := range ended {
			gauge(c.finished, e.n, e.state)
		}
	}
	var tokens, cost int64
	if q.QueryRowContext(ctx, `SELECT COALESCE(SUM(tokens), 0), COALESCE(SUM(cost), 0) FROM runs WHERE finished_at > ?`, since).Scan(&tokens, &cost) == nil {
		gauge(c.tokens, float64(tokens))
		gauge(c.cost, float64(cost)/1e10) // money.USD has ten decimal digits
	}

	cutoff := now - online.Milliseconds()
	type agentRow struct {
		name                    string
		enabled, draining, seen bool
		capacity, held          float64
	}
	rows, err = q.QueryContext(ctx, `SELECT a.name, a.enabled, a.draining, a.last_seen_at > ?, a.max_runs,
		(SELECT COUNT(*) FROM runs r WHERE r.agent_id = a.id AND r.finished_at = 0 AND r.state <> ?) FROM agents a`, cutoff, StateQueued)
	list, err := store.Collect(rows, err, func(r *sql.Rows) (agentRow, error) {
		var a agentRow
		return a, r.Scan(&a.name, &a.enabled, &a.draining, &a.seen, &a.capacity, &a.held)
	})
	if err != nil {
		return
	}
	status := map[string]float64{"online": 0, "offline": 0, "draining": 0, "disabled": 0}
	for _, a := range list {
		switch {
		case !a.enabled:
			status["disabled"]++
		case !a.seen:
			status["offline"]++
		case a.draining:
			status["draining"]++
		default:
			status["online"]++
		}
		if a.enabled && a.seen {
			gauge(c.agentRuns, a.held, a.name)
			gauge(c.agentCapacity, a.capacity, a.name)
		}
	}
	for st, n := range status {
		gauge(c.agents, n, st)
	}
}
