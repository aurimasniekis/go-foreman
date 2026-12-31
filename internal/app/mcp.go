package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aurimasniekis/go-foreman/internal/gateway"
	"github.com/aurimasniekis/go-foreman/internal/httpapi"
)

// MCPPath is where the admin MCP server is served.
const MCPPath = "/mcp"

const mcpInstructions = `Foreman runs autonomous AI agents in Docker containers. These tools are its HTTP API, called with your API token: you can do exactly what the token's owner may do, nothing more.

Tasks describe the work (prompt, input schema, container, tools, result, limits); every change makes a new revision. Runs are named task-slug/number; start one with start_run, or work that needs no task with start_one_off_run (its runs are named one_off/number), and follow it with get_task_run or list_run_events. Execution agents take runs from the queue; credentials are the AI provider keys runs use, and their secrets are never returned.`

// mcpHandler serves every API operation as an MCP tool over streamable
// HTTP. A call runs through api, the API's own handler, with the caller's API
// token: permissions, validation and audit are the API's.
func (a *App) mcpHandler(api http.Handler, version string) (http.Handler, error) {
	doc, err := json.Marshal(a.API.OpenAPI())
	if err != nil {
		return nil, err
	}
	tools, err := mcpserver.FromOpenAPI(doc)
	if err != nil {
		return nil, fmt.Errorf("mcp tools: %w", err)
	}
	srv, err := mcpserver.New(&mcp.Implementation{Name: "foreman", Title: "Foreman", Version: version}, tools,
		mcpserver.InProcess(api, mcpserver.WithPathPrefix(httpapi.Prefix)),
		mcpserver.WithInstructions(mcpInstructions),
		mcpserver.WithLogger(a.log),
		// Each caller sees the tools its token may use.
		mcpserver.WithToolFilter(func(ctx context.Context, t mcpserver.Tool) bool {
			p, ok := webapi.PrincipalFrom(ctx)
			if !ok {
				return false
			}
			if t.Permission == "" {
				return true
			}
			object, action, ok := strings.Cut(t.Permission, ":")
			return ok && p.Can(rbac.Permission{Object: object, Action: action})
		}),
	)
	if err != nil {
		return nil, err
	}
	srv.MCP().AddReceivingMiddleware(gateway.EndListens)
	h := srv.Handler(mcpserver.HandlerOptions{
		Realm: "foreman",
		Authenticate: func(r *http.Request) bool {
			p, ok := webapi.PrincipalFrom(r.Context())
			return ok && !p.Limited
		},
	})
	// The audit log says the call came through MCP.
	via := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := audit.MetaFrom(r.Context())
		m.Via = "mcp"
		h.ServeHTTP(w, r.WithContext(audit.WithMeta(r.Context(), m)))
	})
	// Only API tokens: a browser session cannot call tools.
	return a.auth.Bearer()(via), nil
}
