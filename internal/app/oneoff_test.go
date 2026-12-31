package app_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auditchain"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/task"
)

func (r *rig) startOneOff(t *testing.T, def map[string]any) runs.Run {
	t.Helper()
	var run runs.Run
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/runs", map[string]any{"spec": def}, &run)
	return run
}

func (r *rig) finish(t *testing.T, a runs.Assignment) {
	t.Helper()
	if _, err := r.agent.Finish(t.Context(), a.AttemptID, spec.Outcome{State: spec.StateSucceeded}); err != nil {
		t.Fatal(err)
	}
}

// count runs a query that counts.
func (r *rig) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := r.s.Store.Read().QueryRowContext(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// putSettings changes fields of a settings section.
func (r *rig) putSettings(t *testing.T, section string, change map[string]any) {
	t.Helper()
	var cur map[string]any
	path := "/api/v1/settings/" + section
	etag := r.admin.Want(http.StatusOK, "GET", path, nil, &cur).Get("ETag")
	for k, v := range change {
		cur[k] = v
	}
	r.admin.Want(http.StatusOK, "PUT", path, cur, nil, http.Header{"If-Match": {etag}})
}

// A one-off run is a run like any other, without a task: agents get it, and it
// is found, repeated, counted and removed like the others.
func TestOneOffRun(t *testing.T) {
	r := newRig(t, nil)
	ctx := t.Context()
	// Every task's workspace is kept, but not a one-off run's.
	r.putSettings(t, "retention", map[string]any{"keep_workspace": true})
	def := map[string]any{
		"name": "Compare changelogs", "prompt": "Read run {{ run.number }} of {{ task.slug }}.", "instructions": "Be brief.",
		"container": map[string]any{"env": map[string]any{"MARK": "env-marker"}, "network": map[string]any{"policy": "allowlist", "hosts": []string{"example.com"}}},
		"tools":     map[string]any{"builtin": []string{"Read"}}, "result": map[string]any{"type": "none"}, "labels": map[string]any{"team": "docs"},
	}
	run := r.startOneOff(t, def)
	if run.State != runs.StateQueued || !run.OneOff || run.Name != "one_off/1" || run.TaskSlug != "one_off" || run.TaskID != task.OneOffID ||
		run.TaskName != "Compare changelogs" || run.Revision != 0 || run.Trigger.Kind != "manual" || run.CreatedBy != "admin" {
		t.Fatalf("%+v", run)
	}
	second := r.startOneOff(t, def)
	as := r.sync(t)
	if len(as) != 2 || as[0].RunID != run.ID || as[1].RunID != second.ID {
		t.Fatalf("the agent got %+v, want both", as)
	}
	if a := as[0]; a.Run.Prompt != "Read run 1 of one_off." || !strings.Contains(a.Run.Harness, "Be brief.") || a.KeepWorkspace || len(a.State) > 0 ||
		a.Run.Container.Env["MARK"] != "env-marker" || len(a.Egress) != 1 {
		t.Errorf("%+v", a)
	}

	// The definition is kept as it was given.
	d := r.run(t, run.ID)
	if d.Definition == nil || d.Definition.Prompt != def["prompt"] || d.Definition.Labels["team"] != "docs" || d.Definition.Concurrency != (spec.Concurrency{}) ||
		d.Policy.Retention.KeepWorkspace || d.Policy.Concurrency != (spec.Concurrency{Overlap: spec.OverlapParallel}) {
		t.Fatalf("%+v %+v", d.Definition, d.Policy)
	}
	plain := r.start(t)
	if o := r.run(t, plain.ID); o.OneOff || o.Definition != nil || !o.Policy.Retention.KeepWorkspace {
		t.Errorf("a task's run: %+v %+v", o.Run, o.Policy)
	}

	// Found by number and by filter, by slug and by ID.
	for _, key := range []string{"one_off", task.OneOffID} {
		var by runs.Detail
		r.admin.Want(http.StatusOK, "GET", "/api/v1/tasks/"+key+"/runs/2", nil, &by)
		var page runs.Page
		r.admin.Want(http.StatusOK, "GET", "/api/v1/runs?task="+key, nil, &page)
		if by.ID != second.ID || by.Definition == nil || len(page.Items) != 2 || page.Items[0].ID != second.ID || !page.Items[1].OneOff {
			t.Errorf("by %s: %+v %+v", key, by.Run, page.Items)
		}
	}
	var page runs.Page
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs?task=parse-feed", nil, &page)
	if len(page.Items) != 1 || page.Items[0].ID != plain.ID {
		t.Errorf("runs of the task: %+v", page.Items)
	}

	// Again, from the definition.
	var again runs.Run
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/runs/"+run.ID+"/rerun", nil, &again)
	if again.RerunOf != run.ID || again.Trigger.Kind != "rerun" || again.Trigger.ID != run.ID || again.Name != "one_off/3" || !again.OneOff {
		t.Errorf("%+v", again)
	}
	if g := r.run(t, again.ID); !reflect.DeepEqual(g.Definition, d.Definition) || g.Spec.Prompt != "Read run 3 of one_off." {
		t.Errorf("%+v", g)
	}

	// Usage is under one name, also when retention has removed the run.
	if _, err := r.s.Runs.AddUsage(ctx, run.ID, "claude-opus-4-8", event.Tokens{Input: 100}); err != nil {
		t.Fatal(err)
	}
	usage := func() {
		t.Helper()
		var u runs.UsageReport
		r.admin.Want(http.StatusOK, "GET", "/api/v1/usage?group=task&task="+task.OneOffID, nil, &u)
		if len(u.Groups) != 1 || u.Groups[0].Name != "One-off runs" || u.Groups[0].Deleted || u.Groups[0].Tokens != 100 ||
			len(u.Filters) != 1 || u.Filters[0].Name != "One-off runs" || u.Filters[0].Deleted {
			t.Errorf("%+v %+v", u.Groups, u.Filters)
		}
	}
	usage()
	r.finish(t, as[0])
	if n, err := r.s.Runs.Retain(ctx, time.Now().Add(400*24*time.Hour), 365); err != nil || n.Runs != 1 {
		t.Fatalf("%+v %v", n, err)
	}
	r.admin.Want(http.StatusNotFound, "GET", "/api/v1/runs/"+run.ID, nil, nil)
	r.admin.Want(http.StatusNotFound, "POST", "/api/v1/runs/"+run.ID+"/rerun", nil, nil)
	if n := r.count(t, `SELECT COUNT(*) FROM runs WHERE id = ?`, run.ID); n != 0 {
		t.Errorf("%d rows of the removed run", n)
	}
	usage()
}

// A run without a name is called after its prompt.
func TestOneOffName(t *testing.T) {
	r := newRig(t, nil)
	for prompt, want := range map[string]string{
		"\n  \n  List the changes.  \nThen stop.": "List the changes.",
		strings.Repeat("ž", 100):                  strings.Repeat("ž", 80),
	} {
		run := r.startOneOff(t, map[string]any{"name": "  ", "prompt": prompt})
		if run.TaskName != want {
			t.Errorf("called %q, want %q", run.TaskName, want)
		}
	}
}

// What a one-off run cannot have is refused on its field, not dropped.
func TestOneOffRefusals(t *testing.T) {
	r := newRig(t, nil)
	body := func(k string, v any) map[string]any {
		return map[string]any{"spec": map[string]any{"name": "Once", "prompt": "Hi.", k: v}}
	}
	beside := func(k string, v any) map[string]any {
		b := body("name", "Once")
		b[k] = v
		return b
	}
	for _, c := range []struct {
		field string
		body  map[string]any
	}{
		{"spec.persistence", body("persistence", map[string]any{"memory": true})},
		{"spec.persistence", body("persistence", map[string]any{"storage": true, "storage_mb": 5})},
		{"spec.persistence", body("persistence", map[string]any{"save": "always"})},
		{"spec.retention.keep_workspace", body("retention", map[string]any{"keep_workspace": true})},
		{"spec.retention.workspace_days", body("retention", map[string]any{"workspace_days": 3})},
		{"spec.concurrency", body("concurrency", map[string]any{"overlap": "parallel"})},
		{"spec.concurrency", body("concurrency", map[string]any{"max_runs": 1})},
		{"spec.input_schema", body("input_schema", map[string]any{"type": "object"})},
		{"slug", beside("slug", "x")},
		{"enabled", beside("enabled", true)},
		{"note", beside("note", "x")},
		{"triggers", beside("triggers", []any{})},
		{"input", beside("input", map[string]any{})},
		// The checks of a task.
		{"spec.prompt", body("prompt", " ")},
		{"spec.prompt", body("prompt", "{{ input.url }}")},
		{"spec.container.image", body("container", map[string]any{"image": "ghcr.io/acme/other:1"})},
		{"spec.container.network.policy", body("container", map[string]any{"network": map[string]any{"policy": "full"}})},
		{"spec.container.env", body("container", map[string]any{"env": map[string]any{"PATH": "/x"}})},
		{"spec.runtime.credential", body("runtime", map[string]any{"credential": "crd_none"})},
		{"spec.runtime.pool", body("runtime", map[string]any{"pool": "pol_none"})},
		{"spec.placement.agents", body("placement", map[string]any{"agents": []string{"agt_none"}})},
		{"spec.tools.mcp.0", body("tools", map[string]any{"mcp": []any{map[string]any{"server": "none", "tools": []string{"x"}}}})},
	} {
		var p struct {
			Errors []struct{ Field string }
		}
		r.admin.Want(http.StatusUnprocessableEntity, "POST", "/api/v1/runs", c.body, &p)
		if len(p.Errors) != 1 || strings.TrimPrefix(p.Errors[0].Field, "body.") != c.field {
			t.Errorf("%s: refused on %+v", c.field, p.Errors)
		}
	}
	if n := r.count(t, `SELECT COUNT(*) FROM runs`); n != 0 {
		t.Errorf("%d runs were stored", n)
	}

	// A definition is checked again when it runs again.
	var img struct{ ID string }
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/images", map[string]any{"ref": "ghcr.io/acme/tool:1", "name": "Tool"}, &img)
	run := r.startOneOff(t, map[string]any{"name": "Once", "prompt": "Hi.", "container": map[string]any{"image": "ghcr.io/acme/tool:1"}})
	r.admin.Want(http.StatusNoContent, "DELETE", "/api/v1/images/"+img.ID, nil, nil)
	var p struct {
		Errors []struct{ Field string }
	}
	r.admin.Want(http.StatusUnprocessableEntity, "POST", "/api/v1/runs/"+run.ID+"/rerun", nil, &p)
	if len(p.Errors) != 1 || p.Errors[0].Field != "spec.container.image" {
		t.Errorf("run again without its image: %+v", p.Errors)
	}
}

// Starting a one-off run, also again, takes the permissions to write and to
// run tasks, of the account and of the token.
func TestOneOffPermissions(t *testing.T) {
	r := newRig(t, nil)
	run := r.startOneOff(t, map[string]any{"name": "Once", "prompt": "Hi.", "description": "What the task page would show"})
	as := map[string]*apptest.Client{}
	for _, role := range []string{"viewer", "operator", "editor"} {
		r.admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser(role, role), nil)
		as[role] = r.s.SignIn(role, apptest.AdminPassword)
	}
	perm := func(p string) [2]string { object, action, _ := strings.Cut(p, ":"); return [2]string{object, action} }
	for name, perms := range map[string][][2]string{
		"write token": {perm("tasks:write")}, "run token": {perm("tasks:run")}, "both token": {perm("tasks:write"), perm("tasks:run")},
		"read token": {perm("runs:read")},
	} {
		as[name] = r.s.WithToken(token(t, r.admin, perms...))
	}
	// A token gives no more than its owner has.
	as["operator's token"] = r.s.WithToken(token(t, as["operator"], [2]string{"*", "*"}))
	start := map[string]any{"spec": map[string]any{"name": "Again", "prompt": "Hi."}}
	for name, want := range map[string]int{
		"viewer": 403, "operator": 403, "operator's token": 403, "write token": 403, "run token": 403, "read token": 403, "editor": 201, "both token": 201,
	} {
		before := r.count(t, `SELECT COUNT(*) FROM runs`)
		as[name].Want(want, "POST", "/api/v1/runs", start, nil)
		as[name].Want(want, "POST", "/api/v1/runs/"+run.ID+"/rerun", nil, nil)
		stored := 0
		if want == http.StatusCreated {
			stored = 2
		}
		if n := r.count(t, `SELECT COUNT(*) FROM runs`) - before; n != stored {
			t.Errorf("%s stored %d runs, want %d", name, n, stored)
		}
	}
	// A task's run still needs tasks:run alone.
	plain := r.start(t)
	as["operator"].Want(http.StatusCreated, "POST", "/api/v1/runs/"+plain.ID+"/rerun", nil, nil)
	as["run token"].Want(http.StatusCreated, "POST", "/api/v1/runs/"+plain.ID+"/rerun", nil, nil)

	// The definition is for those who may read tasks, as a revision is.
	for name, want := range map[string]bool{"viewer": true, "read token": false} {
		for _, path := range []string{"/api/v1/runs/" + run.ID, "/api/v1/tasks/one_off/runs/1"} {
			var d runs.Detail
			as[name].Want(http.StatusOK, "GET", path, nil, &d)
			if (d.Definition != nil) != want || d.ID != run.ID {
				t.Errorf("%s reads %s with the definition: %v, want %v", name, path, d.Definition != nil, want)
			}
		}
	}
	as["operator"].Want(http.StatusOK, "POST", "/api/v1/runs/"+run.ID+"/cancel", nil, nil)

	// The admin MCP server is the same API.
	both := connect(t, r.s, token(t, r.admin, perm("tasks:write"), perm("tasks:run")))
	if out, isErr := call(t, both, "start_one_off_run", map[string]any{"body": start}); isErr || out["one_off"] != true {
		t.Errorf("start_one_off_run: %v", out)
	}
	keyed := map[string]any{"body": start, "idempotency_key": "key-of-a-tool-call"}
	once, isErr := call(t, both, "start_one_off_run", keyed)
	stored := r.count(t, `SELECT COUNT(*) FROM runs`)
	if again, failed := call(t, both, "start_one_off_run", keyed); isErr || failed || again["id"] != once["id"] ||
		r.count(t, `SELECT COUNT(*) FROM runs`) != stored {
		t.Errorf("start_one_off_run with a key: %v, then %v", once, again)
	}
	before := r.count(t, `SELECT COUNT(*) FROM runs`)
	if out, isErr := call(t, connect(t, r.s, token(t, r.admin, perm("tasks:write"))), "start_one_off_run", map[string]any{"body": start}); !isErr {
		t.Errorf("start_one_off_run with tasks:write alone: %v", out)
	}
	if n := r.count(t, `SELECT COUNT(*) FROM runs`); n != before {
		t.Error("a refused tool call stored a run")
	}
}

