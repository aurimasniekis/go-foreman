// Package gateway is the server side of a run's MCP access: the agent relays
// the runtime's MCP requests here, and Foreman calls the upstream server with
// headers the run never sees, offering only the tools the task allows and
// counting every call against the run's budget.
package gateway

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/mcpclient"
	"github.com/aurimasniekis/go-x/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aurimasniekis/go-foreman/internal/mcpservers"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// idle is how long an attempt's served server is kept without requests.
const idle = 15 * time.Minute

// MCP serves the MCP servers of runs.
type MCP struct {
	Runs    *runs.Service
	Servers *mcpservers.Service
	Log     *slog.Logger

	mu     sync.Mutex
	served map[key]*entry
	swept  time.Time
}

type key struct{ attempt, server string }

type entry struct {
	revision string
	tools    []string
	handler  http.Handler
	used     time.Time
}

// Serve answers one MCP request of an attempt for the server slug.
func (g *MCP) Serve(w http.ResponseWriter, r *http.Request, agentID, attemptID, slug string) {
	ctx := r.Context()
	acc, err := g.Runs.MCPAccessOf(ctx, agentID, attemptID, slug)
	switch {
	case runs.ErrSuperseded(err):
		problem(w, r, apperr.New(apperr.CodeConflict, "this run attempt has ended"))
		return
	case err != nil:
		problem(w, r, err)
		return
	case acc.Stop != "":
		problem(w, r, apperr.New(apperr.CodeConflict, "the run is being stopped"))
		return
	}
	up, cur, err := g.Servers.Upstream(ctx, slug)
	if err != nil {
		problem(w, r, err)
		return
	}
	if !cur.Enabled {
		problem(w, r, apperr.New(apperr.CodeForbidden, "the MCP server %s is disabled", slug))
		return
	}
	h, err := g.handler(ctx, attemptID, acc, up)
	if err != nil {
		g.Log.Warn("mcp gateway: serve a server", "server", slug, "attempt", attemptID, "error", err)
		problem(w, r, apperr.New(apperr.CodeUnavailable, "%s", err.Error()))
		return
	}
	h.ServeHTTP(w, r)
}

func problem(w http.ResponseWriter, r *http.Request, err error) {
	_ = apperr.WriteProblem(w, r, err)
}

// handler returns the attempt's served server, built again when the server
// or the allowed tools changed.
func (g *MCP) handler(ctx context.Context, attemptID string, acc runs.MCPAccess, up mcpclient.Server) (http.Handler, error) {
	k := key{attemptID, up.ID}
	now := time.Now()
	g.mu.Lock()
	g.sweep(now)
	e := g.served[k]
	if e != nil && e.revision == up.Revision && slices.Equal(e.tools, acc.Tools) {
		e.used = now
		g.mu.Unlock()
		return e.handler, nil
	}
	g.mu.Unlock()

	srv, err := g.Servers.Pool.Serve(ctx, attemptID, up, acc.Tools)
	if err != nil {
		var me *mcpclient.Error
		if errors.As(err, &me) || errors.Is(err, mcpclient.ErrUnknownTool) {
			return nil, err // sanitized: no addresses or header values
		}
		return nil, errors.New("Foreman could not reach the MCP server " + up.Slug)
	}
	srv.AddReceivingMiddleware(EndListens, g.count(attemptID, acc, up.Slug))
	e = &entry{revision: up.Revision, tools: slices.Clone(acc.Tools), used: now,
		handler: mcpserver.NewHandler(srv, mcpserver.HandlerOptions{AllowUnauthenticated: true})}
	g.mu.Lock()
	if g.served == nil {
		g.served = map[key]*entry{}
	}
	g.served[k] = e
	g.mu.Unlock()
	return e.handler, nil
}

// sweep forgets servers of attempts that stopped asking, at most once a
// minute. The caller holds mu.
func (g *MCP) sweep(now time.Time) {
	if now.Sub(g.swept) < time.Minute {
		return
	}
	g.swept = now
	gone := map[string]bool{}
	for k, e := range g.served {
		if now.Sub(e.used) > idle {
			delete(g.served, k)
			gone[k.attempt] = true
		}
	}
	if len(gone) > 0 {
		g.Servers.Pool.CloseWhere(func(k mcpclient.Key) bool { return gone[k.Owner] })
	}
}

// count checks, limits and records every tool call.
func (g *MCP) count(attemptID string, acc runs.MCPAccess, slug string) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			params, ok := req.GetParams().(*mcp.CallToolParamsRaw)
			if method != "tools/call" || !ok {
				return next(ctx, method, req)
			}
			call := runs.MCPCall{RunID: acc.RunID, AttemptID: attemptID, Server: slug, Tool: params.Name, Arguments: string(params.Arguments)}
			defer func() {
				if err := g.Runs.LogMCPCall(context.WithoutCancel(ctx), call); err != nil {
					g.Log.Error("mcp gateway: log a call", "run", acc.RunID, "error", err)
				}
			}()
			if !slices.Contains(acc.Tools, params.Name) {
				call.Status, call.Message = "denied", "not allowed by the task"
				return mcpserver.ErrorResult("not_allowed", "The task does not allow the tool "+params.Name+" of "+slug+".", nil), nil
			}
			call.Allowed = true
			taken, err := g.Runs.TakeMCPCall(ctx, acc.RunID, acc.Limit)
			if err != nil {
				call.Status, call.Message = "failed", "Foreman could not count the call"
				return nil, err
			}
			if !taken {
				call.Status, call.Message = "limit", "the run used up its MCP calls"
				msg := "The run used up its MCP call budget."
				if err := g.Runs.StopFor(context.WithoutCancel(ctx), acc.RunID, spec.StateBudgetExceeded, "mcp_calls", msg); err != nil {
					g.Log.Error("mcp gateway: stop a run over budget", "run", acc.RunID, "error", err)
				}
				return mcpserver.ErrorResult("budget_exceeded", msg, nil), nil
			}
			start := time.Now()
			res, err := next(ctx, method, req)
			call.Duration = time.Since(start)
			switch r, _ := res.(*mcp.CallToolResult); {
			case err != nil:
				call.Status, call.Message = "failed", err.Error()
			case r != nil && r.IsError:
				call.Status, call.Message = "error", firstText(r)
			default:
				call.Status = "ok"
			}
			return res, err
		}
	}
}

// firstText is the start of a result's first text block.
func firstText(r *mcp.CallToolResult) string {
	for _, c := range r.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			s := strings.TrimSpace(t.Text)
			if len(s) > 300 {
				s = s[:300] + "…"
			}
			return s
		}
	}
	return ""
}
