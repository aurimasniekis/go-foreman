package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-x/auth/rbac"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/conformance"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/link"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/linktest"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/task"
	"github.com/aurimasniekis/go-foreman/internal/terralink"
)

// manager may change everything the Link manages.
var manager = [][2]string{
	{"tasks", "read"}, {"tasks", "write"}, {"mcp", "read"}, {"mcp", "manage"},
	{"credentials", "read"}, {"credentials", "manage"}, {"settings", "read"}, {"settings", "manage"},
}

func TestTerraLinkConformance(t *testing.T) {
	s := apptest.New(t)
	tok := token(t, s.Admin(), manager...)
	frozen, err := terralink.New(terralink.Services{Store: s.Store, Tasks: s.Tasks, Triggers: s.Triggers, MCP: s.MCP, Credentials: s.Creds, Images: s.Images})
	if err != nil {
		t.Fatal(err)
	}
	// The pool's member, made here so the pool does not depend on the order
	// the suite takes the types in.
	harness(t, s).Create("credential", map[string]any{"name": "conformance", "kind": "api_key", "secret_wo": "sk-ant-api03-conformance-key", "secret_version": 1})
	fixtures := conformance.Fixtures{Resources: map[string]conformance.ResourceFixture{
		// A write-only secret: the suite checks it is never planned, stored
		// or returned.
		"credential": {
			Create: map[string]any{"name": "suite", "kind": "api_key", "secret_wo": "sk-ant-api03-suite-key", "secret_version": 1},
			Update: map[string]any{"name": "suite", "kind": "api_key", "secret_wo": "sk-ant-api03-suite-key-2", "secret_version": 2, "enabled": false},
		},
		"image": {
			Create: map[string]any{"ref": "ghcr.io/acme/agent:1", "name": "Agent"},
			Update: map[string]any{"ref": "ghcr.io/acme/agent:2", "name": "Agent", "description": "Newer"},
		},
		"mcp_server": {
			Create: map[string]any{"slug": "docs", "name": "Docs", "url": "https://docs.example.com/mcp"},
			Update: map[string]any{"slug": "docs", "name": "Docs", "url": "https://docs.example.com/mcp", "enabled": false},
		},
		"pool": {
			Create: map[string]any{"name": "team", "strategy": "priority", "members": []any{map[string]any{"credential": "conformance", "priority": 5}}},
			Update: map[string]any{"name": "team", "strategy": "round_robin", "members": []any{map[string]any{"credential": "conformance"}}},
		},
		"settings": {
			Create: map[string]any{"section": "general", "values": `{"max_runs":4}`},
			Update: map[string]any{"section": "general", "values": `{"max_runs":6,"instructions":"Be brief."}`},
		},
		"task": {
			Create: map[string]any{"slug": "conformance", "spec": `{"name": "Conformance", "prompt": "Say hi."}`},
			Update: map[string]any{"slug": "conformance", "enabled": false, "spec": `{"name": "Conformance", "prompt": "Say hello."}`, "note": "Friendlier"},
		},
		"trigger": {
			Create: map[string]any{"task": "${task.slug}", "name": "Hook", "kind": "webhook", "input": `{"url": "{{ payload.url }}"}`},
			Update: map[string]any{"task": "${task.slug}", "name": "Hook renamed", "kind": "webhook", "input": `{"url": "{{ payload.url }}"}`, "condition": `payload.url != nil`},
		},
	}}
	rep := linktest.Conformance(t, s.Handler(), "", frozen, fixtures, map[string]string{"Authorization": "Bearer " + tok})
	if rep == nil {
		t.Fatal("no report")
	}
	// Every type with a fixture went through its whole lifecycle.
	passed := map[string]bool{}
	for _, r := range rep.Results {
		if r.Status == conformance.Pass {
			passed[r.Name] = true
		}
	}
	for typ := range fixtures.Resources {
		for _, check := range []string{"update returns a conforming state that keeps planned values", "import by identity returns the instance", "read after delete is 404 not_found"} {
			if !passed["resource "+typ+": "+check] {
				t.Errorf("%s: %q did not pass\n%s", typ, check, rep)
			}
		}
	}
}

