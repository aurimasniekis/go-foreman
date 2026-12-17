package app_test

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// With several agents, runs spread to the least busy one that fits; a
// placement no online agent fits says so; a draining agent takes nothing new.
func TestSeveralHosts(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	admin.Want(http.StatusCreated, "POST", "/api/v1/images", map[string]any{"ref": "foreman-claude:dev", "name": "Claude Code", "default": true}, nil)
	admin.Want(http.StatusCreated, "POST", "/api/v1/credentials", map[string]any{"name": "key", "kind": "api_key", "secret": "sk-ant-api03-test", "enabled": true}, nil)
	agent := func(name string, labels map[string]string) (*agentapi.Client, string) {
		var created struct{ ID, Token string }
		admin.Want(http.StatusCreated, "POST", "/api/v1/agents", map[string]any{"name": name, "max_runs": 2, "enabled": true, "labels": labels}, &created)
		return &agentapi.Client{Base: s.URL, Token: created.Token, HTTP: http.DefaultClient}, created.ID
	}
	a, _ := agent("host-a", nil)
	b, bID := agent("host-b", map[string]string{"gpu": "true"})
	sync := func(c *agentapi.Client) []runs.Assignment {
		t.Helper()
		res, err := c.Sync(t.Context(), agentapi.SyncRequest{Version: "test"})
		if err != nil {
			t.Fatal(err)
		}
		return res.Attempts
	}
	sync(a)
	sync(b) // both online, both empty

	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks", map[string]any{"slug": "spread", "enabled": true,
		"spec": map[string]any{"name": "Spread", "prompt": "Hi.", "concurrency": map[string]any{"overlap": "parallel"}}}, nil)
	for range 2 {
		admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/spread/runs", map[string]any{}, nil)
	}
	if got := sync(a); len(got) != 1 {
		t.Fatalf("host-a took %d runs while host-b was idle", len(got))
	}
	if got := sync(b); len(got) != 1 {
		t.Fatalf("host-b took %d runs", len(got))
	}

	// Only host-b has a GPU, and it is full: the run waits for it, and host-a
	// does not take it.
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks", map[string]any{"slug": "gpu", "enabled": true,
		"spec": map[string]any{"name": "GPU", "prompt": "Hi.", "placement": map[string]any{"labels": map[string]string{"gpu": "true"}}}}, nil)
	var gpuRun runs.Run
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/gpu/runs", map[string]any{}, &gpuRun)
	if got := sync(a); len(got) != 1 {
		t.Fatalf("host-a: %d attempts", len(got))
	}
	// A placement nobody online fits is explained, and the message goes
	// once an agent fits.
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks", map[string]any{"slug": "arm", "enabled": true,
		"spec": map[string]any{"name": "ARM", "prompt": "Hi.", "placement": map[string]any{"labels": map[string]string{"arch": "arm64"}}}}, nil)
	var armRun runs.Run
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/arm/runs", map[string]any{}, &armRun)
	if err := s.Runs.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	get := func(id string) runs.Detail {
		var d runs.Detail
		admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+id, nil, &d)
		return d
	}
	d := get(armRun.ID)
	if d.Reason != runs.ReasonNoAgent || !strings.Contains(d.Message, "arch=arm64") {
		t.Fatalf("%q %q", d.Reason, d.Message)
	}
	d = get(gpuRun.ID)
	if d.Reason != "" {
		t.Fatalf("the GPU run can be taken by host-b: %q", d.Message)
	}

	// Draining host-b: it keeps its run, takes nothing new.
	var cur map[string]any
	h := admin.Want(http.StatusOK, "GET", "/api/v1/agents/"+bID, nil, &cur)
	admin.Want(http.StatusOK, "PUT", "/api/v1/agents/"+bID, map[string]any{"name": "host-b", "max_runs": 2, "enabled": true, "draining": true,
		"labels": map[string]string{"gpu": "true", "arch": "arm64"}}, nil, http.Header{"If-Match": {h.Get("ETag")}})
	if got := sync(b); len(got) != 1 {
		t.Fatalf("draining host-b: %d attempts", len(got))
	}
	if err := s.Runs.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	d = get(armRun.ID)
	if d.State != runs.StateQueued || d.Reason != runs.ReasonNoAgent {
		t.Fatalf("a draining agent fits nothing: %s %q", d.State, d.Reason)
	}
	h = admin.Want(http.StatusOK, "GET", "/api/v1/agents/"+bID, nil, nil)
	admin.Want(http.StatusOK, "PUT", "/api/v1/agents/"+bID, map[string]any{"name": "host-b", "max_runs": 3, "enabled": true,
		"labels": map[string]string{"gpu": "true", "arch": "arm64"}}, nil, http.Header{"If-Match": {h.Get("ETag")}})
	if got := sync(b); len(got) != 3 {
		t.Fatalf("host-b after the drain: %d attempts", len(got))
	}
	d = get(armRun.ID)
	if d.State != runs.StateAssigned || d.Reason != "" {
		t.Fatalf("%s %q", d.State, d.Reason)
	}
}

