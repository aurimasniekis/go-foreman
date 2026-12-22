package app_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/fakeclaude"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

const providerKey = "sk-ant-test-0123456789abcdef"

type rig struct {
	s     *apptest.Server
	admin *apptest.Client
	agent *agentapi.Client
	calls int
}

// newRig starts a server with an image, an API key for a fake provider, an
// agent and a task that wants a report.
func newRig(t *testing.T, task map[string]any) *rig {
	t.Helper()
	return newRigOn(t, apptest.New(t), task)
}

func newRigOn(t *testing.T, s *apptest.Server, task map[string]any) *rig {
	t.Helper()
	r := &rig{s: s}
	r.admin = r.s.Admin()
	provider := httptest.NewServer(&fakeclaude.Server{Key: providerKey, OnRequest: func(*http.Request) { r.calls++ }})
	t.Cleanup(provider.Close)
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/images", map[string]any{"ref": "foreman-claude:dev", "name": "Claude Code", "default": true}, nil)
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/credentials", map[string]any{
		"name": "test key", "kind": "api_key", "secret": providerKey, "base_url": provider.URL, "enabled": true,
	}, nil)
	var created struct{ Token string }
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/agents", map[string]any{"name": "docker-1", "max_runs": 2, "enabled": true}, &created)
	r.agent = &agentapi.Client{Base: r.s.URL, Token: created.Token, HTTP: http.DefaultClient}
	spec := map[string]any{
		"name": "Parse feed", "prompt": "Read {{ input.url }}.",
		"input_schema": map[string]any{"type": "object", "properties": map[string]any{"url": map[string]any{"type": "string"}}, "required": []string{"url"}},
		"result":       map[string]any{"type": "report", "required": []string{"report.md"}},
	}
	for k, v := range task {
		spec[k] = v
	}
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/tasks", map[string]any{"slug": "parse-feed", "enabled": true, "spec": spec}, nil)
	return r
}

func (r *rig) start(t *testing.T) runs.Run {
	t.Helper()
	var run runs.Run
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/parse-feed/runs", map[string]any{"input": map[string]any{"url": "https://hnrss.org/newest"}}, &run)
	return run
}

func (r *rig) sync(t *testing.T, have ...runs.Report) []runs.Assignment {
	t.Helper()
	res, err := r.agent.Sync(t.Context(), agentapi.SyncRequest{Version: "test", Attempts: have})
	if err != nil {
		t.Fatal(err)
	}
	return res.Attempts
}

func (r *rig) run(t *testing.T, id string) runs.Detail {
	t.Helper()
	var d runs.Detail
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+id, nil, &d)
	return d
}

func ask(t *testing.T, c *agentapi.Client, attempt, text string) *http.Response {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"model": "claude-opus-5-5", "max_tokens": 100,
		"messages": []map[string]any{{"role": "user", "content": fakeclaude.Script{{Text: text}}.Prompt("Hi.")}}})
	req := httptest.NewRequest(http.MethodPost, "/llm/v1/messages", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Anthropic-Version", "2023-06-01")
	req.Header.Set("X-Api-Key", "the run token, which must not travel on")
	res, err := c.LLM(t.Context(), attempt, req, "/v1/messages")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	return res
}

func ev(seq int64, typ event.Type, payload any) event.Event {
	b, _ := json.Marshal(payload)
	return event.Event{V: event.Version, Seq: seq, Time: time.Now(), Type: typ, Source: event.SourceRuntime, Payload: b}
}

