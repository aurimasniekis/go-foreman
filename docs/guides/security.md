# Sign-in, roles and tokens

How people and programs sign in to Foreman, what each may do, and how it is recorded. What Foreman protects and from
whom is in the [security model](../../SECURITY.md).

## People

People sign in with a username and password, or with [single sign-on](configuration.md#single-sign-on) through any
OpenID Connect provider. Under **Settings → Authentication** each person manages their own password, two-factor
authentication (an authenticator app, with recovery codes shown once), linked single sign-on identities and signed-in
sessions. Sensitive account changes ask for the password, or the second factor, again when the sign-in is not recent.

Administrators manage people under **Settings → Users & Access** (`users:manage`): add them, set their role, disable
them, and reset a lost second factor. A reset signs the user out everywhere, also an administrator who resets their own
through the API.

The browser session is a cookie; requests that change something also carry a CSRF token. Sign-in works only at
`http.external_url`.

## Roles and permissions

Most API operations need one permission. Starting a one-off run needs two, and so does running one again. The web app offers only what the person may do.

| Permission | Allows |
|---|---|
| `tasks:read` | See tasks, their revisions, triggers and deliveries, and the definition of a one-off run |
| `tasks:write` | Create, change and delete tasks and triggers; rotate webhook secrets; restore or clear kept state; with `tasks:run`, start a one-off run |
| `tasks:run` | Start runs of tasks; with `tasks:write`, start one-off runs |
| `runs:read` | See runs and their events, Home, usage and the versions a task keeps |
| `runs:cancel` | Cancel runs |
| `runs:sensitive` | See a run's terminal, raw logs and workspace archive, and the files a task keeps between runs |
| `artifacts:read` | Download submitted results |
| `agents:read`, `agents:manage` | See execution agents; add, change and remove them |
| `credentials:read`, `credentials:manage` | See credentials (never their secrets) and pools; add, change and remove them |
| `mcp:read`, `mcp:manage` | See MCP servers; add, change and remove them |
| `settings:read`, `settings:manage` | See settings, images, prices, health and metrics; change them |
| `users:manage` | Manage people and their roles |
| `audit:read` | Read and verify the audit log |

| Role | Permissions |
|---|---|
| **viewer** | `tasks:read`, `runs:read`, `artifacts:read`, `agents:read` |
| **operator** | A viewer's, and `tasks:run`, `runs:cancel`, `runs:sensitive` |
| **editor** | An operator's, and `tasks:write`, `credentials:read`, `mcp:read`, `settings:read` |
| **admin** | Everything |

Starting a one-off run, and running one again, needs `tasks:write` and `tasks:run` together. An operator may start a task, but may not choose what a one-off run executes.

There is one team per installation: roles apply to every task.

A change is stored only while its caller may make it: the permission is checked again in the transaction that stores
it. If the session or API token has ended, the account is disabled or its role no longer gives the permission by then,
nothing is stored, the answer is `401` or `403`, and the audit log has a `denied` entry whose action is the name of the
change (such as `user.update`), without a target. A refused change of your own account or API tokens is a `failure` entry with the reason `account_changed`.

Live views (the change feed, a run's events and its terminal) end when the session or API token ends or the account's
permissions change; for a revoked token, within 30 seconds. The web app connects again, and is let in if access
remains. Other clients have to connect again themselves.

## API tokens

Programs use API tokens: scripts, CI, the [admin MCP server](admin-mcp.md) and [Terraform](../terraform.md). Make one
under **Settings → API Tokens** with a name, an expiry (90 days unless chosen otherwise) and a scope: all of your
permissions, or only some of them. The token, `foreman_at_…`, is shown **once**; Foreman keeps a hash. Send it as
`Authorization: Bearer foreman_at_…`.

A token acts for its owner: it never has more than the owner has now, so a person whose role is lowered takes their
tokens' power with them. Revoke a token on the same page.

When an administrator disables or enables an account, sets its password or resets its two-factor authentication, all of
its API tokens are revoked for good, as they are when the account is deleted. Changing your own password under
**Settings → Authentication** keeps your tokens, and so does a change to an account's name or roles.

```sh
curl -H "Authorization: Bearer $FOREMAN_TOKEN" https://foreman.example.com/api/v1/tasks
```

Execution agents have tokens of their own (`fag_…`), made with the agent; they can do nothing but serve their own runs.
An agent's token, like a webhook's secret, is checked again when the result is stored: see
[execution agents](execution-agents.md) and [triggers](triggers.md).

## The audit log

Every change, by anyone and through any surface (the web app, the API, the admin MCP server, Terraform, triggers), is
in the audit log under **Settings → Audit Logs** (`audit:read`): who, what, on which object, from which address, through
which surface, and whether it succeeded. Sign-ins and failed sign-ins are there too.

![Audit Logs: changes to an MCP server, tasks, triggers and runs, newest first, each with its actor, target, address and outcome](../../site/public/screenshots/audit-log.png "The audit log")

The log is a **hash chain**: each entry carries the hash of the one before it, so editing, deleting or reordering
entries in the database is detected. **Verify** (`POST /api/v1/audit-events/verify`) walks the chain and says whether it
is intact and, if not, where it breaks. Details of entries are encrypted with the master key.

## The master key

`secrets.master_key` encrypts every stored secret: credentials, MCP server headers, Pulse credentials, webhook secrets,
two-factor seeds and audit details. Without a configured key, Foreman makes `master.key` in the data directory on
first start. Keep a copy **apart from the backups**: a backup without the key restores everything except those secrets,
and the key without the backup is useless to a thief ([backup](backup.md)).
