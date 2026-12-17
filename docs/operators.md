# Running Foreman

This guide is now split into pages of its own, in [guides/](guides/), which are also the Operators section of the
[documentation website](https://aurimasniekis.github.io/go-foreman/):

| Page | Covers |
|---|---|
| [Installation](guides/install.md) | What runs where, Docker Compose, building from source, the first start, the run image |
| [Configuration](guides/configuration.md) | Keys, secrets, a reverse proxy, single sign-on, the commands |
| [Execution agents](guides/execution-agents.md) | Adding agents, placement, what a run's container may do |
| [Credentials and pools](guides/credentials.md) | API keys and subscription tokens, health, pools |
| [Sign-in, roles and tokens](guides/security.md) | People, roles and permissions, API tokens, the audit log, the master key |
| [Backup and restore](guides/backup.md) | What to back up, `foreman backup`, restoring |
| [Upgrading](guides/upgrade.md) | Migrations, snapshots, versions |
| [Monitoring](guides/monitoring.md) | Health checks, metrics, logs |
| [Pulse](guides/pulse.md) | The connection, run events |
| [Memory and storage](guides/memory.md) | What tasks keep between runs |
| [Terraform](terraform.md) | The TerraLink provider |

The configuration keys and environment variables are generated into [reference/](reference/).
