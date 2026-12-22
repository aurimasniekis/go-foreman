package app_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/mcpservers"
)

// Reading a server's tools again does not make an open edit stale; another
// change does, even one that only sets a new value for a header.
func TestMCPServerEditAfterRefresh(t *testing.T) {
	up, upSrv, _ := upstreamServer(t)
	admin := apptest.New(t).Admin()
	change := func(name string) map[string]any {
		return map[string]any{"slug": "docs", "name": name, "url": up.URL, "enabled": true, "allow_private": true}
	}
	withHeader := func(body map[string]any, value string) map[string]any {
		body["headers"] = map[string]string{"Authorization": value}
		return body
	}
	var created mcpservers.Server
	admin.Want(http.StatusCreated, "POST", "/api/v1/mcp-servers", withHeader(change("Docs"), "Bearer one"), &created)
	path := "/api/v1/mcp-servers/" + created.ID
	etag := func() http.Header {
		t.Helper()
		return http.Header{"If-Match": {admin.Want(http.StatusOK, "GET", path, nil, nil).Get("ETag")}}
	}
	refresh := func() {
		t.Helper()
		time.Sleep(2 * time.Millisecond) // checked_at has millisecond precision
		admin.Want(http.StatusOK, "POST", path+"/refresh", nil, nil)
	}
	addTool := func(name string) {
		mcp.AddTool(upSrv, &mcp.Tool{Name: name, Description: "Its pages."}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{}, nil, nil
		})
	}

	// The server offers another tool, which a check reads. Then a check that
	// also sets last_error, after the upstream is gone.
	opened := etag()
	addTool("list_pages")
	refresh()
	var read mcpservers.Server
	admin.Want(http.StatusOK, "GET", path, nil, &read)
	if len(read.Tools) != 3 {
		t.Fatalf("the check read %d tools, want 3", len(read.Tools))
	}
	admin.Want(http.StatusOK, "PUT", path, change("Documentation"), nil, opened)
	opened = etag()
	up.Close()
	refresh()
	admin.Want(http.StatusOK, "PUT", path, change("Manuals"), nil, opened)

	// Someone else's change is still refused, when it only sets another value
	// for the same header: the name and every other field are unchanged.
	headed := func(value string) map[string]any { return withHeader(change("Manuals"), value) }
	opened = etag()
	time.Sleep(2 * time.Millisecond) // updated_at has millisecond precision
	admin.Want(http.StatusOK, "PUT", path, headed("Bearer two"), nil, opened)
	admin.Want(http.StatusPreconditionFailed, "PUT", path, headed("Bearer three"), nil, opened)
}
