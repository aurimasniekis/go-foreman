# Events and webhooks

What Foreman records during a run, how to follow it, and what goes in and out of Foreman as events.

## Run events

Everything that happens in a run is an event, in one form for the live view, the history and every runtime. The run
page, `GET /api/v1/runs/{run}/events` and the stream below all show the same events.

```json
{
  "v": 1,
  "run_id": "run_01JF8Q4W3G2N5V7X9Z0B1C2D3E",
  "attempt": 1,
  "seq": 14,
  "time": "2026-12-17T07:00:09.512Z",
  "type": "tool.call",
  "source": "runtime",
  "correlation_id": "toolu_01…",
  "payload": { "kind": "read", "tool": "Read", "title": "Read /foreman/input.json", "input": { "file_path": "/foreman/input.json" } }
}
```

`seq` starts at 1 and has no gaps within a run. `correlation_id` links a tool call to its result. `source` is
`server`, `agent`, `runner` or `runtime` (Claude Code).

| Type | Payload |
|---|---|
| `run.state` | `state`, `reason`, `message`: a change of the run's state |
| `log` | `level`, `message`: what Foreman itself is doing |
| `session.started` | `runtime`, `version`, `model`: Claude Code started |
| `prompt` | `text`: what was typed into the session |
| `message` | `text`: Markdown the model wrote |
| `thinking` | `text`: the model's thinking, when shown |
| `tool.call` | `kind` (`command`, `read`, `edit`, `write`, `search`, `web`, `mcp`, `result`, `subagent`, `plan`, `other`), `tool`, `server` for MCP tools, `title`, `input` |
| `tool.result` | `status` (`ok`, `error`, `denied`, `interrupted`), `output`, `stderr`, `file` (a changed file with its diff hunks), `duration_ms` |
| `usage` | `models`: tokens per model so far (`input`, `output`, `cache_read`, `cache_write`, `cache_write_1h`), `context_percent`, `final` |
| `result.accepted`, `result.rejected` | `kind`, `name`, `size`, and `problems` when rejected |
| `error` | `code`, `message`, `status` (the provider's HTTP status), `retrying` |

A text is cut at 128 KB, with `size` giving its full length; the complete transcript is kept as a log file of the run.

## Following a run

`GET /api/v1/runs/{run}/stream` is a Server-Sent Events stream (`runs:read`). It sends every event after `?after=<seq>`
(or the `Last-Event-ID` header) as an `event` with the sequence number as its ID, then new ones as they happen, and ends
with an `end` event once the run has finished and everything was sent. A reconnecting client resumes where it stopped.

```sh
curl -N -H "Authorization: Bearer $FOREMAN_TOKEN" \
  "https://foreman.example.com/api/v1/runs/run_01JF8Q4W3G2N5V7X9Z0B1C2D3E/stream?after=0"
```

`GET /api/v1/runs/{run}/terminal/stream` streams the container's terminal the same way (`runs:sensitive`), and
`GET /api/v1/changes` streams changes to every object a signed-in client can see, which is how the web app stays live.

## Webhooks in

A webhook trigger takes `POST /hooks/<trigger id>` with a secret or an HMAC signature, and answers with what became of
the delivery: `202` and the run's name, `200` for a duplicate or a delivery its condition filtered out, `422` when it
was rejected. Details are in [triggers](../guides/triggers.md#webhooks).

## Events out

Foreman does not call webhooks of its own. It publishes `foreman.run.started.v1` and `foreman.run.finished.v1` to
[Pulse](../guides/pulse.md#run-events), from which other systems can be notified.
