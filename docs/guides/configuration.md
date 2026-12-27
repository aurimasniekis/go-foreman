# Configuration

The server reads its configuration from, in rising order of precedence:

1. its defaults;
2. a YAML file: `-config <file>`, or `FOREMAN_CONFIG`, or `foreman.yaml` in the working directory if there is one;
3. environment variables, `FOREMAN_` and the key in capitals with `_` for `.` (`http.listen` is `FOREMAN_HTTP_LISTEN`);
4. flags, `-<key>` (`-http.listen=0.0.0.0:8080`).

`foreman config` prints a YAML file with every key and its explanation, and `foreman config -env` a table of the
environment variables. Both are in the [configuration reference](../reference/environment.md), generated from the same
code. An environment variable that starts with `FOREMAN_` and is not a known key is reported at start, so a typo does
not go unnoticed.

The configuration holds only what the server needs before it can read its database: addresses, TLS, the data
directory, the master key, logging, the first administrator and single sign-on. Everything else (container limits,
run defaults, retention, Pulse, model prices, images) is set in the web app, the API or Terraform, and every change is
in the audit log.

## The keys

| Key | Default | |
|---|---|---|
| `http.listen` | `127.0.0.1:8080` | The address to listen on. The container image sets `0.0.0.0:8080` |
| `http.external_url` | `http://` and the listen address | The address browsers and agents use, such as `https://foreman.example.com`. Sign-in cookies, webhook addresses, SSO callbacks and links in Pulse events are built from it, and sign-in works only there |
| `http.trusted_proxies` | none | Addresses or prefixes of reverse proxies whose `X-Forwarded-For` is believed |
| `http.tls_cert`, `http.tls_key` | none | PEM files; serve HTTPS directly instead of behind a proxy |
| `data.dir` | `data` | The database, the generated master key, run files and task state |
| `data.database` | `foreman.db` in the data directory | The SQLite file |
| `secrets.master_key` | `master.key` in the data directory, made on first start | 32 bytes, base64; encrypts every stored secret |
| `log.level` | `info` | `debug`, `info`, `warn` or `error` |
| `log.format` | `json` | `json` or `text` |
| `bootstrap.username` | `admin` | The first administrator |
| `bootstrap.password` | none | Their password; used only while no user exists |
| `sso.providers` | none | OpenID Connect providers; YAML only ([below](#single-sign-on)) |
| `sso.accounts.*`, `sso.second_factor` | | Who single sign-on may let in ([below](#single-sign-on)) |

## Secrets

`secrets.master_key` and `bootstrap.password` (and an SSO provider's `client_secret`) never have to be written into the
file:

| Where | Form |
|---|---|
| Environment | `FOREMAN_SECRETS_MASTER_KEY_FILE=/run/secrets/master_key`, or the value itself in `FOREMAN_SECRETS_MASTER_KEY` |
| YAML | `master_key: env:FOREMAN_MASTER_KEY` or `master_key: file:/run/secrets/master_key` |

Generate a master key with `openssl rand -base64 32` and keep a copy apart from the backups
([security](security.md#the-master-key)).

## Behind a reverse proxy

Terminate TLS at the proxy, set `http.external_url` to the public `https://` address and `http.trusted_proxies` to the
proxy's address. The proxy must not buffer `text/event-stream` responses: live updates, run streams and the terminal
view use them. Sign-in cookies are `Secure` whenever the external address is HTTPS.

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto https;
    proxy_buffering off;          # server-sent events
    proxy_read_timeout 1h;
    client_max_body_size 0;       # agents upload results, logs and workspaces (up to 2 GiB a file)
}
```

## Single sign-on

Foreman signs people in with any OpenID Connect provider (Okta, Microsoft Entra ID, Google, Keycloak, Authentik, Dex
and others). Providers are set in the YAML file:

```yaml
sso:
  providers:
    - id: acme                     # in URLs: lowercase letters, digits, - and _
      label: Acme ID               # the text of the sign-in button
      issuer: https://id.acme.example
      client_id: foreman
      client_secret: env:FOREMAN_SSO_ACME_SECRET
      # scopes: [email, profile]           # besides openid; the default
      # groups_claim: groups               # where accounts.groups is read from
      # ca_file: /etc/foreman/acme-ca.pem  # a private CA
      # allow_private_network: true        # an issuer on this machine or a private network
  accounts:
    create: false
    role: viewer
    email_domains: [acme.example]
  second_factor: false
```

At the provider, register a confidential client with the redirect URI
`<external_url>/api/v1/auth/sso/<id>/callback`.

**Who may sign in.** With `accounts.create` off (the default), single sign-on signs in only people who already have a
Foreman account and linked the identity to it: they sign in with their password once and press **Link** under
**Settings → Authentication**. With it on, a first sign-in makes an account with `accounts.role`, but only for someone
who meets at least one rule: a verified address in `email_domains`, membership of one of `groups`, a Microsoft Entra
tenant in `tenants`, or a Google Workspace domain in `hosted_domains`. Foreman refuses to start with `create` on and
no rule.

People can unlink an identity on the same page, except the last way they can sign in. Linking one to an account with
two-factor authentication needs a session that has passed it. Unlinking also ends older single sign-on sessions whose
provider is no longer configured. `second_factor: true` asks for Foreman's own two-factor code after a single sign-on,
for providers that do not enforce one.

## The commands

| Command | |
|---|---|
| `foreman serve` | Run the server |
| `foreman demo` | Run the server with example data ([try it locally](try-locally.md)) |
| `foreman create-admin [-username admin]` | Make an administrator, with the password read from standard input, while the server is stopped |
| `foreman backup [-o file]` | Write a consistent copy of the database, safe while the server runs ([backup](backup.md)) |
| `foreman healthcheck [-url …] [-timeout …]` | Probe `/readyz` (default `http://127.0.0.1:8080/readyz`); exit non-zero when not ready |
| `foreman config [-env]` | Print the example YAML, or the environment variables |
| `foreman openapi` | Print the OpenAPI document of the API |
| `foreman version` | Print the version |

Every command that opens the data directory takes `-config` and the same keys as flags.
