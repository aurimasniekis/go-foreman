// Package config holds the bootstrap configuration: what the server needs
// before it can open its database. Everything else is stored in the database
// and managed through the API.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/aurimasniekis/go-x/config"
)

// EnvPrefix starts every environment variable of the server.
const EnvPrefix = "FOREMAN"

// Config is the server's bootstrap configuration.
type Config struct {
	HTTP      HTTP      `yaml:"http"`
	Data      Data      `yaml:"data"`
	Secrets   Secrets   `yaml:"secrets"`
	Log       Log       `yaml:"log"`
	Bootstrap Bootstrap `yaml:"bootstrap"`
	SSO       SSO       `yaml:"sso"`
}

// HTTP configures the listener.
type HTTP struct {
	Listen         string   `yaml:"listen" default:"127.0.0.1:8080" desc:"Address to listen on."`
	ExternalURL    string   `yaml:"external_url" desc:"Origin browsers and agents use, such as https://foreman.example.com. Default: http:// and the listen address."`
	TrustedProxies []string `yaml:"trusted_proxies" desc:"Addresses or prefixes of reverse proxies whose X-Forwarded-For is believed."`
	TLSCert        string   `yaml:"tls_cert" desc:"PEM certificate file; enables HTTPS together with tls_key."`
	TLSKey         string   `yaml:"tls_key" desc:"PEM private key file."`
}

// Data configures where state is kept.
type Data struct {
	Dir      string `yaml:"dir" default:"data" desc:"Directory of the database, the generated master key and run storage."`
	Database string `yaml:"database" desc:"SQLite file. Default: foreman.db in the data directory."`
}

// Secrets configures encryption at rest.
type Secrets struct {
	MasterKey config.Secret `yaml:"master_key" desc:"Base64 key of 32 bytes that encrypts stored secrets. Default: the file master.key in the data directory, created on first start."`
}

// Log configures logging.
type Log struct {
	Level  string `yaml:"level" default:"info" desc:"debug, info, warn or error."`
	Format string `yaml:"format" default:"json" desc:"json or text."`
}

// Bootstrap creates the first administrator while no user exists.
type Bootstrap struct {
	Username string        `yaml:"username" default:"admin" desc:"Name of the first administrator."`
	Password config.Secret `yaml:"password" desc:"Password of the first administrator. Used only while no user exists."`
}

// SSO configures sign-in through OpenID Connect providers.
type SSO struct {
	Providers []SSOProvider `yaml:"providers" desc:"OpenID Connect providers shown on the sign-in page. Set in the YAML file only."`
	// Accounts says who may get an account on a first sign-in.
	Accounts SSOAccounts `yaml:"accounts"`
	// SecondFactor asks users who turned on two-factor authentication in
	// Foreman for their code after an SSO sign-in too.
	SecondFactor bool `yaml:"second_factor" desc:"Ask for Foreman's own second factor after an SSO sign-in, for providers that do not enforce one."`
}

// SSOProvider is one OpenID Connect provider.
type SSOProvider struct {
	ID           string        `yaml:"id" desc:"Short name used in URLs: lower case letters, digits, - and _."`
	Label        string        `yaml:"label" desc:"Text of the sign-in button, such as Sign in with Okta."`
	Issuer       string        `yaml:"issuer" desc:"The provider's issuer URL, exactly as in its tokens."`
	ClientID     string        `yaml:"client_id"`
	ClientSecret config.Secret `yaml:"client_secret" desc:"A reference such as env:OKTA_CLIENT_SECRET or file:/run/secrets/okta. Empty for a public client."`
	Scopes       []string      `yaml:"scopes" desc:"Scopes besides openid. Default: email and profile."`
	GroupsClaim  string        `yaml:"groups_claim" desc:"Claim with the user's groups, for accounts.groups. Default: groups."`
	CA           string        `yaml:"ca_file" desc:"PEM file of the certificate authority of a provider behind a private CA."`
	// AllowPrivate allows a provider on this machine or a private network.
	AllowPrivate bool `yaml:"allow_private_network" desc:"The provider is on this machine or a private network."`
}

