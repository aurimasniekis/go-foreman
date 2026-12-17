package app_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"

	gxconfig "github.com/aurimasniekis/go-x/config"

	"github.com/aurimasniekis/go-x/auth/oidc/oidctest"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/config"
)

// browser is a cookie-keeping client that does not follow redirects, so a
// test sees where each step of a sign-in sends it.
type browser struct {
	t    *testing.T
	c    *http.Client
	base string
	csrf string
}

func newBrowser(t *testing.T, base string) *browser {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &browser{t: t, base: base, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (b *browser) do(method, target string, body any) (*http.Response, string) {
	b.t.Helper()
	if !strings.HasPrefix(target, "http") {
		target = b.base + target
	}
	var r io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		r = strings.NewReader(string(raw))
	}
	req, err := http.NewRequestWithContext(b.t.Context(), method, target, r)
	if err != nil {
		b.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", b.base)
		if b.csrf != "" {
			req.Header.Set("X-CSRF-Token", b.csrf)
		}
	}
	resp, err := b.c.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, string(raw)
}

type me struct {
	Authenticated bool `json:"authenticated"`
	User          *struct {
		Username string `json:"username"`
	} `json:"user"`
	Roles     []string `json:"roles"`
	CSRF      string   `json:"csrf_token"`
	Providers []struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	} `json:"providers"`
}

func (b *browser) me() me {
	b.t.Helper()
	_, body := b.do(http.MethodGet, "/api/v1/auth/me", nil)
	var m me
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		b.t.Fatalf("me: %v: %s", err, body)
	}
	b.csrf = m.CSRF
	return m
}

// sso signs in through the provider and returns where Foreman sent the
// browser at the end.
func (b *browser) sso(idp *oidctest.IDP, start *http.Response) *url.URL {
	b.t.Helper()
	if start.StatusCode/100 != 3 {
		b.t.Fatalf("start: %d", start.StatusCode)
	}
	callback := idp.Authorize(b.t.Context(), start.Header.Get("Location"))
	resp, body := b.do(http.MethodGet, callback.String(), nil)
	if resp.StatusCode/100 != 3 {
		b.t.Fatalf("callback: %d %s", resp.StatusCode, body)
	}
	to, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		b.t.Fatal(err)
	}
	return to
}

func ssoServer(t *testing.T, accounts config.SSOAccounts) (*apptest.Server, *oidctest.IDP) {
	t.Helper()
	idp := oidctest.New(t)
	s := apptest.New(t, func(c *config.Config) {
		c.SSO = config.SSO{Providers: []config.SSOProvider{{
			ID: "corp", Label: "Sign in with Corp", Issuer: idp.Issuer(), ClientID: idp.ClientID(),
			ClientSecret: gxconfig.NewSecret(idp.ClientSecret()), AllowPrivate: true,
		}}, Accounts: accounts}
	})
	return s, idp
}

func person(idp *oidctest.IDP, sub, email string) {
	idp.ModifyClaims(func(c map[string]any) {
		c["sub"], c["email"], c["email_verified"], c["preferred_username"], c["name"] = sub, email, true, strings.Split(email, "@")[0], "Ana Example"
	})
}

func TestSSOCreatesAccounts(t *testing.T) {
	s, idp := ssoServer(t, config.SSOAccounts{Create: true, Role: "operator", EmailDomains: []string{"example.com"}})
	b := newBrowser(t, s.URL)

	m := b.me()
	if m.Authenticated || len(m.Providers) != 1 || m.Providers[0].ID != "corp" || m.Providers[0].Label != "Sign in with Corp" {
		t.Fatalf("sign-in page: %+v", m)
	}
	person(idp, "u-ana", "ana@example.com")
	start, _ := b.do(http.MethodGet, "/api/v1/auth/sso/corp/start?next=/runs", nil)
	if to := b.sso(idp, start); to.Path != "/runs" {
		t.Fatalf("after sign-in: %s", to)
	}
	m = b.me()
	if !m.Authenticated || m.User == nil || m.User.Username != "ana" || len(m.Roles) != 1 || m.Roles[0] != "operator" {
		t.Fatalf("signed in: %+v", m)
	}
	// The same identity signs in to the same account the next time.
	b2 := newBrowser(t, s.URL)
	start, _ = b2.do(http.MethodGet, "/api/v1/auth/sso/corp/start", nil)
	b2.sso(idp, start)
	if m := b2.me(); m.User == nil || m.User.Username != "ana" {
		t.Fatalf("second sign-in: %+v", m)
	}
	// Ana has no password: her only identity cannot be unlinked.
	_, body := b.do(http.MethodGet, "/api/v1/auth/identities", nil)
	var listed struct {
		Identities []struct {
			ID string `json:"id"`
		} `json:"identities"`
	}
	if err := json.Unmarshal([]byte(body), &listed); err != nil || len(listed.Identities) != 1 {
		t.Fatalf("identities: %s", body)
	}
	resp, body := b.do(http.MethodDelete, "/api/v1/auth/identities/"+url.PathEscape(listed.Identities[0].ID), nil)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "only way to sign in") {
		t.Fatalf("unlinking the last sign-in method: %d %s", resp.StatusCode, body)
	}
	users := must(s.Users.List(t.Context()))
	if len(users) != 2 {
		t.Fatalf("%d users, want the admin and ana", len(users))
	}

	// Another domain gets no account.
	person(idp, "u-eve", "eve@elsewhere.org")
	b3 := newBrowser(t, s.URL)
	start, _ = b3.do(http.MethodGet, "/api/v1/auth/sso/corp/start", nil)
	to := b3.sso(idp, start)
	if to.Path != "/sign-in" || to.Query().Get("sso_error") == "" {
		t.Fatalf("other domain sent to %s", to)
	}
	if b3.me().Authenticated {
		t.Fatal("other domain signed in")
	}
}