// A run from start to result, as an agent sees it.
func TestRunLifecycle(t *testing.T) {
	r := newRig(t, nil)
	run := r.start(t)
	if run.State != runs.StateQueued || run.Name != "parse-feed/1" {
		t.Fatalf("%+v", run)
	}
	as := r.sync(t)
	if len(as) != 1 || as[0].RunID != run.ID || !strings.HasPrefix(as[0].Secrets.Token, "frt_") || !strings.Contains(as[0].Run.Prompt, "https://hnrss.org/newest") {
		t.Fatalf("%+v", as)
	}
	a := as[0]
	if again := r.sync(t, runs.Report{AttemptID: a.AttemptID}); len(again) != 1 || again[0].Secrets.Token != a.Secrets.Token {
		t.Fatalf("a repeated sync changed the assignment: %+v", again)
	}
	ctx := t.Context()
	for _, st := range []string{runs.StatePreparing, runs.StateStarting, runs.StateRunning} {
		if err := r.agent.Progress(ctx, a.AttemptID, agentapi.ProgressRequest{State: st}); err != nil {
			t.Fatal(err)
		}
	}
	if d := r.run(t, run.ID); d.State != runs.StateRunning || d.StartedAt == nil || d.AgentName != "docker-1" {
		t.Fatalf("%+v", d.Run)
	}

	// The broker swaps in the key, forwards, and counts.
	res := ask(t, r.agent, a.AttemptID, "Hello from the model.")
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(b), "Done.") {
		t.Fatalf("%d %s", res.StatusCode, b)
	}
	if d := r.run(t, run.ID); d.Tokens != 1050 || d.Cost != "0.005" || d.Usage.Input != 1000 || !d.CostComplete {
		t.Fatalf("usage: %+v", d.Run)
	}

	// Events are stored once, in order, after the server's own.
	events := []event.Event{ev(1, event.TypeMessage, event.Text{Text: "Reading the feed."}), ev(2, event.TypeLog, event.Log{Level: "info", Message: "x"})}
	for range 2 {
		if last, err := r.agent.Events(ctx, a.AttemptID, events); err != nil || last != 2 {
			t.Fatalf("%d %v", last, err)
		}
	}
	var page runs.EventPage
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+run.ID+"/events", nil, &page)
	var types []string
	for _, e := range page.Items {
		types = append(types, string(e.Type))
	}
	if got := strings.Join(types, " "); got != "run.state run.state run.state run.state run.state message log" {
		t.Errorf("events: %s", got)
	}
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+run.ID+"/events?after=6", nil, &page)
	if len(page.Items) != 1 || page.Items[0].Seq != 7 || page.Done {
		t.Errorf("page after 6: %+v", page)
	}

	report := []byte("# New\n\n- one\n")
	sum := sha256.Sum256(report)
	file := spec.File{Name: "report.md", Kind: "report", MediaType: "text/markdown", Size: int64(len(report)), SHA256: hex.EncodeToString(sum[:])}
	if err := r.agent.Upload(ctx, a.AttemptID, runs.CategoryResult, file, bytes.NewReader(report)); err != nil {
		t.Fatal(err)
	}
	bad := file
	bad.Name, bad.SHA256 = "other.md", strings.Repeat("0", 64)
	if err := r.agent.Upload(ctx, a.AttemptID, runs.CategoryResult, bad, bytes.NewReader(report)); err == nil {
		t.Error("a file with the wrong checksum was kept")
	}
	done, err := r.agent.Finish(ctx, a.AttemptID, spec.Outcome{State: spec.StateSucceeded, Files: []spec.File{file}, Turns: 3})
	if err != nil || done.State != spec.StateSucceeded || done.Turns != 3 {
		t.Fatalf("%+v %v", done, err)
	}

	var d runs.Detail
	r.admin.Want(http.StatusOK, "GET", "/api/v1/tasks/parse-feed/runs/1", nil, &d)
	if len(d.Attempts) != 1 || d.Attempts[0].Outcome != spec.StateSucceeded || len(d.Artifacts) != 1 || d.FinishedAt == nil {
		t.Fatalf("%+v", d)
	}
	var content []byte
	resp := r.admin.Do(ctx, "GET", "/api/v1/runs/"+run.ID+"/artifacts/"+d.Artifacts[0].ID+"/content", nil, nil)
	content, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(content) != string(report) || resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("%s %v", content, resp.Header)
	}
	if _, err := r.agent.Events(ctx, a.AttemptID, events); !agentapi.Superseded(err) {
		t.Errorf("a finished attempt took events: %v", err)
	}
	if as := r.sync(t, runs.Report{AttemptID: a.AttemptID}); len(as) != 0 {
		t.Errorf("a finished attempt is still assigned: %+v", as)
	}
}

// A result that does not fit the task fails the run, whatever the runner said.
func TestResultCheckedAgain(t *testing.T) {
	r := newRig(t, nil)
	run := r.start(t)
	a := r.sync(t)[0]
	done, err := r.agent.Finish(t.Context(), a.AttemptID, spec.Outcome{State: spec.StateSucceeded, Files: []spec.File{{Name: "report.md", Size: 3, SHA256: "x"}}})
	if err != nil || done.State != spec.StateFailed || done.Reason != "result_invalid" {
		t.Fatalf("%+v %v", done, err)
	}
	_ = run
}

func TestCancel(t *testing.T) {
	r := newRig(t, map[string]any{"concurrency": map[string]any{"overlap": "parallel"}})
	queued := r.start(t)
	running := r.start(t)
	var c runs.Run
	r.admin.Want(http.StatusOK, "POST", "/api/v1/runs/"+queued.ID+"/cancel", nil, &c)
	if c.State != spec.StateCancelled {
		t.Fatalf("%+v", c)
	}
	as := r.sync(t)
	if len(as) != 1 || as[0].RunID != running.ID {
		t.Fatalf("%+v", as)
	}
	r.admin.Want(http.StatusOK, "POST", "/api/v1/runs/"+running.ID+"/cancel", nil, &c)
	if c.State != runs.StateAssigned || c.Stopping != spec.StateCancelled {
		t.Fatalf("%+v", c)
	}
	as = r.sync(t, runs.Report{AttemptID: as[0].AttemptID})
	if len(as) != 1 || as[0].Stop == nil || as[0].Stop.State != spec.StateCancelled {
		t.Fatalf("no stop: %+v", as)
	}
	done, err := r.agent.Finish(t.Context(), as[0].AttemptID, spec.Outcome{State: spec.StateFailed, Code: "x"})
	if err != nil || done.State != spec.StateCancelled {
		t.Fatalf("%+v %v", done, err)
	}
	r.admin.Want(http.StatusConflict, "POST", "/api/v1/runs/"+running.ID+"/cancel", nil, nil)
}

