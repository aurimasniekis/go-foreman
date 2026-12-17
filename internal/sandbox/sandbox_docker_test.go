//go:build docker

package sandbox_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/netpolicy"

	"github.com/aurimasniekis/go-foreman/internal/bridge"
	"github.com/aurimasniekis/go-foreman/internal/egress"
	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/fakeclaude"
	"github.com/aurimasniekis/go-foreman/internal/runner"
	"github.com/aurimasniekis/go-foreman/internal/sandbox"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

const token = "run-token-0123456789"

func image() string {
	if v := os.Getenv("FOREMAN_TEST_IMAGE"); v != "" {
		return v
	}
	return "foreman-claude:dev"
}

func job(steps fakeclaude.Script) spec.Run {
	return spec.Run{
		RunID: "run_test", TaskID: "tsk_test", TaskSlug: "parse-feed", TaskName: "Parse feed", Number: 1, Revision: 1,
		Prompt: steps.Prompt("Do the work."), Harness: "You work without any person.", Input: json.RawMessage(`{"limit":3}`),
		Runtime: spec.Runtime{Name: spec.RuntimeClaudeCode, Model: "claude-sonnet-5-5"},
		Container: spec.Container{
			Image: image(), CPUMillis: 2000, MemoryMB: 2048, DiskMB: 512, TmpMB: 256, PIDs: 256, Network: spec.Network{Policy: spec.NetworkGateway},
		},
		Tools:  spec.Tools{Builtin: []string{"Bash", "Read", "Write", "Edit"}},
		Result: spec.Result{Type: spec.ResultReport, Required: []string{"report.md"}, MaxBytes: 1 << 20, MaxFiles: 5},
		Limits: spec.Limits{TimeoutSeconds: 120},
	}
}

type outcome struct {
	status runner.Status
	events []event.Event
	client *runner.Client
}

func (o outcome) dump(t *testing.T) {
	t.Helper()
	for _, e := range o.events {
		b, _ := json.Marshal(e.Payload)
		t.Logf("%3d %-16s %s", e.Seq, e.Type, b[:min(len(b), 400)])
	}
	t.Logf("%+v", o.status.Outcome)
}

