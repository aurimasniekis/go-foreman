package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/changefeed"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/term/recording"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/runs"
)

// liveRig is a running run whose three live streams can be given something new.
type liveRig struct {
	*rig
	run     runs.Run
	attempt string
	seq     int64
}

func newLiveRig(t *testing.T) *liveRig {
	t.Helper()
	r := &liveRig{rig: newRig(t, nil)}
	r.run = r.start(t)
	r.attempt = r.sync(t)[0].AttemptID
	if err := r.agent.Progress(t.Context(), r.attempt, agentapi.ProgressRequest{State: runs.StateRunning}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.agent.Terminal(t.Context(), r.attempt, []recording.Record{
		{Seq: 1, T: time.Now().UnixMicro(), Kind: recording.KindOpen, Cols: 100, Rows: 30},
	}); err != nil {
		t.Fatal(err)
	}
	return r
}

type liveKind int

const (
	changesStream liveKind = iota
	runStream
	terminalStream
)

var liveNames = [...]string{"changes", "run", "terminal"}

func (r *liveRig) path(k liveKind) string {
	return [...]string{
		"/api/v1/changes?live=1",
		"/api/v1/runs/" + r.run.ID + "/stream",
		"/api/v1/runs/" + r.run.ID + "/terminal/stream",
	}[k]
}

// stream is an open live stream.
type stream struct {
	kind   liveKind
	name   string
	events chan sseEvent
}

// open opens a stream that must be let in, and waits for its first event.
func (r *liveRig) open(t *testing.T, who string, c *apptest.Client, kinds ...liveKind) []stream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var out []stream
	for _, k := range kinds {
		res := c.Do(ctx, "GET", r.path(k), nil, nil)
		t.Cleanup(func() { _ = res.Body.Close() })
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s, %s: %d", who, liveNames[k], res.StatusCode)
		}
		s := stream{kind: k, name: who + ", " + liveNames[k], events: make(chan sseEvent, 1024)}
		go readSSE(res.Body, s.events)
		next(t, s.events, [...]string{"position", "event", "start"}[k])
		out = append(out, s)
	}
	return out
}

// arrives gives every kind of stream something new and waits for each of the
// streams to deliver it.
func (r *liveRig) arrives(t *testing.T, streams []stream) {
	t.Helper()
	r.seq++
	mark := fmt.Sprintf("step %d", r.seq)
	b, _ := json.Marshal(event.Text{Text: mark})
	if _, err := r.agent.Events(t.Context(), r.attempt, []event.Event{
		{V: event.Version, Seq: r.seq, Type: event.TypeMessage, Source: event.SourceRuntime, Payload: b},
	}); err != nil {
		t.Fatal(err)
	}
	seq := uint64(r.seq) + 1
	if _, err := r.agent.Terminal(t.Context(), r.attempt, []recording.Record{
		{Seq: seq, T: time.Now().UnixMicro(), Kind: recording.KindOutput, Data: []byte(mark)},
	}); err != nil {
		t.Fatal(err)
	}
	run := r.start(t)
	for _, s := range streams {
		name, want := "change", run.ID
		switch s.kind {
		case runStream:
			name, want = "event", mark
		case terminalStream:
			name, want = "records", fmt.Sprintf(`"seq":%d`, seq)
		case changesStream:
		}
		for !strings.Contains(next(t, s.events, name).data, want) {
		}
	}
}

// ends waits for every stream to end.
func ends(t *testing.T, streams []stream) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for _, s := range streams {
		for open := true; open; {
			select {
			case ev, ok := <-s.events:
				// "end" says a run is over, which would stop the client.
				if ev.name == "end" {
					t.Errorf("%s: sent %q", s.name, ev.name)
				}
				open = ok
			case <-deadline:
				t.Fatalf("%s did not end", s.name)
			}
		}
	}
}

