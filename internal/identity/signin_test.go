package identity_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/webapi"

	"github.com/aurimasniekis/go-foreman/internal/identity"
)

const origin = "http://foreman.example"

// hooked runs a function once, in the middle of one call of the sign-in API
// to the store.
type hooked struct {
	*identity.Store
	afterLookup, beforePassword func()
}

func once(f *func()) {
	if run := *f; run != nil {
		*f = nil
		run()
	}
}

func (h *hooked) UserByUsername(ctx context.Context, username string) (webapi.User, error) {
	u, err := h.Store.UserByUsername(ctx, username)
	once(&h.afterLookup)
	return u, err
}

func (h *hooked) ReplacePasswordHash(ctx context.Context, userID, oldHash, newHash string) (bool, error) {
	once(&h.beforePassword)
	return h.Store.ReplacePasswordHash(ctx, userID, oldHash, newHash)
}

// signInAPI serves the sign-in API over Foreman's store.
type signInAPI struct {
	fixture
	hooks   *hooked
	handler http.Handler
}

func newSignInAPI(t *testing.T) signInAPI {
	t.Helper()
	f := newFixture(t)
	hooks := &hooked{Store: f.store}
	api, err := webapi.New(webapi.Config{
		PublicURL: origin, Users: hooks, Sessions: f.sessions, RBAC: f.engine, Domain: identity.Domain,
		RecoveryKey: []byte(strings.Repeat("k", 32)), Hasher: f.hasher, Tokens: f.tokens,
	})
	if err != nil {
		t.Fatal(err)
	}
	return signInAPI{f, hooks, api.Handler()}
}

// caller is a browser's cookies and CSRF token.
type caller struct {
	cookies []*http.Cookie
	csrf    string
}

func (a signInAPI) post(t *testing.T, as caller, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, origin+"/auth"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", origin)
	r.Header.Set("X-CSRF-Token", as.csrf)
	for _, c := range as.cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	a.handler.ServeHTTP(w, r)
	return w
}

func (a signInAPI) login(t *testing.T, username string) *httptest.ResponseRecorder {
	t.Helper()
	return a.post(t, caller{}, "/login", `{"username":"`+username+`","password":"`+goodPassword+`"}`)
}

func (a signInAPI) signIn(t *testing.T, username string) caller {
	t.Helper()
	w := a.login(t, username)
	var me struct {
		CSRF string `json:"csrf_token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &me); err != nil || w.Code != http.StatusOK || me.CSRF == "" {
		t.Fatalf("sign-in as %s: %d %s", username, w.Code, w.Body)
	}
	return caller{w.Result().Cookies(), me.CSRF}
}

// people makes an administrator, who is always kept, and a second account.
func (a signInAPI) people(t *testing.T) identity.User {
	t.Helper()
	var u identity.User
	for _, in := range []identity.UserInput{
		{Username: "root", Roles: []rbac.Role{identity.RoleAdmin}, Password: goodPassword},
		{Username: "eve", Roles: []rbac.Role{identity.RoleEditor}, Password: goodPassword},
	} {
		var err error
		if u, err = a.users.Create(t.Context(), in); err != nil {
			t.Fatal(err)
		}
	}
	return u
}

func (a signInAPI) liveSessions(t *testing.T, userID string) int {
	t.Helper()
	list, err := a.sessions.List(t.Context(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return len(list)
}

func TestSignInThatOverlapsADisableLeavesNoSession(t *testing.T) {
	a := newSignInAPI(t)
	eve := a.people(t)
	a.hooks.afterLookup = func() {
		in := identity.UserInput{Username: eve.Username, Roles: eve.Roles, Disabled: true}
		if _, err := a.users.Update(t.Context(), eve.ID, in, anyVersion); err != nil {
			t.Error(err)
		}
	}
	if w := a.login(t, "eve"); w.Code == http.StatusOK {
		t.Errorf("sign-in answered %d %s", w.Code, w.Body)
	}
	if n := a.liveSessions(t, eve.ID); n != 0 {
		t.Errorf("%d live sessions of a disabled account", n)
	}
}

// The sign-in API, the session manager and the store's transaction are the ones
// Foreman runs with.
func TestPasswordChangeByAnEndedSessionStoresNothing(t *testing.T) {
	a := newSignInAPI(t)
	eve := a.people(t)
	stored := func() string {
		u, err := a.store.UserByID(t.Context(), eve.ID)
		if err != nil {
			t.Fatal(err)
		}
		return u.PasswordHash
	}
	before := stored()
	body := `{"current_password":"` + goodPassword + `","new_password":"another long password"}`

	browser := a.signIn(t, "eve")
	a.hooks.beforePassword = func() {
		if _, err := a.sessions.RevokeUser(t.Context(), eve.ID, "", "test"); err != nil {
			t.Error(err)
		}
	}
	if w := a.post(t, browser, "/password", body); w.Code != http.StatusUnauthorized {
		t.Errorf("change by an ended session: %d %s", w.Code, w.Body)
	}
	if stored() != before {
		t.Error("the password of an ended session was stored")
	}

	if w := a.post(t, a.signIn(t, "eve"), "/password", body); w.Code != http.StatusOK {
		t.Fatalf("change by a live session: %d %s", w.Code, w.Body)
	}
	if stored() == before {
		t.Error("the password was not stored")
	}
}
