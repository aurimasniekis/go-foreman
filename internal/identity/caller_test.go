package identity_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auditchain"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/session"
	"github.com/aurimasniekis/go-x/auth/token"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/store"
)

func TestStoredPermissions(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	for _, c := range []struct {
		name     string
		roles    []rbac.Role
		disabled bool
		can      []rbac.Permission
		cannot   []rbac.Permission
	}{
		{"none", nil, false, nil, []rbac.Permission{identity.TasksRead}},
		{"viewer", []rbac.Role{identity.RoleViewer}, false, []rbac.Permission{identity.TasksRead}, []rbac.Permission{identity.TasksRun}},
		{"both", []rbac.Role{identity.RoleViewer, identity.RoleOperator}, false, []rbac.Permission{identity.TasksRead, identity.TasksRun}, []rbac.Permission{identity.TasksWrite}},
		{"admin", []rbac.Role{identity.RoleAdmin}, false, []rbac.Permission{identity.UsersManage}, nil},
		{"off", []rbac.Role{identity.RoleAdmin}, true, nil, []rbac.Permission{identity.TasksRead}},
	} {
		u, err := f.users.Create(ctx, identity.UserInput{Username: c.name, Roles: c.roles, Disabled: c.disabled})
		if err != nil {
			t.Fatal(err)
		}
		have, enabled, err := identity.StoredPermissions(ctx, f.db.Read(), u.ID)
		if err != nil || enabled == c.disabled {
			t.Errorf("%s: enabled %v, %v", c.name, enabled, err)
		}
		if !rbac.Covers(have, c.can) {
			t.Errorf("%s: %v lacks one of %v", c.name, have, c.can)
		}
		for _, p := range c.cannot {
			if rbac.Covers(have, []rbac.Permission{p}) {
				t.Errorf("%s: %v allows %v", c.name, have, p)
			}
		}
	}
	if have, enabled, err := identity.StoredPermissions(ctx, f.db.Read(), "usr_nobody"); err != nil || enabled || len(have) > 0 {
		t.Errorf("no such account: %v %v %v", have, enabled, err)
	}
}

// signedIn returns the context of a request that eve, an editor, makes with an
// API token, and her account.
func signedIn(t *testing.T) (fixture, context.Context, identity.User) {
	t.Helper()
	f := newFixture(t)
	f.db.Permissions = identity.StoredPermissions
	eve := signInAPI{fixture: f}.people(t)
	return f, tokenContext(t, f, eve), eve
}

