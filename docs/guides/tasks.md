# Tasks

A task describes work once: what to ask, what input it takes, where it runs, what it may use, what it must deliver and
what it may spend. Every run of the task follows it. Create one under **Tasks → New task**, through the API
(`POST /api/v1/tasks`), the [admin MCP server](admin-mcp.md) or [Terraform](../terraform.md) (`tl_foreman_task`). A run that has no task at all is a [one-off run](runs.md#one-off-runs).

Tasks need `tasks:read` to see, `tasks:write` to change and `tasks:run` to start ([roles](security.md#roles-and-permissions)).

## Revisions

A task has a slug (`parse-feed`, used in run names such as `parse-feed/12` and in addresses) and a specification. Every
save of the specification is a new **revision** with an optional note; a run records the revision it ran. **History**
compares two revisions and restores an old one, as a new revision. A disabled task keeps its configuration and its
triggers but starts no runs.

## The specification

In the editor the fields are spread over tabs; in the API and Terraform they are one JSON document, `spec`. A number
left at `0` takes the default from **Settings → Run Defaults** or **Container Policies**; `-1` means no limit where
having none is allowed.

### General

| Field | |
|---|---|
| `name`, `description`, `icon` | What people see |
| `labels` | `key=value` pairs for finding and grouping tasks |

### Input and prompt

| Field | |
|---|---|
| `input_schema` | A JSON Schema (draft 2020-12 or draft-07) of an object. Every run's input is checked against it before the run is queued; the **Run** dialog is a form made from it. Leave it empty for a task without input |
| `prompt` | Markdown. `{{ input.name }}` inserts an input field; `{{ run.id }}`, `{{ run.number }}`, `{{ task.slug }}` and `{{ trigger.kind }}` are known too. `\{{` keeps the braces as they are. Placeholders only fill in values: there are no functions or conditions |
| `instructions` | Added to Foreman's own system instructions for the run, after the ones from **Settings → General** |

Inside the container the input is also a file, `/foreman/input.json`. The run works in `/workspace`.

![The Input & Prompt tab: the input schema of Parse feed, and its prompt with input placeholders](../../site/public/screenshots/task-prompt.png "Input schema and prompt")

### Runtime and container

| Field | |
|---|---|
| `runtime.model` | The model ID. Empty: the default model of **Settings → General**, or else Claude Code's own default |
| `runtime.effort` | `low`, `medium`, `high`, `xhigh` or `max` |
| `runtime.pool`, `runtime.credential` | A credential pool, or one credential, by ID. Neither: the default pool ([credentials](credentials.md)) |
| `container.image` | The image. Empty: the default image of **Settings → Docker Images**. Which images a task may name is set by the image policy ([install](install.md#the-run-image)) |
| `container.pull` | `missing`, `always` or `never` |
| `container.cpu_millis`, `memory_mb`, `disk_mb`, `tmp_mb`, `pids` | Limits. Defaults: 2,000 millicores, 4,096 MB of memory, 5,120 MB of disk, 512 MB of `/tmp` and 512 processes, each at most the policy's maximum |
| `container.network.policy` | `gateway` (the default: no network; only Foreman's broker and MCP gateway), `allowlist` (also the hosts in `container.network.hosts`, where `*.example.com` matches subdomains) or `full` (unrestricted outbound access on the `foreman-runs` bridge, only when an administrator allows it) |
| `container.env` | Environment variables. **Not for secrets**: everyone who may see the task sees them |
| `placement.agents`, `placement.labels` | Which execution agents may take the runs: by ID, or by labels they must have ([execution agents](execution-agents.md)) |

### Tools and MCP

Claude Code runs with its permission mode set so that it never asks: what the task allows runs, everything else is
refused at once and the model is told so. Tools that wait for a person (asking a question, plan mode) are never
available.

| Field | |
|---|---|
| `tools.builtin` | Claude Code's tools, such as `Read`, `Write`, `Edit`, `Glob`, `Grep`, `Bash`, `WebFetch`, `WebSearch`, `TodoWrite`, `Task`, `NotebookEdit`, and rules that allow a tool only in part, such as `Bash(git *)` or `WebFetch(domain:example.com)` |
| `tools.mcp` | Grants of MCP tools, per server: `[{"server": "issues", "tools": ["list_issues", "get_issue"]}]`. The model sees them as `mcp__issues__list_issues`, and the [MCP gateway](mcp-servers.md) checks every call against the grants again |

A network policy and a tool are separate: allowing `WebFetch` does not open the network, and the `allowlist` policy is
what lets `Bash(curl *)` reach a host.

![The Tools & MCP tab: two of Claude Code's tools allowed, and three tools of the Issue tracker MCP server granted](../../site/public/screenshots/task-tools.png "Tools and MCP grants")

### Results

A run delivers its result through Foreman's own tools, never through its last chat message. The runner checks a
submission at once and tells the model what is wrong, so it can correct it; the server checks it again when the run
ends. If the model stops without the required result, the runner reminds it a few times and then fails the run with
`result_missing`.

| `result.type` | The run submits | With |
|---|---|---|
| `none` | Nothing; the run succeeds when Claude Code finishes | |
| `text`, `markdown` | A text | `submit_result` |
| `json` | A JSON value, checked against `result.schema` (JSON Schema) | `submit_result` |
| `report` | A Markdown or HTML file it wrote below `/output` | `submit_report` |
| `file`, `files` | Files it wrote below `/output` or `/workspace` | `submit_file` |

Every type except `none` also has `submit_file` for extra files, and every run has `report_failure`, which ends it as
failed with the model's reason: better than guessing when nobody will answer. `result.required` names files that must
be submitted, `result.description` tells the model what the result should contain, and `max_bytes` and `max_files`
bound all submissions together (defaults: 50 MB and 50 files).

### Budgets and limits

| Field | Enforced by |
|---|---|
| `limits.timeout_seconds` | The agent and the server. Every run has one; the default is 30 minutes, the most a week |
| `limits.input_tokens`, `output_tokens`, `total_tokens` | The provider broker, before each model request. Total counts input, output and cache writes, not cache reads |
| `limits.cost_usd` | The broker, as a decimal such as `"2.50"`, at the [model prices](usage.md) |
| `limits.max_turns` | The runner |
| `limits.mcp_calls` | The MCP gateway |

A run that reaches a token or cost budget ends as `budget_exceeded`, and further model requests are refused. With an
API key the broker checks before each request, so the requests in flight can overshoot a little; with a subscription
token the runner checks after each message ([architecture: budgets](../architecture.md#budgets)).

### Concurrency and retries

| Field | |
|---|---|
| `concurrency.max_runs` | Runs of this task at once. `0`: one, or no limit with `parallel` |
| `concurrency.overlap` | When a run starts while others are active: `queue` (wait, the default), `parallel` (run together), `skip` (start nothing) or `replace` (cancel the older runs) |
| `retry.max_attempts` | Attempts in total, at most 10 (default 3). Only failures whose cause lies outside the task are tried again, such as an image that could not be pulled, a container that disappeared or an agent that lost its runner. What the model reports as failed, a missing result and a wait for a person are never retried |
| `retry.backoff_seconds` | The pause before the second attempt, doubling each time (default 30) |

### Retention and persistence

| Field | |
|---|---|
| `retention.logs_days` | Days to keep events, the transcript and the terminal recording (default 30; `-1` forever) |
| `retention.artifacts_days` | Days to keep submitted results (default 90) |
| `retention.keep_workspace`, `workspace_days` | Archive `/workspace` after the run, and for how long (default 7 days) |
| `persistence` | Memory and storage kept between runs ([memory and storage](memory.md)) |

The defaults are under **Settings → Storage & Retention**, which also sets after how many days a whole run is deleted
(never, by default).

## An example

The demo's Parse feed task, as JSON:

```json
{
  "name": "Parse feed",
  "labels": { "team": "content" },
  "description": "Reads an RSS or Atom feed and writes a short report of the newest articles.",
  "prompt": "Read the feed at {{ input.feed_url }}.\n\nWrite `report.md` with the newest {{ input.limit }} articles: title, link, date and a one-sentence summary each, newest first. Note articles that could not be read.",
  "input_schema": {
    "type": "object",
    "required": ["feed_url"],
    "additionalProperties": false,
    "properties": {
      "feed_url": { "type": "string", "format": "uri", "title": "Feed URL", "description": "RSS or Atom feed" },
      "limit": { "type": "integer", "title": "Articles", "minimum": 1, "maximum": 100, "default": 20 }
    }
  },
  "container": {
    "cpu_millis": 2000, "memory_mb": 4096, "disk_mb": 5120,
    "network": { "policy": "allowlist", "hosts": ["hnrss.org", "*.githubusercontent.com"] }
  },
  "tools": { "builtin": ["Read", "Write", "Edit", "WebFetch", "Bash(curl *)", "Bash(python3 *)"] },
  "result": { "type": "report", "required": ["report.md"], "description": "report.md with one section per article" },
  "limits": { "timeout_seconds": 900, "total_tokens": 100000, "cost_usd": "2" },
  "concurrency": { "max_runs": 1, "overlap": "queue" },
  "retention": { "logs_days": 30, "artifacts_days": 90, "workspace_days": 7 },
  "persistence": { "memory": true, "storage": true, "storage_mb": 64 }
}
```

`POST /api/v1/tasks/preview` checks a specification and renders its prompt without saving it; the editor uses it to
show errors next to their fields.
