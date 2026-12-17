package demo

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/agent"
	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/agents"
	"github.com/aurimasniekis/go-foreman/internal/app"
	"github.com/aurimasniekis/go-foreman/internal/credentials"
	"github.com/aurimasniekis/go-foreman/internal/fakeclaude"
	"github.com/aurimasniekis/go-foreman/internal/sandbox"
)

// ModelName names the demo's credential. Runs that use it talk to a scripted
// stand-in, not to a real model.
const ModelName = "Demo model (scripted, not a real AI)"

// AgentName names the agent the demo runs inside its own process.
const AgentName = "this-computer"

const step = 900 // milliseconds per answer, so a run can be watched

// Script is what the demo model does in every run: it looks at the input,
// writes a result in the shape the task wants, submits it and stops. A task
// that keeps memory or storage gets a note in each, so later runs show them.
func Script(c fakeclaude.Conversation) fakeclaude.Script {
	tools := c.Tools
	intro := fakeclaude.Step{DelayMS: step, Text: "This is Foreman's **demo model**: a script, not a real AI. " +
		"It reads the input, writes a placeholder result and submits it, so the whole path of a run can be seen.",
		Tool: "Read", Input: map[string]string{"file_path": "/foreman/input.json"}}
	done := fakeclaude.Step{DelayMS: step, Text: "Done. Add an AI provider credential in Settings → Credentials for real runs."}
	note := "# Demo result\n\nThis run used Foreman's scripted demo model, so this report says nothing about the input.\n\n" +
		"- The container, the agent and Claude Code were real.\n- The model was a script.\n"
	script := fakeclaude.Script{intro}
	now := time.Now().UTC().Format(time.RFC3339)
	if strings.Contains(c.System, "`/memory`") {
		// Claude Code refuses to overwrite a file that was not read first.
		script = append(script, fakeclaude.Step{DelayMS: step, Text: "Reading my memory of this task (the first run finds none).",
			Tool: "Read", Input: map[string]string{"file_path": "/memory/MEMORY.md"}})
		script = append(script, fakeclaude.Step{DelayMS: step, Text: "Updating my memory of this task. Claude Code gives it to the next run.",
			Tool: "Write", Input: map[string]string{"file_path": "/memory/MEMORY.md", "content": "# Memory of this task\n\n" +
				"- The demo model last ran this task at " + now + ".\n" +
				"- Claude Code reads this file when a run starts; the demo model writes it again each run.\n"}})
	}
	if strings.Contains(c.System, "`/storage`") {
		script = append(script,
			fakeclaude.Step{DelayMS: step, Text: "Reading what the last run left in storage (the first run finds nothing).",
				Tool: "Read", Input: map[string]string{"file_path": "/storage/last-run.txt"}},
			fakeclaude.Step{DelayMS: step, Text: "Leaving a note for the next run.",
				Tool: "Write", Input: map[string]string{"file_path": "/storage/last-run.txt", "content": "The previous run ended at about " + now + ".\n"}})
	}
	switch {
	case has(tools, "submit_report"):
		script = append(script,
			fakeclaude.Step{DelayMS: step, Text: "Writing the report.", Tool: "Write", Input: map[string]string{"file_path": "/output/report.md", "content": note}},
			fakeclaude.Step{DelayMS: step, Tool: "mcp__foreman__submit_report", Input: map[string]string{"path": "/output/report.md"}})
	case has(tools, "submit_result") && strings.Contains(tools["mcp__foreman__submit_result"], "JSON"):
		script = append(script, fakeclaude.Step{DelayMS: step, Tool: "mcp__foreman__submit_result", Input: map[string]any{"result": map[string]any{"findings": []any{}}}})
	case has(tools, "submit_result"):
		script = append(script, fakeclaude.Step{DelayMS: step, Tool: "mcp__foreman__submit_result", Input: map[string]any{"result": note}})
	}
	return append(script, done)
}

func has(tools map[string]string, name string) bool {
	_, ok := tools["mcp__foreman__"+name]
	return ok
}

// StartModel serves the demo model on a local port until ctx ends, and points
// the demo credential at it, creating the credential once.
func StartModel(ctx context.Context, a *app.App, log *slog.Logger) error {
	ctx = app.System(ctx, "demo")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: &fakeclaude.Server{Fallback: Script}, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(l) }()
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	in := credentials.Input{Name: ModelName, Kind: "api_key", BaseURL: "http://" + l.Addr().String(), Enabled: true}
	list, err := a.Creds.List(ctx)
	if err != nil {
		return err
	}
	for _, c := range list {
		if c.Name == ModelName {
			in.Enabled = c.Enabled
			_, err := a.Creds.Update(ctx, c.ID, in, nil)
			return err
		}
	}
	if len(list) > 0 {
		return nil // someone removed it and added their own
	}
	in.Secret = "demo-" + strings.ToLower(rand.Text())
	_, err = a.Creds.Create(ctx, in)
	return err
}

// StartAgent runs an agent inside the demo process against the local Docker
// engine, so runs execute without a separate foreman-agent. Without Docker it
// says so and returns.
func StartAgent(ctx context.Context, a *app.App, server string, log *slog.Logger) error {
	ctx = app.System(ctx, "demo")
	d, host, err := sandbox.Open(ctx, "demo", log)
	if err != nil {
		return fmt.Errorf("no Docker engine, so the demo cannot run tasks itself: %w", err)
	}
	if _, err := d.Pull(ctx, "foreman-claude:dev", "never", nil, func(string) {}); err != nil {
		log.Warn("the image foreman-claude:dev is missing; build it with make image-claude, or runs fail when they start")
	}
	var token string
	list, err := a.Agents.List(ctx)
	if err != nil {
		return err
	}
	for _, ag := range list {
		if ag.Name == AgentName {
			// Its token is not kept anywhere: take a new one at every start.
			c, err := a.Agents.Rotate(ctx, ag.ID)
			if err != nil {
				return err
			}
			token = c.Token
		}
	}
	if token == "" {
		c, err := a.Agents.Create(ctx, agents.Input{Name: AgentName, MaxRuns: 2, Enabled: true, Labels: map[string]string{"host": "demo"}})
		if err != nil {
			return err
		}
		token = c.Token
	}
	go func() {
		defer func() { _ = d.Close() }()
		ag := &agent.Agent{
			Server: &agentapi.Client{Base: server, Token: token, HTTP: &http.Client{}},
			Docker: d, Host: host, Version: "demo", Log: log.With("component", "agent"),
		}
		if err := ag.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Error("the demo agent stopped", "error", err)
		}
	}()
	return nil
}
