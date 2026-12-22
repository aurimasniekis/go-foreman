package app_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/mcpservers"
)

// Reading a server's tools again does not make an open edit stale; another
// change does.
func TestMCPServerEditAfterRefresh(t *testing.T) {
	up, _ := upstream(t)
	admin := apptest.New(t).Admin()
	change := func(name string) map[string]any {
		return map[string]any{"slug": "docs", "name": name, "url": up.URL, "enabled": true, "allow_private": true}
	}
	var srv mcpservers.Server
	admin.Want(http.StatusCreated, "POST", "/api/v1/mcp-servers", change("Docs"), &srv)
	path := "/api/v1/mcp-servers/" + srv.ID
	etag := func() http.Header {
		t.Helper()
		return http.Header{"If-Match": {admin.Want(http.StatusOK, "GET", path, nil, nil).Get("ETag")}}
	}
	refresh := func() {
		t.Helper()
		time.Sleep(2 * time.Millisecond) // checked_at has millisecond precision
		admin.Want(http.StatusOK, "POST", path+"/refresh", nil, nil)
	}

	// A check that moves checked_at, then one that also sets last_error.
	opened := etag()
	refresh()
	admin.Want(http.StatusOK, "PUT", path, change("Documentation"), nil, opened)
	opened = etag()
	up.Close()
	refresh()
	admin.Want(http.StatusOK, "PUT", path, change("Manuals"), nil, opened)

	// Someone else's change is still refused.
	opened = etag()
	time.Sleep(2 * time.Millisecond) // updated_at has millisecond precision
	admin.Want(http.StatusOK, "PUT", path, change("Guides"), nil, opened)
	admin.Want(http.StatusPreconditionFailed, "PUT", path, change("Notes"), nil, opened)
}
