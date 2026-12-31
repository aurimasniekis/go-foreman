package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// startKeyed starts a one-off run with an Idempotency-Key.
func startKeyed(t *testing.T, c *apptest.Client, key string, def map[string]any) (int, runs.Run) {
	t.Helper()
	res := c.Do(t.Context(), "POST", "/api/v1/runs", map[string]any{"spec": def}, http.Header{"Idempotency-Key": {key}})
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	var run runs.Run
	if err == nil && res.StatusCode == http.StatusCreated {
		err = json.Unmarshal(body, &run)
	}
	if err != nil {
		t.Errorf("%d %s: %v", res.StatusCode, body, err)
	}
	return res.StatusCode, run
}

// A retry with the same key starts nothing and gets the run of the first call.
func TestOneOffIdempotencyKey(t *testing.T) {
	r := newRig(t, nil)
	eve := newColleague(t, r.s)
	def := map[string]any{"name": "Once", "prompt": "Hi."}
	const key = "key-0123456789"
	stored := func() int { return r.count(t, `SELECT COUNT(*) FROM runs`) }

	code, first := startKeyed(t, eve.token, key, def)
	if code != http.StatusCreated {
		t.Fatalf("start: %d", code)
	}
	if code, again := startKeyed(t, eve.token, key, def); code != http.StatusCreated || again.ID != first.ID || stored() != 1 {
		t.Errorf("repeat: %d %s, %d runs", code, again.ID, stored())
	}
	if code, _ := startKeyed(t, eve.token, key, map[string]any{"name": "Once", "prompt": "Bye."}); code != http.StatusConflict || stored() != 1 {
		t.Errorf("another definition: %d, %d runs", code, stored())
	}

	// The same key is another's own: of another user, of another token of the
	// same user, and of their session.
	other := r.s.WithToken(token(t, eve.browser, [2]string{"*", "*"}))
	for i, c := range []*apptest.Client{r.admin, other, eve.browser} {
		code, run := startKeyed(t, c, key, def)
		if code != http.StatusCreated || run.ID == first.ID || stored() != i+2 {
			t.Errorf("caller %d: %d %s, %d runs", i, code, run.ID, stored())
		}
		if _, again := startKeyed(t, c, key, def); again.ID != run.ID || stored() != i+2 {
			t.Errorf("caller %d again: %s, want %s", i, again.ID, run.ID)
		}
	}

	// A refused request keeps nothing: once the image is allowed, it starts.
	before := stored()
	later := map[string]any{"name": "Later", "prompt": "Hi.", "container": map[string]any{"image": "ghcr.io/acme/other:1"}}
	if code, _ := startKeyed(t, r.admin, "key-of-a-failure", later); code != http.StatusUnprocessableEntity {
		t.Fatalf("refused image: %d", code)
	}
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/images", map[string]any{"ref": "ghcr.io/acme/other:1", "name": "Other"}, nil)
	if code, _ := startKeyed(t, r.admin, "key-of-a-failure", later); code != http.StatusCreated || stored() != before+1 {
		t.Errorf("retry: %d, %d runs", code, stored()-before)
	}

	before = stored()
	if code, _ := startKeyed(t, r.admin, "short", def); code != http.StatusUnprocessableEntity || stored() != before {
		t.Errorf("a short key: %d", code)
	}
	// Without a key every call starts a run.
	r.startOneOff(t, def)
	r.startOneOff(t, def)
	if stored() != before+2 {
		t.Errorf("%d runs without a key, want 2", stored()-before)
	}
}

// Calls with one key that arrive together start one run.
func TestOneOffIdempotencyKeyAtOnce(t *testing.T) {
	r := newRig(t, nil)
	def := map[string]any{"name": "Once", "prompt": "Hi."}
	var wg sync.WaitGroup
	ids := make([]string, 8)
	for i := range ids {
		wg.Go(func() {
			code, run := startKeyed(t, r.admin, "key-0123456789", def)
			if code != http.StatusCreated {
				t.Errorf("call %d: %d", i, code)
			}
			ids[i] = run.ID
		})
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatalf("got %q, want one run", ids)
		}
	}
	if n := r.count(t, `SELECT COUNT(*) FROM runs`); n != 1 {
		t.Errorf("%d runs", n)
	}
}

// A stored answer is not given to someone who may no longer start the run, also
// when they lose that while the request is under way.
func TestOneOffReplayChecksItsCaller(t *testing.T) {
	r := newRig(t, nil)
	eve := newColleague(t, r.s)
	def := map[string]any{"name": "Once", "prompt": "Hi."}
	const key = "key-0123456789"
	operator := lockout{"tasks:write lost", []string{`UPDATE user_roles SET role = 'operator' WHERE user_id = ?`},
		[]string{`UPDATE user_roles SET role = 'admin' WHERE user_id = ?`}, http.StatusForbidden}
	for who, c := range map[string]*apptest.Client{"session": eve.browser, "token": eve.token} {
		ended := signedOut
		if who == "token" {
			ended = revoked
		}
		if code, _ := startKeyed(t, c, key, def); code != http.StatusCreated {
			t.Fatalf("%s: %d", who, code)
		}
		send := func() answer {
			res := c.Do(t.Context(), "POST", "/api/v1/runs", map[string]any{"spec": def}, http.Header{"Idempotency-Key": {key}})
			defer func() { _ = res.Body.Close() }()
			b, _ := io.ReadAll(res.Body)
			return answer{res.StatusCode, string(b)}
		}
		for _, l := range []lockout{operator, disabled, ended} {
			t.Run(who+" "+l.name, func(t *testing.T) {
				// While it is under way.
				refused(t, r.s, eve.id, l, send)
				// Before it: lockedOut has given the access back.
				for _, q := range l.lock {
					r.exec(t, q, eve.id)
				}
				defer func() {
					for _, q := range l.undo {
						r.exec(t, q, eve.id)
					}
				}()
				if got := send(); got.status != l.status {
					t.Errorf("answered %d %s, want %d", got.status, got.body, l.status)
				}
			})
		}
		if who == "session" {
			// The answer to an ended session takes its cookie away.
			c = r.s.SignIn("eve", "a-long-password-1")
		}
		if got := send(); got.status != http.StatusCreated {
			t.Errorf("%s with the access back: %d %s", who, got.status, got.body)
		}
	}
	if n := r.count(t, `SELECT COUNT(*) FROM runs`); n != 2 {
		t.Errorf("%d runs", n)
	}
}

