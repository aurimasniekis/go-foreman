package app_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auditchain"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/linktest"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/protocol"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/mcpservers"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/store"
	"github.com/aurimasniekis/go-foreman/internal/terralink"
)

// A change is stored only while its caller may make it. These tests take the
// access away after the server has let a request in and before it writes.

// lockout takes an account's access away, and gives it back.
type lockout struct {
	name       string
	lock, undo []string // statements with the account's ID as their parameter
	status     int
}

var (
	signedOut = lockout{"signed out", []string{`UPDATE auth_sessions SET revoked_at = 1 WHERE user_id = ?`},
		[]string{`UPDATE auth_sessions SET revoked_at = 0 WHERE user_id = ?`}, http.StatusUnauthorized}
	revoked = lockout{"token revoked", []string{`UPDATE auth_api_tokens SET revoked_at = 1 WHERE owner_id = ?`},
		[]string{`UPDATE auth_api_tokens SET revoked_at = 0 WHERE owner_id = ?`}, http.StatusUnauthorized}
	disabled = lockout{"disabled", []string{`UPDATE users SET disabled = 1 WHERE id = ?`},
		[]string{`UPDATE users SET disabled = 0 WHERE id = ?`}, http.StatusUnauthorized}
	demoted = lockout{"demoted", []string{`UPDATE user_roles SET role = 'viewer' WHERE user_id = ?`},
		[]string{`UPDATE user_roles SET role = 'admin' WHERE user_id = ?`}, http.StatusForbidden}
)

// colleague is a second administrator, who signs in and has an API token.
type colleague struct {
	id             string
	browser, token *apptest.Client
}

func newColleague(t *testing.T, s *apptest.Server) colleague {
	t.Helper()
	const password = "a-long-password-1"
	u, err := s.Users.Create(t.Context(), identity.UserInput{Username: "eve", Roles: []rbac.Role{identity.RoleAdmin}, Password: password})
	if err != nil {
		t.Fatal(err)
	}
	p := colleague{id: u.ID, browser: s.SignIn("eve", password)}
	p.token = s.WithToken(token(t, p.browser, [2]string{"*", "*"}))
	// The first use of a token is written down; get that out of the way.
	p.token.Want(http.StatusOK, "GET", "/api/v1/version", nil, nil)
	return p
}

// answer is what a request got.
type answer struct {
	status int
	body   string
}

