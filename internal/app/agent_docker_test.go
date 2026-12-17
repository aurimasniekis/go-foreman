//go:build docker

package app_test

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/netpolicy"
	"github.com/aurimasniekis/go-x/term/recording"

	"github.com/aurimasniekis/go-foreman/internal/agent"
	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/fakeclaude"
	"github.com/aurimasniekis/go-foreman/internal/httpapi"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/sandbox"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

func testImage() string {
	if v := os.Getenv("FOREMAN_TEST_IMAGE"); v != "" {
		return v
	}
	return "foreman-claude:dev"
}

// The whole path: the server queues a run, foreman-agent starts a real
// container with the real Claude Code, whose model calls go through the
// agent to the server's broker, which adds the key and counts the tokens.
// The report comes back as a stored file.
func TestAgentEndToEnd(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	var keyLeaked bool
	provider := httptest.NewServer(&fakeclaude.Server{Key: providerKey, OnRequest: func(r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			keyLeaked = true
		}
	}})
	t.Cleanup(provider.Close)

	admin.Want(http.StatusCreated, "POST", "/api/v1/images", map[string]any{"ref": testImage(), "name": "Claude Code", "default": true}, nil)
	admin.Want(http.StatusCreated, "POST", "/api/v1/credentials", map[string]any{
		"name": "test key", "kind": "api_key", "secret": providerKey, "base_url": provider.URL, "enabled": true,
	}, nil)
	// An MCP server that only Foreman can reach and authenticate to.
	docs, seen := upstream(t)
	admin.Want(http.StatusCreated, "POST", "/api/v1/mcp-servers", map[string]any{
		"slug": "docs", "name": "Docs", "url": docs.URL, "enabled": true, "allow_private": true,
		"headers": map[string]string{"Authorization": upstreamSecret},
	}, nil)
	var created struct{ Token string }
	admin.Want(http.StatusCreated, "POST", "/api/v1/agents", map[string]any{"name": "docker-1", "max_runs": 2, "enabled": true}, &created)
	script := fakeclaude.Script{
		{Text: "Looking it up.", Tool: "mcp__docs__search", Input: map[string]string{"query": "feeds"}},
		{Text: "Noting what I did.", Tool: "Write", Input: map[string]string{"file_path": "/workspace/notes.md", "content": "searched feeds\n"}},
		{Text: "Writing the report.", Tool: "Write", Input: map[string]string{"file_path": "/output/report.md", "content": "# Feed\n\n- one\n"}},
		{Tool: "mcp__foreman__submit_report", Input: map[string]string{"path": "/output/report.md"}},
		{Text: "Done."},
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks", map[string]any{"slug": "parse-feed", "enabled": true, "spec": map[string]any{
		"name": "Parse feed", "prompt": script.Prompt("Summarise the feed."),
		"runtime":   map[string]any{"model": "claude-sonnet-5-5"},
		"container": map[string]any{"image": testImage(), "pull": "never"},
		"tools": map[string]any{"builtin": []string{"Write", "Read"},
			"mcp": []map[string]any{{"server": "docs", "tools": []string{"search"}}}},
		"result":    map[string]any{"type": "report", "required": []string{"report.md"}},
		"limits":    map[string]any{"timeout_seconds": 180},
		"retention": map[string]any{"keep_workspace": true},
	}}, nil)

	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	log := slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelDebug}))
	d, host, err := sandbox.Open(ctx, "e2e-"+strings.ToLower(t.Name()), log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	a := &agent.Agent{
		Server: &agentapi.Client{Base: s.URL, Token: created.Token, HTTP: http.DefaultClient},
		Docker: d, Host: host, Version: "test", Log: log, TmpDir: t.TempDir(), Net: netpolicy.Policy{AllowPrivate: true},
	}
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	var run runs.Run
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/parse-feed/runs", map[string]any{}, &run)

	var dt runs.Detail
	for {
		admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+run.ID, nil, &dt)
		if !runs.Active(dt.State) {
			break
		}
		if ctx.Err() != nil {
			t.Fatalf("the run did not end: %+v", dt.Run)
		}
		time.Sleep(500 * time.Millisecond)
	}
	if dt.State != spec.StateSucceeded {
		var page runs.EventPage
		admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+run.ID+"/events", nil, &page)
		for _, e := range page.Items {
			t.Logf("%3d %-16s %s", e.Seq, e.Type, e.Payload)
		}
		t.Fatalf("%+v", dt.Run)
	}
	if keyLeaked {
		t.Error("the provider got an Authorization header: the run token travelled on")
	}
	// Claude Code called the tool through the runner, the agent and the
	// server's gateway, which added the server's credentials.
	if dt.MCPCalls != 1 {
		t.Errorf("MCP calls: %d", dt.MCPCalls)
	}
	var page runs.EventPage
	admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+run.ID+"/events?limit=500", nil, &page)
	answered := false
	for _, e := range page.Items {
		answered = answered || strings.Contains(string(e.Payload), "found: feeds")
	}
	if !answered {
		t.Error("the MCP tool's answer is not among the run's events")
	}
	for _, h := range seen() {
		if h != upstreamSecret {
			t.Errorf("the MCP server got Authorization %q", h)
		}
	}
	if dt.Tokens == 0 || dt.Cost == "" || dt.Cost == "0" {
		t.Errorf("no usage counted: %+v", dt.Run)
	}
	var report, workspace *runs.Artifact
	logs := 0
	for i, f := range dt.Artifacts {
		switch {
		case f.Category == runs.CategoryResult && f.Name == "report.md":
			report = &dt.Artifacts[i]
		case f.Category == runs.CategoryWorkspace && f.Name == "workspace.tar.gz":
			workspace = &dt.Artifacts[i]
		case f.Category == runs.CategoryLog:
			logs++
		}
	}
	if report == nil || workspace == nil || logs == 0 {
		t.Fatalf("files: %+v", dt.Artifacts)
	}
	// The workspace archive holds what the model wrote there.
	ws := admin.Do(ctx, "GET", "/api/v1/runs/"+run.ID+"/artifacts/"+workspace.ID+"/content", nil, nil)
	gz, err := gzip.NewReader(ws.Body)
	if err != nil {
		t.Fatal(err)
	}
	notes := ""
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err != nil {
			break
		}
		if h.Name == "notes.md" {
			b, _ := io.ReadAll(tr)
			notes = string(b)
		}
	}
	_ = ws.Body.Close()
	if notes != "searched feeds\n" {
		t.Errorf("notes.md in the workspace archive: %q", notes)
	}
	res := admin.Do(ctx, "GET", "/api/v1/runs/"+run.ID+"/artifacts/"+report.ID+"/content", nil, nil)
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if string(b) != "# Feed\n\n- one\n" {
		t.Errorf("report: %q", b)
	}
	// Claude Code's screen was recorded in the container and shipped.
	var screen httpapi.TerminalPage
	admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+run.ID+"/terminal/records", nil, &screen)
	var output []byte
	opened := false
	for _, rec := range screen.Records {
		opened = opened || rec.Kind == recording.KindOpen
		if rec.Kind == recording.KindOutput {
			output = append(output, rec.Data...)
		}
	}
	if !opened || len(output) < 500 || screen.Live {
		t.Errorf("the screen: open %v, %d bytes of output, live %v", opened, len(output), screen.Live)
	}
	t.Logf("screen: %d records, %d bytes of output", len(screen.Records), len(output))

	// The agent removes the container once the run has ended.
	for deadline := time.Now().Add(30 * time.Second); ; {
		cs, err := d.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(cs) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("containers left: %+v", cs)
		}
		time.Sleep(250 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
}
