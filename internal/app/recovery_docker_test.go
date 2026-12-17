//go:build docker

package app_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/netpolicy"

	"github.com/aurimasniekis/go-foreman/internal/agent"
	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/fakeclaude"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/sandbox"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// recovery is a server, a Docker host and a task whose run waits a while in
// the middle, for tests that break something during that wait.
type recovery struct {
	s     *apptest.Server
	admin *apptest.Client
	d     *sandbox.Docker
	host  sandbox.Host
	token string
	log   *slog.Logger
}

func newRecovery(t *testing.T, wait int) *recovery {
	t.Helper()
	s := apptest.New(t)
	r := &recovery{s: s, admin: s.Admin(), log: slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelDebug}))}
	provider := httptest.NewServer(&fakeclaude.Server{Key: providerKey})
	t.Cleanup(provider.Close)
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/images", map[string]any{"ref": testImage(), "name": "Claude Code", "default": true}, nil)
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/credentials", map[string]any{
		"name": "test key", "kind": "api_key", "secret": providerKey, "base_url": provider.URL, "enabled": true,
	}, nil)
	var created struct{ Token string }
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/agents", map[string]any{"name": "docker-1", "max_runs": 1, "enabled": true}, &created)
	r.token = created.Token
	script := fakeclaude.Script{
		{Text: "Waiting.", Tool: "Bash", Input: map[string]string{"command": "sleep " + strconv.Itoa(wait), "description": "Wait"}},
		{Text: "Writing the report.", Tool: "Write", Input: map[string]string{"file_path": "/output/report.md", "content": "# Done\n"}},
		{Tool: "mcp__foreman__submit_report", Input: map[string]string{"path": "/output/report.md"}},
		{Text: "Done."},
	}
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/tasks", map[string]any{"slug": "slow", "enabled": true, "spec": map[string]any{
		"name": "Slow", "prompt": script.Prompt("Wait, then report."),
		"runtime":   map[string]any{"model": "claude-sonnet-5-5"},
		"container": map[string]any{"image": testImage(), "pull": "never"},
		"tools":     map[string]any{"builtin": []string{"Bash", "Write"}},
		"result":    map[string]any{"type": "report", "required": []string{"report.md"}},
		"limits":    map[string]any{"timeout_seconds": 240},
		"retry":     map[string]any{"max_attempts": 2, "backoff_seconds": 1},
	}}, nil)
	d, host, err := sandbox.Open(t.Context(), "e2e-"+strings.ToLower(t.Name()), r.log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	r.d, r.host = d, host
	// A test leaves no containers behind, whatever its agents did.
	t.Cleanup(func() {
		cs, _ := d.List(context.WithoutCancel(t.Context()))
		for _, c := range cs {
			_ = d.Remove(context.WithoutCancel(t.Context()), c.ID)
		}
	})
	return r
}

// start runs an agent until the returned stop is called.
func (r *recovery) start(t *testing.T) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	a := &agent.Agent{
		Server: &agentapi.Client{Base: r.s.URL, Token: r.token, HTTP: http.DefaultClient},
		Docker: r.d, Host: r.host, Version: "test", Log: r.log, TmpDir: t.TempDir(), Net: netpolicy.Policy{AllowPrivate: true},
	}
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	return func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func (r *recovery) run(t *testing.T, id string) runs.Detail {
	t.Helper()
	var d runs.Detail
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+id, nil, &d)
	return d
}

// waitFor polls the run until ok, for up to limit.
func (r *recovery) waitFor(t *testing.T, id string, limit time.Duration, what string, ok func(runs.Detail) bool) runs.Detail {
	t.Helper()
	deadline := time.Now().Add(limit)
	for {
		d := r.run(t, id)
		if ok(d) {
			return d
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %s %q %+v", what, d.State, d.Message, d.Attempts)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// waiting reports whether the run's model has asked for the long wait.
func (r *recovery) waiting(t *testing.T, id string) bool {
	var page runs.EventPage
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+id+"/events?limit=500", nil, &page)
	for _, e := range page.Items {
		if strings.Contains(string(e.Payload), "Waiting.") {
			return true
		}
	}
	return false
}

// An agent that restarts in the middle of a run finds its container again and
// carries the same attempt to the end.
func TestAgentRestart(t *testing.T) {
	r := newRecovery(t, 12)
	stop := r.start(t)
	var run runs.Run
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/slow/runs", map[string]any{}, &run)
	r.waitFor(t, run.ID, 2*time.Minute, "the run did not start", func(d runs.Detail) bool { return d.State == runs.StateRunning && r.waiting(t, run.ID) })
	stop()
	// The worker's cleanup may still be running: the container must stay.
	time.Sleep(2 * time.Second)
	if cs, err := r.d.List(t.Context()); err != nil || len(cs) != 1 {
		t.Fatalf("the container did not outlive the agent: %+v %v", cs, err)
	}
	stop = r.start(t)
	defer stop()
	d := r.waitFor(t, run.ID, 3*time.Minute, "the run did not end", func(d runs.Detail) bool { return !runs.Active(d.State) })
	if d.State != spec.StateSucceeded || len(d.Attempts) != 1 {
		t.Fatalf("%s %q, %d attempts", d.State, d.Message, len(d.Attempts))
	}
}

// A container that disappears in the middle of a run fails its attempt as
// lost; the run is retried in a new container and succeeds.
func TestLostContainer(t *testing.T) {
	r := newRecovery(t, 12)
	stop := r.start(t)
	defer stop()
	var run runs.Run
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/slow/runs", map[string]any{}, &run)
	r.waitFor(t, run.ID, 2*time.Minute, "the run did not start", func(d runs.Detail) bool { return d.State == runs.StateRunning && r.waiting(t, run.ID) })
	cs, err := r.d.List(t.Context())
	if err != nil || len(cs) != 1 {
		t.Fatalf("%+v %v", cs, err)
	}
	if err := r.d.Remove(t.Context(), cs[0].ID); err != nil {
		t.Fatal(err)
	}
	d := r.waitFor(t, run.ID, 4*time.Minute, "the run did not end", func(d runs.Detail) bool { return !runs.Active(d.State) })
	if d.State != spec.StateSucceeded || len(d.Attempts) != 2 {
		t.Fatalf("%s %q %+v", d.State, d.Message, d.Attempts)
	}
	if first := d.Attempts[0]; first.Outcome != spec.StateFailed || !strings.Contains(first.Message, "container") {
		t.Fatalf("first attempt: %+v", first)
	}
}
