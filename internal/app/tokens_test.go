package app_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/agents"
	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/triggers"
)

// webhookRig is a webhook of the rig's task. trigger is added to what creates
// it.
type webhookRig struct {
	*rig
	id, url, secret string
}

func newWebhookRig(t *testing.T, trigger map[string]any) webhookRig {
	t.Helper()
	r := webhookRig{rig: newRig(t, nil)}
	in := map[string]any{"name": "new feed", "kind": "webhook", "enabled": true, "input": map[string]any{"url": "https://example.com/rss"}}
	for k, v := range trigger {
		in[k] = v
	}
	var created struct {
		Trigger triggers.Trigger
		Secret  string
	}
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/parse-feed/triggers", in, &created)
	r.id, r.url, r.secret = created.Trigger.ID, r.s.URL+created.Trigger.Path, created.Secret
	return r
}

// nothingStored requires that no call left a delivery or a run.
func (r webhookRig) nothingStored(t *testing.T) {
	t.Helper()
	var n int
	if err := r.s.Store.Read().QueryRowContext(t.Context(), `SELECT (SELECT COUNT(*) FROM deliveries) + (SELECT COUNT(*) FROM runs)`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("stored %d deliveries and runs", n)
	}
}

// The secret and whether a webhook is enabled count as they are once the body
// has arrived.
func TestWebhookIsReadAfterTheBody(t *testing.T) {
	enable := func(r webhookRig, enabled bool) {
		h := r.admin.Want(http.StatusOK, "GET", "/api/v1/triggers/"+r.id, nil, nil)
		r.admin.Want(http.StatusOK, "PUT", "/api/v1/triggers/"+r.id,
			map[string]any{"name": "new feed", "kind": "webhook", "enabled": enabled, "input": map[string]any{"url": "https://example.com/rss"}}, nil, http.Header{"If-Match": {h.Get("ETag")}})
	}
	rotate := func(r webhookRig) {
		r.admin.Want(http.StatusOK, "POST", "/api/v1/triggers/"+r.id+"/rotate-secret", nil, nil)
	}
	disable := func(r webhookRig) { enable(r, false) }
	for name, c := range map[string]struct {
		trigger map[string]any
		change  func(webhookRig)
		want    int
		// signed sends the signature of the body instead of the secret.
		signed bool
	}{
		"a new secret":         {change: rotate, want: http.StatusUnauthorized},
		"disabled":             {change: disable, want: http.StatusConflict},
		"enabled":              {trigger: map[string]any{"enabled": false}, change: func(r webhookRig) { enable(r, true) }, want: http.StatusAccepted},
		"signed, a new secret": {change: rotate, want: http.StatusUnauthorized, signed: true},
		"signed, disabled":     {change: disable, want: http.StatusConflict, signed: true},
		"signed":               {change: func(webhookRig) {}, want: http.StatusAccepted, signed: true},
		"deleted": {change: func(r webhookRig) {
			r.admin.Want(http.StatusNoContent, "DELETE", "/api/v1/triggers/"+r.id, nil, nil)
		}, want: http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			r := newWebhookRig(t, c.trigger)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			// The server asks for the body once it has found the webhook.
			asked := make(chan struct{})
			ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{Got100Continue: func() { close(asked) }})
			body, send := io.Pipe()
			defer func() { _ = send.Close() }()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url, body)
			if err != nil {
				t.Fatal(err)
			}
			if c.signed {
				mac := hmac.New(sha256.New, []byte(r.secret))
				mac.Write([]byte(`{}`))
				req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
			} else {
				req.Header.Set("Authorization", "Bearer "+r.secret)
			}
			req.Header.Set("Expect", "100-continue")
			client := &http.Client{Transport: &http.Transport{ExpectContinueTimeout: time.Minute}}
			defer client.CloseIdleConnections()
			got := make(chan int, 1)
			go func() {
				res, err := client.Do(req)
				if err != nil {
					t.Error(err)
					got <- 0
					return
				}
				_ = res.Body.Close()
				got <- res.StatusCode
			}()
			select {
			case <-asked:
			case <-ctx.Done():
				t.Fatal("the body was not asked for")
			}
			c.change(r)
			if _, err := send.Write([]byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			_ = send.Close()
			if status := <-got; status != c.want {
				t.Errorf("got %d, want %d", status, c.want)
			}
			if c.want != http.StatusAccepted {
				r.nothingStored(t)
			}
		})
	}
}

