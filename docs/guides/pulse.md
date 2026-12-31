# Pulse

Pulse is an event bus on NATS. Foreman connects to it for two things, each optional:

- **Pulse triggers** start runs when events arrive on a subject ([triggers](triggers.md#pulse)).
- **Run events**: Foreman publishes an event when a run starts and when it ends, for dashboards, alerts or other
  systems to act on.

## Connect

Under **Settings → Pulse** (`settings:manage`):

| Field | |
|---|---|
| Enabled | Keep a connection while on |
| URL | Pulse's NATS address; default `nats://127.0.0.1:4222` |
| Credentials | A NATS `.creds` file for Foreman, encrypted with the master key and never shown again |
| CA | Pulse's certificate authority in PEM, when it is not publicly trusted |
| Publish | Publish run events |
| Subject | The prefix of published subjects; default `evt.foreman` |

The page shows the connection's state (off, connecting, connected or error, with the error) and how many triggers
listen. The readiness check `/readyz` includes it, as a check that does not make the server unready.

**Grants.** With credentials, Foreman's subscriptions are durable: events that arrive while Foreman is down are delivered
when it is back. That needs a `durable` grant on Pulse, and **a missing grant shows as a timeout**, not as a refusal.
Without credentials, a trigger starts again from the time of its last delivery, and events already taken are
recognised by their ID.

## Run events

With **Publish** on, every run publishes two events:

| Subject | Type | When |
|---|---|---|
| `<subject>.run.started` | `foreman.run.started.v1` | The run started on an agent |
| `<subject>.run.finished` | `foreman.run.finished.v1` | The run ended, in any final state |

The event ID is `<run id>:started` or `<run id>:finished`, so Pulse drops repeats. Foreman publishes from a stored
cursor, in order: events of runs that started or ended while Pulse was away are published when it is back. When
publishing is first turned on, it starts from that moment, not from the history.

```json
{
  "id": "run_01JF8Q4W3G2N5V7X9Z0B1C2D3E",
  "name": "parse-feed/12",
  "task": "parse-feed",
  "number": 12,
  "state": "succeeded",
  "trigger": "schedule",
  "started_at": "2026-12-17T07:00:04Z",
  "finished_at": "2026-12-17T07:01:13Z",
  "tokens": 9412,
  "cost_usd": "0.05",
  "url": "https://foreman.example.com/tasks/parse-feed/runs/12"
}
```

`reason` says why the run ended, when there is one. `url` uses `http.external_url`. A one-off run has `task` set to
`one_off`, its `name` is `one_off/<number>`, and its `url` ends in `/tasks/one_off/runs/<number>`.

Both directions are at least once. A trigger records the event ID with the run it starts, in one transaction, so an
event delivered twice starts one run.
