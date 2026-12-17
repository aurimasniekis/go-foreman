# Architecture

Foreman runs autonomous AI agents in disposable Docker containers. This document records how it is built and why. Facts
marked *(spike)* were observed on 2026-12-17 with Claude Code 2.1.351 and herdr-core 0.1.23 in a real container, against
a scripted fake Messages API. The delivery plan is in [implementation-plan.md](implementation-plan.md); what each
neighbouring project offers is in [integrations.md](integrations.md).

## Shape

```mermaid
flowchart LR
    subgraph server["foreman (control plane)"]
        API[API + UI] --- SVC[Domain services] --- DB[(SQLite)]
        SVC --- FS[Run storage]
        LLM[Provider broker]
        MCP[MCP gateway]
    end
    subgraph host["execution host"]
        AG[foreman-agent] --- DK[Docker]
        subgraph ctr["run container, no network by default"]
            RN["foreman-runner (PID 1)"] --- HC[herdr-core] --- CC[Claude Code, interactive]
        end
    end
    AG -- "outbound HTTPS" --> API
    AG == "docker exec stdio" ==> RN
    RN -. "tunnel" .-> AG -. "relay" .-> LLM & MCP
    LLM --> ANT[Anthropic API]
    MCP --> UP[Upstream MCP servers]
```

| Binary | Runs | Job |
| --- | --- | --- |
| `foreman` | Server | UI, API, SQLite, triggers, queue, leases, provider broker, MCP gateway, storage, Terralink |
| `foreman-agent` | Each Docker host | Dials out to the server, reconciles containers with assignments, relays events and files |
| `foreman-runner` | PID 1 in every run container | Starts the AI runtime, normalizes its events, enforces policy, validates the result |

Terminology follows the specification: an *agent* is always an execution worker; Claude Code is an *AI runtime*.

## Decisions

### D1. Claude Code runs interactively, under herdr-core, inside the container

The runtime is the full interactive Claude Code, started through go-x `claude/interactive`, as Wisp's workers and
Spaceman do it. `claude -p` is not used.

Interactive mode has no event stream on stdout, so the runner combines four sources:

| Source | Gives |
| --- | --- |
| Transcript JSONL (`claude/transcript`) | Messages, tool calls, results, `structuredPatch` diffs, `permissionDecision`, token usage, `cost-state` |
| Hooks and status line (`claude/hooks`) | Tool start and end as they happen, API failures, running cost, context use |
| Terminal state (OSC 7501 via herdr-core) | Starting, working, blocked, done, error, finished |
| Terminal recording (`term/recording`) | Exact replay of the screen |

The transcript is the authority for content. Hooks only make the live view faster and are matched by `tool_use_id`.

*(spike)* This works in a container with `--network none --read-only --cap-drop ALL`, no-new-privileges and a non-root
user. First API request after 0.26 s. Spaceman's docs say nobody had run herdr-core in a container before.

### D2. A container-side runner, reached over `docker exec` stdio

`foreman-runner` is PID 1 and listens only on a Unix socket inside the container. The agent reaches it by running
`foreman-runner connect` through `docker exec` and speaking HTTP over that process's stdin and stdout.

- It needs no published port, no shared network and no bind-mounted socket, so it works with `--network none` and on
  Docker Desktop, where host Unix sockets cannot be mounted into containers.
- A restarted agent simply connects again. The runner journals events to disk with sequence numbers and the agent
  resumes from the last one the server stored.

Two connections are used: one where the agent calls the runner (start, events, files, stop), and one reversed HTTP/2
connection where the runner calls the agent (provider broker, MCP gateway, egress).

### D3. Containers have no network; Foreman is the only way out

| Policy | Container network | Reachable |
| --- | --- | --- |
| `gateway` (default) | `none` | Provider broker and MCP gateway through the tunnel |
| `allowlist` | `none` | Also the listed hosts, through the runner's proxy and the agent's egress check |
| `full` | Bridge | Everything the host can reach; needs an administrator to allow it |

The boundary is the kernel's network namespace, not a prompt or a proxy variable a program could ignore.

### D4. The real API key never enters the container

| Credential | How it is used | Exposure |
| --- | --- | --- |
| Anthropic API key | Claude Code gets a run token and `ANTHROPIC_BASE_URL` (go-x `GatewayOnly`); the server's broker swaps in the key | Key stays on the server |
| Claude subscription token (`claude setup-token`) | Passed to Claude Code itself; traffic goes unmodified through the egress proxy, limited to `api.anthropic.com` | **The run can read this token** |

Subscription tokens are not swapped in by the broker: that would mean imitating Claude Code's own sign-in. The UI states
the exposure wherever such a credential is configured. *(spike)* With such a token all traffic was
`CONNECT api.anthropic.com:443`.

### D5. Permissions are allow or deny, decided outside the model