// whileWaiting holds the database, sends a request that has to write, runs
// query once it waits for that, and then lets it go on.
func whileWaiting[T any](t *testing.T, s *apptest.Server, send func() T, query string, args ...any) T {
	t.Helper()
	got := make(chan T, 1)
	if err := s.Store.DB.Tx(t.Context(), "test", func(tx *sqlitedb.Tx) error {
		go func() { got <- send() }()
		for deadline := time.Now().Add(20 * time.Second); s.Store.WriterQueue() == 0; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Error("the request did not write")
				break
			}
		}
		_, err := tx.ExecContext(t.Context(), query, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return <-got
}

// A call is stored, started, filtered out or rejected, only while the webhook
// is enabled and has the caller's secret.
func TestWebhookIsCheckedWhereTheCallIsStored(t *testing.T) {
	for kind, trigger := range map[string]map[string]any{
		"a run":      nil,
		"filtered":   {"condition": "false"},
		"a rejected": {"input": map[string]any{"url": 5}},
	} {
		for name, c := range map[string]struct {
			query string
			want  int
		}{
			"a new secret": {`UPDATE triggers SET secret = X'00' WHERE id = ?`, http.StatusUnauthorized},
			"disabled":     {`UPDATE triggers SET enabled = 0 WHERE id = ?`, http.StatusConflict},
			"deleted":      {`DELETE FROM triggers WHERE id = ?`, http.StatusNotFound},
		} {
			t.Run(kind+", "+name, func(t *testing.T) {
				r := newWebhookRig(t, trigger)
				got := whileWaiting(t, r.s, func() int {
					code, _ := hook(t, r.url, `{}`, map[string]string{"Authorization": "Bearer " + r.secret})
					return code
				}, c.query, r.id)
				if got != c.want {
					t.Errorf("got %d, want %d", got, c.want)
				}
				r.nothingStored(t)
			})
		}
	}
}

// The body is limited before the secret is looked at.
func TestWebhookLimitsTheBodyFirst(t *testing.T) {
	r := newWebhookRig(t, nil)
	big := strings.Repeat("x", triggers.MaxWebhookBody+1)
	if code, _ := hook(t, r.url, big, map[string]string{"Authorization": "Bearer wrong"}); code != http.StatusRequestEntityTooLarge {
		t.Errorf("got %d", code)
	}
}

// A sync counts the agent as it is stored when it hands out work, not as it was
// when the request arrived.
func TestSyncReadsTheAgentWhereItHandsOutWork(t *testing.T) {
	for name, c := range map[string]struct {
		query   string
		refused bool
	}{
		"a new token": {`UPDATE agents SET token_id = 'other'`, true},
		"disabled":    {`UPDATE agents SET enabled = 0`, false},
		"draining":    {`UPDATE agents SET draining = 1`, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, map[string]any{"concurrency": map[string]any{"overlap": "parallel"}})
			r.start(t)
			held := r.sync(t)[0]
			queued := r.start(t)
			lease := func() (until int64) {
				if err := r.s.Store.Read().QueryRowContext(t.Context(), `SELECT lease_until FROM run_attempts WHERE id = ?`, held.AttemptID).Scan(&until); err != nil {
					t.Fatal(err)
				}
				return until
			}
			before := lease()
			time.Sleep(2 * time.Millisecond)
			type answer struct {
				res agentapi.SyncResponse
				err error
			}
			got := whileWaiting(t, r.s, func() answer {
				res, err := r.agent.Sync(t.Context(), agentapi.SyncRequest{Version: "test", Attempts: []runs.Report{{AttemptID: held.AttemptID}}})
				return answer{res, err}
			}, c.query)
			switch {
			case c.refused:
				if got.err == nil || !strings.Contains(got.err.Error(), "401") {
					t.Errorf("answered %v, want 401", got.err)
				}
				if lease() != before {
					t.Error("the lease was renewed")
				}
			case got.err != nil:
				t.Error(got.err)
			default:
				// It keeps what it has.
				if len(got.res.Attempts) != 1 || got.res.Attempts[0].AttemptID != held.AttemptID {
					t.Errorf("%+v", got.res.Attempts)
				}
				if lease() <= before {
					t.Error("the lease was not renewed")
				}
			}
			if d := r.run(t, queued.ID); d.State != runs.StateQueued {
				t.Errorf("the queued run is %s", d.State)
			}
		})
	}
}

// A waiting sync is answered 401 once its token is replaced, and the run that
// arrives goes to the new token.
func TestWaitingSyncWithAReplacedToken(t *testing.T) {
	r := newRig(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	old := *r.agent
	polled := make(chan error, 1)
	go func() {
		res, err := old.Sync(ctx, agentapi.SyncRequest{Version: "long-poll", Wait: true})
		if err == nil && len(res.Attempts) > 0 {
			t.Error("the replaced token got a run")
		}
		polled <- err
	}()
	id := longPolling(ctx, t, r)
	var rotated struct{ Token string }
	r.admin.Want(http.StatusOK, "POST", "/api/v1/agents/"+id+"/rotate-token", nil, &rotated)
	run := r.start(t)
	select {
	case err := <-polled:
		if err == nil || !strings.Contains(err.Error(), "401") {
			t.Errorf("answered %v, want 401", err)
		}
	case <-ctx.Done():
		t.Fatal("the waiting sync did not end")
	}
	r.agent.Token = rotated.Token
	if as := r.sync(t); len(as) != 1 || as[0].RunID != run.ID {
		t.Errorf("the new token got %+v", as)
	}
}

// longPolling returns the ID of the agent once its sync with the version
// "long-poll" has arrived.
func longPolling(ctx context.Context, t *testing.T, r *rig) string {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		list, err := r.s.Agents.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if i := slices.IndexFunc(list, func(a agents.Agent) bool { return a.Version == "long-poll" }); i >= 0 {
			return list[i].ID
		}
		if time.Now().After(deadline) {
			t.Fatal("the long poll did not arrive")
		}
	}
}

// A waiting sync gets the run that arrives while its token stays valid.
func TestWaitingSyncGetsARunThatStarts(t *testing.T) {
	r := newRig(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	type answer struct {
		res agentapi.SyncResponse
		err error
	}
	polled := make(chan answer, 1)
	go func() {
		res, err := r.agent.Sync(ctx, agentapi.SyncRequest{Version: "long-poll", Wait: true})
		polled <- answer{res, err}
	}()
	longPolling(ctx, t, r)
	run := r.start(t)
	select {
	case got := <-polled:
		if got.err != nil || len(got.res.Attempts) != 1 || got.res.Attempts[0].RunID != run.ID {
			t.Errorf("answered %+v, %v", got.res.Attempts, got.err)
		}
	case <-ctx.Done():
		t.Fatal("the waiting sync did not end")
	}
}