// SSOAccounts are the rules for accounts made on a first SSO sign-in.
type SSOAccounts struct {
	Create       bool     `yaml:"create" desc:"Make an account on a first SSO sign-in that meets the rules below. Off: only users who linked the identity may sign in with it."`
	Role         string   `yaml:"role" default:"viewer" desc:"Role of accounts made on a first sign-in: viewer, operator, editor or admin."`
	EmailDomains []string `yaml:"email_domains" desc:"Allowed e-mail domains; the address must be verified."`
	Groups       []string `yaml:"groups" desc:"Groups of which the user must be in one."`
	Tenants      []string `yaml:"tenants" desc:"Microsoft Entra tenant IDs allowed."`
	HostedDomain []string `yaml:"hosted_domains" desc:"Google Workspace domains allowed."`
}

// DatabasePath returns the SQLite file.
func (c Config) DatabasePath() string {
	if c.Data.Database != "" {
		return c.Data.Database
	}
	return filepath.Join(c.Data.Dir, "foreman.db")
}

// MasterKeyPath returns the file the master key is kept in when none is
// configured.
func (c Config) MasterKeyPath() string { return filepath.Join(c.Data.Dir, "master.key") }

// PublicURL returns the origin clients use, without a trailing slash.
func (c Config) PublicURL() string {
	if c.HTTP.ExternalURL != "" {
		return strings.TrimRight(c.HTTP.ExternalURL, "/")
	}
	scheme := "http"
	if c.HTTP.TLSCert != "" {
		scheme = "https"
	}
	host := c.HTTP.Listen
	if strings.HasPrefix(host, ":") {
		host = "localhost" + host
	}
	return scheme + "://" + host
}

var ssoID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// Validate implements the check that runs after loading.
func (c Config) Validate() error {
	var errs []error
	if c.HTTP.ExternalURL != "" {
		u, err := url.Parse(c.HTTP.ExternalURL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || strings.Trim(u.Path, "/") != "" {
			errs = append(errs, fmt.Errorf("http.external_url: %q is not an http(s) origin", c.HTTP.ExternalURL))
		}
	}
	seen := map[string]bool{}
	for i, p := range c.SSO.Providers {
		at := fmt.Sprintf("sso.providers[%d]", i)
		switch {
		case !ssoID.MatchString(p.ID):
			errs = append(errs, fmt.Errorf("%s.id: %q must be 1 to 32 lower case letters, digits, - or _", at, p.ID))
		case seen[p.ID]:
			errs = append(errs, fmt.Errorf("%s.id: %q is used twice", at, p.ID))
		}
		seen[p.ID] = true
		if u, err := url.Parse(p.Issuer); err != nil || u.Host == "" || u.Scheme != "https" && (u.Scheme != "http" || !p.AllowPrivate) {
			errs = append(errs, fmt.Errorf("%s.issuer: %q must be an https URL", at, p.Issuer))
		}
		if p.ClientID == "" {
			errs = append(errs, fmt.Errorf("%s.client_id: required", at))
		}
	}
	switch c.SSO.Accounts.Role {
	case "viewer", "operator", "editor", "admin":
	default:
		errs = append(errs, fmt.Errorf("sso.accounts.role: %q is not viewer, operator, editor or admin", c.SSO.Accounts.Role))
	}
	if c.SSO.Accounts.Create && len(c.SSO.Accounts.EmailDomains)+len(c.SSO.Accounts.Groups)+len(c.SSO.Accounts.Tenants)+len(c.SSO.Accounts.HostedDomain) == 0 {
		errs = append(errs, errors.New("sso.accounts.create: name who may get an account in email_domains, groups, tenants or hosted_domains; otherwise anyone the provider signs in gets one"))
	}
	if (c.HTTP.TLSCert == "") != (c.HTTP.TLSKey == "") {
		errs = append(errs, errors.New("http.tls_cert and http.tls_key must be set together"))
	}
	return errors.Join(errs...)
}

// Load reads the configuration from a YAML file, the environment and flags.
func Load(path string, optional bool, flags map[string]string) (*config.Loaded[Config], error) {
	return config.Load[Config](config.Options{
		Path: path, FileOptional: optional, Prefix: EnvPrefix, Flags: flags,
		AllowEnv:           []string{EnvPrefix + "_CONFIG"},
		ExcludeEnvPrefixes: []string{EnvPrefix + "_AGENT_", EnvPrefix + "_RUNNER_"},
	})
}
