# Runs

A run is one execution of a task, named after it: `parse-feed/12` is the twelfth run of Parse feed. It records the task
revision, the input, how it was started (by hand, a schedule, a webhook or Pulse) and by whom, and everything that
happened. Seeing runs needs `runs:read`; starting one `tasks:run`; cancelling one `runs:cancel`; the container's
terminal, the raw logs and what a task keeps need `runs:sensitive` ([roles](security.md#roles-and-permissions)).

## Lifecycle

```mermaid
stateDiagram-v2
    [*] --> queued
    queued --> assigned --> preparing --> starting --> running --> finalizing
    finalizing --> succeeded
    finalizing --> failed
    running --> budget_exceeded
    running --> timed_out
    assigned --> lost
    running --> lost
    queued --> cancelled
    running --> cancelled
    lost --> queued: retry allowed
```

| State | Means |
|---|---|
| `queued` | Waiting for room: the task's concurrency, the installation's limit on runs at once, or a free agent that may take it |
| `assigned`, `preparing`, `starting` | An agent took it, pulls the image if needed and starts the container |
| `running` | Claude Code is at work |
| `finalizing` | The result, logs and files are being uploaded and checked |
| `succeeded` | It submitted a valid result (or the task needs none) |
| `failed` | It reported a failure, never submitted its result, waited for a person, or something outside it failed; the reason says which |
| `timed_out`, `budget_exceeded` | It reached its time limit or a token, cost, turn or MCP call budget |
| `cancelled` | Someone cancelled it, or a newer run replaced it (overlap `replace`) |
| `lost` | Its agent stopped reporting and the lease ran out. It is queued again when the task's retries and the cause allow it |

Every change of state is recorded with a reason. No state waits for a person.

Common failure reasons: `task_failed` (the model called `report_failure`), `result_missing`, `interaction_required`
(Claude Code waited for a person, and the session was ended), `start_timeout`, `stalled`, `provider_error`,
`provider_limited` (the credential reached a limit of the provider), `credential_rejected`, `disk_exceeded` and
`image_incompatible` (the image lacks what the task needs, such as `/storage`).

## Attempts

A run has one or more attempts. Each attempt has its own ID and lease, and every write from an agent names the
attempt, so a host that comes back after its attempt was given to another cannot overwrite anything: its writes are
refused and it removes its container. When the server or an agent restarts, runs in flight continue once the agent
reconnects, or are retried when their lease ends. Foreman does not promise exactly-once execution: a run that is tried
again may repeat outside effects of the first attempt.

## Watching a run

The run page follows the run live and shows the same views afterwards ([the web app](web-app.md#a-run)): the
transcript with every tool call and its result, the file changes as diffs, the container's terminal (live, then as a
recording to replay or download as an asciinema `.cast`), the attempts, and the resolved configuration.

![File changes of a Parse feed run: one line of /storage/last-run.txt replaced, and the report written as a new file](../../site/public/screenshots/run-files.png "File changes as diffs")

Through the API, `GET /api/v1/runs/{run}/events` pages through the run's events and `GET /api/v1/runs/{run}/stream`
follows them as Server-Sent Events from a given sequence number ([events](../reference/events.md)).

## Results and files

The result is shown on the run page: text and Markdown rendered (sanitized), JSON as data, reports rendered, files
listed for download. Files are served as plain text or as attachments, with a strict content security policy, because
whatever a run writes is treated as hostile. Results are kept for `retention.artifacts_days`, logs and recordings for
`retention.logs_days` ([tasks](tasks.md#retention-and-persistence)).

## Cancel and run again

**Cancel** stops an active run: a queued run never starts, a running one has its container stopped. **Run again**
starts a new run of the task's current revision with the same input, and records which run it repeats.