// Whoever loses access while the request is under way stores nothing, also
// when only tasks:write is lost.
func TestOneOffChecksItsCaller(t *testing.T) {
	r := newRig(t, nil)
	run := r.startOneOff(t, map[string]any{"name": "Once", "prompt": "Hi."})
	eve := newColleague(t, r.s)
	operator := lockout{"tasks:write lost", []string{`UPDATE user_roles SET role = 'operator' WHERE user_id = ?`},
		[]string{`UPDATE user_roles SET role = 'admin' WHERE user_id = ?`}, http.StatusForbidden}
	for name, q := range map[string]request{
		"start": {path: "/runs", body: map[string]any{"spec": map[string]any{"name": "Again", "prompt": "Hi."}}},
		"rerun": {path: "/runs/" + run.ID + "/rerun"},
	} {
		for _, l := range []lockout{operator, demoted, disabled, signedOut, revoked} {
			for who, c := range map[string]*apptest.Client{"session": eve.browser, "token": eve.token} {
				if l.name == signedOut.name && who == "token" || l.name == revoked.name && who == "session" {
					continue
				}
				t.Run(name+" "+who+" "+l.name, func(t *testing.T) {
					refused(t, r.s, eve.id, l, func() answer { return q.send(t, c, "POST", nil) })
				})
			}
		}
	}
}

