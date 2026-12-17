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
            RN["foreman-runner"] --- HC[herdr-core] --- CC[Claude Code, interactive]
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
| `foreman-runner` | The entrypoint of every run container, under Docker's init | Starts the AI runtime, normalizes its events, enforces policy, validates the result |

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

`foreman-runner` is the container's entrypoint (Docker's init is PID 1 and reaps orphans) and listens only on a Unix socket inside the container. The agent reaches it by running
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

### D12. Memory and storage persist per task, on the server

A task may keep two things between its runs, each optional:

| Kind | In the container | What it is |
| --- | --- | --- |
| `memory` | `/memory` | Claude Code's own auto memory (`MEMORY.md` and topic files): `autoMemoryEnabled` with `autoMemoryDirectory: /memory`, in the session settings. Claude Code reads it when a session starts and keeps it up to date itself. With memory off, auto memory is turned off |
| `storage` | `/storage` | Files the task keeps for later runs; the system prompt says so |

```json
"persistence": { "memory": true, "storage": true, "storage_mb": 256, "save": "success" }
```

- **Central, versioned.** Both live on the server, not on an execution host, so any agent can run the task and losing a
  host loses nothing. Each save is a new version, a tar stream compressed with zstd, in
  `data/tasks/<task-id>/<kind>/<version>.tar.zst`; each version records its format (`tar+zstd`) so another can be added
  later. The newest 10 are kept. Version numbers are never reused, even after a clear. Versions can be listed, browsed,
  downloaded, restored (as a new version) and cleared.
- **One run at a time.** A task with persistence may not use `overlap: parallel` or `max_runs` above 1. When a run is
  assigned, the attempt records the version it starts from (`run_attempts.state_base`); at the end the server saves
  only if that is still the newest version, so a superseded or replaced attempt can never overwrite a newer one.
- **When it is saved.** `save: success` (the default) keeps state only from succeeded runs; `always` also from failed,
  timed-out and over-budget runs. Cancelled runs never save, nor attempts that are tried again. The run's events say
  what was kept, or why not.
- **Flow.** The agent downloads the base version from the server and hands it to the runner before the start, which
  unpacks it into `/memory` and `/storage` through `os.Root` (files and directories only: no links, devices or pipes,
  no absolute paths or `..`, size- and count-limited). After the run the runner archives both directories (links are
  left out) and the agent uploads them like the workspace archive, with resume. The server reads each archive whole,
  with the same checks, before it saves it, linking the upload into place.
- **Limits.** Memory is capped at 16 MB and 1,000 files, storage at `storage_mb` (default 256, at most 1024 and the
  container policy's disk limit) and 100,000 files, unpacked. The zstd decoder's window is bounded to 64 MB. A run that
  leaves more fails to save, which the run's events say; its result stands. The kept directories count against the
  run's disk limit.
- **Permissions.** The kept directories are added to Claude Code's directories, with `Read`, `Write` and `Edit` allowed
  there whatever tools the task allows; the runtime needs them to keep its memory.
- **Trust.** The contents are written by runs, so they are untrusted: the server never runs or renders them as HTML,
  shows text files as plain text, serves downloads as attachments, and showing contents needs `runs:sensitive`.
- **The image** must provide `/memory` and `/storage` writable by user 10001; without them the run fails with
  `image_incompatible`.

*(verified)* With Claude Code 2.1.351, a second run's first request carried the first run's `/memory/MEMORY.md` as
auto memory (`internal/app/state_docker_test.go`).

### D13. Trigger conditions are expr-lang expressions, checked before a run exists

A webhook or Pulse trigger may have a `condition`: an [expr-lang](https://expr-lang.org) expression that must be true
for a delivery to start a run, such as `event.data.value >= 30` on `evt.pulse.state.changed.playhead.liked_count`.

- **The same names as the input mapping.** Webhooks see `payload`, `headers`, `query` and `trigger`; Pulse triggers
  see `event` (`id`, `type`, `subject`, `source`, `time`, `data`) and `trigger`. A Pulse state's changes are events
  on `evt.pulse.state.changed.<name>` with the state in `data`, so its value is `event.data.value`. Schedules have
  nothing to test and refuse a condition.
- **Checked on save.** The expression is compiled against a typed environment of its kind with `AsBool` and at most
  500 nodes, so an unknown name, a syntax error or a result that is not true or false is refused with the reason;
  `POST /triggers/check-condition` does the same for the editor and evaluates it on a sample.
- **A sandbox by construction.** expr-lang has no I/O, no loops without bounds and no access to Go beyond the
  environment, which holds only the delivery's decoded JSON. Programs always end; the 1 MiB body limit and the node
  limit bound their cost.
- **Filtered, not rejected.** A delivery whose condition is false, or cannot be evaluated (such as comparing a missing
  field with a number), starts nothing and is kept as `filtered` with the reason; a webhook answers 200. It is still
  recorded so a repeated event is recognised, and the latest 100 filtered deliveries of a trigger are kept. One that
  could not be evaluated becomes the trigger's last error, as it most likely means the condition is wrong. Pulse
  acknowledges filtered events, so they are not delivered again.
- **Why expr-lang.** It is what Porch and Harbor Pilot already use for the same job, it compiles once and is checked
  statically, and go-x has no expression package.

### D14. The agents lend Claude Code; no image carries it

Claude Code is Anthropic's proprietary program, so the published run image `foreman-claude` does not contain it.
Each agent downloads it from Anthropic's release host and mounts it read-only into each run.

- **go-x `claude/dist`.** It resolves a channel (`stable`, `latest`) or an exact version, downloads the release for
  the Docker host's platform, checks size and SHA-256 against the release manifest before anything is executable, and
  keeps a cache whose garbage collection never removes a version a run holds. `internal/claudecode` adds what is
  Foreman's: the setting, the copies runs read, and passing over a release that does not start.
- **One setting, on the server.** `claude_code` in the container policy, `stable` by default, travels to the agents
  with every sync. A channel is checked every 15 minutes and its new release downloaded ahead of runs; a run takes the
  newest verified release and never waits for a download while an older one is there. A release that twice fails to
  start Claude Code is passed over until the agent restarts. `image` turns all of this off.
- **The one mount from outside.** The cache stays private to the agent (0700). Runs see a second directory of
  hard links (or copies) that other users may read, mounted read-only at `/opt/foreman/claude-code`; the runner gets
  the path in `FOREMAN_CLAUDE_CODE`, which a task cannot set. The agent chooses directory and source; nothing a task
  configures reaches it. When the agent runs in a container, the directory is a named volume that runs mount by name,
  since Docker resolves a bind mount on its host.
- **Why not install it when the container starts.** Runs have no network, a download per run would be slow and fail
  whenever the release host is unreachable, and a running Claude Code updating itself would change under the run.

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
| Agent → run, Claude Code | The release host or the network may serve a wrong file | Only versions whose size and SHA-256 match the release manifest run; the mount is read-only; the manifest's signature is not checked |
| Trigger → run | Payloads are untrusted | Payloads fill declared inputs only, then JSON Schema validation; conditions are expr-lang over the decoded payload, with no I/O |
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
  tasks/<task-id>/<kind>/   memory and storage versions, <version>.tar.zst
  tmp/                      uploads before their checksum is verified
```
