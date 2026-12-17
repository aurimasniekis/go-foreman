# Monitoring

| Endpoint | Use |
|---|---|
| `GET /healthz` | Liveness: the process answers |
| `GET /readyz` | Readiness: the database answers and the data directory is writable; disk space and Pulse are reported without making it unready |
| `GET /metrics` | Prometheus metrics; needs a token with `settings:read` |
| **Settings → System Health** | The same checks and numbers in the web app |
| [Pulse](pulse.md) | An event when each run starts and ends |

`foreman healthcheck` probes `/readyz` (or `-url`) and exits non-zero when it is not ready; the container image uses
it as its health check.

## Metrics

Besides Go runtime, process, HTTP request and database size metrics:

| Metric | |
|---|---|
| `foreman_runs{state}` | Runs not yet ended, by state |
| `foreman_runs_queued_oldest_seconds` | How long the oldest queued run that may start has waited |
| `foreman_runs_finished{state}` | Runs that ended in the last 24 hours, by outcome |
| `foreman_run_tokens_24h` | Tokens used by runs that ended in the last 24 hours |
| `foreman_run_cost_usd_24h` | Their cost in US dollars, where priced |
| `foreman_agents{status}` | Execution agents: online, offline, draining or disabled |
| `foreman_agent_runs{agent}`, `foreman_agent_capacity{agent}` | Runs an online agent holds, and how many it takes |

A scrape configuration:

```yaml
scrape_configs:
  - job_name: foreman
    scheme: https
    authorization:
      credentials_file: /etc/prometheus/foreman-token   # an API token scoped to settings:read
    static_configs:
      - targets: [foreman.example.com]
```

Worth alerting on: `foreman_runs_queued_oldest_seconds` growing (no agent can take runs, or no credential is
usable), `foreman_agents{status="offline"}` above zero, and a rise in `foreman_runs_finished{state="failed"}`.

## Logs

The server and the agent log to standard error, as JSON by default (`log.format: text` for people), at `log.level`
`info` unless set otherwise.
