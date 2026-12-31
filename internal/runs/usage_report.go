package runs

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"

	"github.com/aurimasniekis/go-foreman/internal/money"
	"github.com/aurimasniekis/go-foreman/internal/store"
	"github.com/aurimasniekis/go-foreman/internal/task"
)

// Ways to group usage.
const (
	GroupTask       = "task"
	GroupCredential = "credential"
	GroupModel      = "model"
	GroupAgent      = "agent"
	GroupTrigger    = "trigger"
)

// usageColumn is the usage_hours column of each grouping.
var usageColumn = map[string]string{ //nolint:gosec // column names, not credentials
	GroupTask: "task_id", GroupCredential: "credential_id", GroupModel: "model", GroupAgent: "agent_id", GroupTrigger: "trigger_kind",
}

// usageRanges are the periods the Usage page offers.
var usageRanges = map[string]int{"24h": 1, "7d": 7, "30d": 30, "90d": 90}

// seriesGroups is how many groups the chart shows; the rest are Other.
const seriesGroups = 7

// UsageQuery says which usage to sum and how.
type UsageQuery struct {
	Range      string `query:"range" enum:"24h,7d,30d,90d" default:"7d" doc:"The last 24 hours by hour, or the last 7, 30 or 90 days by day"`
	Group      string `query:"group" enum:"task,credential,model,agent,trigger" default:"task" doc:"What the chart and the table are split by"`
	TZ         string `query:"tz" doc:"IANA time zone the days follow, such as Europe/Vilnius; default UTC"`
	Task       string `query:"task" doc:"Only this task's usage (its ID)"`
	Credential string `query:"credential" doc:"Only this credential's usage (its ID); none: usage with no credential"`
	Model      string `query:"model" doc:"Only this model's usage"`
	Agent      string `query:"agent" doc:"Only usage of runs on this agent (its ID); none: usage with no agent"`
	Trigger    string `query:"trigger" doc:"Only usage of runs started this way: manual, rerun, schedule, webhook or pulse"`
}

// UsageTotals are summed usage.
type UsageTotals struct {
	// Tokens is input, output, cache read and cache write together.
	Tokens     int64  `json:"tokens" doc:"Input, output, cache read and cache write together"`
	Input      int64  `json:"input"`
	Output     int64  `json:"output"`
	CacheRead  int64  `json:"cache_read"`
	CacheWrite int64  `json:"cache_write"`
	Requests   int64  `json:"requests" doc:"Provider requests the broker saw; runs on subscription tokens report none"`
	Runs       int64  `json:"runs" doc:"Runs with usage in the period"`
	Cost       string `json:"cost" doc:"US dollars at the prices of the time, as an exact decimal"`
	// CostComplete is false when some tokens had no price.
	CostComplete bool `json:"cost_complete"`

	cost money.USD
}

func (t *UsageTotals) add(o UsageTotals) {
	t.Input += o.Input
	t.Output += o.Output
	t.CacheRead += o.CacheRead
	t.CacheWrite += o.CacheWrite
	t.Requests += o.Requests
	t.cost += o.cost
	t.CostComplete = t.CostComplete && o.CostComplete
	t.Tokens = t.Input + t.Output + t.CacheRead + t.CacheWrite
}

// UsageGroup is one row of the table: a task, credential, model, agent or
// way of starting runs.
type UsageGroup struct {
	Key string `json:"key" doc:"The ID, model or trigger kind to filter by; empty for usage with none"`
	// Name is what people call it; for something deleted it is the ID.
	Name    string `json:"name"`
	Deleted bool   `json:"deleted,omitempty" doc:"The task, credential or agent no longer exists"`
	UsageTotals
}

// UsageFilter is a filter the report applied.
type UsageFilter struct {
	Group   string `json:"group" enum:"task,credential,model,agent,trigger"`
	Key     string `json:"key" doc:"The value asked for; none for usage without one"`
	Name    string `json:"name"`
	Deleted bool   `json:"deleted,omitempty"`
}

