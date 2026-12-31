# Runs

A run is one execution of a task, named after it: `parse-feed/12` is the twelfth run of Parse feed. It records the task
revision, the input, how it was started (by hand, a schedule, a webhook or Pulse) and by whom, and everything that
happened. Seeing runs needs `runs:read`; starting one `tasks:run` (a [one-off run](#one-off-runs) needs `tasks:write`
too); cancelling one `runs:cancel`; the container's terminal, the raw logs and what a task keeps need `runs:sensitive`
([roles](security.md#roles-and-permissions)).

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

**Cancel** stops an active run: a queued run never starts, a running one has its container stopped. **Run again** starts
a new run of the task's current revision with the same input, and records which run it repeats. A one-off run starts
again from its own definition, and that needs `tasks:write` as well.

## One-off runs

A one-off run has no task. You give its definition when you start it: what a task's specification holds, such as the
prompt, model, container, network, tools, result and limits. It is named `one_off/17` and listed with the other runs.
Its definition is kept with the run, so retention takes it with the run.

It is not a task. A one-off run has no memory, storage or kept workspace, no input form and no triggers. It does not
wait for other one-off runs: several run at once. Without a name, its name is the first line of its prompt, cut to 80
characters.

Starting one needs `tasks:write` and `tasks:run`. It chooses its own prompt, image, credential, network and tools, which
is what writing a task and running it allow. Seeing one needs `runs:read`, as for any run: that shows its rendered
prompt, its environment variables and its settings, so put no secrets in them. The definition it was started from, which
**Edit and run again** and **Save as a task** use, also needs `tasks:read` ([roles](security.md#roles-and-permissions)).

### In the web app

**One-off run**, on **Runs** or **Tasks** or in the command palette, opens the task editor without what only a saved
task has: no General tab, input, concurrency, memory, storage or triggers. The name is at the top of **Prompt**. **Run**
starts the run and opens its page.

A finished one-off run offers these. **Run again** needs `tasks:write` and `tasks:run`, **Save as a task** `tasks:read`
and `tasks:write`, and **Edit and run again** all three:

- **Run again** starts it again from its own definition.
- **Edit and run again** opens the form filled in with its definition. The run does not change.
- **Save as a task** opens the new task form filled in with it. Nothing is saved until **Create task**.

### Through the API

`POST /api/v1/runs` takes the definition as `spec`, as a task's is, without `input_schema`, `concurrency`, `persistence`
or a kept workspace. `name` and `prompt` are required; an empty `name` becomes the first line of the prompt.

```sh
curl -X POST https://foreman.example.com/api/v1/runs \
  -H "Authorization: Bearer $FOREMAN_TOKEN" \
  -H "Idempotency-Key: changelog-review-1" \
  -H "Content-Type: application/json" \
  -d '{"spec": {
        "name": "",
        "prompt": "Read https://github.com/acme/api/blob/main/CHANGELOG.md and list the breaking changes since 1.0.",
        "runtime": {"model": "claude-opus-5-6"},
        "container": {"network": {"policy": "allowlist", "hosts": ["github.com", "api.anthropic.com"]}},
        "tools": {"builtin": ["WebFetch"]},
        "result": {"type": "markdown"},
        "limits": {"cost_usd": "2"}}}'
```

The answer is `201 Created` with the run: `"name": "one_off/17"` and `"one_off": true`.

> `WebFetch` asks `api.anthropic.com` whether a host is safe before it fetches from it, so an allowlist needs that host
> too.

Send an `Idempotency-Key` header of 8 to 128 printable ASCII characters without spaces to make a retry safe. For 24
hours, the same key with the same definition returns the first run and starts nothing. The same key with another
definition is refused with `409`. A request that failed is not kept, so it may be sent again with its key. Keys belong
to the user, and each API token has its own. They are kept in memory: a restart of the server forgets them, so a retry
after one may start a second run.

Retention deletes a one-off run like any other, and its definition goes with it. Its usage stays under **One-off runs**
([usage](usage.md)).
