package app_test

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// Security regressions: the specification's hard rules, checked across the
// whole API rather than one feature at a time.

// operations reads the served OpenAPI document: every path and its methods.
func operations(t *testing.T, s *apptest.Server) map[string][]string {
	t.Helper()
	res, err := http.Get(s.URL + "/api/v1/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var doc struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
		} `json:"paths"`
	}
	if err := json.NewDecoder(res.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	ops := map[string][]string{}
	for path, methods := range doc.Paths {
		for m := range methods {
			ops[path] = append(ops[path], strings.ToUpper(m))
		}
	}
	if len(ops) < 40 {
		t.Fatalf("only %d paths in the OpenAPI document", len(ops))
	}
	return ops
}

var param = regexp.MustCompile(`\{[^}]+\}`)

// Nobody signed in reaches any operation but the health check, and a
// viewer changes nothing.
func TestEveryOperationIsGuarded(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", map[string]any{"username": "vic", "roles": []string{"viewer"}, "password": "a-long-password-1"}, nil)
	viewer := s.SignIn("vic", "a-long-password-1")
	public := []string{"GET /health"}
	// Previews compute an answer and store nothing.
	reads := []string{"POST /tasks/preview", "POST /triggers/preview-schedule", "POST /triggers/check-condition"}

	for path, methods := range operations(t, s) {
		url := "/api/v1" + param.ReplaceAllString(path, "x")
		for _, m := range methods {
			op := m + " " + path
			var body any
			if m != http.MethodGet && m != http.MethodDelete {
				body = map[string]any{}
			}
			res := s.Anonymous().Do(t.Context(), m, url, body, nil)
			_ = res.Body.Close()
			if slices.Contains(public, op) {
				continue
			}
			if res.StatusCode != http.StatusUnauthorized {
				t.Errorf("anonymous %s: %d, want 401", op, res.StatusCode)
			}
			if m == http.MethodGet || slices.Contains(reads, op) {
				continue
			}
			// A viewer reads; changes are refused before anything is looked up.
			res = viewer.Do(t.Context(), m, url, body, nil)
			_ = res.Body.Close()
			if res.StatusCode != http.StatusForbidden {
				t.Errorf("viewer %s: %d, want 403", op, res.StatusCode)
			}
		}
	}
}

// Runs are fully autonomous: there is no approval queue, approval endpoint
// or permission prompt anywhere in the API.
func TestNoApprovalSurface(t *testing.T) {
	s := apptest.New(t)
	for path := range operations(t, s) {
		for _, word := range []string{"approv", "permission-request", "prompt-response", "confirm"} {
			if strings.Contains(strings.ToLower(path), word) {
				t.Errorf("%s looks like an approval surface", path)
			}
		}
	}
}