// An attempt whose agent goes quiet is lost and tried again later; the old
// attempt can no longer write.
func TestLostAttemptIsRetried(t *testing.T) {
	r := newRig(t, map[string]any{"retry": map[string]any{"max_attempts": 2, "backoff_seconds": 60}})
	run := r.start(t)
	r.s.Runs.Lease = time.Millisecond
	a := r.sync(t)[0]
	time.Sleep(5 * time.Millisecond)
	if err := r.s.Runs.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	d := r.run(t, run.ID)
	if d.State != runs.StateQueued || d.Reason != runs.ReasonRetry || d.Attempts[0].Outcome != spec.StateLost {
		t.Fatalf("%+v", d)
	}
	if err := r.agent.Progress(t.Context(), a.AttemptID, agentapi.ProgressRequest{State: runs.StateRunning}); !agentapi.Superseded(err) {
		t.Errorf("the lost attempt could still write: %v", err)
	}
	if as := r.sync(t); len(as) != 0 {
		t.Errorf("assigned before the backoff ended: %+v", as)
	}
}

func TestOverlapSkip(t *testing.T) {
	r := newRig(t, map[string]any{"concurrency": map[string]any{"overlap": "skip"}})
	r.start(t)
	second := r.start(t)
	if second.State != spec.StateCancelled || second.Reason != runs.ReasonSkipped {
		t.Fatalf("%+v", second)
	}
}

// The broker stops a run whose tokens are used up and refuses further calls.
func TestBudget(t *testing.T) {
	r := newRig(t, map[string]any{"limits": map[string]any{"total_tokens": 1000}})
	run := r.start(t)
	a := r.sync(t)[0]
	if res := ask(t, r.agent, a.AttemptID, "First."); res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	// The broker stops the run just after the answer's last byte.
	d := r.run(t, run.ID)
	for deadline := time.Now().Add(3 * time.Second); d.Stopping == "" && time.Now().Before(deadline); d = r.run(t, run.ID) {
		time.Sleep(10 * time.Millisecond)
	}
	if d.Stopping != spec.StateBudgetExceeded || d.Reason != "tokens" {
		t.Fatalf("%+v", d.Run)
	}
	calls := r.calls
	if res := ask(t, r.agent, a.AttemptID, "Second."); res.StatusCode != http.StatusConflict || r.calls != calls {
		t.Fatalf("%d, provider called %d times", res.StatusCode, r.calls-calls)
	}
	done, err := r.agent.Finish(t.Context(), a.AttemptID, spec.Outcome{State: spec.StateCancelled})
	if err != nil || done.State != spec.StateBudgetExceeded {
		t.Fatalf("%+v %v", done, err)
	}
}

func TestNoCredential(t *testing.T) {
	r := newRig(t, nil)
	var list struct{ Items []struct{ ID string } }
	r.admin.Want(http.StatusOK, "GET", "/api/v1/credentials", nil, &list)
	r.admin.Want(http.StatusNoContent, "DELETE", "/api/v1/credentials/"+list.Items[0].ID, nil, nil)
	run := r.start(t)
	if as := r.sync(t); len(as) != 0 {
		t.Fatalf("%+v", as)
	}
	if d := r.run(t, run.ID); d.State != runs.StateQueued || d.Reason != runs.ReasonNoCredential {
		t.Fatalf("%+v", d.Run)
	}
}

func TestAgentToken(t *testing.T) {
	r := newRig(t, nil)
	bad := *r.agent
	bad.Token += "x"
	if _, err := bad.Sync(t.Context(), agentapi.SyncRequest{}); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("%v", err)
	}
	var list struct{ Items []struct{ ID string } }
	r.admin.Want(http.StatusOK, "GET", "/api/v1/agents", nil, &list)
	var rotated struct{ Token string }
	r.admin.Want(http.StatusOK, "POST", "/api/v1/agents/"+list.Items[0].ID+"/rotate-token", nil, &rotated)
	if _, err := r.agent.Sync(t.Context(), agentapi.SyncRequest{}); err == nil {
		t.Error("the old token still works")
	}
	r.agent.Token = rotated.Token
	r.sync(t)
	var creds struct {
		Items []map[string]any
	}
	r.admin.Want(http.StatusOK, "GET", "/api/v1/credentials", nil, &creds)
	if b, _ := json.Marshal(creds); strings.Contains(string(b), providerKey) || creds.Items[0]["hint"] != "…cdef" {
		t.Errorf("the API shows the secret: %s", b)
	}
}

// A queued run says so when no agent is online.
func TestNoAgentOnline(t *testing.T) {
	r := newRig(t, nil)
	run := r.start(t)
	if err := r.s.Runs.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if d := r.run(t, run.ID); d.Reason != runs.ReasonNoAgent {
		t.Fatalf("%+v", d.Run)
	}
	if as := r.sync(t); len(as) != 1 {
		t.Fatalf("%+v", as)
	}
	if d := r.run(t, run.ID); d.Reason != "" || d.State != runs.StateAssigned {
		t.Fatalf("the claim kept the reason: %+v", d.Run)
	}
}
