package app

import (
	"fmt"
	"net/url"
	"os"

	"github.com/aurimasniekis/go-x/auth/oidc"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/netpolicy"

	"github.com/aurimasniekis/go-foreman/internal/identity"
)

// ssoOptions turns the configured OpenID Connect providers into sign-in
// options. Flow state is kept in memory: Foreman is one server, and a
// restart in the middle of a sign-in only means signing in again.
func (a *App) ssoOptions(users *identity.Store) ([]webapi.Option, error) {
	cfg := a.cfg.SSO
	if len(cfg.Providers) == 0 {
		return nil, nil
	}
	providers := make([]webapi.SSOProvider, 0, len(cfg.Providers))
	// Providers are public and https, unless one is marked private: then
	// private addresses are allowed, and plain http to that provider's host.
	policy := netpolicy.Policy{}
	httpHosts := map[string]bool{}
	for _, p := range cfg.Providers {
		if !p.AllowPrivate {
			continue
		}
		policy.AllowPrivate = true
		if u, err := url.Parse(p.Issuer); err == nil && u.Scheme == "http" {
			httpHosts[u.Hostname()] = true
		}
	}
	if len(httpHosts) > 0 {
		policy.AllowHTTP = func(host string) bool { return httpHosts[host] }
	}
	for _, p := range cfg.Providers {
		var ca string
		if p.CA != "" {
			b, err := os.ReadFile(p.CA)
			if err != nil {
				return nil, fmt.Errorf("sso provider %s: %w", p.ID, err)
			}
			ca = string(b)
		}
		providers = append(providers, webapi.SSOProvider{Label: p.Label, Provider: oidc.Provider{
			ID: p.ID, Issuer: p.Issuer, ClientID: p.ClientID, ClientSecret: p.ClientSecret.Value(),
			Scopes: p.Scopes, GroupsClaim: p.GroupsClaim, CABundlePEM: ca, AllowPrivateNetwork: p.AllowPrivate,
		}})
	}
	client := oidc.NewClient(oidc.NewMemoryStore(), oidc.WithLogger(a.log), oidc.WithNamespace("foreman"), oidc.WithNetPolicy(policy))
	opts := []webapi.Option{
		webapi.WithOIDC(client, providers...),
		webapi.WithSSOSecondFactor(cfg.SecondFactor),
		webapi.WithSSOPaths("/", "/sign-in"),
		// Linking starts and ends on the account page, failures included.
		webapi.WithSSOLinkPaths("/settings/authentication", "/settings/authentication"),
	}
	if acc := cfg.Accounts; acc.Create {
		users.JITRole = identity.RoleViewer
		if acc.Role != "" {
			users.JITRole = rbac.Role(acc.Role)
		}
		opts = append(opts, webapi.WithJIT(oidc.JITRules{
			EmailDomains: acc.EmailDomains, Groups: acc.Groups, Tenants: acc.Tenants, HostedDomains: acc.HostedDomain,
		}))
	}
	return opts, nil
}