// Stored secrets never come back: not from any endpoint, not in the logs,
// and not readable in the database or run files.
func TestSecretsStayHidden(t *testing.T) {
	up, _ := upstream(t)
	ns, user := natsServer(t)
	r := newRig(t, nil)
	admin := r.admin
	creds := user("foreman")
	seed := regexp.MustCompile(`SU[A-Z2-7]{50,}`).FindString(creds)
	if seed == "" {
		t.Fatal("no seed in the creds file")
	}

	var mcp struct{ ID string }
	admin.Want(http.StatusCreated, "POST", "/api/v1/mcp-servers", map[string]any{
		"slug": "docs", "name": "Docs", "url": up.URL, "enabled": true, "allow_private": true,
		"headers": map[string]string{"Authorization": upstreamSecret},
	}, &mcp)
	h := admin.Want(http.StatusOK, "GET", "/api/v1/settings/pulse", nil, nil)
	admin.Want(http.StatusOK, "PUT", "/api/v1/settings/pulse", map[string]any{"enabled": true, "url": ns.ClientURL(), "publish": true, "subject": "evt.foreman", "credentials": creds}, nil, http.Header{"If-Match": {h.Get("ETag")}})
	var hook struct {
		Trigger struct{ ID string }
		Secret  string
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/parse-feed/triggers", map[string]any{"name": "feed", "kind": "webhook", "enabled": true, "input": map[string]any{"url": "{{ payload.url }}"}}, &hook)
	var agent struct {
		ID    string
		Token string
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/agents", map[string]any{"name": "spare", "max_runs": 1, "enabled": true}, &agent)
	run := r.start(t)
	a := r.sync(t)[0]
	if _, err := r.agent.Finish(t.Context(), a.AttemptID, spec.Outcome{State: spec.StateFailed, Code: "x", Message: "stopped"}); err != nil {
		t.Fatal(err)
	}
	var creds2 struct{ Items []struct{ ID string } }
	admin.Want(http.StatusOK, "GET", "/api/v1/credentials", nil, &creds2)

	secrets := map[string]string{
		"provider key": providerKey, "MCP header": upstreamSecret, "Pulse seed": seed,
		"webhook secret": hook.Secret, "agent token": agent.Token, "first agent token": r.agent.Token,
		"administrator password": apptest.AdminPassword,
	}
	look := func(where string, b []byte) {
		for name, secret := range secrets {
			if secret != "" && bytes.Contains(b, []byte(secret)) {
				t.Errorf("the %s is in %s", name, where)
			}
		}
	}

	// Every list and settings page, and the details of what was made.
	paths := []string{
		"/api/v1/credentials/" + creds2.Items[0].ID, "/api/v1/mcp-servers/" + mcp.ID, "/api/v1/triggers/" + hook.Trigger.ID,
		"/api/v1/triggers/" + hook.Trigger.ID + "/deliveries", "/api/v1/agents/" + agent.ID, "/api/v1/runs/" + run.ID,
		"/api/v1/runs/" + run.ID + "/events", "/api/v1/tasks/parse-feed", "/api/v1/tasks/parse-feed/revisions",
		"/api/v1/audit-events?limit=200", "/api/v1/auth/me", "/api/v1/auth/sessions", "/metrics",
	}
	for path, methods := range operations(t, r.s) {
		if slices.Contains(methods, http.MethodGet) && !strings.Contains(path, "{") {
			paths = append(paths, "/api/v1"+path)
		}
	}
	for _, p := range paths {
		res := admin.Do(t.Context(), http.MethodGet, p, nil, nil)
		b, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil || res.StatusCode != http.StatusOK {
			t.Errorf("GET %s: %d %v", p, res.StatusCode, err)
		}
		look("GET "+p, b)
	}
	look("the server log", []byte(r.s.Logs()))

	// At rest: the database, its journal and the run files; not the master key.
	dir := r.s.Config().Data.Dir
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == "master.key" {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		look(strings.TrimPrefix(path, dir), b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The web app runs under a strict content security policy and cannot be framed.
func TestWebAppHeaders(t *testing.T) {
	s := apptest.New(t)
	for _, path := range []string{"/", "/runs", "/api/v1/version"} {
		res := s.Anonymous().Do(t.Context(), http.MethodGet, path, nil, nil)
		_ = res.Body.Close()
		h := res.Header
		csp := h.Get("Content-Security-Policy")
		if path != "/api/v1/version" {
			for _, want := range []string{"default-src 'self'", "object-src 'none'", "frame-ancestors 'none'", "base-uri 'none'"} {
				if !strings.Contains(csp, want) {
					t.Errorf("%s: CSP %q lacks %q", path, csp, want)
				}
			}
			if script := regexp.MustCompile(`script-src[^;]*`).FindString(csp); strings.Contains(script, "unsafe-inline") || strings.Contains(script, "'unsafe-eval'") {
				t.Errorf("%s: %s", path, script)
			}
			if h.Get("X-Frame-Options") != "DENY" {
				t.Errorf("%s: X-Frame-Options %q", path, h.Get("X-Frame-Options"))
			}
		}
		if h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: X-Content-Type-Options %q", path, h.Get("X-Content-Type-Options"))
		}
	}
}
