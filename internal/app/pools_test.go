package app_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/credentials"
	"github.com/aurimasniekis/go-foreman/internal/runs"
)

// Pools decide which credential a run takes: by priority, in turn, skipping
// one that cools down; a pool in use cannot be removed.
func TestPools(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	admin.Want(http.StatusCreated, "POST", "/api/v1/images", map[string]any{"ref": "foreman-claude:dev", "name": "Claude Code", "default": true}, nil)
	ids := map[string]string{}
	for _, name := range []string{"first", "second", "outside"} {
		var c credentials.Credential
		admin.Want(http.StatusCreated, "POST", "/api/v1/credentials", map[string]any{"name": name, "kind": "oauth_token", "secret": "sk-ant-oat01-" + name + "-token", "enabled": true}, &c)
		ids[name] = c.ID
	}
	var pool credentials.Pool
	admin.Want(http.StatusUnprocessableEntity, "POST", "/api/v1/pools", map[string]any{"name": "main", "strategy": "priority", "members": []map[string]any{{"credential": "nobody"}}}, nil)
	admin.Want(http.StatusCreated, "POST", "/api/v1/pools", map[string]any{"name": "main", "strategy": "priority",
		"members": []map[string]any{{"credential": "second", "priority": 1}, {"credential": ids["first"], "priority": 10}}}, &pool)
	if len(pool.Members) != 2 || pool.Members[0].Name != "first" {
		t.Fatalf("%+v", pool)
	}
	var created struct{ Token string }
	admin.Want(http.StatusCreated, "POST", "/api/v1/agents", map[string]any{"name": "docker-1", "max_runs": 10, "enabled": true}, &created)
	agent := &agentapi.Client{Base: s.URL, Token: created.Token, HTTP: http.DefaultClient}
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks", map[string]any{"slug": "hello", "enabled": true,
		"spec": map[string]any{"name": "Hello", "prompt": "Say hello.", "runtime": map[string]any{"pool": pool.ID}, "concurrency": map[string]any{"overlap": "parallel"}}}, nil)

	// next starts a run and returns the token its attempt was given.
	next := func() string {
		t.Helper()
		var run runs.Run
		admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/hello/runs", map[string]any{}, &run)
		res, err := agent.Sync(t.Context(), agentapi.SyncRequest{Version: "test"})
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range res.Attempts {
			if a.RunID == run.ID {
				return a.Secrets.OAuthToken
			}
		}
		t.Fatalf("run %s was not assigned: %+v", run.ID, res)
		return ""
	}
	if got := next(); got != "sk-ant-oat01-first-token" {
		t.Fatalf("priority: %q", got)
	}
	if got := next(); got != "sk-ant-oat01-first-token" {
		t.Fatalf("priority again: %q", got)
	}
	if err := s.Creds.Report(t.Context(), ids["first"], credentials.HealthCooldown, "wait", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := next(); got != "sk-ant-oat01-second-token" {
		t.Fatalf("cooldown: %q", got)
	}

	// A change of health does not change the version an edit is based on.
	h := admin.Want(http.StatusOK, "GET", "/api/v1/pools/"+pool.ID, nil, nil)
	if err := s.Creds.Report(t.Context(), ids["first"], credentials.HealthOK, "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	admin.Want(http.StatusOK, "PUT", "/api/v1/pools/"+pool.ID, map[string]any{"name": "main", "strategy": "round_robin",
		"members": []map[string]any{{"credential": "first"}, {"credential": "second"}}}, &pool, http.Header{"If-Match": {h.Get("ETag")}})
	a, b := next(), next()
	if a == b || (a != "sk-ant-oat01-first-token" && a != "sk-ant-oat01-second-token") {
		t.Fatalf("round robin: %q then %q", a, b)
	}

	admin.Want(http.StatusConflict, "DELETE", "/api/v1/pools/"+pool.ID, nil, nil)
	// A credential a task names is kept too.
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks", map[string]any{"slug": "pinned", "enabled": true,
		"spec": map[string]any{"name": "Pinned", "prompt": "Hi.", "runtime": map[string]any{"credential": ids["outside"]}}}, nil)
	admin.Want(http.StatusConflict, "DELETE", "/api/v1/credentials/"+ids["outside"], nil, nil)
	var p credentials.Pool
	admin.Want(http.StatusOK, "GET", "/api/v1/pools/main", nil, &p)
	if len(p.Tasks) != 1 || p.Tasks[0] != "hello" {
		t.Fatalf("tasks: %v", p.Tasks)
	}

	// The default pool serves tasks that name none; only one is default.
	var other credentials.Pool
	admin.Want(http.StatusCreated, "POST", "/api/v1/pools", map[string]any{"name": "spare", "strategy": "round_robin", "default": true,
		"members": []map[string]any{{"credential": "outside"}}}, &other)
	admin.Want(http.StatusCreated, "POST", "/api/v1/pools", map[string]any{"name": "spare2", "strategy": "round_robin", "default": true, "members": []map[string]any{}}, nil)
	admin.Want(http.StatusOK, "GET", "/api/v1/pools/spare", nil, &other)
	if other.Default {
		t.Fatal("two default pools")
	}
	admin.Want(http.StatusNoContent, "DELETE", "/api/v1/pools/spare", nil, nil)
}

// Stored prices replace the list prices and price new usage.
func TestPrices(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	var list struct{ Items []runs.ModelPrice }
	admin.Want(http.StatusOK, "GET", "/api/v1/prices", nil, &list)
	if len(list.Items) == 0 || list.Items[0].Custom {
		t.Fatalf("%+v", list.Items)
	}
	admin.Want(http.StatusUnprocessableEntity, "PUT", "/api/v1/prices/claude-sonnet-4-6", map[string]any{"input": "three", "output": "15", "cache_read": "", "cache_write": "", "cache_write_1h": ""}, nil)
	var p runs.ModelPrice
	admin.Want(http.StatusOK, "PUT", "/api/v1/prices/claude-sonnet-4-6", map[string]any{"input": "2.5", "output": "12", "cache_read": "0.25", "cache_write": "3", "cache_write_1h": "5"}, &p)
	if !p.Custom || !p.ListPrice || p.Input != "2.5" {
		t.Fatalf("%+v", p)
	}
	got, ok, err := runs.Price(t.Context(), s.Store.Read(), "claude-sonnet-4-6")
	if err != nil || !ok || got.Output != "12" {
		t.Fatalf("%+v %v %v", got, ok, err)
	}
	admin.Want(http.StatusNoContent, "DELETE", "/api/v1/prices/claude-sonnet-4-6", nil, nil)
	admin.Want(http.StatusNotFound, "DELETE", "/api/v1/prices/claude-sonnet-4-6", nil, nil)
	got, _, _ = runs.Price(t.Context(), s.Store.Read(), "claude-sonnet-4-6")
	if got.Output != "15" {
		t.Fatalf("list price: %+v", got)
	}
}