// rows reads everything the database holds, by table, except the audit log.
func rows(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}) (map[string]string, error) {
	list, err := q.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name NOT LIKE 'audit_%'`)
	names, err := store.Collect(list, err, func(r *sql.Rows) (string, error) { var v string; return v, r.Scan(&v) })
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, name := range names {
		list, err := q.QueryContext(ctx, `SELECT * FROM "`+name+`"`)
		if err != nil {
			return nil, err
		}
		cols, err := list.Columns()
		if err != nil {
			return nil, err
		}
		all, err := store.Collect(list, nil, func(r *sql.Rows) (string, error) {
			row, into := make([]any, len(cols)), make([]any, len(cols))
			for i := range row {
				into[i] = &row[i]
			}
			err := r.Scan(into...)
			return fmt.Sprint(row), err
		})
		if err != nil {
			return nil, err
		}
		out[name] = strings.Join(all, "\n")
	}
	return out, nil
}

func changedTables(before, after map[string]string) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(before)) {
		if before[name] != after[name] {
			out = append(out, name)
		}
	}
	return out
}

// newest returns the audit log's entries after seq, oldest first.
func newest(t *testing.T, s *apptest.Server, seq int64) []auditchain.Record {
	t.Helper()
	page, err := s.Store.Chain.List(t.Context(), auditchain.ListOptions{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	var out []auditchain.Record
	for _, r := range slices.Backward(page.Records) {
		if r.Seq > seq {
			out = append(out, r)
		}
	}
	return out
}

func lastSeq(t *testing.T, s *apptest.Server) int64 {
	t.Helper()
	if all := newest(t, s, 0); len(all) > 0 {
		return all[len(all)-1].Seq
	}
	return 0
}

// refused sends a change that waits for the database while l happens, and
// checks that it is refused, stores nothing and leaves one denied entry.
func refused(t *testing.T, s *apptest.Server, userID string, l lockout, send func() answer) {
	t.Helper()
	entries := lockedOut(t, s, userID, l, send)
	if len(entries) != 1 || entries[0].Event.Outcome != audit.OutcomeDenied || entries[0].Event.Actor.ID != userID {
		t.Errorf("audit entries: %+v, want one denied", entries)
	}
}

// lockedOut sends a change that waits for the database while l happens, checks
// that it is answered with l's status and stores nothing, and returns what the
// audit log has of it.
func lockedOut(t *testing.T, s *apptest.Server, userID string, l lockout, send func() answer) []auditchain.Record {
	t.Helper()
	ctx, seq := t.Context(), lastSeq(t, s)
	got := make(chan answer, 1)
	var before map[string]string
	var early *answer
	err := s.Store.DB.Tx(ctx, "test.lockout", func(tx *sqlitedb.Tx) error {
		go func() { got <- send() }()
		// The request was let in once it waits to write.
		for deadline := time.Now().Add(20 * time.Second); s.Store.WriterQueue() == 0; time.Sleep(time.Millisecond) {
			select {
			case a := <-got:
				early = &a
				return nil
			default:
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("the request neither wrote nor ended")
			}
		}
		for _, q := range l.lock {
			if _, err := tx.ExecContext(ctx, q, userID); err != nil {
				return err
			}
		}
		var err error
		before, err = rows(ctx, tx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if early != nil {
		t.Fatalf("answered %d before it wrote anything: %s", early.status, early.body)
	}
	a := <-got
	after, err := rows(ctx, s.Store.Read())
	if err != nil {
		t.Fatal(err)
	}
	if a.status != l.status {
		t.Errorf("answered %d, want %d: %s", a.status, l.status, a.body)
	}
	if diff := changedTables(before, after); len(diff) > 0 {
		t.Errorf("stored something in %v", diff)
	}
	entries := newest(t, s, seq)
	err = s.Store.DB.Tx(ctx, "test.undo", func(tx *sqlitedb.Tx) error {
		for _, q := range l.undo {
			if _, err := tx.ExecContext(ctx, q, userID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// request is one operation's example.
type request struct {
	path string
	body any
	// version is the resource an If-Match header names.
	version string
}

// ifMatch reads the version the request is based on.
func (q request) ifMatch(t *testing.T, c *apptest.Client) http.Header {
	t.Helper()
	if q.version == "" {
		return nil
	}
	return http.Header{"If-Match": {c.Want(http.StatusOK, "GET", "/api/v1"+q.version, nil, nil).Get("ETag")}}
}

func (q request) send(t *testing.T, c *apptest.Client, method string, h http.Header) answer {
	res := c.Do(t.Context(), method, "/api/v1"+q.path, q.body, h)
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return answer{res.StatusCode, string(b)}
}

// changes makes one of everything and returns an example of every operation
// that changes something.
func changes(t *testing.T) (*rig, map[string]request) {
	t.Helper()
	r := newRig(t, keepingTask(""))
	admin := r.admin
	r.runOnce(t, spec.StateSucceeded, map[string][]byte{spec.StateMemory: stateArchive(t, map[string]string{"MEMORY.md": "- one\n"})})
	run := r.start(t).ID
	create := func(path string, body any) string {
		t.Helper()
		var made struct {
			ID      string
			Trigger struct{ ID string }
		}
		admin.Want(http.StatusCreated, "POST", "/api/v1"+path, body, &made)
		return made.ID + made.Trigger.ID
	}
	// Nothing listens there, so reading its tools fails at once.
	server := map[string]any{"slug": "docs", "name": "Docs", "url": "http://127.0.0.1:1/mcp", "enabled": true, "allow_private": true}
	hook := map[string]any{"name": "Hook", "kind": "webhook", "enabled": true}
	key := func(name string) map[string]any {
		return map[string]any{"name": name, "kind": "api_key", "secret": "sk-ant-api03-example-key", "enabled": true}
	}
	pool := func(name string) map[string]any {
		return map[string]any{"name": name, "strategy": "priority", "members": []any{}}
	}
	image := func(name string) map[string]any {
		return map[string]any{"ref": "ghcr.io/acme/" + name + ":1", "name": name}
	}
	agent := func(name string) map[string]any { return map[string]any{"name": name, "max_runs": 1, "enabled": true} }
	price := map[string]any{"input": "1", "output": "2"}
	renamed := func(body map[string]any, field, value string) map[string]any {
		body = maps.Clone(body)
		body[field] = value
		return body
	}

	user := "/users/" + create("/users", newUser("target", "viewer"))
	img := "/images/" + create("/images", image("one"))
	ag := "/agents/" + create("/agents", agent("one"))
	cred := "/credentials/" + create("/credentials", key("one"))
	pl := "/pools/" + create("/pools", pool("one"))
	mcp := "/mcp-servers/" + create("/mcp-servers", server)
	trg := "/triggers/" + create("/tasks/parse-feed/triggers", hook)
	admin.Want(http.StatusOK, "PUT", "/api/v1/prices/some-model", price, nil)

	const task = "/tasks/parse-feed"
	out := map[string]request{
		"POST /users":                       {path: "/users", body: newUser("another", "admin")},
		"PUT /users/{id}":                   {path: user, body: map[string]any{"username": "target", "roles": []string{"admin"}}, version: user},
		"DELETE /users/{id}":                {path: user},
		"POST /users/{id}/reset-two-factor": {path: user + "/reset-two-factor"},

		"POST /tasks":          {path: "/tasks", body: taskBody("another", "Hi.")},
		"PUT /tasks/{task}":    {path: task, body: map[string]any{"slug": "parse-feed", "enabled": true, "spec": keepingTask("always")}, version: task},
		"DELETE /tasks/{task}": {path: task},
		"POST /tasks/{task}/revisions/{revision}/restore":            {path: task + "/revisions/1/restore", version: task},
		"POST /tasks/{task}/state/{kind}/versions/{version}/restore": {path: task + "/state/memory/versions/1/restore"},
		"DELETE /tasks/{task}/state/{kind}":                          {path: task + "/state/memory"},
		"POST /tasks/{task}/runs":                                    {path: task + "/runs", body: map[string]any{"input": map[string]any{"url": "https://example.com"}}},
		"POST /runs":                                                 {path: "/runs", body: map[string]any{"spec": map[string]any{"name": "Once", "prompt": "Hi."}}},
		"POST /runs/{run}/cancel":                                    {path: "/runs/" + run + "/cancel"},
		"POST /runs/{run}/rerun":                                     {path: "/runs/" + run + "/rerun"},

		"POST /tasks/{task}/triggers":       {path: task + "/triggers", body: hook},
		"PUT /triggers/{id}":                {path: trg, body: renamed(hook, "name", "Renamed"), version: trg},
		"POST /triggers/{id}/rotate-secret": {path: trg + "/rotate-secret"},
		"DELETE /triggers/{id}":             {path: trg},

		"POST /images":        {path: "/images", body: image("two")},
		"PUT /images/{id}":    {path: img, body: image("three"), version: img},
		"DELETE /images/{id}": {path: img},

		"POST /agents":                   {path: "/agents", body: agent("two")},
		"PUT /agents/{id}":               {path: ag, body: agent("three"), version: ag},
		"POST /agents/{id}/rotate-token": {path: ag + "/rotate-token"},
		"DELETE /agents/{id}":            {path: ag},

		"POST /credentials":        {path: "/credentials", body: key("two")},
		"PUT /credentials/{id}":    {path: cred, body: key("three"), version: cred},
		"DELETE /credentials/{id}": {path: cred},
		"POST /pools":              {path: "/pools", body: pool("two")},
		"PUT /pools/{id}":          {path: pl, body: pool("three"), version: pl},
		"DELETE /pools/{id}":       {path: pl},

		"PUT /prices/{model}":    {path: "/prices/some-model", body: map[string]any{"input": "3", "output": "4"}},
		"DELETE /prices/{model}": {path: "/prices/some-model"},

		"POST /mcp-servers":              {path: "/mcp-servers", body: renamed(server, "slug", "more")},
		"PUT /mcp-servers/{id}":          {path: mcp, body: renamed(server, "name", "Manuals"), version: mcp},
		"POST /mcp-servers/{id}/refresh": {path: mcp + "/refresh"},
		"DELETE /mcp-servers/{id}":       {path: mcp},
	}
	for _, section := range []string{"general", "containers", "runs", "retention", "pulse"} {
		path := "/settings/" + section
		var cur map[string]any
		admin.Want(http.StatusOK, "GET", "/api/v1"+path, nil, &cur)
		out["PUT "+path] = request{path: path, body: cur, version: path}
	}
	return r, out
}

// The OpenAPI document says which operations there are, so a new one needs an
// example here before this test passes again.
func TestEveryChangeChecksItsCaller(t *testing.T) {
	r, examples := changes(t)
	eve := newColleague(t, r.s)
	// These compute an answer and store nothing.
	reads := map[string]request{
		"POST /tasks/preview":             {path: "/tasks/preview", body: map[string]any{"spec": map[string]any{"name": "X", "prompt": "Hi."}}},
		"POST /triggers/preview-schedule": {path: "/triggers/preview-schedule", body: map[string]any{"cron": "@daily"}},
		"POST /triggers/check-condition":  {path: "/triggers/check-condition", body: map[string]any{"kind": "webhook", "condition": "true", "data": map[string]any{}}},
		"POST /audit-events/verify":       {path: "/audit-events/verify"},
	}
	seen := map[string]bool{}
	for path, methods := range operations(t, r.s) {
		for _, method := range methods {
			if method == http.MethodGet || method == http.MethodHead {
				continue
			}
			op := method + " " + path
			seen[op] = true
			t.Run(op, func(t *testing.T) {
				if q, ok := reads[op]; ok {
					seq, before := lastSeq(t, r.s), must(rows(t.Context(), r.s.Store.Read()))
					if a := q.send(t, eve.browser, method, nil); a.status != http.StatusOK {
						t.Errorf("answered %d: %s", a.status, a.body)
					}
					if diff := changedTables(before, must(rows(t.Context(), r.s.Store.Read()))); len(diff) > 0 || len(newest(t, r.s, seq)) > 0 {
						t.Errorf("it stores something in %v; it needs an example in changes", diff)
					}
					return
				}
				q, ok := examples[op]
				if !ok {
					t.Fatal("no example of this operation in changes")
				}
				for _, l := range []lockout{signedOut, disabled, demoted, revoked} {
					t.Run(l.name, func(t *testing.T) {
						c := eve.browser
						if l.name == revoked.name {
							c = eve.token
						}
						h := q.ifMatch(t, c)
						refused(t, r.s, eve.id, l, func() answer { return q.send(t, c, method, h) })
					})
				}
			})
		}
	}
	for _, m := range []map[string]request{examples, reads} {
		for op := range m {
			if !seen[op] {
				t.Errorf("%s is not in the OpenAPI document", op)
			}
		}
	}
}

// Every resource type of the Link is created, updated and deleted only while
// the token's owner may do it.
func TestEveryTerraLinkChangeChecksItsCaller(t *testing.T) {
	s := apptest.New(t)
	eve := newColleague(t, s)
	h := harness(t, s)
	h.Create("task", map[string]any{"slug": "feed", "spec": `{"name":"Feed","prompt":"Hi."}`})
	configs := map[string][2]map[string]any{ // before and after an update
		"credential": {{"name": "team", "kind": "api_key", "secret_wo": "sk-ant-api03-one", "secret_version": 1}, {"name": "team", "kind": "api_key", "secret_wo": "sk-ant-api03-two", "secret_version": 2}},
		"image":      {{"ref": "ghcr.io/acme/agent:1", "name": "Agent"}, {"ref": "ghcr.io/acme/agent:2", "name": "Agent"}},
		"mcp_server": {{"slug": "docs", "name": "Docs", "url": "https://docs.example.com/mcp"}, {"slug": "docs", "name": "Manuals", "url": "https://docs.example.com/mcp"}},
		"pool":       {{"name": "main", "strategy": "priority"}, {"name": "main", "strategy": "round_robin"}},
		"settings":   {{"section": "general", "values": `{"max_runs":4}`}, {"section": "general", "values": `{"max_runs":6}`}},
		"task":       {{"slug": "x", "spec": `{"name":"X","prompt":"Hi."}`}, {"slug": "x", "spec": `{"name":"X","prompt":"Hello."}`}},
		"trigger":    {{"task": "feed", "name": "Hook", "kind": "webhook"}, {"task": "feed", "name": "Hook 2", "kind": "webhook"}},
	}
	frozen, err := terralink.New(terralink.Services{Store: s.Store, Tasks: s.Tasks, Triggers: s.Triggers, MCP: s.MCP, Credentials: s.Creds, Images: s.Images})
	if err != nil {
		t.Fatal(err)
	}
	raw := func(v map[string]any) json.RawMessage { return must(json.Marshal(v)) }
	for _, typ := range frozen.ResourceTypes() {
		cfg, ok := configs[typ]
		if !ok {
			t.Errorf("no example of a %s", typ)
			continue
		}
		var prior *linktest.State
		request := func(op string) protocol.ResourceRequest {
			q := protocol.ResourceRequest{Protocol: protocol.Version, Contract: frozen.Contract(), RequestID: "test"}
			switch op {
			case protocol.OpCreate:
				planned, unknown := h.Plan(typ, cfg[0], nil)
				q.Config, q.Planned, q.UnknownPaths = raw(cfg[0]), raw(planned), unknown
			case protocol.OpUpdate:
				planned, unknown := h.Plan(typ, cfg[1], prior)
				q.Config, q.Planned, q.UnknownPaths = raw(cfg[1]), raw(planned), unknown
				q.Prior, q.Private = raw(prior.Values), prior.Private
			case protocol.OpDelete:
				q.Prior, q.Private = raw(prior.Values), prior.Private
			}
			return q
		}
		for _, op := range []string{protocol.OpCreate, protocol.OpUpdate, protocol.OpDelete} {
			if op == protocol.OpUpdate {
				prior = h.Create(typ, cfg[0])
			}
			for _, l := range []lockout{revoked, disabled, demoted} {
				t.Run(typ+" "+op+" "+l.name, func(t *testing.T) {
					refused(t, s, eve.id, l, func() answer {
						res := eve.token.Do(t.Context(), "POST", "/terralink/v1/links/foreman/resources/"+typ+"/"+op, request(op), nil)
						defer func() { _ = res.Body.Close() }()
						b, _ := io.ReadAll(res.Body)
						return answer{res.StatusCode, string(b)}
					})
				})
			}
		}
	}
}

// A user's own API token is created and revoked only while their session is
// live and their account enabled.
func TestOwnTokenChangesCheckTheSession(t *testing.T) {
	s := apptest.New(t)
	eve := newColleague(t, s)
	var tokens []struct{ ID string }
	eve.browser.Want(http.StatusOK, "GET", "/api/v1/auth/tokens", nil, &tokens)
	for _, c := range []struct {
		action, method string
		q              request
		status         int
	}{
		{"token.issue", "POST", request{path: "/auth/tokens", body: map[string]any{"name": "ci"}}, http.StatusCreated},
		{"token.revoke", "DELETE", request{path: "/auth/tokens/" + tokens[0].ID}, http.StatusNoContent},
	} {
		for _, l := range []lockout{signedOut, disabled} {
			t.Run(c.action+" "+l.name, func(t *testing.T) {
				entries := lockedOut(t, s, eve.id, l, func() answer { return c.q.send(t, eve.browser, c.method, nil) })
				if len(entries) != 1 || entries[0].Event.Action != c.action || entries[0].Event.Outcome != audit.OutcomeFailure ||
					entries[0].Event.Reason != "account_changed" || entries[0].Event.Actor.ID != eve.id {
					t.Errorf("audit entries: %+v, want the refusal", entries)
				}
			})
		}
		t.Run(c.action+" with a live session", func(t *testing.T) {
			if a := c.q.send(t, eve.browser, c.method, nil); a.status != c.status {
				t.Errorf("answered %d, want %d: %s", a.status, c.status, a.body)
			}
		})
	}
}

// body runs before when the server begins to read it.
type body struct {
	io.Reader
	before func()
}

func (b *body) Read(p []byte) (int, error) {
	once := b.before
	b.before = nil
	if once != nil {
		once()
	}
	return b.Reader.Read(p)
}

// The same, as it happens: an administrator locks someone out who is still
// sending a request.
func TestLockoutWhileTheBodyArrives(t *testing.T) {
	s := apptest.New(t)
	eve, admin := newColleague(t, s), s.Admin()
	set := func(role string, off bool) {
		t.Helper()
		path := "/api/v1/users/" + eve.id
		etag := admin.Want(http.StatusOK, "GET", path, nil, nil).Get("ETag")
		admin.Want(http.StatusOK, "PUT", path, map[string]any{"username": "eve", "roles": []string{role}, "disabled": off}, nil, http.Header{"If-Match": {etag}})
	}
	var tokens []struct{ ID string }
	eve.browser.Want(http.StatusOK, "GET", "/api/v1/auth/tokens", nil, &tokens)
	for _, c := range []struct {
		name   string
		as     *apptest.Client
		lock   func()
		status int
	}{
		{"demoted", eve.browser, func() { set("viewer", false) }, http.StatusForbidden},
		{"disabled", eve.token, func() { set("admin", true) }, http.StatusUnauthorized},
		{"token revoked", eve.token, func() {
			s.SignIn("eve", "a-long-password-1").Want(http.StatusNoContent, "DELETE", "/api/v1/auth/tokens/"+tokens[0].ID, nil, nil)
		}, http.StatusUnauthorized},
	} {
		set("admin", false)
		// With this header the client waits to be asked for the body, which
		// the server does once it has let the request in.
		h := http.Header{"Content-Type": {"application/json"}, "Expect": {"100-continue"}}
		res := c.as.Send(t.Context(), "POST", "/api/v1/users", &body{strings.NewReader(`{"username":"mallory","roles":["admin"]}`), c.lock}, h)
		b, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != c.status {
			t.Errorf("%s: %d, want %d: %s", c.name, res.StatusCode, c.status, b)
		}
		page, err := s.Store.Chain.List(t.Context(), auditchain.ListOptions{Action: "user.create", Outcome: audit.OutcomeDenied, Limit: 1})
		if err != nil || len(page.Records) != 1 {
			t.Errorf("%s: %d denied entries, %v", c.name, len(page.Records), err)
		}
	}
	for _, u := range must(s.Users.List(t.Context())) {
		if u.Username == "mallory" {
			t.Error("the user was stored")
		}
	}
}

// What Foreman records about a stored change does not depend on the caller,
// who may lose access right after it.
func TestFollowUpsOfAStoredChange(t *testing.T) {
	r := newRig(t, map[string]any{"concurrency": map[string]any{"overlap": "replace"}})
	stored := r.s.Store.Permissions
	// after runs one request whose caller is locked out after its change.
	after := func(status int, method, path string, body, out any, h ...http.Header) {
		t.Helper()
		calls := 0
		r.s.Store.Permissions = func(ctx context.Context, q store.RowReader, userID string) ([]rbac.Permission, bool, error) {
			if calls++; calls > 1 {
				return nil, false, nil
			}
			return stored(ctx, q, userID)
		}
		r.admin.Want(status, method, path, body, out, h...)
		r.s.Store.Permissions = stored
		if calls != 1 {
			t.Errorf("%s %s: the caller was checked %d times", method, path, calls)
		}
	}
	events := func(id string) string {
		t.Helper()
		var page runs.EventPage
		r.admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+id+"/events", nil, &page)
		var types []string
		for _, e := range page.Items {
			types = append(types, string(e.Type))
		}
		return strings.Join(types, " ")
	}
	start := func() runs.Run {
		t.Helper()
		var run runs.Run
		after(http.StatusCreated, "POST", "/api/v1/tasks/parse-feed/runs", map[string]any{"input": map[string]any{"url": "https://example.com"}}, &run)
		return run
	}
	const state = string(event.TypeRunState)

	first := start()
	if got := events(first.ID); got != state {
		t.Errorf("events of a started run: %q", got)
	}
	second := start()
	if got := events(first.ID); got != state+" "+state {
		t.Errorf("events of a replaced run: %q", got)
	}
	after(http.StatusOK, "POST", "/api/v1/runs/"+second.ID+"/cancel", nil, nil)
	if got := events(second.ID); got != state+" "+state {
		t.Errorf("events of a cancelled run: %q", got)
	}

	up, _ := upstream(t)
	server := map[string]any{"slug": "docs", "name": "Docs", "url": up.URL, "enabled": true, "allow_private": true}
	var made mcpservers.Server
	after(http.StatusCreated, "POST", "/api/v1/mcp-servers", server, &made)
	if len(made.Tools) != 2 || made.LastError != "" {
		t.Errorf("tools of a new server: %+v", made)
	}
	path := "/api/v1/mcp-servers/" + made.ID
	etag := r.admin.Want(http.StatusOK, "GET", path, nil, nil).Get("ETag")
	time.Sleep(2 * time.Millisecond) // checked_at has millisecond precision
	server["name"] = "Manuals"
	var saved mcpservers.Server
	after(http.StatusOK, "PUT", path, server, &saved, http.Header{"If-Match": {etag}})
	if saved.Name != "Manuals" || len(saved.Tools) != 2 || !saved.CheckedAt.After(*made.CheckedAt) {
		t.Errorf("a changed server: %+v", saved)
	}
}