// post calls a Link operation over HTTP and returns the status and body.
func post(t *testing.T, s *apptest.Server, tok, path, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestTerraLinkPermissions(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	reader := token(t, admin, [2]string{"tasks", "read"})

	// Discovery is open; the rest needs a token.
	resp := s.Anonymous().Do(t.Context(), "GET", "/.well-known/terralink", nil, nil)
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"foreman"`) {
		t.Fatalf("discovery: %d %s", resp.StatusCode, b)
	}
	frozen, err := terralink.New(terralink.Services{Store: s.Store, Tasks: s.Tasks, Triggers: s.Triggers, MCP: s.MCP, Credentials: s.Creds, Images: s.Images})
	if err != nil {
		t.Fatal(err)
	}
	contract, _ := json.Marshal(frozen.Contract())
	create := `{"protocol":"1","contract":` + string(contract) + `,"config":{"slug":"x","spec":"{\"name\":\"X\",\"prompt\":\"Hi.\"}"},` +
		`"planned":{"id":null,"slug":"x","enabled":true,"spec":"{\"name\":\"X\",\"prompt\":\"Hi.\"}","note":null,"revision":null},"unknown_paths":["/id","/revision"]}`
	const path = "/terralink/v1/links/foreman/resources/task/create"

	if code, body := post(t, s, "", path, create); code != http.StatusUnauthorized || !strings.Contains(body, "unauthenticated") {
		t.Fatalf("no token: %d %s", code, body)
	}
	if code, body := post(t, s, reader, path, create); code != http.StatusForbidden || !strings.Contains(body, "permission_denied") || !strings.Contains(body, "tasks:write") {
		t.Fatalf("read-only token: %d %s", code, body)
	}
	if n := len(must(s.Tasks.List(t.Context()))); n != 0 {
		t.Fatalf("a refused create made %d tasks", n)
	}
	writer := token(t, admin, [2]string{"tasks", "read"}, [2]string{"tasks", "write"})
	if code, body := post(t, s, writer, path, create); code != http.StatusOK {
		t.Fatalf("create: %d %s", code, body)
	}
	// What the Link does is audited as the token's owner, as the API's is.
	tk := must(s.Tasks.Get(t.Context(), "x"))
	if tk.CreatedBy != apptest.AdminName {
		t.Fatalf("created by %q", tk.CreatedBy)
	}
	// A field error points at the attribute.
	bad := strings.ReplaceAll(create, `\"prompt\":\"Hi.\"`, `\"prompt\":\"\"`)
	bad = strings.ReplaceAll(bad, `"slug":"x"`, `"slug":"y"`)
	if code, body := post(t, s, writer, path, bad); code != http.StatusBadRequest || !strings.Contains(body, `"/spec"`) {
		t.Fatalf("invalid spec: %d %s", code, body)
	}
}

// harness runs the Link's handlers with every permission.
func harness(t *testing.T, s *apptest.Server) *linktest.Harness {
	t.Helper()
	frozen, err := terralink.New(terralink.Services{
		Store: s.Store, Tasks: s.Tasks, Triggers: s.Triggers, MCP: s.MCP, Credentials: s.Creds, Images: s.Images,
		Allow: func(context.Context, rbac.Permission) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return linktest.New(t, frozen)
}

func TestTerraLinkTask(t *testing.T) {
	s := apptest.New(t)
	h := harness(t, s)
	spec := `{
  "name": "Parse feed",
  "prompt": "Read {{ input.url }}.",
  "input_schema": {"type": "object", "properties": {"url": {"type": "string"}}}
}`
	st := h.Create("task", map[string]any{"slug": "parse-feed", "spec": spec})
	if st.Values["spec"] != spec || fmt.Sprint(st.Values["revision"]) != "1" {
		t.Fatalf("created: %v", st.Values)
	}
	// Refreshing keeps the spec as written, spacing and all: no drift.
	st = h.Read("task", st)
	if st.Values["spec"] != spec {
		t.Fatalf("read changed the spec: %v", st.Values["spec"])
	}
	// A change made in the web app shows as drift.
	tk := must(s.Tasks.Get(t.Context(), "parse-feed"))
	in := tk.Spec
	in.Prompt = "Read {{ input.url }} twice."
	if _, err := s.Tasks.Update(t.Context(), tk.ID, taskInput(tk.Slug, in), nil); err != nil {
		t.Fatal(err)
	}
	st = h.Read("task", st)
	if !strings.Contains(st.Values["spec"].(string), "twice") {
		t.Fatalf("drift not seen: %v", st.Values["spec"])
	}
	// Applying the configuration again puts it back, as revision 3.
	st = h.Update("task", st, map[string]any{"slug": "parse-feed", "spec": spec})
	tk = must(s.Tasks.Get(t.Context(), "parse-feed"))
	if tk.Revision != 3 || strings.Contains(tk.Spec.Prompt, "twice") {
		t.Fatalf("after apply: revision %d, prompt %q", tk.Revision, tk.Spec.Prompt)
	}
	// Import by slug.
	imp := h.Import("task", "parse-feed")
	if imp.Values["id"] != tk.ID || !strings.Contains(imp.Values["spec"].(string), `"prompt":"Read {{ input.url }}."`) {
		t.Fatalf("import: %v", imp.Values)
	}
	// An unknown spec field is refused, not dropped.
	if _, err := h.TryUpdate("task", st, map[string]any{"slug": "parse-feed", "spec": `{"name":"P","prompt":"Hi.","promtp":"typo"}`}); err == nil || !strings.Contains(err.Error(), "promtp") {
		t.Fatalf("unknown field: %v", err)
	}
	// Removed elsewhere: gone from state on the next refresh.
	if err := s.Tasks.Delete(t.Context(), tk.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.TryRead("task", st); !link.IsNotFound(err) {
		t.Fatalf("read of a removed task: %v", err)
	}
}

func TestTerraLinkTriggerSecret(t *testing.T) {
	s := apptest.New(t)
	h := harness(t, s)
	h.Create("image", map[string]any{"ref": "ghcr.io/acme/agent:1", "name": "Agent"})
	h.Create("task", map[string]any{"slug": "feed", "spec": `{"name":"Feed","prompt":"Read {{ input.url }}.","input_schema":{"type":"object","properties":{"url":{"type":"string"}}}}`})
	cfg := map[string]any{"task": "feed", "name": "Hook", "kind": "webhook", "input": `{"url": "{{ payload.url }}"}`}
	st := h.Create("trigger", cfg)
	secret, _ := st.Values["secret"].(string)
	if secret == "" || st.Values["path"] == nil || st.Values["url"] == nil {
		t.Fatalf("created: %v", st.Values)
	}
	// The secret works.
	code, body := deliver(t, s, st.Values["path"].(string), secret)
	if code != http.StatusAccepted {
		t.Fatalf("delivery: %d %s", code, body)
	}
	// Refresh keeps it; it is not shown by Foreman again.
	if st = h.Read("trigger", st); st.Values["secret"] != secret {
		t.Fatal("read lost the secret")
	}
	st = h.Update("trigger", st, map[string]any{"task": "feed", "name": "Hook 2", "kind": "webhook", "input": `{"url":"{{ payload.url }}"}`})
	if st.Values["secret"] != secret || st.Values["input"] != `{"url": "{{ payload.url }}"}` && st.Values["input"] != `{"url":"{{ payload.url }}"}` {
		t.Fatalf("update: %v", st.Values)
	}
	// Raising secret_version replaces it.
	st = h.Update("trigger", st, map[string]any{"task": "feed", "name": "Hook 2", "kind": "webhook", "input": `{"url":"{{ payload.url }}"}`, "secret_version": 2})
	if fresh, _ := st.Values["secret"].(string); fresh == "" || fresh == secret {
		t.Fatalf("not rotated: %v", st.Values["secret"])
	}
	if code, _ := deliver(t, s, st.Values["path"].(string), secret); code != http.StatusUnauthorized {
		t.Fatalf("the old secret still works: %d", code)
	}
}

func TestTerraLinkSchedule(t *testing.T) {
	s := apptest.New(t)
	h := harness(t, s)
	h.Create("task", map[string]any{"slug": "feed", "spec": `{"name":"Feed","prompt":"Hi."}`})
	st := h.Create("trigger", map[string]any{"task": "feed", "name": "Mornings", "kind": "schedule",
		"schedule": map[string]any{"cron": "0 7 * * 1-5", "timezone": "Europe/Vilnius"}})
	sched, _ := st.Values["schedule"].(map[string]any)
	if sched["missed"] != nil || st.Values["secret"] != nil || st.Values["path"] != nil {
		t.Fatalf("created: %v", st.Values)
	}
	st = h.Update("trigger", st, map[string]any{"task": "feed", "name": "Mornings", "kind": "schedule",
		"schedule": map[string]any{"cron": "@daily", "missed": "once"}})
	tr := must(s.Triggers.Get(t.Context(), st.Values["id"].(string)))
	if tr.Schedule.Cron != "@daily" || tr.Schedule.Missed != "once" || tr.Schedule.Timezone != "" || len(tr.Upcoming) == 0 {
		t.Fatalf("stored: %+v", tr.Schedule)
	}
	// A condition is refused on a schedule, and kept on a Pulse trigger.
	if _, err := h.TryUpdate("trigger", st, map[string]any{"task": "feed", "name": "Mornings", "kind": "schedule",
		"schedule": map[string]any{"cron": "@daily"}, "condition": "true"}); err == nil {
		t.Fatal("a schedule with a condition was accepted")
	}
	ps := h.Create("trigger", map[string]any{"task": "feed", "name": "Liked", "kind": "pulse",
		"pulse": map[string]any{"subject": "evt.pulse.state.changed.playhead.liked_count"}, "condition": " event.data.value >= 30 "})
	if ps.Values["condition"] != " event.data.value >= 30 " {
		t.Fatalf("the configuration's form was not kept: %v", ps.Values["condition"])
	}
	if pt := must(s.Triggers.Get(t.Context(), ps.Values["id"].(string))); pt.Condition != "event.data.value >= 30" {
		t.Fatalf("stored: %q", pt.Condition)
	}
	// A block of another kind is refused with the reason.
	if _, err := h.TryUpdate("trigger", st, map[string]any{"task": "feed", "name": "Mornings", "kind": "schedule", "pulse": map[string]any{"subject": "evt.x"}}); err == nil {
		t.Fatal("a schedule without its block was accepted")
	}
}

func deliver(t *testing.T, s *apptest.Server, path, secret string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL+path, strings.NewReader(`{"url":"https://example.com/feed"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestTerraLinkSecrets(t *testing.T) {
	s := apptest.New(t)
	h := harness(t, s)
	// A credential's secret goes to Foreman and stays out of state.
	st := h.Create("credential", map[string]any{"name": "team", "kind": "api_key", "secret_wo": "sk-ant-api03-first-key-0001", "secret_version": 1})
	if _, ok := st.Values["secret_wo"]; ok && st.Values["secret_wo"] != nil {
		t.Fatalf("the secret is in state: %v", st.Values)
	}
	raw, _ := json.Marshal(st.Values)
	if strings.Contains(string(raw), "first-key") {
		t.Fatalf("state holds the secret: %s", raw)
	}
	if st.Values["hint"] != "0001" && !strings.HasSuffix(st.Values["hint"].(string), "0001") {
		t.Fatalf("hint: %v", st.Values["hint"])
	}
	// The same version keeps the stored secret, even with another value.
	st = h.Update("credential", st, map[string]any{"name": "team", "kind": "api_key", "secret_wo": "sk-ant-api03-other-key-0002", "secret_version": 1})
	if !strings.HasSuffix(st.Values["hint"].(string), "0001") {
		t.Fatalf("secret replaced without a new version: %v", st.Values["hint"])
	}
	st = h.Update("credential", st, map[string]any{"name": "team", "kind": "api_key", "secret_wo": "sk-ant-api03-other-key-0002", "secret_version": 2})
	if !strings.HasSuffix(st.Values["hint"].(string), "0002") {
		t.Fatalf("secret not replaced: %v", st.Values["hint"])
	}
	_, secret, err := s.Creds.Open(t.Context(), st.Values["id"].(string))
	if err != nil || secret != "sk-ant-api03-other-key-0002" {
		t.Fatalf("stored secret: %v", err)
	}
	// A credential needs one.
	if _, err := h.TryCreate("credential", map[string]any{"name": "empty", "kind": "api_key"}); err == nil || !strings.Contains(err.Error(), "secret_wo") {
		t.Fatalf("credential without a secret: %v", err)
	}

	// Pulse's credentials cannot be put in values, which state keeps.
	if _, err := h.TryCreate("settings", map[string]any{"section": "pulse", "values": `{"credentials":"x"}`}); err == nil || !strings.Contains(err.Error(), "secret_wo") {
		t.Fatalf("credentials in values: %v", err)
	}
}

func TestTerraLinkSettings(t *testing.T) {
	s := apptest.New(t)
	h := harness(t, s)
	st := h.Create("settings", map[string]any{"section": "containers", "values": `{"image_policy": "registries", "registries": ["ghcr.io/acme/"]}`})
	eff, _ := st.Values["effective"].(string)
	if !strings.Contains(eff, `"memory_mb":4096`) || !strings.Contains(eff, `"image_policy":"registries"`) {
		t.Fatalf("effective: %s", eff)
	}
	if st = h.Read("settings", st); st.Values["values"] != `{"image_policy": "registries", "registries": ["ghcr.io/acme/"]}` {
		t.Fatalf("read changed values: %v", st.Values["values"])
	}
	// A change in the web app shows as drift.
	admin := s.Admin()
	var cur map[string]any
	hdr := admin.Want(http.StatusOK, "GET", "/api/v1/settings/containers", nil, &cur)
	cur["image_policy"] = "any"
	admin.Want(http.StatusOK, "PUT", "/api/v1/settings/containers", cur, nil, http.Header{"If-Match": {hdr.Get("ETag")}})
	st = h.Read("settings", st)
	if !strings.Contains(st.Values["values"].(string), `"image_policy":"any"`) {
		t.Fatalf("drift not seen: %v", st.Values["values"])
	}
	// A value of the wrong section is refused.
	if _, err := h.TryUpdate("settings", st, map[string]any{"section": "containers", "values": `{"max_runs": 3}`}); err == nil || !strings.Contains(err.Error(), "max_runs") {
		t.Fatalf("unknown field: %v", err)
	}
	// Destroying puts the defaults back.
	h.Delete("settings", st)
	hdr = admin.Want(http.StatusOK, "GET", "/api/v1/settings/containers", nil, &cur)
	_ = hdr
	if cur["image_policy"] != "approved" {
		t.Fatalf("after delete: %v", cur["image_policy"])
	}
	// Import of a section never set.
	imp := h.Import("settings", "retention")
	if !strings.Contains(imp.Values["effective"].(string), `"runs_days"`) {
		t.Fatalf("import: %v", imp.Values)
	}
	h.Read("settings", imp)
}

func taskInput(slug string, sp spec.Task) task.Input {
	return task.Input{Slug: slug, Enabled: true, Spec: sp}
}