// UsageBucket is one bar of the chart.
type UsageBucket struct {
	Start time.Time `json:"start"`
	// Tokens are by the keys of Series, in its order; the last is Other.
	Tokens []int64 `json:"tokens" doc:"Tokens of each series, in the order of series; the last is everything else"`
	Total  int64   `json:"total"`
}

// UsageReport is the Usage page.
type UsageReport struct {
	From   time.Time   `json:"from"`
	To     time.Time   `json:"to"`
	Bucket string      `json:"bucket" enum:"hour,day"`
	Group  string      `json:"group"`
	Totals UsageTotals `json:"totals"`
	// Groups are every group with usage, most tokens first.
	Groups []UsageGroup `json:"groups"`
	// Series are the keys of the chart's colours: the groups with the most
	// tokens, then other.
	Series  []string      `json:"series" doc:"Keys of the groups the chart shows apart, most tokens first; buckets add one more for everything else"`
	Buckets []UsageBucket `json:"buckets"`
	// Filters name the filters asked for, so a page can label them without
	// reading the task, credential or agent lists.
	Filters []UsageFilter `json:"filters"`
}

// Usage sums model usage over a period, by the chosen grouping, with days in
// loc.
func (s *Service) Usage(ctx context.Context, q UsageQuery, loc *time.Location, now time.Time) (UsageReport, error) {
	q.Range, q.Group = cmp.Or(q.Range, "7d"), cmp.Or(q.Group, GroupTask)
	days, ok := usageRanges[q.Range]
	if !ok {
		return UsageReport{}, apperr.New(apperr.CodeInvalid, "unknown range %q", q.Range)
	}
	col, ok := usageColumn[q.Group]
	if !ok {
		return UsageReport{}, apperr.New(apperr.CodeInvalid, "unknown grouping %q", q.Group)
	}
	r := UsageReport{To: now.UTC(), Group: q.Group, Bucket: "day", Groups: []UsageGroup{}, Series: []string{}, Buckets: []UsageBucket{}, Filters: []UsageFilter{}}
	var starts []time.Time
	if days == 1 {
		r.Bucket = "hour"
		first := now.UTC().Truncate(time.Hour).Add(-23 * time.Hour)
		for i := range 24 {
			starts = append(starts, first.Add(time.Duration(i)*time.Hour))
		}
	} else {
		local := now.In(loc)
		today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
		for i := days - 1; i >= 0; i-- {
			starts = append(starts, today.AddDate(0, 0, -i))
		}
	}
	r.From = starts[0].UTC()
	bucketOf := func(hour time.Time) int {
		i, found := slices.BinarySearchFunc(starts, hour, func(s, h time.Time) int { return s.Compare(h) })
		if !found {
			i--
		}
		return i
	}

	where, args := []string{"hour >= ?"}, []any{r.From.UnixMilli() / 3_600_000 * 3_600_000}
	for _, f := range []struct{ group, value string }{
		{GroupTask, q.Task}, {GroupCredential, q.Credential}, {GroupModel, q.Model}, {GroupAgent, q.Agent}, {GroupTrigger, q.Trigger},
	} {
		if f.value == "" {
			continue
		}
		value := f.value
		// Only credentials and agents can be missing from usage.
		if value == "none" && (f.group == GroupCredential || f.group == GroupAgent) {
			value = ""
		}
		where, args = append(where, usageColumn[f.group]+" = ?"), append(args, value)
		uf := UsageFilter{Group: f.group, Key: f.value, Name: "None"}
		if value != "" {
			var err error
			if uf.Name, uf.Deleted, err = s.usageName(ctx, f.group, value); err != nil {
				return r, err
			}
		}
		r.Filters = append(r.Filters, uf)
	}
	cond := strings.Join(where, " AND ")
	db := s.st.Read()

	type row struct {
		hour int64
		key  string
		t    UsageTotals
	}
	// col comes from usageColumn and cond from fixed text; values are bound.
	const totals = "SUM(input), SUM(output), SUM(cache_read), SUM(cache_write), SUM(cost), SUM(unpriced), SUM(requests)"
	sums := "SELECT hour, " + col + ", " + totals + " FROM usage_hours WHERE " + cond + " GROUP BY hour, " + col //nolint:gosec // see above
	rows, err := db.QueryContext(ctx, sums, args...)
	found, err := store.Collect(rows, err, func(rs *sql.Rows) (row, error) {
		var x row
		var cost, unpriced int64
		err := rs.Scan(&x.hour, &x.key, &x.t.Input, &x.t.Output, &x.t.CacheRead, &x.t.CacheWrite, &cost, &unpriced, &x.t.Requests)
		x.t.cost, x.t.CostComplete = money.USD(cost), unpriced == 0
		return x, err
	})
	if err != nil {
		return r, err
	}
	rows, err = db.QueryContext(ctx, `SELECT `+col+`, COUNT(DISTINCT run_id) FROM usage_hours WHERE `+cond+` GROUP BY `+col, args...) //nolint:gosec // as above
	type count struct {
		key string
		n   int64
	}
	counts, err := store.Collect(rows, err, func(rs *sql.Rows) (count, error) { var c count; return c, rs.Scan(&c.key, &c.n) })
	if err != nil {
		return r, err
	}

	r.Totals.CostComplete = true
	groups := map[string]*UsageGroup{}
	for _, x := range found {
		g := groups[x.key]
		if g == nil {
			g = &UsageGroup{Key: x.key, UsageTotals: UsageTotals{CostComplete: true}}
			groups[x.key] = g
		}
		g.add(x.t)
		r.Totals.add(x.t)
	}
	for _, c := range counts {
		if g := groups[c.key]; g != nil {
			g.Runs = c.n
		}
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT run_id) FROM usage_hours WHERE `+cond, args...).Scan(&r.Totals.Runs); err != nil {
		return r, err
	}
	r.Totals.Cost = r.Totals.cost.String()
	for _, g := range groups {
		g.Cost = g.cost.String()
		g.Name, g.Deleted, err = s.usageName(ctx, q.Group, g.Key)
		if err != nil {
			return r, err
		}
		r.Groups = append(r.Groups, *g)
	}
	slices.SortFunc(r.Groups, func(a, b UsageGroup) int {
		return cmp.Or(cmp.Compare(b.Tokens, a.Tokens), cmp.Compare(a.Name, b.Name))
	})

	index := map[string]int{}
	for i, g := range r.Groups {
		if i == seriesGroups {
			break
		}
		index[g.Key] = i
		r.Series = append(r.Series, g.Key)
	}
	for _, start := range starts {
		r.Buckets = append(r.Buckets, UsageBucket{Start: start.UTC(), Tokens: make([]int64, len(r.Series)+1)})
	}
	for _, x := range found {
		b := bucketOf(time.UnixMilli(x.hour))
		if b < 0 {
			continue
		}
		i, shown := index[x.key]
		if !shown {
			i = len(r.Series)
		}
		n := x.t.Input + x.t.Output + x.t.CacheRead + x.t.CacheWrite
		r.Buckets[b].Tokens[i] += n
		r.Buckets[b].Total += n
	}
	return r, nil
}

// usageName is what a group's key is called.
func (s *Service) usageName(ctx context.Context, group, key string) (string, bool, error) {
	var query string
	switch group {
	case GroupTask:
		query = `SELECT name, deleted_at > 0 FROM tasks WHERE id = ?`
	case GroupCredential:
		query = `SELECT name, 0 FROM credentials WHERE id = ?`
	case GroupAgent:
		query = `SELECT name, 0 FROM agents WHERE id = ?`
	default:
		return key, false, nil
	}
	if key == "" {
		return "", false, nil
	}
	var name string
	var deleted bool
	err := s.st.Read().QueryRowContext(ctx, query, key).Scan(&name, &deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return key, true, nil
	}
	// The task of one-off runs is stored as deleted but is there for good.
	return name, deleted && key != task.OneOffID, err
}