// A request that waits for one with its key starts the run when that one fails.
func TestOneOffIdempotencyKeyAfterAFailure(t *testing.T) {
	r := newRig(t, nil)
	tok := token(t, r.admin, [2]string{"*", "*"})
	c := r.s.WithToken(tok)
	// The first use of a token is written down; get that out of the way.
	c.Want(http.StatusOK, "GET", "/api/v1/version", nil, nil)
	const key = "key-0123456789"
	def := map[string]any{"name": "Once", "prompt": "Hi."}

	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	first, second := make(chan error, 1), make(chan runs.Run, 1)
	if err := r.s.Store.DB.Tx(t.Context(), "test.hold", func(*sqlitedb.Tx) error {
		req, err := http.NewRequestWithContext(ctx, "POST", r.s.URL+"/api/v1/runs", strings.NewReader(`{"spec":{"name":"Once","prompt":"Hi."}}`))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		go func() {
			res, err := http.DefaultClient.Do(req)
			if err == nil {
				err = res.Body.Close()
			}
			first <- err
		}()
		waitUntil(t, "the first request waits to write", func() bool { return r.s.Store.WriterQueue() > 0 })
		go func() {
			_, run := startKeyed(t, c, key, def)
			second <- run
		}()
		waitUntil(t, "the second request waits for the first", waitsForKey)
		// The first one cannot store anything while the writer is held, so it
		// ends only by failing.
		leave()
		waitUntil(t, "the first request has failed", func() bool { return !waitsForKey() })
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Errorf("first: %v", err)
	}
	run := <-second
	if n := r.count(t, `SELECT COUNT(*) FROM runs`); n != 1 || run.ID == "" {
		t.Errorf("%d runs, the second request got %q", n, run.ID)
	}
}

// waitsForKey reports whether a request waits for another with its
// Idempotency-Key, which only the goroutines' stacks show.
func waitsForKey() bool {
	buf := make([]byte, 1<<22)
	for g := range strings.SplitSeq(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
		if strings.Contains(g, "humakit.(*Idempotency).lock(") && strings.Contains(g, "Mutex).Lock") {
			return true
		}
	}
	return false
}

func waitUntil(t *testing.T, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Errorf("never: %s", what)
			return
		}
	}
}

// A model name is short, so that a stored answer is.
func TestModelNameLength(t *testing.T) {
	r := newRig(t, nil)
	// Characters that take the most room in JSON.
	long := strings.Repeat("<", spec.MaxModelName)
	def := map[string]any{"name": long, "prompt": "Hi.", "runtime": map[string]any{"model": long}}
	task := func(slug string) map[string]any { return map[string]any{"slug": slug, "enabled": true, "spec": def} }
	_, run := startKeyed(t, r.admin, "key-0123456789", def)
	if b, err := json.Marshal(run); err != nil || run.Model != long || len(b) > 4<<10 {
		t.Errorf("%d bytes, %v", len(b), err)
	}
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/tasks", task("long"), nil)

	def["runtime"] = map[string]any{"model": long + "x"}
	for path, body := range map[string]any{"/api/v1/runs": map[string]any{"spec": def}, "/api/v1/tasks": task("longer")} {
		var problem struct{ Errors []struct{ Field string } }
		r.admin.Want(http.StatusUnprocessableEntity, "POST", path, body, &problem)
		if len(problem.Errors) != 1 || problem.Errors[0].Field != "body.spec.runtime.model" {
			t.Errorf("%s: %+v", path, problem)
		}
	}
	r.admin.Want(http.StatusUnprocessableEntity, "PUT", "/api/v1/settings/general",
		map[string]any{"default_model": long + "x", "max_runs": 0, "instructions": ""}, nil)

	// A longer name that is stored already can still be read.
	r.exec(t, `UPDATE task_revisions SET spec = json_set(spec, '$.runtime.model', ?)`, long+"x")
	r.admin.Want(http.StatusOK, "GET", "/api/v1/tasks", nil, nil)
	r.admin.Want(http.StatusOK, "GET", "/api/v1/tasks/long", nil, nil)
}

func (r *rig) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if err := r.s.Store.DB.Tx(t.Context(), "test", func(tx *sqlitedb.Tx) error {
		_, err := tx.ExecContext(t.Context(), query, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
