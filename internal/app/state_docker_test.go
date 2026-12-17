//go:build docker

package app_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

// Memory and storage with the real Claude Code: run 1 writes its auto memory
// and a file in /storage; run 2, in a new container, gets the memory from
// Claude Code itself (it is in the request the model receives) and reads the
// file back.
func TestStateAcrossRuns(t *testing.T) {
	const remembered, stored = "The magic word is PERSIMMON-7731.", "left by run 1: OKAPI-4410"
	s := apptest.New(t)
	admin := s.Admin()
	var mu sync.Mutex
	var bodies []string
	fake := &fakeclaude.Server{Key: providerKey}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(b))
		fake.ServeHTTP(w, r)
	}))
	t.Cleanup(provider.Close)
	admin.Want(http.StatusCreated, "POST", "/api/v1/images", map[string]any{"ref": testImage(), "name": "Claude Code", "default": true}, nil)
	admin.Want(http.StatusCreated, "POST", "/api/v1/credentials", map[string]any{
		"name": "test key", "kind": "api_key", "secret": providerKey, "base_url": provider.URL, "enabled": true,
	}, nil)
	var created struct{ Token string }
	admin.Want(http.StatusCreated, "POST", "/api/v1/agents", map[string]any{"name": "docker-1", "max_runs": 2, "enabled": true}, &created)
	// The task allows no tools of its own: the kept directories are the
	// runtime's to read and write anyway.
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks", map[string]any{"slug": "remember", "enabled": true, "spec": map[string]any{
		"name": "Remember", "prompt": "Do what you are asked.\n\n{{ input.script }}",
		"input_schema": map[string]any{"type": "object", "properties": map[string]any{"script": map[string]any{"type": "string"}}},
		"runtime":      map[string]any{"model": "claude-sonnet-5-5"},
		"container":    map[string]any{"image": testImage(), "pull": "never"},
		"result":       map[string]any{"type": "none"},
		"limits":       map[string]any{"timeout_seconds": 180},
		"persistence":  map[string]any{"memory": true, "storage": true},
	}}, nil)

	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	log := slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelInfo}))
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

	run := func(script fakeclaude.Script) runs.Detail {
		t.Helper()
		var r runs.Run
		admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/remember/runs", map[string]any{"input": map[string]any{"script": script.Prompt("")}}, &r)
		var dt runs.Detail
		for {
			admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+r.ID, nil, &dt)
			if !runs.Active(dt.State) {
				break
			}
			if ctx.Err() != nil {
				t.Fatalf("the run did not end: %+v", dt.Run)
			}
			time.Sleep(500 * time.Millisecond)
		}
		var page runs.EventPage
		admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+r.ID+"/events?limit=500", nil, &page)
		if dt.State != spec.StateSucceeded {
			for _, e := range page.Items {
				t.Logf("%3d %-16s %s", e.Seq, e.Type, e.Payload)
			}
			t.Fatalf("%+v", dt.Run)
		}
		return dt
	}
	events := func(id string) string {
		var page runs.EventPage
		admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+id+"/events?limit=500", nil, &page)
		var b strings.Builder
		for _, e := range page.Items {
			b.WriteString(string(e.Type) + " " + string(e.Payload) + "\n")
		}
		return b.String()
	}

	run1 := run(fakeclaude.Script{
		{Text: "Remembering.", Tool: "Write", Input: map[string]string{"file_path": "/memory/MEMORY.md", "content": "- " + remembered + "\n"}},
		{Text: "Keeping a note.", Tool: "Write", Input: map[string]string{"file_path": "/storage/note.txt", "content": stored + "\n"}},
		{Text: "Done."},
	})
	ev1 := events(run1.ID)
	if !strings.Contains(ev1, "Kept the memory as version 1") || !strings.Contains(ev1, "Kept the storage as version 1") {
		t.Fatalf("run 1 kept nothing:\n%s", ev1)
	}
	var st runs.TaskState
	admin.Want(http.StatusOK, "GET", "/api/v1/tasks/remember/state", nil, &st)
	res := admin.Do(ctx, "GET", "/api/v1/tasks/remember/state/storage/versions/1/files/note.txt", nil, nil)
	note, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if string(note) != stored+"\n" {
		t.Fatalf("note.txt of version 1: %d %q", res.StatusCode, note)
	}

	mu.Lock()
	before := len(bodies)
	mu.Unlock()
	run2 := run(fakeclaude.Script{
		{Text: "Reading the note.", Tool: "Read", Input: map[string]string{"file_path": "/storage/note.txt"}},
		{Text: "Done."},
	})
	mu.Lock()
	second := strings.Join(bodies[before:], "\n")
	mu.Unlock()
	if i := strings.Index(second, remembered); i < 0 {
		t.Errorf("Claude Code did not give the model the memory of run 1 (%d requests)", len(bodies)-before)
	} else {
		t.Logf("the model got the memory: …%s…", second[max(0, i-400):min(len(second), i+100)])
	}
	ev2 := events(run2.ID)
	if !strings.Contains(ev2, "OKAPI-4410") {
		t.Errorf("run 2 did not read /storage/note.txt back:\n%s", ev2)
	}
	if !strings.Contains(ev2, "Kept the memory as version 2") {
		t.Errorf("run 2 kept nothing:\n%s", ev2)
	}
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
}
