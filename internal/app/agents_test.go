package app_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/agents"
	"github.com/aurimasniekis/go-foreman/internal/apptest"
)

// An agent syncing does not make an open edit stale; another change does.
func TestAgentEditAfterSync(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	var created agents.Created
	admin.Want(http.StatusCreated, "POST", "/api/v1/agents", map[string]any{"name": "docker-1", "max_runs": 2, "enabled": true}, &created)
	client := &agentapi.Client{Base: s.URL, Token: created.Token, HTTP: http.DefaultClient}
	sync := func(version string) {
		t.Helper()
		if _, err := client.Sync(t.Context(), agentapi.SyncRequest{Version: version}); err != nil {
			t.Fatal(err)
		}
	}
	path := "/api/v1/agents/" + created.ID
	etag := func() http.Header {
		t.Helper()
		return http.Header{"If-Match": {admin.Want(http.StatusOK, "GET", path, nil, nil).Get("ETag")}}
	}
	change := func(maxRuns int) map[string]any {
		return map[string]any{"name": "docker-1", "max_runs": maxRuns, "enabled": true}
	}

	// The first sync, and a later one that only moves last_seen_at.
	opened := etag()
	sync("1.0.0")
	admin.Want(http.StatusOK, "PUT", path, change(3), nil, opened)
	opened = etag()
	time.Sleep(2 * time.Millisecond) // last_seen_at has millisecond precision
	sync("1.0.1")
	admin.Want(http.StatusOK, "PUT", path, change(4), nil, opened)

	// Someone else's change is still refused.
	opened = etag()
	time.Sleep(2 * time.Millisecond)
	admin.Want(http.StatusOK, "PUT", path, change(5), nil, opened)
	admin.Want(http.StatusPreconditionFailed, "PUT", path, change(6), nil, opened)
}
