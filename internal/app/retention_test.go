package app_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/term/recording"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

func upload(t *testing.T, r *rig, attemptID, category, name string, body []byte) spec.File {
	t.Helper()
	sum := sha256.Sum256(body)
	f := spec.File{Name: name, Kind: "file", MediaType: "text/plain", Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:])}
	if err := r.agent.Upload(t.Context(), attemptID, category, f, bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	return f
}

// Logs go after 30 days, results after 90, and with a runs limit the run
// itself; what is gone says so.
func TestRetention(t *testing.T) {
	r := newRig(t, nil)
	ctx := t.Context()
	run := r.start(t)
	a := r.sync(t)[0]
	if err := r.agent.Progress(ctx, a.AttemptID, agentapi.ProgressRequest{State: runs.StateRunning}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.agent.Events(ctx, a.AttemptID, []event.Event{ev(1, event.TypeMessage, event.Text{Text: "Reading."})}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.agent.Terminal(ctx, a.AttemptID, []recording.Record{{Seq: 1, T: time.Now().UnixMicro(), Kind: recording.KindOpen, Cols: 80, Rows: 24}}); err != nil {
		t.Fatal(err)
	}
	report := upload(t, r, a.AttemptID, runs.CategoryResult, "report.md", []byte("# New\n"))
	upload(t, r, a.AttemptID, runs.CategoryLog, "claude.log", []byte("debug\n"))
	if _, err := r.agent.Finish(ctx, a.AttemptID, spec.Outcome{State: spec.StateSucceeded, Files: []spec.File{report}}); err != nil {
		t.Fatal(err)
	}
	ended := time.Now()
	dir := r.s.Runs.Dir(run.ID)

	// Nothing is due yet.
	if n, err := r.s.Runs.Retain(ctx, ended.Add(29*24*time.Hour), 0); err != nil || n != (runs.Retained{}) {
		t.Fatalf("%+v %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "events.ndjson")); err != nil {
		t.Fatal(err)
	}

	// After 30 days the logs go: events, the screen and log files.
	if n, err := r.s.Runs.Retain(ctx, ended.Add(31*24*time.Hour), 0); err != nil || n.Logs != 1 || n.Files != 0 {
		t.Fatalf("%+v %v", n, err)
	}
	var page runs.EventPage
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+run.ID+"/events", nil, &page)
	if !page.Removed || len(page.Items) != 0 {
		t.Fatalf("%+v", page)
	}
	r.admin.Want(http.StatusNotFound, "GET", "/api/v1/runs/"+run.ID+"/terminal/records", nil, nil)
	for _, p := range []string{"events.ndjson", "terminal"} {
		if _, err := os.Stat(filepath.Join(dir, p)); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", p, err)
		}
	}
	d := r.run(t, run.ID)
	for _, f := range d.Artifacts {
		if f.Expired != (f.Category == runs.CategoryLog) {
			t.Errorf("%s: expired %v", f.Name, f.Expired)
		}
	}

	// After 90 days the results too; the record stays.
	if n, err := r.s.Runs.Retain(ctx, ended.Add(91*24*time.Hour), 0); err != nil || n.Files != 1 {
		t.Fatalf("%+v %v", n, err)
	}
	d = r.run(t, run.ID)
	for _, f := range d.Artifacts {
		if !f.Expired {
			t.Errorf("%s is kept", f.Name)
		}
		if f.Category == runs.CategoryResult {
			r.admin.Want(http.StatusNotFound, "GET", "/api/v1/runs/"+run.ID+"/artifacts/"+f.ID+"/content", nil, nil)
		}
	}

	// A runs limit deletes the run with its directory.
	if n, err := r.s.Runs.Retain(ctx, ended.Add(400*24*time.Hour), 365); err != nil || n.Runs != 1 {
		t.Fatalf("%+v %v", n, err)
	}
	r.admin.Want(http.StatusNotFound, "GET", "/api/v1/runs/"+run.ID, nil, nil)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the run's directory is still there: %v", err)
	}
}

// A task that keeps its files forever is never swept.
func TestRetentionForever(t *testing.T) {
	r := newRig(t, map[string]any{"retention": map[string]any{"logs_days": -1, "artifacts_days": -1}})
	ctx := t.Context()
	run := r.start(t)
	a := r.sync(t)[0]
	if _, err := r.agent.Events(ctx, a.AttemptID, []event.Event{ev(1, event.TypeMessage, event.Text{Text: "Reading."})}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.agent.Finish(ctx, a.AttemptID, spec.Outcome{State: spec.StateFailed, Code: "test", Message: "done"}); err != nil {
		t.Fatal(err)
	}
	if n, err := r.s.Runs.Retain(ctx, time.Now().Add(10*365*24*time.Hour), 0); err != nil || n != (runs.Retained{}) {
		t.Fatalf("%+v %v", n, err)
	}
	var page runs.EventPage
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+run.ID+"/events", nil, &page)
	if page.Removed || len(page.Items) == 0 {
		t.Fatalf("%+v", page)
	}
}