// /metrics reports runs and agents as the database has them.
func TestRunMetrics(t *testing.T) {
	r := newRig(t, nil)
	r.start(t)
	r.sync(t)
	r.start(t) // waits: the task runs one at a time
	res := r.admin.Do(t.Context(), "GET", "/metrics", nil, nil)
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	for _, want := range []string{
		`foreman_runs{state="assigned"} 1`,
		`foreman_runs{state="queued"} 1`,
		`foreman_agents{status="online"} 1`,
		`foreman_agent_capacity{agent="docker-1"} 2`,
		`foreman_agent_runs{agent="docker-1"} 1`,
		`foreman_runs_queued_oldest_seconds `,
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no %q in /metrics", want)
		}
	}
}

// The overview counts active and ended runs, by day in the time zone asked.
func TestOverview(t *testing.T) {
	r := newRig(t, nil)
	run := r.start(t)
	a := r.sync(t)[0]
	r.start(t)
	if _, err := r.agent.Finish(t.Context(), a.AttemptID, spec.Outcome{State: spec.StateFailed, Code: "x", Message: "no"}); err != nil {
		t.Fatal(err)
	}
	var o runs.Overview
	r.admin.Want(http.StatusOK, "GET", "/api/v1/overview?tz=Europe/Vilnius", nil, &o)
	if o.Active[runs.StateQueued] != 1 || o.Day.Outcomes[spec.StateFailed] != 1 || len(o.Days) != 14 || o.Days[13].Outcomes[spec.StateFailed] != 1 {
		t.Fatalf("%+v", o)
	}
	if o.Days[13].Date != time.Now().In(must(time.LoadLocation("Europe/Vilnius"))).Format(time.DateOnly) {
		t.Fatalf("today is %s", o.Days[13].Date)
	}
	// The second run waits for an agent; none waits out a backoff.
	if o.WaitingSince == nil || time.Since(*o.WaitingSince) > time.Minute || o.QueuedLater != 0 {
		t.Fatalf("waiting since %v, later %d", o.WaitingSince, o.QueuedLater)
	}
	r.admin.Want(http.StatusUnprocessableEntity, "GET", "/api/v1/overview?tz=Mars/Base", nil, nil)

	// Runs that ended after a time.
	var page runs.Page
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs?finished_after="+url.QueryEscape(time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)), nil, &page)
	if len(page.Items) != 1 || page.Items[0].ID != run.ID {
		t.Fatalf("finished in the last hour: %+v", page.Items)
	}
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs?finished_after="+url.QueryEscape(time.Now().Add(time.Hour).UTC().Format(time.RFC3339)), nil, &page)
	if len(page.Items) != 0 {
		t.Fatalf("finished in the future: %+v", page.Items)
	}
	r.admin.Want(http.StatusUnprocessableEntity, "GET", "/api/v1/runs?finished_after=yesterday", nil, nil)
}
