# Triggers

A trigger starts runs of a task without a person: on a **schedule**, when a **webhook** is called, or when a **Pulse**
event arrives. A task can have any number of triggers, on its **Triggers** tab, through the API
(`/api/v1/tasks/{task}/triggers`), the [admin MCP server](admin-mcp.md) or [Terraform](../terraform.md)
(`tl_foreman_trigger`). Changing triggers needs `tasks:write`.

![The Triggers tab of Parse feed: a webhook with its address, its condition and its last delivery, and a schedule on weekday mornings with its next starts](../../site/public/screenshots/task-triggers.png "Triggers of a task")

Every trigger has:

| Field | |
|---|---|
| `name` | Shown in the run list as how the run was started |
| `enabled` | A disabled trigger starts nothing; a disabled task's triggers start nothing either |
| `input` | The run's input, as JSON with placeholders: `{"feed_url": "{{ payload.url }}", "limit": 10}`. A value that is only one placeholder keeps its type (a number stays a number); a placeholder whose value is missing leaves the field out, so the input schema's default applies |
| `condition` | Webhooks and Pulse only: an expression that must be true for a delivery to start a run ([below](#conditions)) |

What the placeholders and the condition can see depends on the kind:

| Kind | Names |
|---|---|
| Schedule | `schedule.time` (the time it was due, RFC 3339), `schedule.late` (true when it fires after downtime), `trigger.name` |
| Webhook | `payload` (the JSON body), `headers` (lowercase names; the secret and signature headers are left out), `query`, `trigger.name` |
| Pulse | `event.id`, `event.type`, `event.subject`, `event.source`, `event.time`, `event.data` (JSON when it is, else text), `trigger.name` |

The run's input is checked against the task's input schema like any other. A delivery whose input does not fit is
kept as **rejected**, with the reason, and starts nothing.

## Schedules

| Field | |
|---|---|
| `schedule.cron` | Five fields (`0 7 * * 1-5`) or a macro such as `@daily` or `@hourly` |
| `schedule.timezone` | An IANA time zone, such as `Europe/Vilnius`; default `UTC`. Daylight saving changes are handled |
| `schedule.missed` | When Foreman was down at a time it was due: `skip` (the default) starts nothing for it, `once` starts one run for the latest missed time |

The editor shows the next times it will fire. A schedule fires once per due time even when several servers or restarts
are involved: the time is the delivery's identity.

## Webhooks

A webhook trigger has an address, `POST <external_url>/hooks/<trigger id>`, and a secret. The secret is shown **once**,
when the trigger is made or its secret rotated; afterwards only its hint is shown.

The caller proves it knows the secret in one of two ways:

```sh
# As a bearer token
curl -X POST https://foreman.example.com/hooks/trg_01J… \
  -H "Authorization: Bearer $SECRET" \
  -H "Content-Type: application/json" \
  -d '{"url": "https://hnrss.org/frontpage"}'

# Or by signing the body: HMAC-SHA256 with the secret, as GitHub does
sig=$(printf '%s' "$BODY" | openssl dgst -sha256 -hmac "$SECRET" -hex | sed 's/.* //')
curl -X POST https://foreman.example.com/hooks/trg_01J… -H "X-Hub-Signature-256: sha256=$sig" -d "$BODY"
```

`X-Foreman-Signature` takes the same `sha256=<hex>` value. The body is optional, at most 1 MiB, and must be JSON when
present.

The secret, and whether the trigger is enabled, are checked again when the call is stored: a call still under way when
you rotate the secret or disable the trigger is refused with `401` or `409`.

| Answer | When | Body |
|---|---|---|
| `202 Accepted` | A run was started (or queued) | `{"delivery": "dlv_…", "status": "started", "run": "parse-feed/12"}` |
| `202 Accepted` | The task's overlap policy is `skip` and a run is active | `status: "skipped"`, with the reason |
| `200 OK` | The same delivery arrived before | `status: "duplicate"`, with the first delivery's outcome |
| `200 OK` | The condition was not met | `status: "filtered"`, with the reason |
| `422` | The input did not fit the schema, or the task is disabled | `status: "rejected"`, with the reason |
| `401` | No secret, a wrong one, or a bad signature | A problem document |
| `404` | No such webhook | |
| `409` | The trigger is disabled | |
| `413` | The body is larger than 1 MiB | |

**Duplicates.** A delivery is recognised by a header: the one named in `webhook.dedupe_header`, or else
`Idempotency-Key`, `X-Request-Id` or `X-GitHub-Delivery`. A repeated delivery starts nothing and gets the first one's
answer, so a sender may retry safely. Without such a header, every call is a new delivery.

## Pulse

Pulse is an event bus on NATS. Once the connection is set up under
**Settings → Pulse** ([Pulse](pulse.md)), a Pulse trigger subscribes to a subject, such as `evt.github.push` or
`evt.pulse.state.changed.>` (NATS wildcards: `*` for one token, `>` for the rest), and every event on it starts a run.

The event's ID is the delivery's identity (`event:<id>`), so an event delivered twice starts one run. With credentials
the subscription is durable: events that arrive while Foreman is down are delivered when it is back.

## Conditions

A webhook or Pulse trigger may have a `condition`: an [expr-lang](https://expr-lang.org/) expression over the same
names as its input. A delivery starts a run only when it is true. Schedules have no condition.

```text
event.data.value >= 30
payload.action == "opened" && headers["x-github-event"] == "issues"
(event.data?.value ?? 0) >= 30
"urgent" in payload.labels
```

For example, a Pulse trigger on `evt.pulse.state.changed.playhead.liked_count` with the condition
`event.data.value >= 30` starts a run only once the state's value reaches 30: a Pulse state change carries the state
in `event.data`, its value in `event.data.value`.

- A missing field is `nil`. Use `?.` and `??` when a field may be absent.
- The condition is checked when the trigger is saved: an unknown name, a syntax error or an expression that is not
  true or false is refused. The editor checks it as you type, against an example delivery
  (`POST /api/v1/triggers/check-condition`).
- A delivery that does not meet it is kept as **filtered** with the reason (*The condition is false.*), starts nothing,
  and a webhook answers `200`. A trigger keeps its latest 100 filtered deliveries.
- A condition that cannot be evaluated for a delivery, such as comparing text with a number, filters it too, with the
  error as the reason, and shows as the trigger's last problem until a delivery gets through.

The reasons for conditions in Foreman rather than in the sender are in
[decision D13](../architecture.md#d13-trigger-conditions-are-expr-lang-expressions-checked-before-a-run-exists).

## Deliveries

Every arrival is a **delivery**, listed under the trigger with its status, the run it started, the reason and the
payload (its first 16 KB):

| Status | |
|---|---|
| `started` | A run was made |
| `skipped` | The task's overlap policy is `skip` and a run was active |
| `filtered` | The condition was not met |
| `rejected` | The run was refused: an input that does not fit, or a disabled task |

A run started by a trigger records the trigger, the delivery and the sender's delivery ID, if any.

Delivery is **at least once** with duplicates recognised, not exactly once: a sender that retries without a dedupe
header, or a Pulse event published twice with two IDs, starts two runs.