// Nothing but the runs themselves reaches the task that one-off runs belong to.
func TestOneOffTaskIsHidden(t *testing.T) {
	r := newRig(t, nil)
	run := r.startOneOff(t, map[string]any{"name": "Once", "prompt": "Hi."})
	var tasks struct{ Items []apiTask }
	r.admin.Want(http.StatusOK, "GET", "/api/v1/tasks", nil, &tasks)
	if len(tasks.Items) != 1 || tasks.Items[0].Slug != "parse-feed" {
		t.Errorf("%+v", tasks.Items)
	}
	before := must(rows(t.Context(), r.s.Store.Read()))
	match := http.Header{"If-Match": {`"0"`}}
	for _, key := range []string{"one_off", task.OneOffID} {
		path := "/api/v1/tasks/" + key
		for _, c := range []struct {
			method, path string
			body         any
		}{
			{"GET", path, nil},
			{"PUT", path, map[string]any{"slug": "mine", "enabled": true, "spec": map[string]any{"name": "Mine", "prompt": "Hi."}}},
			{"DELETE", path, nil},
			{"GET", path + "/revisions", nil},
			{"GET", path + "/revisions/1", nil},
			{"POST", path + "/revisions/1/restore", nil},
			{"POST", path + "/runs", map[string]any{}},
			{"POST", path + "/triggers", map[string]any{"name": "Hook", "kind": "webhook", "enabled": true}},
			{"GET", "/api/v1/triggers?task=" + key, nil},
			{"GET", path + "/state", nil},
			{"GET", path + "/state/memory/versions/1/files", nil},
			{"GET", path + "/state/memory/versions/1/download", nil},
			{"POST", path + "/state/memory/versions/1/restore", nil},
			{"DELETE", path + "/state/memory", nil},
		} {
			res := r.admin.Do(t.Context(), c.method, c.path, c.body, match)
			b, _ := io.ReadAll(res.Body)
			_ = res.Body.Close()
			if res.StatusCode != http.StatusNotFound {
				t.Errorf("%s %s: %d, want 404: %s", c.method, c.path, res.StatusCode, b)
			}
		}
	}
	// Nobody can take its slug, and the service for a task's runs, which
	// triggers use, does not know it.
	r.admin.Want(http.StatusUnprocessableEntity, "POST", "/api/v1/tasks", taskBody("one_off", "Hi."), nil)
	if _, err := r.s.Runs.Create(t.Context(), runs.Start{Task: task.OneOffID}); err == nil {
		t.Error("a trigger could start the built-in task")
	}
	if _, err := r.s.Runs.Rerun(t.Context(), run.ID); err == nil {
		t.Error("a one-off run ran again as a task's run")
	}
	if diff := changedTables(before, must(rows(t.Context(), r.s.Store.Read()))); len(diff) > 0 {
		t.Errorf("stored something in %v", diff)
	}
}

