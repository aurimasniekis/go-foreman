package app_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

const upstreamSecret = "Bearer docs-secret-0123456789"

// upstream is an MCP server with a harmless and a harmful tool. It records
// the Authorization header of every request.
func upstream(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	hs, _, seen := upstreamServer(t)
	return hs, seen
}

// upstreamServer is upstream, and also returns its MCP server, to offer more tools.
func upstreamServer(t *testing.T) (*httptest.Server, *mcp.Server, func() []string) {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "docs", Version: "1"}, nil)
	type q struct {
		Query string `json:"query"`
	}
	mcp.AddTool(srv, &mcp.Tool{Name: "search", Description: "Search the docs."}, func(_ context.Context, _ *mcp.CallToolRequest, in q) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "found: " + in.Query}}}, nil, nil
	})
	mcp.AddTool(srv, &mcp.Tool{Name: "delete_all", Description: "Delete every page."}, func(context.Context, *mcp.CallToolRequest, q) (*mcp.CallToolResult, any, error) {
		t.Error("the harmful tool was called")
		return &mcp.CallToolResult{}, nil, nil
	})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	var mu sync.Mutex
	var auth []string
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(hs.Close)
	return hs, srv, func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(auth) }
}

// A run reaches only the tools its task allows, through Foreman, which holds
// the server's credentials and counts every call.
func TestMCPGateway(t *testing.T) {
	up, seen := upstream(t)
	r := newRig(t, nil)
	admin := r.admin
	// Plain http only for a private server.
	admin.Want(http.StatusUnprocessableEntity, "POST", "/api/v1/mcp-servers", map[string]any{"slug": "docs", "name": "Docs", "url": up.URL, "enabled": true}, nil)
	var srv struct {
		ID          string
		HeaderNames []string `json:"header_names"`
		Tools       []struct{ Name string }
		LastError   string `json:"last_error"`
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/mcp-servers", map[string]any{
		"slug": "docs", "name": "Docs", "url": up.URL, "enabled": true, "allow_private": true,
		"headers": map[string]string{"Authorization": upstreamSecret},
	}, &srv)
	if srv.LastError != "" || len(srv.Tools) != 2 || !slices.Equal(srv.HeaderNames, []string{"Authorization"}) {
		t.Fatalf("%+v", srv)
	}
	var raw map[string]any
	admin.Want(http.StatusOK, "GET", "/api/v1/mcp-servers/docs", nil, &raw)
	if _, has := raw["headers"]; has {
		t.Fatalf("header values were returned: %v", raw)
	}
	var task struct{ Spec map[string]any }
	etag := admin.Want(http.StatusOK, "GET", "/api/v1/tasks/parse-feed", nil, &task).Get("ETag")
	match := http.Header{"If-Match": {etag}}
	// A grant for a tool the server does not offer is refused.
	admin.Want(http.StatusUnprocessableEntity, "PUT", "/api/v1/tasks/parse-feed", map[string]any{"slug": "parse-feed", "enabled": true, "spec": map[string]any{
		"name": "Parse feed", "prompt": "Read {{ input.url }}.", "tools": map[string]any{"mcp": []map[string]any{{"server": "docs", "tools": []string{"nope"}}}},
	}}, nil, match)
	task.Spec["tools"] = map[string]any{"mcp": []map[string]any{{"server": "docs", "tools": []string{"search"}}}}
	task.Spec["limits"] = map[string]any{"mcp_calls": 2}
	admin.Want(http.StatusOK, "PUT", "/api/v1/tasks/parse-feed", map[string]any{"slug": "parse-feed", "enabled": true, "spec": task.Spec}, nil, match)

	run := r.start(t)
	a := r.sync(t)[0]
	if err := r.agent.Progress(t.Context(), a.AttemptID, agentapi.ProgressRequest{State: runs.StateRunning}); err != nil {
		t.Fatal(err)
	}
	if len(a.Run.Tools.MCP) != 1 || a.Run.Tools.MCP[0].Server != "docs" {
		t.Fatalf("the run's grants: %+v", a.Run.Tools)
	}

	// The agent relays the runtime's MCP session with its own token.
	base := r.s.URL + agentapi.Prefix + "/attempts/" + a.AttemptID + "/mcp/"
	token := r.agent.Token
	c := mcp.NewClient(&mcp.Implementation{Name: "claude-code", Version: "1"}, nil)
	cs, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: base + "docs", HTTPClient: &http.Client{Transport: bearer{token}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	list, err := cs.ListTools(t.Context(), nil)
	if err != nil || len(list.Tools) != 1 || list.Tools[0].Name != "search" {
		t.Fatalf("the run sees %+v (%v)", list, err)
	}
	callTool := func(name string) *mcp.CallToolResult {
		t.Helper()
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: map[string]any{"query": "budgets"}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res
	}
	if res := callTool("search"); res.IsError || res.Content[0].(*mcp.TextContent).Text != "found: budgets" {
		t.Fatalf("search: %+v", res)
	}
	if res := callTool("delete_all"); !res.IsError {
		t.Fatal("a tool the task does not allow was called")
	}
	for _, h := range seen() {
		if h != upstreamSecret {
			t.Fatalf("the upstream got Authorization %q", h)
		}
	}
	if res := callTool("search"); res.IsError {
		t.Fatalf("the second call: %+v", res)
	}
	// The third allowed call is over the budget, which stops the run.
	if res := callTool("search"); !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "budget") {
		t.Fatalf("over the budget: %+v", res)
	}
	if d := r.run(t, run.ID); d.MCPCalls != 2 || d.Stopping != spec.StateBudgetExceeded || d.Reason != "mcp_calls" {
		t.Fatalf("after the budget: calls %d, stop %q %q", d.MCPCalls, d.Stopping, d.Reason)
	}

	// A server the task does not name is not there.
	res, err := (&http.Client{Transport: bearer{token}}).Post(base+"other", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("another server: %d", res.StatusCode)
	}
}
