package app_test

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/term/recording"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/httpapi"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

type sseEvent struct {
	name string
	data string
}

// readSSE delivers a stream's events until it ends.
func readSSE(body io.Reader, out chan<- sseEvent) {
	defer close(out)
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	var ev sseEvent
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event:"):
			ev.name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			ev.data += strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		case line == "" && ev.name != "":
			out <- ev
			ev = sseEvent{}
		}
	}
}

func next(t *testing.T, c <-chan sseEvent, name string) sseEvent {
	t.Helper()
	for {
		select {
		case ev, ok := <-c:
			if !ok {
				t.Fatalf("the stream ended before %q", name)
			}
			if ev.name == name {
				return ev
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %q event", name)
		}
	}
}

// The screen of an attempt reaches viewers live, stays for replay, and
// exports for asciinema.
func TestTerminal(t *testing.T) {
	r := newRig(t, nil)
	run := r.start(t)
	a := r.sync(t)[0]
	ctx := t.Context()
	if err := r.agent.Progress(ctx, a.AttemptID, agentapi.ProgressRequest{State: runs.StateRunning}); err != nil {
		t.Fatal(err)
	}
	// Nothing recorded yet.
	r.admin.Want(http.StatusNotFound, "GET", "/api/v1/runs/"+run.ID+"/terminal/records", nil, nil)

	rec := func(seq uint64, k recording.Kind, data string) recording.Record {
		return recording.Record{Seq: seq, T: time.Now().UnixMicro(), Kind: k, Data: []byte(data), Cols: 100, Rows: 30}
	}
	stored, err := r.agent.Terminal(ctx, a.AttemptID, []recording.Record{rec(1, recording.KindOpen, ""), rec(2, recording.KindOutput, "\x1b[?1049hClaude Code\r\n")})
	if err != nil || stored != 2 {
		t.Fatalf("stored %d, %v", stored, err)
	}
	// Shipping again is harmless.
	if stored, err := r.agent.Terminal(ctx, a.AttemptID, []recording.Record{rec(2, recording.KindOutput, "\x1b[?1049hClaude Code\r\n")}); err != nil || stored != 2 {
		t.Fatalf("again: %d, %v", stored, err)
	}

	// A viewer gets the end so far, with the modes to restore, then what
	// follows, then the end.
	res := r.admin.Do(ctx, "GET", "/api/v1/runs/"+run.ID+"/terminal/stream", nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("stream: %d", res.StatusCode)
	}
	defer func() { _ = res.Body.Close() }()
	events := make(chan sseEvent, 16)
	go readSSE(res.Body, events)
	var start httpapi.TerminalStart
	_ = json.Unmarshal([]byte(next(t, events, "start").data), &start)
	if start.Attempt != 1 || !start.Live || start.Cols != 100 || start.Rows != 30 {
		t.Fatalf("start: %+v", start)
	}
	var batch []recording.Record
	_ = json.Unmarshal([]byte(next(t, events, "records").data), &batch)
	if len(batch) != 2 || string(batch[1].Data) != "\x1b[?1049hClaude Code\r\n" {
		t.Fatalf("the tail: %+v", batch)
	}
	if _, err := r.agent.Terminal(ctx, a.AttemptID, []recording.Record{rec(3, recording.KindOutput, "Working…")}); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal([]byte(next(t, events, "records").data), &batch)
	if len(batch) != 1 || batch[0].Seq != 3 || string(batch[0].Data) != "Working…" {
		t.Fatalf("live: %+v", batch)
	}
	code := 0
	if _, err := r.agent.Terminal(ctx, a.AttemptID, []recording.Record{{Seq: 4, T: time.Now().UnixMicro(), Kind: recording.KindClose, ExitCode: &code, Reason: "exited"}}); err != nil {
		t.Fatal(err)
	}
	next(t, events, "end")

	// Replay reads it in pages; only runs:sensitive may.
	var page httpapi.TerminalPage
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+run.ID+"/terminal/records?after=1", nil, &page)
	if page.Attempt != 1 || len(page.Records) != 3 || page.LastSeq != 4 || page.More {
		t.Fatalf("page: %+v", page)
	}
	cast := r.admin.Do(ctx, "GET", "/api/v1/runs/"+run.ID+"/terminal.cast", nil, nil)
	b, _ := io.ReadAll(cast.Body)
	_ = cast.Body.Close()
	if cast.StatusCode != http.StatusOK || !strings.Contains(string(b), `"version":3`) || !strings.Contains(string(b), "Working") {
		t.Fatalf("cast: %d %s", cast.StatusCode, b)
	}
	var viewer struct{ ID string }
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/users", map[string]any{"username": "vera", "password": "correct horse battery staple 1", "roles": []string{"viewer"}}, &viewer)
	vera := r.s.SignIn("vera", "correct horse battery staple 1")
	vera.Want(http.StatusForbidden, "GET", "/api/v1/runs/"+run.ID+"/terminal/records", nil, nil)

	// After the attempt, a new viewer gets it all and the end at once.
	if _, err := r.agent.Finish(ctx, a.AttemptID, spec.Outcome{State: spec.StateFailed, Code: "test", Message: "done"}); err != nil {
		t.Fatal(err)
	}
	res2 := r.admin.Do(ctx, "GET", "/api/v1/runs/"+run.ID+"/terminal/stream", nil, nil)
	defer func() { _ = res2.Body.Close() }()
	ev2 := make(chan sseEvent, 16)
	go readSSE(res2.Body, ev2)
	_ = json.Unmarshal([]byte(next(t, ev2, "start").data), &start)
	if start.Live {
		t.Fatal("a finished attempt is not live")
	}
	next(t, ev2, "end")
}
