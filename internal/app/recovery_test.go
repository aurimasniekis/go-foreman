package app_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// A server restart in the middle of a run loses nothing: the agent keeps its
// attempt, its token still works with the broker, events resume where they
// stopped, and the run finishes.
func TestServerRestart(t *testing.T) {
	r := newRig(t, nil)
	run := r.start(t)
	a := r.sync(t)[0]
	ctx := t.Context()
	for _, st := range []string{runs.StatePreparing, runs.StateStarting, runs.StateRunning} {
		if err := r.agent.Progress(ctx, a.AttemptID, agentapi.ProgressRequest{State: st}); err != nil {
			t.Fatal(err)
		}
	}
	if last, err := r.agent.Events(ctx, a.AttemptID, []event.Event{ev(1, event.TypeMessage, event.Text{Text: "Before."})}); err != nil || last != 1 {
		t.Fatalf("%d %v", last, err)
	}

	r.s.Restart()
	r.admin = r.s.Admin() // sessions are kept, but sign in as a new browser would
	if err := r.s.Runs.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if d := r.run(t, run.ID); d.State != runs.StateRunning {
		t.Fatalf("after the restart: %s %q", d.State, d.Message)
	}

	// The agent syncs again with what it has; it is told to go on.
	again := r.sync(t, runs.Report{AttemptID: a.AttemptID, LastEvent: 1})
	if len(again) != 1 || again[0].AttemptID != a.AttemptID || again[0].LastEvent != 1 || again[0].Secrets.Token != a.Secrets.Token {
		t.Fatalf("%+v", again)
	}
	res := ask(t, r.agent, a.AttemptID, "After the restart.")
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("the broker after the restart: %d %s", res.StatusCode, b)
	}
	// Event 1 again, as an agent that did not hear the answer would send it.
	if last, err := r.agent.Events(ctx, a.AttemptID, []event.Event{ev(1, event.TypeMessage, event.Text{Text: "Before."}), ev(2, event.TypeMessage, event.Text{Text: "After."})}); err != nil || last != 2 {
		t.Fatalf("%d %v", last, err)
	}
	report := []byte("# Report\n")
	sum := sha256.Sum256(report)
	file := spec.File{Name: "report.md", Kind: "report", MediaType: "text/markdown", Size: int64(len(report)), SHA256: hex.EncodeToString(sum[:])}
	if err := r.agent.Upload(ctx, a.AttemptID, runs.CategoryResult, file, bytes.NewReader(report)); err != nil {
		t.Fatal(err)
	}
	if done, err := r.agent.Finish(ctx, a.AttemptID, spec.Outcome{State: spec.StateSucceeded, Files: []spec.File{file}}); err != nil || done.State != spec.StateSucceeded {
		t.Fatalf("%+v %v", done, err)
	}
	var page runs.EventPage
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+run.ID+"/events", nil, &page)
	var texts []string
	for _, e := range page.Items {
		if e.Type == event.TypeMessage {
			texts = append(texts, string(e.Payload))
		}
	}
	if len(texts) != 2 || !strings.Contains(texts[0], "Before.") || !strings.Contains(texts[1], "After.") {
		t.Fatalf("messages: %v", texts)
	}
	if d := r.run(t, run.ID); d.Tokens == 0 {
		t.Fatalf("usage after the restart was not counted: %+v", d.Run)
	}
}

// A server that was down longer than the lease finds the attempt lost when it
// starts; the agent that comes back is told its attempt is over, and the run
// is retried on a fresh attempt.
func TestServerDownPastTheLease(t *testing.T) {
	r := newRig(t, map[string]any{"retry": map[string]any{"max_attempts": 2, "backoff_seconds": 60}})
	run := r.start(t)
	r.s.Runs.Lease = 50 * time.Millisecond
	a := r.sync(t)[0]
	if err := r.agent.Progress(t.Context(), a.AttemptID, agentapi.ProgressRequest{State: runs.StateRunning}); err != nil {
		t.Fatal(err)
	}
	r.s.Restart()
	r.s.Runs.Lease = 50 * time.Millisecond
	time.Sleep(100 * time.Millisecond)
	if err := r.s.Runs.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.admin = r.s.Admin()
	d := r.run(t, run.ID)
	if d.State != runs.StateQueued || d.Attempts[0].Outcome != spec.StateLost {
		t.Fatalf("%s %+v", d.State, d.Attempts)
	}
	// The agent comes back with the old attempt: it is told to drop it (and
	// its container), and the retry waits for its backoff.
	if as := r.sync(t, runs.Report{AttemptID: a.AttemptID}); len(as) != 0 {
		t.Fatalf("%+v", as)
	}
	if err := r.agent.Progress(t.Context(), a.AttemptID, agentapi.ProgressRequest{State: runs.StateRunning}); !agentapi.Superseded(err) {
		t.Fatalf("the old attempt could still write: %v", err)
	}
	if res := ask(t, r.agent, a.AttemptID, "Old attempt."); res.StatusCode == http.StatusOK {
		t.Fatal("the broker served a lost attempt")
	}
}