func TestSSOWithoutAccounts(t *testing.T) {
	s, idp := ssoServer(t, config.SSOAccounts{})
	person(idp, "u-admin", "admin@example.com")

	// An unknown identity is refused: accounts are not made by default.
	b := newBrowser(t, s.URL)
	start, _ := b.do(http.MethodGet, "/api/v1/auth/sso/corp/start", nil)
	if to := b.sso(idp, start); to.Path != "/sign-in" || to.Query().Get("sso_error") == "" {
		t.Fatalf("unknown identity sent to %s", to)
	}

	// The administrator links the identity while signed in...
	admin := newBrowser(t, s.URL)
	admin.me()
	resp, body := admin.do(http.MethodPost, "/api/v1/auth/login", map[string]string{"username": apptest.AdminName, "password": apptest.AdminPassword})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login: %d %s", resp.StatusCode, body)
	}
	admin.me()
	resp, body = admin.do(http.MethodPost, "/api/v1/auth/sso/corp/link", map[string]string{})
	var link struct {
		RedirectURL string `json:"url"`
	}
	_ = json.Unmarshal([]byte(body), &link)
	location := resp.Header.Get("Location")
	if location == "" {
		location = link.RedirectURL
	}
	if location == "" {
		t.Fatalf("link: %d %s", resp.StatusCode, body)
	}
	callback := idp.Authorize(t.Context(), location)
	if resp, body = admin.do(http.MethodGet, callback.String(), nil); resp.StatusCode/100 != 3 {
		t.Fatalf("link callback: %d %s", resp.StatusCode, body)
	}
	_, body = admin.do(http.MethodGet, "/api/v1/auth/identities", nil)
	if !strings.Contains(body, idp.Issuer()) {
		t.Fatalf("identities: %s", body)
	}

	// ...and from then on signs in with it.
	b = newBrowser(t, s.URL)
	start, _ = b.do(http.MethodGet, "/api/v1/auth/sso/corp/start", nil)
	b.sso(idp, start)
	if m := b.me(); m.User == nil || m.User.Username != apptest.AdminName {
		t.Fatalf("linked sign-in: %+v", m)
	}
	// Sign-ins are audited.
	resp, body = admin.do(http.MethodGet, "/api/v1/audit-events?limit=50", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "sso") {
		t.Fatalf("audit: %d %.400s", resp.StatusCode, body)
	}
}

func TestSSOConfig(t *testing.T) {
	base := config.Config{SSO: config.SSO{Accounts: config.SSOAccounts{Role: "viewer"}}}
	cases := map[string]func(*config.Config){
		"bad id": func(c *config.Config) {
			c.SSO.Providers = []config.SSOProvider{{ID: "Corp!", Issuer: "https://id.example.com", ClientID: "x"}}
		},
		"http issuer": func(c *config.Config) {
			c.SSO.Providers = []config.SSOProvider{{ID: "corp", Issuer: "http://id.example.com", ClientID: "x"}}
		},
		"no client": func(c *config.Config) {
			c.SSO.Providers = []config.SSOProvider{{ID: "corp", Issuer: "https://id.example.com"}}
		},
		"open accounts": func(c *config.Config) { c.SSO.Accounts.Create = true },
		"unknown role":  func(c *config.Config) { c.SSO.Accounts.Role = "root" },
		"same id twice": func(c *config.Config) {
			p := config.SSOProvider{ID: "corp", Issuer: "https://id.example.com", ClientID: "x"}
			c.SSO.Providers = []config.SSOProvider{p, p}
		},
	}
	for name, change := range cases {
		c := base
		change(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	ok := base
	ok.SSO.Providers = []config.SSOProvider{{ID: "corp", Issuer: "http://10.0.0.5:8080/realms/corp", ClientID: "x", AllowPrivate: true}}
	ok.SSO.Accounts = config.SSOAccounts{Create: true, Role: "editor", Groups: []string{"foreman"}}
	if err := ok.Validate(); err != nil {
		t.Errorf("valid: %v", err)
	}
}