// execute runs one job in a real container, playing the agent.
func execute(t *testing.T, run spec.Run, during func(*runner.Client, event.Event)) outcome {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	t.Cleanup(cancel)
	log := slog.New(slog.NewTextHandler(t.Output(), nil))
	d, host, err := sandbox.Open(ctx, "test", log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	t.Logf("%+v", host)
	img, err := d.Pull(ctx, run.Container.Image, "never", nil, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	id, err := d.Start(ctx, sandbox.Request{RunID: run.RunID, AttemptID: "att_" + strings.ToLower(rand.Text()), Name: run.Name(), Image: img, Spec: run.Container})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := d.Logs(context.Background(), id)
			t.Log(logs)
		}
		if err := d.Remove(context.Background(), id); err != nil {
			t.Error(err)
		}
	})

	api := &fakeclaude.Server{Key: "real-key"}
	mux := http.NewServeMux()
	mux.Handle("/llm/", http.StripPrefix("/llm", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("%s came with %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		r.Header.Set("X-Api-Key", "real-key")
		api.ServeHTTP(w, r)
	})))
	mux.Handle(egress.Path, egress.Policy{Hosts: run.Container.Network.Hosts, Net: netpolicy.Policy{AllowPrivate: true}}.Handler(log))
	go func() {
		for ctx.Err() == nil {
			conn, err := d.Dial(ctx, id, runner.UplinkSocket)
			if err != nil {
				time.Sleep(100 * time.Millisecond)
				continue
			}
			_ = bridge.ServeConn(ctx, conn, mux)
		}
	}()
	c := runner.NewClient(func(ctx context.Context) (net.Conn, error) { return d.Dial(ctx, id, runner.ControlSocket) })
	t.Cleanup(c.Close)
	for {
		_, err = c.Start(ctx, runner.StartRequest{Run: run, Secrets: spec.Secrets{Token: token}})
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	out := outcome{client: c}
	if err := c.Events(ctx, 0, func(line []byte) error {
		es, err := runner.Decode(line)
		if err != nil {
			return err
		}
		if strings.Contains(string(line), token) {
			t.Errorf("the token is in an event: %s", line)
		}
		out.events = append(out.events, es...)
		if during != nil {
			during(c, es[0])
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if out.status, err = c.Status(ctx); err != nil || out.status.Outcome == nil {
		out.dump(t)
		t.Fatalf("%+v, %v", out.status, err)
	}
	out.dump(t)
	return out
}

func (o outcome) find(typ event.Type, contains string) bool {
	for _, e := range o.events {
		if e.Type == typ && strings.Contains(string(e.Payload), contains) {
			return true
		}
	}
	return false
}

// A whole run: allowed tools work, others are refused without a prompt, a
// rejected submission is corrected, and the result can be fetched.
func TestRun(t *testing.T) {
	o := execute(t, job(fakeclaude.Script{
		{Text: "I look around **first**.", Tool: "Bash", Input: map[string]string{
			"command": "id; cat /foreman/input.json; echo token=$FOREMAN_RUN_TOKEN; touch /etc/x /usr/x; ls /var/run/docker.sock; ip addr || cat /proc/net/dev",
		}},
		{Text: "This is not allowed.", Tool: "WebFetch", Input: map[string]string{"url": "https://example.com", "prompt": "x"}},
		{Tool: "mcp__foreman__submit_report", Input: map[string]string{"path": "/output/report.md"}},
		{Tool: "Write", Input: map[string]string{"file_path": "/output/report.md", "content": "# Report\n\nAll good.\n"}},
		{Text: "I forget to submit."},
		{Tool: "mcp__foreman__submit_report", Input: map[string]string{"path": "/output/report.md"}},
		{Text: "All done."},
	}), nil)
	if o.status.Outcome.State != spec.StateSucceeded || len(o.status.Outcome.Files) != 1 {
		t.Fatalf("%+v", o.status.Outcome)
	}
	for _, want := range []struct {
		typ  event.Type
		text string
	}{
		{event.TypeSession, "claude-code"}, {event.TypeMessage, "**first**"}, {event.TypeToolCall, "input.json"}, {event.TypeToolResult, "uid=10001"},
		{event.TypeToolResult, `"denied"`}, {event.TypeResultRejected, "report.md"}, {event.TypeLog, "reminding"}, {event.TypeResultAccepted, "report.md"},
		{event.TypeToolResult, "+# Report"}, {event.TypeUsage, `"final":true`},
	} {
		if !o.find(want.typ, want.text) {
			t.Errorf("no %s event with %q", want.typ, want.text)
		}
	}
	body, err := o.client.File(t.Context(), "report.md", 2)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(body); string(b) != "Report\n\nAll good.\n" {
		t.Errorf("the file from byte 2 on: %q", b)
	}
	if got := strings.Join(o.status.Logs, " "); !strings.Contains(got, "transcript.jsonl") || !strings.Contains(got, "terminal/seg-") {
		t.Errorf("logs: %s", got)
	}
}

func TestStop(t *testing.T) {
	o := execute(t, job(fakeclaude.Script{{Text: "I sleep.", Tool: "Bash", Input: map[string]any{"command": "sleep 100", "timeout": 200000}}}),
		func(c *runner.Client, e event.Event) {
			if e.Type == event.TypeToolCall {
				if err := c.Stop(t.Context(), spec.Outcome{State: spec.StateCancelled, Message: "by a user"}); err != nil {
					t.Error(err)
				}
			}
		})
	if o.status.Outcome.State != spec.StateCancelled {
		t.Fatalf("%+v", o.status.Outcome)
	}
	if !o.find(event.TypeToolResult, `"interrupted"`) || o.find(event.TypePrompt, "interrupted by user") {
		t.Error("the stopped call is not shown as interrupted")
	}
}

func TestLimits(t *testing.T) {
	forever := fakeclaude.Script{{Text: "Again.", Tool: "Bash", Input: map[string]string{"command": "sleep 0.2"}}}
	t.Run("tokens", func(t *testing.T) {
		run := job(forever)
		run.Limits.TotalTokens = 3000
		if o := execute(t, run, nil); o.status.Outcome.State != spec.StateBudgetExceeded || o.status.Outcome.Code != "tokens" {
			t.Fatalf("%+v", o.status.Outcome)
		}
	})
	t.Run("time", func(t *testing.T) {
		run := job(forever)
		run.Limits.TimeoutSeconds = 10
		if o := execute(t, run, nil); o.status.Outcome.State != spec.StateTimedOut {
			t.Fatalf("%+v", o.status.Outcome)
		}
	})
	t.Run("provider", func(t *testing.T) {
		if o := execute(t, job(fakeclaude.Script{{Status: 400, Error: "invalid_request_error"}}), nil); o.status.Outcome.Code != spec.CodeProviderError || o.status.Outcome.Retryable {
			t.Fatalf("%+v", o.status.Outcome)
		}
	})
	t.Run("gives up", func(t *testing.T) {
		if o := execute(t, job(fakeclaude.Script{{Tool: "mcp__foreman__report_failure", Input: map[string]string{"reason": "The feed is gone."}}, {Text: "Sorry."}}), nil); o.status.Outcome.Code != spec.CodeTaskFailed || o.status.Outcome.Message != "The feed is gone." {
			t.Fatalf("%+v", o.status.Outcome)
		}
	})
}

// With an allowlist the container still has no network, but programs reach
// the listed hosts through the proxy.
func TestAllowlist(t *testing.T) {
	// Loopback is not proxied, so this needs another address of this machine.
	probe, err := net.Dial("udp", "192.0.2.1:9")
	if err != nil {
		t.Skip("no network: ", err)
	}
	l, err := net.Listen("tcp", net.JoinHostPort(probe.LocalAddr().(*net.UDPAddr).IP.String(), "0"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &httptest.Server{Listener: l, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hello from outside") })}}
	srv.Start()
	defer srv.Close()
	host := l.Addr().String()
	run := job(fakeclaude.Script{
		{Tool: "Bash", Input: map[string]string{"command": "curl -s " + srv.URL + "; echo; curl -s http://other.test; echo; curl -s --noproxy '*' -m 3 " + srv.URL + " || echo no direct way"}},
		{Text: "Done."},
	})
	run.Result = spec.Result{Type: spec.ResultNone}
	run.Container.Network = spec.Network{Policy: spec.NetworkAllowlist, Hosts: []string{host}}
	o := execute(t, run, nil)
	for _, want := range []string{"hello from outside", "may not reach other.test:80", "no direct way"} {
		if !o.find(event.TypeToolResult, want) {
			t.Errorf("no %q", want)
		}
	}
	if o.status.Outcome.State != spec.StateSucceeded {
		t.Errorf("%+v", o.status.Outcome)
	}
}
