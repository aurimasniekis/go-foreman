//go:build docker

package app_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/claude/dist"
	"github.com/aurimasniekis/go-x/claude/dist/disttest"
	"github.com/aurimasniekis/go-x/netpolicy"

	"github.com/aurimasniekis/go-foreman/internal/agent"
	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/claudecode"
	"github.com/aurimasniekis/go-foreman/internal/fakeclaude"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/sandbox"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// bareImage is the test image with its Claude Code moved off PATH, so that a
// run can start Claude Code only from what the agent lends it.
func bareImage(t *testing.T) string {
	t.Helper()
	const ref = "foreman-claude:test-bare"
	build := exec.CommandContext(t.Context(), "docker", "build", "-q", "-t", ref, "-")
	build.Stdin = strings.NewReader("FROM " + testImage() + "\nUSER root\n" +
		"RUN mkdir -p /usr/local/lib/claude-real && mv /usr/local/bin/claude /usr/local/lib/claude-real/claude\nUSER 10001:10001\n")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", ref, err, out)
	}
	return ref
}

// The agent downloads Claude Code from the release host, checks it, and
// lends it to a run whose image has none; the run records which it got.
func TestAgentLendsClaudeCode(t *testing.T) {
	if runtime.GOOS == "darwin" {
		if info, _ := debug.ReadBuildInfo(); info != nil {
			for _, m := range info.Deps {
				if m.Path == "github.com/aurimasniekis/go-x/claude/dist" && m.Version == "v0.1.0" && m.Replace == nil {
					t.Skip("go-x claude/dist v0.1.0 cannot install on macOS")
				}
			}
		}
	}
	image := bareImage(t)
	const version = "2.1.900"
	releases := disttest.New(t)
	// The release is a launcher of the real program, which the image keeps
	// off PATH: without the lent copy the run cannot start Claude Code.
	releases.Add(version, []byte("#!/bin/sh\nexec /usr/local/lib/claude-real/claude \"$@\"\n"))
	releases.SetPointer(dist.ChannelStable, version)

	s := apptest.New(t)
	admin := s.Admin()
	provider := httptest.NewServer(&fakeclaude.Server{Key: providerKey})
	t.Cleanup(provider.Close)
	admin.Want(http.StatusCreated, "POST", "/api/v1/images", map[string]any{"ref": image, "name": "Without Claude Code", "default": true}, nil)
	admin.Want(http.StatusCreated, "POST", "/api/v1/credentials", map[string]any{
		"name": "test key", "kind": "api_key", "secret": providerKey, "base_url": provider.URL, "enabled": true,
	}, nil)
	var created struct{ Token string }
	admin.Want(http.StatusCreated, "POST", "/api/v1/agents", map[string]any{"name": "docker-1", "max_runs": 1, "enabled": true}, &created)
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks", map[string]any{"slug": "hello", "enabled": true, "spec": map[string]any{
		"name": "Hello", "prompt": fakeclaude.Script{{Text: "Hello."}}.Prompt("Say hello."),
		"runtime":   map[string]any{"model": "claude-sonnet-5-5"},
		"container": map[string]any{"image": image, "pull": "never"},
		"result":    map[string]any{"type": "none"},
		"limits":    map[string]any{"timeout_seconds": 180},
		"retry":     map[string]any{"max_attempts": 1},
	}}, nil)
	// The setting is stable unless changed.
	var settings struct {
		ClaudeCode string `json:"claude_code"`
	}
	admin.Want(http.StatusOK, "GET", "/api/v1/settings/containers", nil, &settings)
	if settings.ClaudeCode != claudecode.Default {
		t.Fatalf("claude_code %q", settings.ClaudeCode)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	log := slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelInfo}))
	d, host, err := sandbox.Open(ctx, "e2e-"+strings.ToLower(t.Name()), log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	dir := t.TempDir()
	t.Cleanup(func() { disttest.MakeWritable(dir) })
	keeper, err := claudecode.New(claudecode.Options{Dir: dir, Arch: host.Arch, Log: log,
		// The fake host has linux-x64 releases only; this one is a script.
		Dist: []dist.Option{dist.WithBaseURL(releases.BaseURL()), dist.WithHTTPClient(releases.Client()), dist.WithPlatform(disttest.Platform)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(keeper.Close)
	a := &agent.Agent{
		Server: &agentapi.Client{Base: s.URL, Token: created.Token, HTTP: http.DefaultClient},
		Docker: d, Host: host, Version: "test", Log: log, TmpDir: t.TempDir(), Net: netpolicy.Policy{AllowPrivate: true},
		ClaudeCode: keeper,
	}
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	var run runs.Run
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/hello/runs", map[string]any{}, &run)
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
		admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+run.ID+"/events?limit=500", nil, &page)
		for _, e := range page.Items {
			t.Logf("%3d %-16s %s", e.Seq, e.Type, e.Payload)
		}
		t.Fatalf("%+v %+v", dt.Run, dt.Attempts)
	}
	var env struct {
		ClaudeCode claudecode.Lent `json:"claude_code"`
	}
	if err := json.Unmarshal(dt.Attempts[0].Environment, &env); err != nil {
		t.Fatal(err)
	}
	if env.ClaudeCode.Version != version || env.ClaudeCode.Requested != "stable" || env.ClaudeCode.Path != claudecode.ContainerDir+"/run/"+version+"/claude" {
		t.Errorf("environment %s", dt.Attempts[0].Environment)
	}

	// With the setting at "image", the agent lends nothing, and an image
	// without Claude Code says so.
	settingsPut(t, admin, "image")
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/hello/runs", map[string]any{}, &run)
	for {
		admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+run.ID, nil, &dt)
		if !runs.Active(dt.State) || ctx.Err() != nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	last := dt.Attempts[len(dt.Attempts)-1]
	if dt.State != spec.StateFailed || !strings.Contains(last.Message, "the image has no Claude Code") {
		t.Errorf("with the image's: %s %+v", dt.State, last)
	}
	cancel()
	<-done
}

func settingsPut(t *testing.T, admin *apptest.Client, claudeCode string) {
	t.Helper()
	var c map[string]any
	h := admin.Want(http.StatusOK, "GET", "/api/v1/settings/containers", nil, &c)
	c["claude_code"] = claudeCode
	delete(c, "$schema")
	admin.Want(http.StatusOK, "PUT", "/api/v1/settings/containers", c, nil, http.Header{"If-Match": {h.Get("ETag")}})
}
