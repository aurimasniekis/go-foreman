package app_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/credentials"
)

// Runs using a credential and what the provider says about it do not make an
// open edit stale; another change does.
func TestCredentialEditAfterUse(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	admin.Want(http.StatusCreated, "POST", "/api/v1/images", map[string]any{"ref": "foreman-claude:dev", "name": "Claude Code", "default": true}, nil)
	change := func(maxRuns int) map[string]any {
		return map[string]any{"name": "main", "kind": "oauth_token", "enabled": true, "max_runs": maxRuns}
	}
	create := change(0)
	create["secret"] = "sk-ant-oat01-main-token"
	var cred credentials.Credential
	admin.Want(http.StatusCreated, "POST", "/api/v1/credentials", create, &cred)
	var created struct{ Token string }
	admin.Want(http.StatusCreated, "POST", "/api/v1/agents", map[string]any{"name": "docker-1", "max_runs": 2, "enabled": true}, &created)
	agent := &agentapi.Client{Base: s.URL, Token: created.Token, HTTP: http.DefaultClient}
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks", map[string]any{"slug": "hello", "enabled": true,
		"spec": map[string]any{"name": "Hello", "prompt": "Say hello."}}, nil)

	path := "/api/v1/credentials/" + cred.ID
	etag := func() http.Header {
		t.Helper()
		return http.Header{"If-Match": {admin.Want(http.StatusOK, "GET", path, nil, nil).Get("ETag")}}
	}
	report := func(health string, until time.Time) {
		t.Helper()
		if err := s.Creds.Report(t.Context(), cred.ID, health, "", until); err != nil {
			t.Fatal(err)
		}
	}

	// A run is assigned the credential, which moves last_used_at.
	opened := etag()
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/hello/runs", map[string]any{}, nil)
	res, err := agent.Sync(t.Context(), agentapi.SyncRequest{Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Attempts) != 1 {
		t.Fatalf("the run was not assigned: %+v", res)
	}
	admin.Want(http.StatusOK, "PUT", path, change(1), nil, opened)

	// The provider's answers move health and cooldown_until.
	opened = etag()
	report(credentials.HealthCooldown, time.Now().Add(time.Hour))
	admin.Want(http.StatusOK, "PUT", path, change(2), nil, opened)
	opened = etag()
	report(credentials.HealthRejected, time.Time{})
	admin.Want(http.StatusOK, "PUT", path, change(3), nil, opened)

	// A cooldown that ends changes what is read without any write.
	report(credentials.HealthCooldown, time.Now().Add(500*time.Millisecond))
	opened = etag()
	time.Sleep(600 * time.Millisecond)
	admin.Want(http.StatusOK, "PUT", path, change(4), nil, opened)

	// Someone else's change is still refused, a new secret with the same hint too.
	opened = etag()
	time.Sleep(2 * time.Millisecond) // updated_at has millisecond precision
	replaced := change(4)
	replaced["secret"] = "sk-ant-oat01-other-token"
	admin.Want(http.StatusOK, "PUT", path, replaced, nil, opened)
	admin.Want(http.StatusPreconditionFailed, "PUT", path, change(5), nil, opened)
}
