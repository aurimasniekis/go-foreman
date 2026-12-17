package app_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/runs"
)

// Usage the broker counts is summed by hour and day, split by what was asked
// for, and filtered.
func TestUsage(t *testing.T) {
	r := newRig(t, nil)
	run := r.start(t)
	r.sync(t)
	for _, model := range []string{"claude-opus-4-8", "claude-opus-4-8", "claude-haiku-4-5"} {
		if _, err := r.s.Runs.AddUsage(t.Context(), run.ID, model, event.Tokens{Input: 100, Output: 20, CacheRead: 1000, CacheWrite: 10}); err != nil {
			t.Fatal(err)
		}
	}

	var u runs.UsageReport
	r.admin.Want(http.StatusOK, "GET", "/api/v1/usage?range=24h&group=model", nil, &u)
	if u.Bucket != "hour" || len(u.Buckets) != 24 || u.Totals.Tokens != 3*1130 || u.Totals.Requests != 3 || u.Totals.Runs != 1 || !u.Totals.CostComplete || u.Totals.Cost == "0.00" {
		t.Fatalf("totals: %+v", u.Totals)
	}
	if len(u.Groups) != 2 || u.Groups[0].Key != "claude-opus-4-8" || u.Groups[0].Tokens != 2260 || u.Groups[0].Requests != 2 || u.Groups[1].Key != "claude-haiku-4-5" {
		t.Fatalf("groups: %+v", u.Groups)
	}
	last := u.Buckets[23]
	if len(u.Series) != 2 || len(last.Tokens) != 3 || last.Tokens[0] != 2260 || last.Tokens[1] != 1130 || last.Tokens[2] != 0 || last.Total != 3390 {
		t.Fatalf("series %v, last hour %+v", u.Series, last)
	}

	r.admin.Want(http.StatusOK, "GET", "/api/v1/usage?range=7d&group=task&tz=Europe/Vilnius", nil, &u)
	today := time.Now().In(must(time.LoadLocation("Europe/Vilnius")))
	if u.Bucket != "day" || len(u.Buckets) != 7 || u.Buckets[6].Total != 3390 || u.Buckets[6].Start.In(today.Location()).Day() != today.Day() {
		t.Fatalf("days: %+v", u.Buckets)
	}
	if len(u.Groups) != 1 || u.Groups[0].Name != "Parse feed" || u.Groups[0].Runs != 1 {
		t.Fatalf("by task: %+v", u.Groups)
	}
	for _, group := range []string{"credential", "agent", "trigger"} {
		r.admin.Want(http.StatusOK, "GET", "/api/v1/usage?group="+group, nil, &u)
		if len(u.Groups) != 1 || u.Groups[0].Name == "" || u.Groups[0].Tokens != 3390 {
			t.Fatalf("by %s: %+v", group, u.Groups)
		}
	}
	r.admin.Want(http.StatusOK, "GET", "/api/v1/usage?group=task", nil, &u)
	task := u.Groups[0].Key
	r.admin.Want(http.StatusOK, "GET", "/api/v1/usage?group=model&model=claude-haiku-4-5&task="+task, nil, &u)
	if u.Totals.Tokens != 1130 || len(u.Groups) != 1 {
		t.Fatalf("one model: %+v", u.Totals)
	}
	// The report names its filters.
	if len(u.Filters) != 2 || u.Filters[0].Group != "task" || u.Filters[0].Name != "Parse feed" || u.Filters[1].Name != "claude-haiku-4-5" {
		t.Fatalf("filters: %+v", u.Filters)
	}
	// "none" matches usage without a credential: there is none here.
	r.admin.Want(http.StatusOK, "GET", "/api/v1/usage?credential=none", nil, &u)
	if u.Totals.Tokens != 0 || len(u.Filters) != 1 || u.Filters[0].Name != "None" {
		t.Fatalf("no credential: %+v %+v", u.Totals, u.Filters)
	}
	r.admin.Want(http.StatusOK, "GET", "/api/v1/usage?task=tsk_none", nil, &u)
	if u.Totals.Tokens != 0 || len(u.Groups) != 0 || len(u.Buckets) != 7 {
		t.Fatalf("no usage: %+v", u)
	}
	r.admin.Want(http.StatusUnprocessableEntity, "GET", "/api/v1/usage?range=1y", nil, nil)
	r.admin.Want(http.StatusUnprocessableEntity, "GET", "/api/v1/usage?group=user", nil, nil)

	// Viewers may read it.
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/users", map[string]any{"username": "vic", "roles": []string{"viewer"}, "password": "a-long-password-1"}, nil)
	r.s.SignIn("vic", "a-long-password-1").Want(http.StatusOK, "GET", "/api/v1/usage", nil, nil)
}
