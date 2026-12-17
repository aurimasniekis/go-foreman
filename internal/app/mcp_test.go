package app_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
)

// bearer adds an API token to every request of an MCP client.
type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func connect(t *testing.T, s *apptest.Server, token string) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: s.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{token}}, DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func token(t *testing.T, c *apptest.Client, perms ...[2]string) string {
	t.Helper()
	list := []map[string]string{}
	for _, p := range perms {
		list = append(list, map[string]string{"object": p[0], "action": p[1]})
	}
	var issued struct{ Token string }
	c.Want(http.StatusCreated, "POST", "/api/v1/auth/tokens", map[string]any{"name": "mcp", "permissions": list}, &issued)
	return issued.Token
}

func names(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, tool := range res.Tools {
		out = append(out, tool.Name)
	}
	return out
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args any) (map[string]any, bool) {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.StructuredContent)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m, res.IsError
}

// The admin MCP server is the API: the token decides which tools exist and
// what they may do, and writes are audited as the token's owner.
func TestMCP(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	full := connect(t, s, token(t, admin, [2]string{"*", "*"}))
	all := names(t, full)
	for _, want := range []string{"create_task", "start_run", "list_runs", "cancel_run", "create_credential", "list_agents", "get_version"} {
		if !slices.Contains(all, want) {
			t.Errorf("no tool %s in %v", want, all)
		}
	}

	task := map[string]any{"slug": "hello", "enabled": true, "spec": map[string]any{"name": "Hello", "prompt": "Say hello."}}
	if out, isErr := call(t, full, "create_task", map[string]any{"body": task}); isErr || out["slug"] != "hello" {
		t.Fatalf("create_task: %v", out)
	}
	// The API's validation answers through the tool.
	if out, isErr := call(t, full, "create_task", map[string]any{"body": task}); !isErr || !strings.Contains(string(must(json.Marshal(out))), "already_exists") {
		t.Errorf("a duplicate slug: %v", out)
	}
	var audit struct {
		Items []struct {
			Actor struct{ Name, Via string }
			Meta  struct{ Via string }
		}
	}
	admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action=task.create", nil, &audit)
	if len(audit.Items) != 1 || audit.Items[0].Actor.Name != "admin" || !strings.HasPrefix(audit.Items[0].Actor.Via, "token ") || audit.Items[0].Meta.Via != "mcp" {
		t.Errorf("the tool's write in the audit log: %+v", audit.Items)
	}

	reader := connect(t, s, token(t, admin, [2]string{"tasks", "read"}))
	some := names(t, reader)
	if !slices.Contains(some, "list_tasks") || slices.Contains(some, "create_task") || slices.Contains(some, "list_users") {
		t.Errorf("a read-only token sees %v", some)
	}
	// A hidden tool is not callable either.
	if res, err := reader.CallTool(t.Context(), &mcp.CallToolParams{Name: "delete_task", Arguments: map[string]any{"task": "hello"}}); err == nil && !res.IsError {
		t.Error("a read-only token deleted a task")
	}

	// Without a token there is no MCP.
	res, err := http.Post(s.URL+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized || !strings.Contains(res.Header.Get("WWW-Authenticate"), "Bearer") {
		t.Errorf("anonymous: %d %v", res.StatusCode, res.Header)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