// The audit log keeps what a one-off run was allowed, never its prompt or
// environment; the server's log has neither.
func TestOneOffAudit(t *testing.T) {
	r := newRig(t, nil)
	up, _ := upstream(t)
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/mcp-servers", map[string]any{"slug": "docs", "name": "Docs", "url": up.URL, "enabled": true, "allow_private": true}, nil)
	def := func(name string) map[string]any {
		return map[string]any{
			"name": name, "prompt": "prompt-marker says hello.", "instructions": "instructions-marker", "description": "description-marker",
			"container": map[string]any{"env": map[string]any{"MARK": "env-marker"}, "network": map[string]any{"policy": "allowlist", "hosts": []string{"example.com"}}},
			"tools":     map[string]any{"mcp": []any{map[string]any{"server": "docs", "tools": []string{"search"}}}},
		}
	}
	seq := lastSeq(t, r.s)
	named, unnamed := r.startOneOff(t, def("Compare")), r.startOneOff(t, def(""))
	var again runs.Run
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/runs/"+unnamed.ID+"/rerun", nil, &again)
	entries := newest(t, r.s, seq)
	if len(entries) != 3 {
		t.Fatalf("%d entries: %+v", len(entries), entries)
	}
	want := func(e auditchain.Record, run runs.Run, trigger, name string) {
		t.Helper()
		details := map[string]any{"task": "one_off", "number": run.Number, "trigger": trigger, "state": "queued", "one_off": true,
			"image": "foreman-claude:dev", "network": "allowlist", "mcp_servers": []string{"docs"}}
		if name != "" {
			details["name"] = name
		}
		got, expected := string(must(json.Marshal(e.Event.Details))), string(must(json.Marshal(details)))
		if e.Event.Action != "run.create" || e.Event.Outcome != audit.OutcomeSuccess || e.Event.Actor.Name != "admin" || e.Event.Target.ID != run.ID ||
			e.Event.Target.Name != run.Name || got != expected {
			t.Errorf("%+v\ngot  %s\nwant %s", e.Event, got, expected)
		}
	}
	want(entries[0], named, "manual", "Compare")
	// A name taken from the prompt is a piece of the prompt.
	want(entries[1], unnamed, "manual", "")
	want(entries[2], again, "rerun", "")
	for where, text := range map[string]string{"audit log": fmt.Sprintf("%+v", entries), "server log": r.s.Logs()} {
		if strings.Contains(text, "-marker") {
			t.Errorf("the %s has a part of the definition", where)
		}
	}
}
