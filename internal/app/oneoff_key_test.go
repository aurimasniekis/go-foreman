package app_test

import (
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"testing"

	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/runs"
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
		if code, _ := startKeyed(t, c, key, def); code != http.StatusCreated {
			t.Fatalf("%s: %d", who, code)
		}
		send := func() answer {
			res := c.Do(t.Context(), "POST", "/api/v1/runs", map[string]any{"spec": def}, http.Header{"Idempotency-Key": {key}})
			defer func() { _ = res.Body.Close() }()
			b, _ := io.ReadAll(res.Body)
			return answer{res.StatusCode, string(b)}
		}
		for _, l := range []lockout{operator, disabled} {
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
		if got := send(); got.status != http.StatusCreated {
			t.Errorf("%s with the access back: %d %s", who, got.status, got.body)
		}
	}
	if n := r.count(t, `SELECT COUNT(*) FROM runs`); n != 2 {
		t.Errorf("%d runs", n)
	}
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