- Claude Code runs with `defaultMode: dontAsk`: what the task allows runs, everything else is refused at once.
  *(spike)* Without an explicit mode Claude Code chose `auto`, whose safety check cannot run through a gateway, and
  refused even allowed tools.
- A `PreToolUse` hook records the decision and gives Foreman's reason. A `PermissionRequest` hook always denies.
  `AskUserQuestion` and `EnterPlanMode` are denied.
- A session that reports `blocked` is ended with reason `interaction_required`.
- MCP calls are authorized again by the server's gateway against the run's snapshot. The container's own rules are
  convenience; the gateway is the control.

No state, API or screen for approvals exists.

### D6. Results go through a built-in MCP server and are checked twice

The runner serves `foreman` tools to Claude Code: `submit_result`, `submit_file`, `submit_report`, `report_failure`.
The runner validates at once (type, required files, JSON Schema, sizes, paths opened with `os.Root`) and returns errors
the model can act on. The server validates again when the attempt is finalized.

If a turn ends without a required result, the runner types a reminder into the session, up to a fixed number of times,
then fails the run with `result_missing`. The final chat message is never parsed.

### D7. Agents poll desired state; leases and attempt IDs prevent duplicates

The agent calls `sync` with what it is running and gets back what it should be running (long poll). There are no
one-shot commands to lose.

- Every attempt has its own random ID, and every write from an agent names it. Writes for an attempt that is no longer
  the current one get 409 and the agent removes its container.
- An attempt whose lease expires is `lost`. It is retried only if its failure class allows it, because the work may have
  had outside effects. Foreman does not claim exactly-once execution.
- Containers carry labels for run and attempt, so a restarted agent rebuilds its state from Docker.

### D8. One event model for live and historical views

Events are versioned envelopes with a per-run sequence (`internal/event`). They are stored in an append-only NDJSON file
per run, with a sparse index of sequence to offset in SQLite. SQLite also records the size of the file that is valid, so
what a crash left behind it is cut off. The browser reads pages, then follows an SSE stream from its last sequence; both
use the same renderers. Large payloads are cut.

### D9. go-x for the platform, Orbit's UI kit for the frontend

Orbit and Playhead share code by copying and import no go-x module. go-x has since extracted the same ideas as modules, so
Foreman builds on those; [integrations.md](integrations.md) maps each feature to its module. For the web UI no package exists: Foreman copies Orbit's components,
tokens and shell, as Playhead did.

### D10. Docker through the Engine API

go-x `hostexec` can start and exec in containers by running the `docker` program, but has no image pull, inspect, stats or
event support. The agent uses Docker's Go client (`github.com/moby/moby/client`, Apache-2.0).

### D11. The admin MCP server is the API

`/mcp` offers every operation of `/api/v1` as an MCP tool, through go-x
`mcpserver` over streamable HTTP. Tools are derived from the OpenAPI document:
a GET is `read`, a DELETE `destructive`, anything else `write`, and each tool
carries the permission its operation needs. A call is dispatched in process
through the API's own handler with the caller's API token, so authentication,
permissions, validation and the audit log are the API's; audit entries say
`via: mcp`. Only API tokens are accepted, a caller sees only the tools its token
may use, and there are no approval prompts: a tool does exactly what the API
would do for that token.

## Run lifecycle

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

Any active state can go to `failed`, `cancelled` or `lost`. Transitions are compare-and-swap updates in one place
(`internal/run`), each with a reason code. No state waits for a person.

## Budgets

| Limit | Enforced | Can overshoot |
| --- | --- | --- |
| Wall clock | Agent and server timers | No |
| CPU, memory, processes | Docker cgroups | No |
| Tokens and cost, API key | Broker, before each request | By the requests in flight |
| Tokens and cost, subscription token | Runner, after each message | By the current message |
| Turns, MCP calls | Runner, gateway | No |
| Disk | `--storage-opt` where the storage driver supports it, otherwise a size check | Shown as *hard* or *checked* |

A limit that cannot be enforced on a host blocks placement there; it is never ignored.

## Trust boundaries

| Boundary | Assumption | Control |
| --- | --- | --- |
| Container → runner | Everything in the container is hostile, including what the model runs | Run-scoped token; runner holds no server credential |
| Runner → agent | The runner may be compromised | Agent fixes run and attempt itself; sizes and rates are bounded |
| Agent → server | A host may be compromised | Per-agent credential; access only to attempts leased to it |
| Trigger → run | Payloads are untrusted | Payloads fill declared inputs only, then JSON Schema validation |
| Artifact → browser | Output is hostile | Sanitized rendering, downloads as attachments, strict CSP |

The hook token is readable by processes in the container, so hook events are treated as reports, never as proof.

## Storage layout

```text
data/
  foreman.db
  runs/<run-id>/            stable ID, so renaming a task moves nothing
    events.ndjson
    attempts/<attempt-id>/  terminal recording, transcript, logs
    artifacts/
    workspace.tar.zst
  tmp/                      uploads before their checksum is verified
```
