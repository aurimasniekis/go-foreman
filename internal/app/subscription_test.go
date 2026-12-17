package app_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/runs"
)

// A subscription token goes to the run, which may reach only the provider
// with it; its usage comes from the runner, and the API never shows it.
func TestSubscriptionToken(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	const token = "sk-ant-oat01-subscription-token-for-the-test"
	admin.Want(http.StatusCreated, "POST", "/api/v1/images", map[string]any{"ref": "foreman-claude:dev", "name": "Claude Code", "default": true}, nil)
	var cred map[string]any
	admin.Want(http.StatusCreated, "POST", "/api/v1/credentials", map[string]any{"name": "max plan", "kind": "oauth_token", "secret": token, "enabled": true}, &cred)
	var created struct{ Token string }
	admin.Want(http.StatusCreated, "POST", "/api/v1/agents", map[string]any{"name": "docker-1", "max_runs": 1, "enabled": true}, &created)
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks", map[string]any{"slug": "hello", "enabled": true, "spec": map[string]any{"name": "Hello", "prompt": "Say hello."}}, nil)
	var run runs.Run
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/hello/runs", map[string]any{}, &run)

	agent := &agentapi.Client{Base: s.URL, Token: created.Token, HTTP: http.DefaultClient}
	res, err := agent.Sync(t.Context(), agentapi.SyncRequest{Version: "test"})
	if err != nil || len(res.Attempts) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	a := res.Attempts[0]
	if a.Secrets.OAuthToken != token || !slices.Contains(a.Egress, "api.anthropic.com") || !strings.HasPrefix(a.Secrets.Token, "frt_") {
		t.Fatalf("the assignment: oauth %q, egress %v", a.Secrets.OAuthToken, a.Egress)
	}

	// The broker does not see this traffic: the runner's count is the run's.
	usage := event.Usage{Models: map[string]event.Tokens{"claude-sonnet-4-5": {Input: 2000, Output: 100}}}
	b, _ := json.Marshal(usage)
	if _, err := agent.Events(t.Context(), a.AttemptID, []event.Event{{V: event.Version, Seq: 1, Type: event.TypeUsage, Source: event.SourceRuntime, Payload: b}}); err != nil {
		t.Fatal(err)
	}
	var d runs.Detail
	admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+run.ID, nil, &d)
	if d.Tokens != 2100 {
		t.Fatalf("tokens: %+v", d.Run)
	}
	// Later reports are totals so far: the Usage page counts only what is new.
	usage.Models["claude-sonnet-4-5"] = event.Tokens{Input: 3000, Output: 150, CacheRead: 500}
	b, _ = json.Marshal(usage)
	if _, err := agent.Events(t.Context(), a.AttemptID, []event.Event{{V: event.Version, Seq: 2, Type: event.TypeUsage, Source: event.SourceRuntime, Payload: b}}); err != nil {
		t.Fatal(err)
	}
	var u runs.UsageReport
	admin.Want(http.StatusOK, "GET", "/api/v1/usage?range=24h&group=credential", nil, &u)
	if len(u.Groups) != 1 || u.Groups[0].Name != "max plan" || u.Totals.Input != 3000 || u.Totals.Output != 150 || u.Totals.CacheRead != 500 || u.Totals.Requests != 0 || u.Totals.Runs != 1 {
		t.Fatalf("usage: %+v", u)
	}

	// The token is never shown again.
	for _, path := range []string{"/api/v1/credentials", "/api/v1/credentials/" + cred["id"].(string), "/api/v1/runs/" + run.ID, "/api/v1/runs/" + run.ID + "/events"} {
		var raw json.RawMessage
		admin.Want(http.StatusOK, "GET", path, nil, &raw)
		if strings.Contains(string(raw), token) {
			t.Errorf("%s shows the token", path)
		}
	}
}