// tokenContext is the context of a request with an API token of u that may do
// all u may.
func tokenContext(t *testing.T, f fixture, u identity.User) context.Context {
	t.Helper()
	api, err := webapi.New(webapi.Config{
		PublicURL: origin, Users: f.store, Sessions: f.sessions, RBAC: f.engine, Domain: identity.Domain,
		RecoveryKey: []byte(strings.Repeat("k", 32)), Hasher: f.hasher, Tokens: f.tokens,
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, _, err := f.tokens.Issue(t.Context(), token.IssueInput[webapi.TokenScope]{
		Name: "test", OwnerID: u.ID, Scope: webapi.TokenScope{Permissions: []rbac.Permission{{Object: "*", Action: "*"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, origin+"/", nil)
	r.Header.Set("Authorization", "Bearer "+raw)
	var ctx context.Context
	api.Bearer()(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { ctx = r.Context() })).ServeHTTP(httptest.NewRecorder(), r)
	if p, ok := webapi.PrincipalFrom(ctx); !ok || p.UserID != u.ID {
		t.Fatalf("not signed in: %+v", p)
	}
	return ctx
}

// denied returns the refused changes in the audit log.
func (f fixture) denied(t *testing.T) []audit.Event {
	t.Helper()
	page, err := f.log.List(t.Context(), auditchain.ListOptions{Outcome: audit.OutcomeDenied})
	if err != nil {
		t.Fatal(err)
	}
	out := []audit.Event{}
	for _, r := range page.Records {
		out = append(out, r.Event)
	}
	return out
}

// note makes a change and reports whether it was stored.
func (f fixture) note(t *testing.T, ctx context.Context) (bool, error) {
	t.Helper()
	const count = `SELECT count(*) FROM settings WHERE section = 'note'`
	err := f.db.Tx(ctx, "note.write", func(tx *sqlitedb.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO settings (section, value, updated_at) VALUES ('note', '{}', 1)`)
		return err
	})
	var n int
	if qerr := f.db.Read().QueryRowContext(t.Context(), count).Scan(&n); qerr != nil {
		t.Fatal(qerr)
	}
	return n == 1, err
}

// A change is stored only while its caller may make it.
func TestChangeOfASignedInCaller(t *testing.T) {
	ended := func(ctx context.Context) context.Context {
		return webapi.ContextWithCallerCheck(ctx, func(context.Context, session.Querier) error { return webapi.ErrSessionEnded })
	}
	for _, c := range []struct {
		name   string
		ctx    func(context.Context) context.Context
		eve    *identity.UserInput // how her account changes before the write
		want   error               // nil: stored
		reason string              // of the denied entry, when there is one
	}{
		{name: "allowed", ctx: func(ctx context.Context) context.Context { return store.Require(ctx, identity.TasksWrite) }},
		{name: "ended", ctx: func(ctx context.Context) context.Context { return ended(store.Require(ctx, identity.TasksWrite)) },
			want: apperr.ErrUnauthenticated, reason: "access_ended"},
		{name: "disabled", ctx: func(ctx context.Context) context.Context { return store.Require(ctx, identity.TasksWrite) },
			eve:  &identity.UserInput{Username: "eve", Roles: []rbac.Role{identity.RoleEditor}, Disabled: true},
			want: apperr.ErrUnauthenticated, reason: "access_ended"},
		{name: "demoted", ctx: func(ctx context.Context) context.Context { return store.Require(ctx, identity.TasksWrite) },
			eve:  &identity.UserInput{Username: "eve", Roles: []rbac.Role{identity.RoleOperator}},
			want: apperr.ErrForbidden, reason: "permission_missing"},
		{name: "permission of another role", ctx: func(ctx context.Context) context.Context { return store.Require(ctx, identity.UsersManage) },
			want: apperr.ErrForbidden, reason: "permission_missing"},
		{name: "two permissions", ctx: func(ctx context.Context) context.Context {
			return store.Require(ctx, identity.TasksWrite, identity.TasksRun)
		}},
		{name: "the first of two is lost", ctx: func(ctx context.Context) context.Context {
			return store.Require(ctx, identity.TasksWrite, identity.TasksRun)
		},
			eve:  &identity.UserInput{Username: "eve", Roles: []rbac.Role{identity.RoleOperator}},
			want: apperr.ErrForbidden, reason: "permission_missing"},
		{name: "the second of two is missing", ctx: func(ctx context.Context) context.Context {
			return store.Require(ctx, identity.TasksWrite, identity.UsersManage)
		}, want: apperr.ErrForbidden, reason: "permission_missing"},
		{name: "a later requirement does not drop an earlier one", ctx: func(ctx context.Context) context.Context {
			return store.Require(store.Require(ctx, identity.UsersManage), identity.TasksWrite)
		}, want: apperr.ErrForbidden, reason: "permission_missing"},
		{name: "an empty list of permissions", ctx: func(ctx context.Context) context.Context { return store.Require(ctx) }, want: apperr.ErrInternal},
		{name: "no permission named", ctx: func(ctx context.Context) context.Context { return ctx }, want: apperr.ErrInternal},
		{name: "no check", ctx: func(ctx context.Context) context.Context {
			return webapi.ContextWithCallerCheck(store.Require(ctx, identity.TasksWrite), nil)
		}, want: apperr.ErrInternal},
		{name: "check fails", ctx: func(ctx context.Context) context.Context {
			return webapi.ContextWithCallerCheck(store.Require(ctx, identity.TasksWrite), func(context.Context, session.Querier) error { return errors.New("no database") })
		}, want: apperr.ErrInternal},
		{name: "follow-up", ctx: func(ctx context.Context) context.Context { return store.FollowUp(ended(ctx)) }},
		{name: "request over", ctx: func(ctx context.Context) context.Context {
			ctx, cancel := context.WithCancel(store.Require(ctx, identity.TasksWrite))
			return webapi.ContextWithCallerCheck(ctx, func(context.Context, session.Querier) error { cancel(); return webapi.ErrSessionEnded })
		}, want: apperr.ErrUnauthenticated, reason: "access_ended"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, ctx, eve := signedIn(t)
			if c.eve != nil {
				if _, err := f.users.Update(t.Context(), eve.ID, *c.eve, anyVersion); err != nil {
					t.Fatal(err)
				}
			}
			stored, err := f.note(t, c.ctx(ctx))
			if stored != (c.want == nil) {
				t.Errorf("stored: %v", stored)
			}
			if c.want == nil && err != nil || c.want != nil && apperr.CodeOf(err) != apperr.CodeOf(c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
			var reasons []string
			for _, e := range f.denied(t) {
				if e.Action != "note.write" {
					t.Errorf("unexpected entry %+v", e)
				}
				reasons = append(reasons, e.Reason)
			}
			var want []string
			if c.reason != "" {
				want = []string{c.reason}
			}
			if !slices.Equal(reasons, want) {
				t.Errorf("denied entries %v, want %v", reasons, want)
			}
		})
	}
}

// Without the lookup of permissions a signed-in caller changes nothing.
func TestChangeNeedsThePermissionLookup(t *testing.T) {
	f, ctx, _ := signedIn(t)
	f.db.Permissions = nil
	if stored, err := f.note(t, store.Require(ctx, identity.TasksWrite)); stored || err == nil {
		t.Errorf("stored %v, %v", stored, err)
	}
}

// Work without a signed-in caller needs no permission.
func TestChangeOfTheServer(t *testing.T) {
	f := newFixture(t)
	if stored, err := f.note(t, t.Context()); !stored || err != nil {
		t.Errorf("stored %v, %v", stored, err)
	}
}

// A change that its own rules refuse is not a lost permission.
func TestRefusalOfTheChangeItself(t *testing.T) {
	f, ctx, _ := signedIn(t)
	err := f.db.Tx(store.Require(ctx, identity.TasksWrite), "note.write", func(*sqlitedb.Tx) error {
		return apperr.New(apperr.CodeForbidden, "not this one")
	})
	if !errors.Is(err, apperr.ErrForbidden) || len(f.denied(t)) > 0 {
		t.Errorf("%v, %d denied entries", err, len(f.denied(t)))
	}
}
