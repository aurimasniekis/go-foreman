# Security

## Reporting a vulnerability

Report vulnerabilities privately through GitHub's **Report a vulnerability** button on the repository's Security tab.
Please do not open a public issue. Include the version (`foreman version`), what an attacker needs, and the steps to
reproduce. Only the latest release receives fixes.

## Security model

Foreman assumes that **everything inside a run container is hostile**: the task's input, what the model writes, and
every program it runs. Instructions in a prompt are not a security control; the limits below hold whatever the model
does.

| Boundary | Assumption | Control |
| --- | --- | --- |
| Run container → host | Hostile | No privileges or capabilities, non-root, no Docker socket, no host mounts but the agent's Claude Code (read-only, the agent's own choice of directory), private namespaces, CPU, memory, process and disk limits. A run without limits is refused |
| Run container → network | Hostile | No network by default. The model and MCP servers are reached only through Foreman's provider broker and MCP gateway; an allowlist policy adds named hosts through an egress proxy |
| Run container → credentials | Hostile | A run-scoped token instead of an API key; the broker adds the key on the server. One credential per run, never the pool. (A Claude subscription token is the exception: the run can read it, so prefer API keys) |
| Run → tools | Hostile | Tools are allowed or denied before the run, enforced by Claude Code's settings and hooks in the container and again by the server's MCP gateway. There is no approval prompt, queue or API |
| Runner → agent | May be compromised | The agent fixes the run and attempt itself; sizes and rates are bounded |
| Agent → server | A host may be compromised | One token per agent, stored hashed; an agent reaches only the attempts leased to it |
| Trigger → run | Payloads are untrusted | Payloads fill declared inputs only, then JSON Schema validation; webhooks need the trigger's secret |
| Artifact → browser | Output is hostile | Sanitized rendering, a strict content security policy, downloads served as attachments in a sandbox |

Stored secrets (provider credentials, MCP server headers, Pulse credentials, webhook secrets) are encrypted with a
master key and never returned by the API, written to logs, events, artifacts or the audit log; the API shows only
their last characters. Passwords and tokens are stored as hashes. Every change, by anyone and through any surface,
is in a tamper-evident audit log.

People sign in with a password and optional two-factor authentication, or with OpenID Connect. Roles (viewer,
operator, editor, admin) set what each person and API token may do; the API, the admin MCP server and Terraform
enforce the same permissions.

`internal/app/security_test.go` and `internal/sandbox/configure_internal_test.go` check these rules across the whole
API and every container network policy. [docs/architecture.md](docs/architecture.md) explains the design.

## What an operator must protect

- **The master key**, which decrypts every stored secret. Keep it out of backups of the data directory.
- **The execution hosts.** An agent controls its host's Docker engine, so anyone who controls an agent controls the host.
- **The `full` network policy**, which puts a run on Foreman's `foreman-runs` bridge with unrestricted outbound access
  (the internet and whatever the Docker host can reach; runs on it cannot reach each other). Allow it only for tasks
  that need it.