func (r *liveRig) setAccount(t *testing.T, id string, in identity.UserInput) {
	t.Helper()
	if _, err := r.s.Users.Update(t.Context(), id, in, func(identity.User) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func account(name string, role rbac.Role) identity.UserInput {
	return identity.UserInput{Username: name, Roles: []rbac.Role{role}}
}

func (r *liveRig) store(t *testing.T, query string, args ...any) {
	t.Helper()
	if err := r.s.Store.DB.Tx(t.Context(), "test", func(tx *sqlitedb.Tx) error {
		_, err := tx.ExecContext(t.Context(), query, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

var allStreams = []liveKind{changesStream, runStream, terminalStream}

// A live stream ends when what its caller may do changes, and the next one is
// checked against the new access.
func TestStreamsEndWhenPermissionsChange(t *testing.T) {
	r := newLiveRig(t)
	eve := newColleague(t, r.s)
	open := func() []stream {
		return append(r.open(t, "browser", eve.browser, allStreams...), r.open(t, "token", eve.token, allStreams...)...)
	}
	streams := open()
	r.arrives(t, streams)

	r.setAccount(t, eve.id, account("eve", identity.RoleOperator))
	ends(t, streams)

	streams = open()
	r.arrives(t, streams)
	r.setAccount(t, eve.id, account("eve", identity.RoleViewer))
	ends(t, streams)
	streams = nil
	for _, c := range []*apptest.Client{eve.browser, eve.token} {
		notLetIn(t, c, http.StatusForbidden, r.path(terminalStream))
		streams = append(streams, r.open(t, "viewer", c, changesStream, runStream)...)
	}

	// Gaining permissions ends a stream too.
	r.setAccount(t, eve.id, account("eve", identity.RoleAdmin))
	ends(t, streams)
	r.arrives(t, open())
}

// notLetIn requires that a stream is not let in. The deadline is for one that is.
func notLetIn(t *testing.T, c *apptest.Client, status int, path string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	res := c.Do(ctx, "GET", path, nil, nil)
	_ = res.Body.Close()
	if res.StatusCode != status {
		t.Fatalf("GET %s: got %d, want %d", path, res.StatusCode, status)
	}
}

// Once a stream has ended, what its handler still writes goes nowhere.
func TestStreamsWriteNothingAfterTheEnd(t *testing.T) {
	r := newLiveRig(t)
	eve := newColleague(t, r.s)
	written := make(chan error, 1)
	srv := httptest.NewServer(r.s.ServeWithPermissions(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if err := http.NewResponseController(w).Flush(); err != nil {
			written <- err
			return
		}
		select {
		case <-req.Context().Done():
			_, err := w.Write([]byte("late"))
			written <- err
		case <-time.After(5 * time.Second):
			written <- errors.New("the stream did not end")
		}
	})))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token(t, eve.browser, [2]string{"*", "*"}))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("got %d", res.StatusCode)
	}
	r.setAccount(t, eve.id, account("eve", identity.RoleViewer))
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-written; !errors.Is(err, context.Canceled) {
		t.Errorf("writing after the end: %v", err)
	}
	if len(body) != 0 {
		t.Errorf("got %q", body)
	}
}

func TestStreamsEndWhenTheAccountIsDisabledOrDeleted(t *testing.T) {
	for name, end := range map[string]func(*testing.T, *liveRig, string){
		"disabled": func(t *testing.T, r *liveRig, id string) {
			r.setAccount(t, id, identity.UserInput{Username: "eve", Roles: []rbac.Role{identity.RoleAdmin}, Disabled: true})
		},
		"deleted": func(t *testing.T, r *liveRig, id string) {
			if err := r.s.Users.Delete(t.Context(), id); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLiveRig(t)
			eve := newColleague(t, r.s)
			streams := append(r.open(t, "browser", eve.browser, allStreams...), r.open(t, "token", eve.token, allStreams...)...)
			end(t, r, eve.id)
			ends(t, streams)
			for _, k := range allStreams {
				notLetIn(t, eve.browser, http.StatusUnauthorized, r.path(k))
				notLetIn(t, eve.token, http.StatusUnauthorized, r.path(k))
			}
		})
	}
}

// Changes that leave a caller's permissions as they were do not interrupt.
func TestStreamsStayWhilePermissionsDo(t *testing.T) {
	r := newLiveRig(t)
	eve := newColleague(t, r.s)
	// A token may do less than its owner, from the start and throughout.
	narrow := r.s.WithToken(token(t, eve.browser, [2]string{"runs", "*"}))
	viewer, err := r.s.Users.Create(t.Context(), identity.UserInput{Username: "vera", Roles: []rbac.Role{identity.RoleViewer}, Password: "a-long-password-2"})
	if err != nil {
		t.Fatal(err)
	}
	vera := r.s.SignIn("vera", "a-long-password-2")
	streams := append(r.open(t, "admin", eve.browser, allStreams...), r.open(t, "narrow token", narrow, allStreams...)...)
	streams = append(streams, r.open(t, "viewer", vera, changesStream, runStream)...)
	r.arrives(t, streams)

	for _, in := range []struct {
		id string
		identity.UserInput
	}{
		{eve.id, identity.UserInput{Username: "eve", DisplayName: "Eve", Roles: []rbac.Role{identity.RoleAdmin}}},
		{viewer.ID, identity.UserInput{Username: "vera", DisplayName: "Vera", Roles: []rbac.Role{identity.RoleViewer}}},
	} {
		r.setAccount(t, in.id, in.UserInput)
		r.arrives(t, streams)
	}
}

// Revoking a session or token changes no account; the stream notices it itself.
func TestStreamsEndWithSessionOrToken(t *testing.T) {
	t.Run("signed out", func(t *testing.T) {
		r := newLiveRig(t)
		eve := newColleague(t, r.s)
		// Well within the interval of the checks: the sign-out is signalled.
		streams := r.open(t, "browser", eve.browser, allStreams...)
		eve.browser.Want(http.StatusNoContent, "POST", "/api/v1/auth/logout", nil, nil)
		ends(t, streams)
	})
	t.Run("token revoked", func(t *testing.T) {
		r := newLiveRig(t)
		r.s.SetStreamRecheck(20 * time.Millisecond)
		eve := newColleague(t, r.s)
		streams := r.open(t, "token", eve.token, allStreams...)
		r.arrives(t, streams)
		var tokens []struct{ ID string }
		eve.browser.Want(http.StatusOK, "GET", "/api/v1/auth/tokens", nil, &tokens)
		eve.browser.Want(http.StatusNoContent, "DELETE", "/api/v1/auth/tokens/"+tokens[0].ID, nil, nil)
		ends(t, streams)
		for _, k := range allStreams {
			notLetIn(t, eve.token, http.StatusUnauthorized, r.path(k))
		}
	})
}

// A stream starts from the stored roles, also when the roles in memory have
// not caught up with them.
func TestStreamsStartFromStoredPermissions(t *testing.T) {
	r := newLiveRig(t)
	eve := newColleague(t, r.s)
	r.store(t, `UPDATE user_roles SET role = 'viewer' WHERE user_id = ?`, eve.id)
	for _, c := range []*apptest.Client{eve.browser, eve.token} {
		notLetIn(t, c, http.StatusForbidden, r.path(terminalStream))
		feed := r.open(t, "viewer", c, changesStream)[0]
		// Only who may manage users hears of them.
		if _, err := r.s.Users.Create(t.Context(), account(fmt.Sprintf("new-%d", r.seq), identity.RoleViewer)); err != nil {
			t.Fatal(err)
		}
		r.seq++
		run := r.start(t)
		for {
			data := next(t, feed.events, "change").data
			if strings.Contains(data, `"type":"user"`) {
				t.Errorf("a viewer got %s", data)
			}
			if strings.Contains(data, run.ID) {
				break
			}
		}
	}
	r.store(t, `DELETE FROM user_roles WHERE user_id = ?`, eve.id)
	for _, k := range []liveKind{runStream, terminalStream} {
		notLetIn(t, eve.browser, http.StatusForbidden, r.path(k))
		notLetIn(t, eve.token, http.StatusForbidden, r.path(k))
	}
}

// When more changes arrive than a stream keeps, it reads the account again.
func TestStreamsReadTheAccountAfterMissedNotices(t *testing.T) {
	r := newLiveRig(t)
	eve := newColleague(t, r.s)
	streams := r.open(t, "browser", eve.browser, allStreams...)
	// Stored without a notice of its own, as if that had been missed.
	r.store(t, `UPDATE user_roles SET role = 'viewer' WHERE user_id = ?`, eve.id)

	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	defer func() { stop(); <-done }()
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			for range 1000 {
				r.s.Store.Changes.Publish(changefeed.Topic, changefeed.Change{Type: "task", ID: "other"})
			}
			time.Sleep(time.Millisecond)
		}
	}()
	ends(t, streams)
}
